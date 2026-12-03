package controllers

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"

	"huasteca-backend/internal/database"
	"huasteca-backend/internal/models"
)

type returnCreateRequest struct {
	ProductoID string `json:"producto_id"`
	Cantidad   int    `json:"cantidad"`
	Reason     string `json:"reason"`
}

type returnReviewRequest struct {
	Approve bool   `json:"approve"`
	Comment string `json:"comment"`
}

func (vc *VentasController) CreateReturnRequest(c *gin.Context) {
	userID, exists := c.Get("user_id")
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}
	orderID, ok := objectIDParam(c, "id")
	if !ok {
		return
	}
	var req returnCreateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}
	productID, err := primitive.ObjectIDFromHex(req.ProductoID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid producto_id"})
		return
	}
	req.Cantidad = clampInt(req.Cantidad, 1, MaxItemQuantity)
	req.Reason = clampLen(req.Reason, MaxReturnReasonLen)

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	var order models.Order
	if err := database.GetCollection("orders").FindOne(ctx, bson.M{"_id": orderID}).Decode(&order); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Order not found"})
		return
	}
	if order.CompradorID != userID.(primitive.ObjectID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "No autorizado para esta orden"})
		return
	}
	if time.Since(order.CreatedAt) > time.Duration(ReturnWindowMinutes)*time.Minute {
		c.JSON(http.StatusBadRequest, gin.H{"error": "El plazo de devolución de 10 minutos ha expirado"})
		return
	}

	var matched *models.OrderItem
	for i := range order.Items {
		if order.Items[i].ProductoID == productID {
			matched = &order.Items[i]
			break
		}
	}
	if matched == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Producto no encontrado en la orden"})
		return
	}
	if req.Cantidad > matched.Cantidad {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Cantidad inválida"})
		return
	}

	returnsCol := database.GetCollection("return_requests")
	existsFilter := bson.M{"order_id": orderID, "producto_id": productID, "vendedor_id": matched.VendedorID, "status": models.ReturnStatusPending}
	if err := returnsCol.FindOne(ctx, existsFilter).Err(); err == nil {
		c.JSON(http.StatusConflict, gin.H{"error": "Ya existe una solicitud de devolución pendiente para este producto"})
		return
	} else if err != mongo.ErrNoDocuments {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to check return requests"})
		return
	}

	buyerName := ""
	var buyer models.User
	if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": userID.(primitive.ObjectID)}).Decode(&buyer); err == nil {
		buyerName = buyer.Name
	}

	now := time.Now()
	rr := models.ReturnRequest{
		ID:             primitive.NewObjectID(),
		OrderID:        orderID,
		OrderNumber:    order.OrderNumber,
		CompradorID:    userID.(primitive.ObjectID),
		CompradorName:  buyerName,
		VendedorID:     matched.VendedorID,
		ProductoID:     matched.ProductoID,
		ProductoNombre: matched.ProductoNombre,
		Cantidad:       req.Cantidad,
		Monto:          matched.PrecioUnitario * float64(req.Cantidad),
		Reason:         req.Reason,
		Status:         models.ReturnStatusPending,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if _, err := returnsCol.InsertOne(ctx, rr); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create return request"})
		return
	}
	c.JSON(http.StatusCreated, gin.H{"return_request": rr})
}

