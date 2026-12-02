package controllers

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo/options"

	"huasteca-backend/internal/database"
	"huasteca-backend/internal/models"
	"huasteca-backend/internal/security"
)

type AdminUsersController struct{}

func NewAdminUsersController() *AdminUsersController { return &AdminUsersController{} }

func (ac *AdminUsersController) UpdateUserRole(c *gin.Context) {
	targetID, ok := objectIDParam(c, "id")
	if !ok { return }
	adminID := c.MustGet("user_id").(primitive.ObjectID)
	if targetID == adminID {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Cannot change your own role"})
		return
	}
	var req struct { Role models.Role `json:"role" binding:"required"` }
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}
	switch req.Role {
	case models.RoleADMIN, models.RoleVENDEDOR, models.RoleCLIENTE:
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid role"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var target models.User
	if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": targetID}).Decode(&target); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return
	}
	if target.Role == models.RoleADMIN {
		c.JSON(http.StatusForbidden, gin.H{"error": "Cannot modify another admin"})
		return
	}
	_, err := database.GetCollection("users").UpdateOne(ctx, bson.M{"_id": targetID}, bson.M{"$set": bson.M{"role": req.Role, "updated_at": time.Now()}})
	if err != nil { c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update role"}); return }
	c.JSON(http.StatusOK, gin.H{"message": "Role updated", "role": req.Role})
}

func (ac *AdminUsersController) BanUser(c *gin.Context) {
	targetID, ok := objectIDParam(c, "id")
	if !ok { return }
	adminID := c.MustGet("user_id").(primitive.ObjectID)
	if targetID == adminID { c.JSON(http.StatusBadRequest, gin.H{"error": "Cannot ban yourself"}); return }
	var req struct {
		Type    models.BanType `json:"type" binding:"required"`
		Reason  string         `json:"reason"`
		Days    int            `json:"days"`
	}
	if err := c.ShouldBindJSON(&req); err != nil { c.JSON(http.StatusBadRequest, gin.H{"error":"Invalid request"}); return }
	req.Reason = clampLen(req.Reason, 300)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var target models.User
	if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": targetID}).Decode(&target); err != nil { c.JSON(http.StatusNotFound, gin.H{"error":"User not found"}); return }
	if target.Role == models.RoleADMIN { c.JSON(http.StatusForbidden, gin.H{"error":"Cannot ban another admin"}); return }
	update := bson.M{"updated_at": time.Now(), "ban_reason": req.Reason, "banned_at": time.Now()}
	switch req.Type {
	case models.BanPermanent:
		update["ban_type"] = models.BanPermanent
		update["disabled"] = true
		update["banned_until"] = nil
	case models.BanTemporary:
		if req.Days < 1 { req.Days = 1 }
		if req.Days > 3650 { req.Days = 3650 }
		until := time.Now().Add(time.Duration(req.Days) * 24 * time.Hour)
		update["ban_type"] = models.BanTemporary
		update["disabled"] = true
		update["banned_until"] = until
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error":"Invalid ban type"})
		return
	}
	if _, err := database.GetCollection("users").UpdateOne(ctx, bson.M{"_id": targetID}, bson.M{"$set": update}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error":"Failed to ban user"}); return
	}
	_ = security.RevokeAllSessions(ctx, targetID, "banned")
	c.JSON(http.StatusOK, gin.H{"message":"User banned"})
}

func (ac *AdminUsersController) UnbanUser(c *gin.Context) {
	targetID, ok := objectIDParam(c, "id")
	if !ok { return }
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var target models.User
	if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": targetID}).Decode(&target); err != nil { c.JSON(http.StatusNotFound, gin.H{"error":"User not found"}); return }
	if target.Role == models.RoleADMIN { c.JSON(http.StatusForbidden, gin.H{"error":"Cannot modify another admin"}); return }
	_, err := database.GetCollection("users").UpdateOne(ctx, bson.M{"_id": targetID}, bson.M{"$set": bson.M{"disabled": false, "ban_type": models.BanNone, "ban_reason": "", "banned_until": nil, "updated_at": time.Now()}, "$unset": bson.M{"banned_at": ""}})
	if err != nil { c.JSON(http.StatusInternalServerError, gin.H{"error":"Failed to unban user"}); return }
	c.JSON(http.StatusOK, gin.H{"message":"User unbanned"})
}

func (ac *AdminUsersController) DeleteUser(c *gin.Context) {
	targetID, ok := objectIDParam(c, "id")
	if !ok { return }
	adminID := c.MustGet("user_id").(primitive.ObjectID)
	if targetID == adminID { c.JSON(http.StatusBadRequest, gin.H{"error":"Cannot delete yourself"}); return }
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var target models.User
	if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": targetID}).Decode(&target); err != nil { c.JSON(http.StatusNotFound, gin.H{"error":"User not found"}); return }
	if target.Role == models.RoleADMIN { c.JSON(http.StatusForbidden, gin.H{"error":"Cannot expel another admin"}); return }
	_ = security.RevokeAllSessions(ctx, targetID, "deleted")
	if _, err := database.GetCollection("users").DeleteOne(ctx, bson.M{"_id": targetID}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error":"Failed to delete user"}); return
	}
	c.JSON(http.StatusOK, gin.H{"message":"User deleted"})
}

type SellerApplicationsController struct{}
func NewSellerApplicationsController() *SellerApplicationsController { return &SellerApplicationsController{} }

