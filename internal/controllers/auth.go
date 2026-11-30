package controllers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"

	"huasteca-backend/internal/config"
	"huasteca-backend/internal/database"
	"huasteca-backend/internal/middleware"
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

func validateGoogleAccessToken(accessToken string, clientID string) (map[string]interface{}, error) {
	url := "https://oauth2.googleapis.com/tokeninfo?access_token=" + accessToken
	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("invalid token: status %d", resp.StatusCode)
	}

	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}

	if clientID != "" {
		if aud, ok := result["aud"].(string); ok && aud != clientID {
			return nil, fmt.Errorf("audience mismatch")
		}
	}

	return result, nil
}

func (ac *AuthController) GoogleAuth(c *gin.Context) {
	var req GoogleAuthRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}

	payload, err := validateGoogleAccessToken(req.AccessToken, ac.cfg.GetGoogleClientID())
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid Google token"})
		return
	}

	email, _ := payload["email"].(string)
	name, _ := payload["name"].(string)
	pictureURL, _ := payload["picture"].(string)
	sub, _ := payload["sub"].(string)

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	usersCollection := database.GetCollection("users")

	var existingUser models.User
	err = usersCollection.FindOne(ctx, bson.M{"email": email}).Decode(&existingUser)
	if err == nil {
		log.Printf("[LOGIN] email=%s role=%s", email, existingUser.Role)
		token, err := generateJWT(existingUser.ID.Hex(), string(existingUser.Role), ac.cfg.GetJWTKey())
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate token"})
			return
		}
		existingUser.PictureURL = absoluteURL(c, existingUser.PictureURL)
		c.JSON(http.StatusOK, gin.H{"token": token, "user": existingUser})
		return
	}

	if err != mongo.ErrNoDocuments {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Database error"})
		return
	}

	now := time.Now()
	newUser := models.User{
		ID:         primitive.NewObjectID(),
		Email:      email,
		Name:       name,
		PictureURL: pictureURL,
		Role:       models.RoleCLIENTE,
		GoogleID:   sub,
		CreatedAt:  now,
		UpdatedAt:  now,
	}

	if _, err = usersCollection.InsertOne(ctx, newUser); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create user"})
		return
	}

	token, err := generateJWT(newUser.ID.Hex(), string(newUser.Role), ac.cfg.GetJWTKey())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate token"})
		return
	}
	newUser.PictureURL = absoluteURL(c, newUser.PictureURL)
	c.JSON(http.StatusOK, gin.H{"token": token, "user": newUser})
}

func generateJWT(userID string, role string, jwtKey []byte) (string, error) {
	claims := middleware.Claims{
		UserID: userID,
		Role:   role,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(24 * time.Hour)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(jwtKey)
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

	updateFields := bson.M{"updated_at": time.Now()}
	if req.Name != "" {
		updateFields["name"] = req.Name
	}
	if req.PictureURL != "" {
		updateFields["picture_url"] = relativeURL(c, req.PictureURL)
	}
	updateFields["ubicacion"] = sanitizeString(req.Ubicacion)

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	usersCollection := database.GetCollection("users")
	if _, err := usersCollection.UpdateOne(ctx, bson.M{"_id": userID}, bson.M{"$set": updateFields}); err != nil {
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

	file, header, err := c.Request.FormFile("image")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Image file required"})
		return
	}
	defer file.Close()

	if header.Size > 2*1024*1024 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "File size must be less than 2MB"})
		return
	}

	contentType := header.Header.Get("Content-Type")
	if contentType != "image/jpeg" && contentType != "image/png" && contentType != "image/gif" && contentType != "image/webp" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Only image files are allowed"})
		return
	}

	ext := filepath.Ext(header.Filename)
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
		_ = saveUpload(c.Request.Context(), filename, file, contentType)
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
