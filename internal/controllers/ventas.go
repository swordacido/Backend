package controllers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"

	"huasteca-backend/internal/database"
	"huasteca-backend/internal/models"
)

type VentasController struct{}

func NewVentasController() *VentasController { return &VentasController{} }

func newOrderNumber() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("ORD-%s-%s", time.Now().Format("20060102"), hex.EncodeToString(b))
}

func (vc *VentasController) GetVentas(c *gin.Context) {
	userID, _ := c.Get("user_id")
	roleVal, _ := c.Get("role")
	role, _ := roleVal.(models.Role)
	page, limit := paginationParams(c, 20, 100)

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	filter := bson.M{}
	switch role {
	case models.RoleADMIN:
		if v := c.Query("vendedor_id"); v != "" {
			if oid, err := primitive.ObjectIDFromHex(v); err == nil {
				filter["vendedor_id"] = oid
			}
		}
		if v := c.Query("comprador_id"); v != "" {
			if oid, err := primitive.ObjectIDFromHex(v); err == nil {
				filter["comprador_id"] = oid
			}
		}
	case models.RoleVENDEDOR:
		filter["vendedor_id"] = userID
	default:
		filter["comprador_id"] = userID
	}
	if status := c.Query("status"); status != "" {
		filter["status"] = status
	}

	col := database.GetCollection("ventas")
	total, err := col.CountDocuments(ctx, filter)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Error fetching sales"})
		return
	}
	cursor, err := col.Find(ctx, filter, findOptions(page, limit, bson.D{{Key: "fecha", Value: -1}}))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Error fetching sales"})
		return
	}
	defer cursor.Close(ctx)

	ventas := []models.Venta{}
	if err := cursor.All(ctx, &ventas); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Error decoding sales"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ventas": ventas, "items": ventas, "total": total, "page": page, "limit": limit, "total_pages": totalPages(total, limit)})
}

func (vc *VentasController) GetOrders(c *gin.Context) {
	userID, _ := c.Get("user_id")
	roleVal, _ := c.Get("role")
	role, _ := roleVal.(models.Role)
	page, limit := paginationParams(c, 20, 100)

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	filter := bson.M{}
	switch role {
	case models.RoleADMIN:
	case models.RoleVENDEDOR:
		// sellers see orders containing their products
		filter["items.vendedor_id"] = userID
	default:
		filter["comprador_id"] = userID
	}
	if status := c.Query("status"); status != "" {
		filter["status"] = status
	}

	col := database.GetCollection("orders")
	total, err := col.CountDocuments(ctx, filter)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Error fetching orders"})
		return
	}
	cursor, err := col.Find(ctx, filter, findOptions(page, limit, bson.D{{Key: "created_at", Value: -1}}))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Error fetching orders"})
		return
	}
	defer cursor.Close(ctx)
	orders := []models.Order{}
	if err := cursor.All(ctx, &orders); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Error decoding orders"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"orders": orders, "items": orders, "total": total, "page": page, "limit": limit, "total_pages": totalPages(total, limit)})
}