func (sc *SellerApplicationsController) Create(c *gin.Context) {
	userID := c.MustGet("user_id").(primitive.ObjectID)
	role := c.MustGet("role").(models.Role)
	if role == models.RoleVENDEDOR || role == models.RoleADMIN {
		c.JSON(http.StatusBadRequest, gin.H{"error":"User already has seller/admin role"})
		return
	}
	var req struct {
		BusinessName string `json:"business_name" binding:"required"`
		Reason string `json:"reason" binding:"required"`
		Products string `json:"products" binding:"required"`
		BusinessProof string `json:"business_proof" binding:"required"`
		Handling string `json:"handling" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil { c.JSON(http.StatusBadRequest, gin.H{"error":"Invalid request"}); return }
	req.BusinessName = clampLen(req.BusinessName, 120)
	req.Reason = clampLen(req.Reason, 1000)
	req.Products = clampLen(req.Products, 1000)
	req.BusinessProof = clampLen(req.BusinessProof, 1000)
	req.Handling = clampLen(req.Handling, 1000)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var user models.User
	if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": userID}).Decode(&user); err != nil { c.JSON(http.StatusNotFound, gin.H{"error":"User not found"}); return }
	count, _ := database.GetCollection("seller_applications").CountDocuments(ctx, bson.M{"user_id": userID, "status": models.SellerAppPending})
	if count > 0 { c.JSON(http.StatusConflict, gin.H{"error":"Ya tienes una solicitud pendiente"}); return }
	now := time.Now()
	app := models.SellerApplication{ID: primitive.NewObjectID(), UserID: userID, UserName: user.Name, UserEmail: user.Email, BusinessName: req.BusinessName, Reason: req.Reason, Products: req.Products, BusinessProof: req.BusinessProof, Handling: req.Handling, Status: models.SellerAppPending, CreatedAt: now, UpdatedAt: now}
	if _, err := database.GetCollection("seller_applications").InsertOne(ctx, app); err != nil { c.JSON(http.StatusInternalServerError, gin.H{"error":"Failed to create application"}); return }
	c.JSON(http.StatusCreated, gin.H{"application": app})
}

func (sc *SellerApplicationsController) Mine(c *gin.Context) {
	userID := c.MustGet("user_id").(primitive.ObjectID)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	opts := options.Find().SetSort(bson.D{{Key:"created_at",Value:-1}}).SetLimit(20)
	cur, err := database.GetCollection("seller_applications").Find(ctx, bson.M{"user_id": userID}, opts)
	if err != nil { c.JSON(http.StatusInternalServerError, gin.H{"error":"Failed to fetch applications"}); return }
	defer cur.Close(ctx)
	apps := []models.SellerApplication{}
	if err := cur.All(ctx, &apps); err != nil { c.JSON(http.StatusInternalServerError, gin.H{"error":"Failed to decode applications"}); return }
	c.JSON(http.StatusOK, gin.H{"applications": apps})
}

func (sc *SellerApplicationsController) AdminList(c *gin.Context) {
	status := c.Query("status")
	filter := bson.M{}
	if status != "" { filter["status"] = models.SellerApplicationStatus(status) }
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	opts := options.Find().SetSort(bson.D{{Key:"created_at",Value:-1}}).SetLimit(100)
	cur, err := database.GetCollection("seller_applications").Find(ctx, filter, opts)
	if err != nil { c.JSON(http.StatusInternalServerError, gin.H{"error":"Failed to fetch applications"}); return }
	defer cur.Close(ctx)
	apps := []models.SellerApplication{}
	if err := cur.All(ctx, &apps); err != nil { c.JSON(http.StatusInternalServerError, gin.H{"error":"Failed to decode applications"}); return }
	c.JSON(http.StatusOK, gin.H{"applications": apps})
}

func (sc *SellerApplicationsController) Review(c *gin.Context) {
	appID, ok := objectIDParam(c, "id")
	if !ok { return }
	adminID := c.MustGet("user_id").(primitive.ObjectID)
	var req struct { Approve bool `json:"approve"`; Comment string `json:"comment"` }
	if err := c.ShouldBindJSON(&req); err != nil { c.JSON(http.StatusBadRequest, gin.H{"error":"Invalid request"}); return }
	req.Comment = clampLen(req.Comment, 500)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var app models.SellerApplication
	if err := database.GetCollection("seller_applications").FindOne(ctx, bson.M{"_id": appID}).Decode(&app); err != nil { c.JSON(http.StatusNotFound, gin.H{"error":"Application not found"}); return }
	if app.Status != models.SellerAppPending { c.JSON(http.StatusBadRequest, gin.H{"error":"Application already reviewed"}); return }
	now := time.Now()
	status := models.SellerAppRejected
	if req.Approve { status = models.SellerAppApproved }
	_, err := database.GetCollection("seller_applications").UpdateOne(ctx, bson.M{"_id": appID}, bson.M{"$set": bson.M{"status": status, "admin_comment": req.Comment, "reviewed_by": adminID, "reviewed_at": now, "updated_at": now}})
	if err != nil { c.JSON(http.StatusInternalServerError, gin.H{"error":"Failed to review application"}); return }
	if req.Approve {
		_, _ = database.GetCollection("users").UpdateOne(ctx, bson.M{"_id": app.UserID, "role": models.RoleCLIENTE}, bson.M{"$set": bson.M{"role": models.RoleVENDEDOR, "updated_at": now}})
	}
	c.JSON(http.StatusOK, gin.H{"message":"Application reviewed", "status": status})
}
