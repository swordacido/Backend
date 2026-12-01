//go:build dev

package controllers

// SOLO PARA PRUEBAS LOCALES. Se registra únicamente si DEV_LOGIN=true y GIN_MODE != release.
// BORRA ESTE ARCHIVO (y su ruta en main.go) antes de desplegar.

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo/options"

	"huasteca-backend/internal/database"
	"huasteca-backend/internal/models"
)

func (ac *AuthController) DevLogin(c *gin.Context) {
	var req struct {
		Email string      `json:"email" binding:"required"`
		Role  models.Role `json:"role"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "email required"})
		return
	}
	req.Email = strings.ToLower(strings.TrimSpace(req.Email))
	if req.Email == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "email required"})
		return
	}
	if req.Role == "" {
		req.Role = models.RoleCLIENTE
	}
	switch req.Role {
	case models.RoleADMIN, models.RoleVENDEDOR, models.RoleCLIENTE:
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "role must be ADMIN, VENDEDOR or CLIENTE"})
		return
	}

	now := time.Now()
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	var user models.User
	err := database.GetCollection("users").FindOneAndUpdate(ctx,
		bson.M{"email": req.Email},
		bson.M{
			"$set": bson.M{"role": req.Role, "email_verified": true, "updated_at": now},
			"$setOnInsert": bson.M{
				"_id":         primitive.NewObjectID(),
				"email":       req.Email,
				"name":        req.Email,
				"picture_url": "",
				"google_id":   "dev",
				"created_at":  now,
			},
		},
		options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After),
	).Decode(&user)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create dev user"})
		return
	}

	ac.loginOrChallenge(c, &user)
}