func (vc *VentasController) CreateVenta(c *gin.Context) {
	userIDVal, exists := c.Get("user_id")
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}
	userID, _ := userIDVal.(primitive.ObjectID)

	var input struct {
		ProductoID string `json:"producto_id"`
		Cantidad   int    `json:"cantidad"`
	}
	if err := c.ShouldBindJSON(&input); err != nil || input.ProductoID == "" || input.Cantidad <= 0 || input.Cantidad > MaxItemQuantity {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("producto_id y cantidad (1-%d) son requeridos", MaxItemQuantity)})
		return
	}
	order, err := vc.createOrderInternal(c.Request.Context(), userID, []struct {
		ProductoID string
		Cantidad   int
	}{{ProductoID: input.ProductoID, Cantidad: input.Cantidad}}, "", "", "COMPRA_DIRECTA")
	if err != nil {
		status := http.StatusBadRequest
		if err == mongo.ErrNoDocuments {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	// legacy response shape includes venta
	var venta models.Venta
	if len(order.Items) > 0 {
		_ = database.GetCollection("ventas").FindOne(c.Request.Context(), bson.M{"order_id": order.ID}).Decode(&venta)
	}
	c.JSON(http.StatusCreated, gin.H{"message": "Purchase completed", "venta": venta, "order": order})
}

func (vc *VentasController) CreateOrder(c *gin.Context) {
	userIDVal, exists := c.Get("user_id")
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}
	userID, _ := userIDVal.(primitive.ObjectID)

	var req struct {
		Items []struct {
			ProductoID string `json:"producto_id"`
			Cantidad   int    `json:"cantidad"`
		} `json:"items"`
		PaymentMethod   string `json:"payment_method"`
		ShippingAddress string `json:"shipping_address"`
		Notes           string `json:"notes"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Items) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "items requeridos"})
		return
	}
	if len(req.Items) > MaxOrderItems {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Máximo %d artículos por pedido", MaxOrderItems)})
		return
	}
	items := make([]struct {
		ProductoID string
		Cantidad   int
	}, 0, len(req.Items))
	for _, it := range req.Items {
		if it.ProductoID == "" || it.Cantidad <= 0 || it.Cantidad > MaxItemQuantity {
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Cada item requiere producto_id y cantidad entre 1 y %d", MaxItemQuantity)})
			return
		}
		items = append(items, struct {
			ProductoID string
			Cantidad   int
		}{ProductoID: it.ProductoID, Cantidad: it.Cantidad})
	}

	req.ShippingAddress = clampLen(req.ShippingAddress, MaxShippingAddressLen)
	req.Notes = clampLen(req.Notes, MaxOrderNotesLen)

	paymentMethod := req.PaymentMethod
	if paymentMethod == "" {
		paymentMethod = "PENDIENTE"
	}
	if paymentMethod != "PENDIENTE" && paymentMethod != "CONTRA_ENTREGA" {
		// Stripe/others deferred as requested
		paymentMethod = "PENDIENTE"
	}

	order, err := vc.createOrderInternal(c.Request.Context(), userID, items, paymentMethod, req.ShippingAddress, req.Notes)
	if err != nil {
		status := http.StatusBadRequest
		if err == mongo.ErrNoDocuments {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusCreated, gin.H{"message": "Order created", "order": order})
}

func (vc *VentasController) createOrderInternal(reqCtx context.Context, userID primitive.ObjectID, items []struct {
	ProductoID string
	Cantidad   int
}, paymentMethod, shippingAddress, notes string) (*models.Order, error) {
	ctx, cancel := context.WithTimeout(reqCtx, 15*time.Second)
	defer cancel()

	productsCol := database.GetCollection("products")
	ordersCol := database.GetCollection("orders")
	ventasCol := database.GetCollection("ventas")

	type reserved struct {
		productID primitive.ObjectID
		cantidad  int
	}
	reservations := []reserved{}
	orderItems := make([]models.OrderItem, 0, len(items))
	total := 0.0

	for _, it := range items {
		pid, err := primitive.ObjectIDFromHex(it.ProductoID)
		if err != nil {
			return nil, fmt.Errorf("Invalid product ID")
		}
		var product models.Product
		if err := productsCol.FindOne(ctx, bson.M{"_id": pid}).Decode(&product); err != nil {
			if err == mongo.ErrNoDocuments {
				return nil, fmt.Errorf("Product not found")
			}
			return nil, fmt.Errorf("Failed to fetch product")
		}
		if product.Stock < it.Cantidad {
			// rollback
			for _, r := range reservations {
				_, _ = productsCol.UpdateOne(ctx, bson.M{"_id": r.productID}, bson.M{"$inc": bson.M{"stock": r.cantidad}})
			}
			return nil, fmt.Errorf("Not enough stock for %s", product.Nombre)
		}
		res, err := productsCol.UpdateOne(ctx,
			bson.M{"_id": pid, "stock": bson.M{"$gte": it.Cantidad}},
			bson.M{"$inc": bson.M{"stock": -it.Cantidad}, "$set": bson.M{"updated_at": time.Now()}},
		)
		if err != nil || res.MatchedCount == 0 {
			for _, r := range reservations {
				_, _ = productsCol.UpdateOne(ctx, bson.M{"_id": r.productID}, bson.M{"$inc": bson.M{"stock": r.cantidad}})
			}
			return nil, fmt.Errorf("Not enough stock for %s", product.Nombre)
		}
		reservations = append(reservations, reserved{productID: pid, cantidad: it.Cantidad})
		subtotal := math.Round(product.Precio*float64(it.Cantidad)*100) / 100
		total += subtotal
		img := product.ImagenURL
		if img == "" && len(product.Imagenes) > 0 {
			img = product.Imagenes[0]
		}
		orderItems = append(orderItems, models.OrderItem{
			ProductoID: pid, ProductoNombre: product.Nombre, Cantidad: it.Cantidad,
			PrecioUnitario: product.Precio, Subtotal: subtotal, VendedorID: product.VendedorID, ImagenURL: img,
		})
	}

	now := time.Now()
	status := models.OrderStatusPending
	if paymentMethod == "CONTRA_ENTREGA" {
		status = models.OrderStatusPaid
	}
	order := models.Order{
		ID: primitive.NewObjectID(), OrderNumber: newOrderNumber(), CompradorID: userID,
		Items: orderItems, Total: math.Round(total * 100) / 100, Status: status,
		PaymentMethod: paymentMethod, ShippingAddress: shippingAddress, Notes: notes,
		CreatedAt: now, UpdatedAt: now,
	}
	if _, err := ordersCol.InsertOne(ctx, order); err != nil {
		for _, r := range reservations {
			_, _ = productsCol.UpdateOne(ctx, bson.M{"_id": r.productID}, bson.M{"$inc": bson.M{"stock": r.cantidad}})
		}
		return nil, fmt.Errorf("Failed to create order")
	}

	ventaDocs := make([]interface{}, 0, len(orderItems))
	for _, it := range orderItems {
		ventaDocs = append(ventaDocs, models.Venta{
			ID: primitive.NewObjectID(), OrderID: order.ID, OrderNumber: order.OrderNumber,
			ProductoID: it.ProductoID, ProductoNombre: it.ProductoNombre, Cantidad: it.Cantidad,
			PrecioUnitario: it.PrecioUnitario, Total: it.Subtotal, CompradorID: userID,
			VendedorID: it.VendedorID, Status: status, Fecha: now,
		})
	}
	if len(ventaDocs) > 0 {
		if _, err := ventasCol.InsertMany(ctx, ventaDocs); err != nil {
			_, _ = ordersCol.DeleteOne(ctx, bson.M{"_id": order.ID})
			for _, r := range reservations {
				_, _ = productsCol.UpdateOne(ctx, bson.M{"_id": r.productID}, bson.M{"$inc": bson.M{"stock": r.cantidad}})
			}
			return nil, fmt.Errorf("Failed to create sales records")
		}
	}

	return &order, nil
}

func (vc *VentasController) UpdateOrderStatus(c *gin.Context) {
	roleVal, _ := c.Get("role")
	role, _ := roleVal.(models.Role)
	if role != models.RoleADMIN {
		c.JSON(http.StatusForbidden, gin.H{"error": "Only admin can update order status"})
		return
	}
	orderID, ok := objectIDParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Status == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "status requerido"})
		return
	}
	status := models.OrderStatus(req.Status)
	switch status {
	case models.OrderStatusPending, models.OrderStatusPaid, models.OrderStatusShipped, models.OrderStatusDelivered, models.OrderStatusCancelled:
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid status"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	res, err := database.GetCollection("orders").UpdateOne(ctx, bson.M{"_id": orderID}, bson.M{"$set": bson.M{"status": status, "updated_at": time.Now()}})
	if err != nil || res.MatchedCount == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Order not found"})
		return
	}
	_, _ = database.GetCollection("ventas").UpdateMany(ctx, bson.M{"order_id": orderID}, bson.M{"$set": bson.M{"status": status}})
	c.JSON(http.StatusOK, gin.H{"message": "Order status updated", "status": status})
}

func (vc *VentasController) GetOrderByID(c *gin.Context) {
	userID, _ := c.Get("user_id")
	roleVal, _ := c.Get("role")
	role, _ := roleVal.(models.Role)
	uid, _ := userID.(primitive.ObjectID)
	orderID, ok := objectIDParam(c, "id")
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var order models.Order
	if err := database.GetCollection("orders").FindOne(ctx, bson.M{"_id": orderID}).Decode(&order); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Order not found"})
		return
	}
	if role == models.RoleCLIENTE && order.CompradorID != uid {
		c.JSON(http.StatusForbidden, gin.H{"error": "Not authorized"})
		return
	}
	if role == models.RoleVENDEDOR {
		allowed := false
		for _, it := range order.Items {
			if it.VendedorID == uid {
				allowed = true
				break
			}
		}
		if !allowed {
			c.JSON(http.StatusForbidden, gin.H{"error": "Not authorized"})
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"order": order})
}
