package middleware

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"huasteca-backend/internal/database"
	"huasteca-backend/internal/models"
	"huasteca-backend/internal/security"
)

type Claims struct {
	UserID string `json:"user_id"`
	Role   string `json:"role"`
	jwt.RegisteredClaims
}

func AuthMiddleware(jwtSecret string) gin.HandlerFunc {
	secret := []byte(jwtSecret)
	return func(c *gin.Context) {
		authHeader := c.GetHeader("Authorization")
		if authHeader == "" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Authorization header required"})
			c.Abort()
			return
		}
		tokenString := strings.TrimPrefix(authHeader, "Bearer ")
		if tokenString == authHeader {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Bearer token required"})
			c.Abort()
			return
		}

		// New session-based access tokens
		if claims, err := security.ParseToken(secret, tokenString, security.PurposeAccess); err == nil && claims.SessionID != "" {
			userID, err := primitive.ObjectIDFromHex(claims.UserID)
			if err != nil {
				c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid user ID"})
				c.Abort()
				return
			}
			sessionID, err := primitive.ObjectIDFromHex(claims.SessionID)
			if err != nil {
				c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid session"})
				c.Abort()
				return
			}
			ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
			defer cancel()
			session, err := security.GetActiveSession(ctx, sessionID)
			if err != nil || session.UserID != userID {
				c.JSON(http.StatusUnauthorized, gin.H{"error": "Session revoked or expired", "code": "session_revoked"})
				c.Abort()
				return
			}
			var user models.User
			err = database.GetCollection("users").FindOne(ctx, bson.M{"_id": userID}).Decode(&user)
			if err != nil {
				c.JSON(http.StatusUnauthorized, gin.H{"error": "User not available"})
				c.Abort()
				return
			}
			banned := user.BanType == models.BanPermanent || (user.BanType == models.BanTemporary && user.BannedUntil != nil && time.Now().Before(*user.BannedUntil)) || (user.Disabled && user.BanType == "")
			if banned {
				c.JSON(http.StatusUnauthorized, gin.H{"error": "Account banned or disabled", "code": "account_banned"})
				c.Abort()
				return
			}
			c.Set("user_id", userID)
			c.Set("session_id", sessionID)
			c.Set("role", user.Role)
			c.Next()
			return
		}

		// Legacy JWT compatibility (role in claims, no session)
		legacy := &Claims{}
		token, err := jwt.ParseWithClaims(tokenString, legacy, func(token *jwt.Token) (interface{}, error) {
			return secret, nil
		})
		if err != nil || !token.Valid {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid token"})
			c.Abort()
			return
		}
		userID, err := primitive.ObjectIDFromHex(legacy.UserID)
		if err != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid user ID"})
			c.Abort()
			return
		}
		ctx2, cancel2 := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel2()
		var user models.User
		if err := database.GetCollection("users").FindOne(ctx2, bson.M{"_id": userID}).Decode(&user); err != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "User not available"})
			c.Abort()
			return
		}
		if user.Disabled || user.BanType == models.BanPermanent || (user.BanType == models.BanTemporary && user.BannedUntil != nil && time.Now().Before(*user.BannedUntil)) {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Account banned or disabled", "code": "account_banned"})
			c.Abort()
			return
		}
		c.Set("user_id", userID)
		c.Set("role", user.Role)
		c.Next()
	}
}

func RBACMiddleware(allowedRoles ...models.Role) gin.HandlerFunc {
	return func(c *gin.Context) {
		roleVal, exists := c.Get("role")
		if !exists {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Role not found in context"})
			c.Abort()
			return
		}
		userRole := roleVal.(models.Role)
		for _, role := range allowedRoles {
			if userRole == role {
				c.Next()
				return
			}
		}
		c.JSON(http.StatusForbidden, gin.H{"error": "Insufficient permissions"})
		c.Abort()
	}
}
