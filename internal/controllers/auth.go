package controllers

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"huasteca-backend/internal/config"
	"huasteca-backend/internal/database"
	"huasteca-backend/internal/models"
)

type AuthController struct {
	cfg *config.Config
}

func NewAuthController(cfg *config.Config) *AuthController {
	return &AuthController{cfg: cfg}
}

type GoogleAuthRequest struct {
	AccessToken string `json:"access_token" binding:"required"`
}

func (ac *AuthController) GetCurrentUser(c *gin.Context) {
	userID, exists := c.Get("user_id")
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	var user models.User
	if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": userID}).Decode(&user); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return
	}
	user.PictureURL = absoluteURL(c, user.PictureURL)
	c.JSON(http.StatusOK, gin.H{"user": user})
}

func (ac *AuthController) UpdateProfile(c *gin.Context) {
	userID, exists := c.Get("user_id")
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}

	var req struct {
		Name       string `json:"name"`
		PictureURL string `json:"picture_url"`
		Ubicacion  string `json:"ubicacion"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}

	req.Name = clampLen(req.Name, MaxUserNameLen)
	req.Ubicacion = clampLen(req.Ubicacion, MaxUbicacionLen)

	// Validar URL de imagen de perfil
	pic := relativeURL(c, strings.TrimSpace(req.PictureURL))

	if pic != "" && !strings.HasPrefix(pic, "/uploads/") &&
		!strings.HasPrefix(pic, "https://lh3.googleusercontent.com/") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid picture URL"})
		return
	}

	updateFields := bson.M{"updated_at": time.Now()}

	if req.Name != "" {
		updateFields["name"] = req.Name
	}

	if req.PictureURL != "" {
		updateFields["picture_url"] = pic
	}

	updateFields["ubicacion"] = req.Ubicacion

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	usersCollection := database.GetCollection("users")

	if _, err := usersCollection.UpdateOne(
		ctx,
		bson.M{"_id": userID},
		bson.M{"$set": updateFields},
	); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update profile"})
		return
	}

	var updatedUser models.User

	if err := usersCollection.FindOne(ctx, bson.M{"_id": userID}).Decode(&updatedUser); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load updated profile"})
		return
	}

	updatedUser.PictureURL = absoluteURL(c, updatedUser.PictureURL)

	c.JSON(http.StatusOK, gin.H{"user": updatedUser})
}

func (ac *AuthController) GetUsers(c *gin.Context) {
	page, limit := paginationParams(c, 20, 100)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	usersCollection := database.GetCollection("users")
	total, err := usersCollection.CountDocuments(ctx, bson.M{})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch users"})
		return
	}
	cursor, err := usersCollection.Find(ctx, bson.M{}, findOptions(page, limit, bson.D{{Key: "created_at", Value: -1}}))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch users"})
		return
	}
	defer cursor.Close(ctx)

	users := []models.User{}
	if err := cursor.All(ctx, &users); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to decode users"})
		return
	}
	for i := range users {
		users[i].PictureURL = absoluteURL(c, users[i].PictureURL)
	}

	c.JSON(http.StatusOK, gin.H{"users": users, "items": users, "total": total, "page": page, "limit": limit, "total_pages": totalPages(total, limit)})
}

func (ac *AuthController) UploadProfileImage(c *gin.Context) {
	userID, exists := c.Get("user_id")
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20) // 2MB

	file, _, err := c.Request.FormFile("image")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Image file required"})
		return
	}
	defer file.Close()

	buf := make([]byte, 512)
	n, err := file.Read(buf)
	if err != nil && err != io.EOF {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid image"})
		return
	}
	detectedType := http.DetectContentType(buf[:n])
	allowed := map[string]string{
		"image/jpeg": ".jpg",
		"image/png":  ".png",
		"image/webp": ".webp",
	}
	ext, ok := allowed[detectedType]
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Only JPG, PNG or WEBP images are allowed"})
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid image"})
		return
	}

	filename := fmt.Sprintf("profile_%d_%s%s", time.Now().Unix(), userID.(primitive.ObjectID).Hex(), ext)
	if err := os.MkdirAll("./public/uploads", 0755); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create upload directory"})
		return
	}

	out, err := os.Create(filepath.Join("./public/uploads", filename))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create file"})
		return
	}
	if _, err := io.Copy(out, file); err != nil {
		out.Close()
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save file"})
		return
	}
	out.Close()

	if _, err := file.Seek(0, io.SeekStart); err == nil {
		if err := saveUpload(c.Request.Context(), filename, file, detectedType); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to store upload"})
			return
		}
	}

	relativePath := "/uploads/" + filename
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	_, err = database.GetCollection("users").UpdateOne(ctx, bson.M{"_id": userID}, bson.M{"$set": bson.M{"picture_url": relativePath, "updated_at": time.Now()}})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update profile picture"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"url": absoluteURL(c, relativePath), "message": "Profile picture updated"})
}