func (vc *VentasController) GetReturnRequests(c *gin.Context) {
	userID, exists := c.Get("user_id")
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}
	roleVal, _ := c.Get("role")
	role, _ := roleVal.(models.Role)
	page, limit := paginationParams(c, 20, 100)
	filter := bson.M{}
	if role == models.RoleVENDEDOR {
		filter["vendedor_id"] = userID.(primitive.ObjectID)
	} else if role == models.RoleADMIN {
		if v := c.Query("vendedor_id"); v != "" {
			if oid, err := primitive.ObjectIDFromHex(v); err == nil { filter["vendedor_id"] = oid }
		}
		if v := c.Query("comprador_id"); v != "" {
			if oid, err := primitive.ObjectIDFromHex(v); err == nil { filter["comprador_id"] = oid }
		}
	} else {
		c.JSON(http.StatusForbidden, gin.H{"error": "Solo vendedor y admin pueden ver devoluciones"})
		return
	}
	if status := c.Query("status"); status != "" {
		filter["status"] = models.ReturnStatus(status)
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	col := database.GetCollection("return_requests")
	total, err := col.CountDocuments(ctx, filter)
	if err != nil { c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to count return requests"}); return }
	cursor, err := col.Find(ctx, filter, findOptions(page, limit, bson.D{{Key: "created_at", Value: -1}}))
	if err != nil { c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch return requests"}); return }
	defer cursor.Close(ctx)
	items := []models.ReturnRequest{}
	if err := cursor.All(ctx, &items); err != nil { c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to decode return requests"}); return }
	c.JSON(http.StatusOK, gin.H{"returns": items, "items": items, "total": total, "page": page, "limit": limit, "total_pages": totalPages(total, limit)})
}

func (vc *VentasController) ReviewReturnRequest(c *gin.Context) {
	userID, exists := c.Get("user_id")
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}
	roleVal, _ := c.Get("role")
	role, _ := roleVal.(models.Role)
	id, ok := objectIDParam(c, "id")
	if !ok { return }
	var req returnReviewRequest
	if err := c.ShouldBindJSON(&req); err != nil { c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"}); return }
	req.Comment = clampLen(req.Comment, MaxReturnReasonLen)

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	col := database.GetCollection("return_requests")
	var rr models.ReturnRequest
	if err := col.FindOne(ctx, bson.M{"_id": id}).Decode(&rr); err != nil { c.JSON(http.StatusNotFound, gin.H{"error": "Return request not found"}); return }
	if role == models.RoleVENDEDOR && rr.VendedorID != userID.(primitive.ObjectID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "No autorizado"}); return
	}
	if rr.Status != models.ReturnStatusPending {
		c.JSON(http.StatusBadRequest, gin.H{"error": "La solicitud ya fue revisada"}); return
	}
	newStatus := models.ReturnStatusRejected
	if req.Approve { newStatus = models.ReturnStatusApproved }
	now := time.Now()
	reviewer := userID.(primitive.ObjectID)
	res, err := col.UpdateOne(ctx, bson.M{"_id": id, "status": models.ReturnStatusPending}, bson.M{"$set": bson.M{"status": newStatus, "decision_comment": req.Comment, "reviewed_by": reviewer, "reviewed_at": now, "updated_at": now}})
	if err != nil || res.MatchedCount == 0 { c.JSON(http.StatusConflict, gin.H{"error": "No se pudo actualizar la solicitud"}); return }

	if req.Approve {
		_, _ = database.GetCollection("products").UpdateOne(ctx, bson.M{"_id": rr.ProductoID}, bson.M{"$inc": bson.M{"stock": rr.Cantidad}})
		_, _ = database.GetCollection("ventas").UpdateMany(ctx, bson.M{"order_id": rr.OrderID, "producto_id": rr.ProductoID, "vendedor_id": rr.VendedorID}, bson.M{"$set": bson.M{"status": models.OrderStatusCancelled}})
	}
	c.JSON(http.StatusOK, gin.H{"message": "Solicitud actualizada", "status": newStatus})
}

func (vc *VentasController) GetMyReturnRequests(c *gin.Context) {
	userID, exists := c.Get("user_id")
	if !exists { c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"}); return }
	page, limit := paginationParams(c, 20, 100)
	filter := bson.M{"comprador_id": userID.(primitive.ObjectID)}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	col := database.GetCollection("return_requests")
	total, err := col.CountDocuments(ctx, filter)
	if err != nil { c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to count return requests"}); return }
	cursor, err := col.Find(ctx, filter, findOptions(page, limit, bson.D{{Key: "created_at", Value: -1}}))
	if err != nil { c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch return requests"}); return }
	defer cursor.Close(ctx)
	items := []models.ReturnRequest{}
	if err := cursor.All(ctx, &items); err != nil { c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to decode return requests"}); return }
	c.JSON(http.StatusOK, gin.H{"returns": items, "items": items, "total": total, "page": page, "limit": limit, "total_pages": totalPages(total, limit)})
}
