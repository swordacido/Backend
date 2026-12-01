package controllers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"

	"huasteca-backend/internal/database"
	"huasteca-backend/internal/models"
	"huasteca-backend/internal/security"
)

var errEmailNotVerified = errors.New("email not verified")

var googleHTTPClient = &http.Client{Timeout: 5 * time.Second}

func tooManyRequests(c *gin.Context, wait time.Duration) {
	secs := int(wait.Seconds()) + 1
	c.Header("Retry-After", strconv.Itoa(secs))
	c.JSON(http.StatusTooManyRequests, gin.H{
		"error":               "Too many failed attempts. Try again later.",
		"retry_after_seconds": secs,
	})
}

func googleEmailVerified(payload map[string]interface{}) bool {
	switch v := payload["email_verified"].(type) {
	case bool:
		return v
	case string:
		return v == "true"
	}
	return false
}

func validateGoogleAccessToken(accessToken string, clientID string) (map[string]interface{}, error) {
	endpoint := "https://oauth2.googleapis.com/tokeninfo?access_token=" + url.QueryEscape(accessToken)
	resp, err := googleHTTPClient.Get(endpoint)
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

	// La audiencia es OBLIGATORIA: evita aceptar tokens emitidos para otra aplicación.
	if clientID == "" {
		return nil, fmt.Errorf("GOOGLE_CLIENT_ID not configured")
	}
	if aud, _ := result["aud"].(string); aud != clientID {
		return nil, fmt.Errorf("audience mismatch")
	}

	// Verificación de correo: solo se acepta si Google confirma que el correo está verificado.
	if !googleEmailVerified(result) {
		return nil, errEmailNotVerified
	}

	return result, nil
}

func (ac *AuthController) GoogleAuth(c *gin.Context) {
	var req GoogleAuthRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}

	ctx := c.Request.Context()
	ipKey := "google:ip:" + c.ClientIP()
	if locked, wait := security.IsLocked(ctx, ipKey); locked {
		tooManyRequests(c, wait)
		return
	}

	payload, err := validateGoogleAccessToken(req.AccessToken, ac.cfg.GetGoogleClientID())
	if err != nil {
		security.RegisterFailure(ctx, ipKey, security.IPLockout)
		if errors.Is(err, errEmailNotVerified) {
			c.JSON(http.StatusForbidden, gin.H{"error": "Google email is not verified"})
			return
		}
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid Google token"})
		return
	}

	email, _ := payload["email"].(string)
	if email == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Google token without email"})
		return
	}
	name, _ := payload["name"].(string)
	pictureURL, _ := payload["picture"].(string)
	sub, _ := payload["sub"].(string)

	usersCollection := database.GetCollection("users")

	var user models.User
	err = usersCollection.FindOne(ctx, bson.M{"email": email}).Decode(&user)

	switch {
	case err == nil:
		if !user.EmailVerified {
			usersCollection.UpdateOne(ctx, bson.M{"_id": user.ID}, bson.M{"$set": bson.M{"email_verified": true}})
			user.EmailVerified = true
		}
		log.Printf("[LOGIN] email=%s role=%s", email, user.Role)

	case errors.Is(err, mongo.ErrNoDocuments):
		user = models.User{
			ID:            primitive.NewObjectID(),
			Email:         email,
			Name:          name,
			PictureURL:    pictureURL,
			Role:          models.RoleCLIENTE,
			GoogleID:      sub,
			EmailVerified: true,
			CreatedAt:     time.Now(),
			UpdatedAt:     time.Now(),
		}
		if _, err := usersCollection.InsertOne(ctx, user); err != nil {
			log.Printf("[ERROR] Failed to create user: email=%s error=%v", email, err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create user"})
			return
		}
		log.Printf("[REGISTER] email=%s role=CLIENTE", email)

	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Database error"})
		return
	}

	ac.loginOrChallenge(c, &user)
}

// Si el usuario tiene 2FA activo, no se entregan tokens: se devuelve un challenge de 5 min.
func (ac *AuthController) loginOrChallenge(c *gin.Context, user *models.User) {
	if user.Disabled {
		c.JSON(http.StatusForbidden, gin.H{"error": "Account disabled"})
		return
	}

	if user.TOTPEnabled {
		challenge, err := security.NewChallengeToken(ac.cfg.GetJWTKey(), user.ID.Hex())
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to start 2FA"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"requires_2fa": true, "challenge_token": challenge})
		return
	}

	ac.issueTokens(c, user)
}

// Crea la sesión en BD y entrega access token (15 min) + refresh token (7 días, con rotación).
func (ac *AuthController) issueTokens(c *gin.Context, user *models.User) {
	session, refresh, err := security.CreateSession(c.Request.Context(), user.ID, c.ClientIP(), c.Request.UserAgent())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create session"})
		return
	}

	access, err := security.NewAccessToken(ac.cfg.GetJWTKey(), user.ID.Hex(), session.ID.Hex())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate token"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"token":         access, // alias para no romper el frontend actual
		"access_token":  access,
		"refresh_token": refresh,
		"token_type":    "Bearer",
		"expires_in":    int(security.AccessTokenTTL.Seconds()),
		"user":          user,
	})
}

func (ac *AuthController) Refresh(c *gin.Context) {
	var req struct {
		RefreshToken string `json:"refresh_token" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "refresh_token required"})
		return
	}

	ctx := c.Request.Context()
	ipKey := "refresh:ip:" + c.ClientIP()
	if locked, wait := security.IsLocked(ctx, ipKey); locked {
		tooManyRequests(c, wait)
		return
	}

	session, newRefresh, err := security.RotateSession(ctx, req.RefreshToken)
	if err != nil {
		security.RegisterFailure(ctx, ipKey, security.IPLockout)
		if errors.Is(err, security.ErrRefreshReuse) {
			log.Printf("[SECURITY] refresh token reuse detected, session revoked ip=%s", c.ClientIP())
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Session revoked", "code": "refresh_reuse"})
			return
		}
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid refresh token"})
		return
	}

	var user models.User
	if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": session.UserID}).Decode(&user); err != nil || user.Disabled {
		security.RevokeSession(ctx, session.ID, session.UserID, "user_unavailable")
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not available"})
		return
	}

	access, err := security.NewAccessToken(ac.cfg.GetJWTKey(), user.ID.Hex(), session.ID.Hex())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate token"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"token":         access,
		"access_token":  access,
		"refresh_token": newRefresh,
		"token_type":    "Bearer",
		"expires_in":    int(security.AccessTokenTTL.Seconds()),
	})
}

// Cierra SOLO la sesión actual.
func (ac *AuthController) Logout(c *gin.Context) {
	userID := c.MustGet("user_id").(primitive.ObjectID)
	sessionID := c.MustGet("session_id").(primitive.ObjectID)

	if err := security.RevokeSession(c.Request.Context(), sessionID, userID, "logout"); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to close session"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Session closed"})
}

// Cierra TODAS las sesiones del usuario (todos sus dispositivos).
func (ac *AuthController) LogoutAll(c *gin.Context) {
	userID := c.MustGet("user_id").(primitive.ObjectID)

	if err := security.RevokeAllSessions(c.Request.Context(), userID, "logout_all"); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to close sessions"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "All sessions closed"})
}

func (ac *AuthController) loadUser(ctx context.Context, id primitive.ObjectID) (*models.User, error) {
	var u models.User
	if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": id}).Decode(&u); err != nil {
		return nil, err
	}
	return &u, nil
}
