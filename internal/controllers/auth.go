package controllers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"golang.org/x/crypto/bcrypt"

	"huasteca-backend/internal/config"
	"huasteca-backend/internal/database"
	"huasteca-backend/internal/middleware"
	"huasteca-backend/internal/models"
	"huasteca-backend/internal/security"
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
	if clientID == "" {
		return nil, fmt.Errorf("GOOGLE_CLIENT_ID not configured")
	}
	if aud, _ := result["aud"].(string); aud != clientID {
		return nil, fmt.Errorf("audience mismatch")
	}
	if !googleEmailVerified(result) {
		return nil, errEmailNotVerified
	}
	return result, nil
}

func generateLegacyJWT(userID string, role string, jwtKey []byte) (string, error) {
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

type PasswordAuthRequest struct {
	Email    string `json:"email" binding:"required"`
	Password string `json:"password" binding:"required"`
	Name     string `json:"name"`
}

func normalizeEmail(email string) string { return strings.ToLower(strings.TrimSpace(email)) }
func validPassword(p string) bool { return len(p) >= 8 && len(p) <= 72 }
func validEmail(email string) bool { _, err := mail.ParseAddress(email); return err == nil }

func (ac *AuthController) Register(c *gin.Context) {
	var req PasswordAuthRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Email, password y nombre son requeridos"})
		return
	}
	req.Email = normalizeEmail(req.Email)
	req.Name = clampLen(strings.TrimSpace(req.Name), MaxUserNameLen)
	if !validEmail(req.Email) { c.JSON(http.StatusBadRequest, gin.H{"error": "Correo inválido"}); return }
	if !validPassword(req.Password) { c.JSON(http.StatusBadRequest, gin.H{"error": "La contraseña debe tener entre 8 y 72 caracteres"}); return }
	if req.Name == "" { c.JSON(http.StatusBadRequest, gin.H{"error": "El nombre es requerido"}); return }

	ctx := c.Request.Context()
	ipKey := "register:ip:" + c.ClientIP()
	if locked, wait := security.IsLocked(ctx, ipKey); locked { tooManyRequests(c, wait); return }

	users := database.GetCollection("users")
	var existing models.User
	err := users.FindOne(ctx, bson.M{"email": req.Email}).Decode(&existing)
	if err == nil {
		if existing.PasswordHash == "" {
			c.JSON(http.StatusConflict, gin.H{"error": "Esta cuenta usa Google. Inicia con Google o configura una contraseña."})
			return
		}
		c.JSON(http.StatusConflict, gin.H{"error": "El correo ya está registrado"})
		return
	}
	if !errors.Is(err, mongo.ErrNoDocuments) {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Database error"})
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil { c.JSON(http.StatusInternalServerError, gin.H{"error": "No se pudo crear la cuenta"}); return }

	now := time.Now()
	user := models.User{
		ID: primitive.NewObjectID(), Email: req.Email, Name: req.Name, Role: models.RoleCLIENTE,
		PasswordHash: string(hash), EmailVerified: true, CreatedAt: now, UpdatedAt: now,
	}
	if _, err := users.InsertOne(ctx, user); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "No se pudo crear la cuenta"})
		return
	}
	ac.loginOrChallenge(c, &user)
}

func (ac *AuthController) Login(c *gin.Context) {
	var req PasswordAuthRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Email y contraseña requeridos"})
		return
	}
	req.Email = normalizeEmail(req.Email)
	ctx := c.Request.Context()
	ipKey := "login:ip:" + c.ClientIP()
	emailKey := "login:email:" + req.Email
	if locked, wait := security.IsLocked(ctx, ipKey); locked { tooManyRequests(c, wait); return }
	if locked, wait := security.IsLocked(ctx, emailKey); locked { tooManyRequests(c, wait); return }

	users := database.GetCollection("users")
	var user models.User
	if err := users.FindOne(ctx, bson.M{"email": req.Email}).Decode(&user); err != nil {
		security.RegisterFailure(ctx, ipKey, security.IPLockout)
		security.RegisterFailure(ctx, emailKey, security.DefaultLockout)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Credenciales inválidas"})
		return
	}
	if user.PasswordHash == "" {
		security.RegisterFailure(ctx, ipKey, security.IPLockout)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Esta cuenta usa Google. Inicia sesión con Google."})
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.Password)); err != nil {
		security.RegisterFailure(ctx, ipKey, security.IPLockout)
		security.RegisterFailure(ctx, emailKey, security.DefaultLockout)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Credenciales inválidas"})
		return
	}
	security.ResetFailures(ctx, ipKey)
	security.ResetFailures(ctx, emailKey)
	ac.loginOrChallenge(c, &user)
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
			_, _ = usersCollection.UpdateOne(ctx, bson.M{"_id": user.ID}, bson.M{"$set": bson.M{"email_verified": true}})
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

func isUserBanned(u *models.User) (bool, string) {
	if u == nil { return false, "" }
	if u.BanType == models.BanPermanent {
		return true, "Account permanently banned"
	}
	if u.BanType == models.BanTemporary && u.BannedUntil != nil {
		if time.Now().Before(*u.BannedUntil) {
			return true, "Account temporarily banned until " + u.BannedUntil.Format(time.RFC3339)
		}
		return false, "" // expired temp ban
	}
	if u.Disabled && u.BanType == "" {
		return true, "Account disabled"
	}
	return false, ""
}

func (ac *AuthController) loginOrChallenge(c *gin.Context, user *models.User) {
	if banned, msg := isUserBanned(user); banned {
		c.JSON(http.StatusForbidden, gin.H{"error": msg, "code": "account_banned"})
		return
	}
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

func (ac *AuthController) issueTokens(c *gin.Context, user *models.User) {
	u := *user
	u.PictureURL = absoluteURL(c, u.PictureURL)
	hasPassword := u.PasswordHash != ""
	session, refresh, err := security.CreateSession(c.Request.Context(), user.ID, c.ClientIP(), c.Request.UserAgent())
	if err != nil {
		token, jerr := generateLegacyJWT(user.ID.Hex(), string(user.Role), ac.cfg.GetJWTKey())
		if jerr != nil { c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate token"}); return }
		c.JSON(http.StatusOK, gin.H{"token": token, "user": u, "has_password": hasPassword})
		return
	}
	access, err := security.NewAccessToken(ac.cfg.GetJWTKey(), user.ID.Hex(), session.ID.Hex())
	if err != nil { c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate token"}); return }
	c.JSON(http.StatusOK, gin.H{
		"token": access, "access_token": access, "refresh_token": refresh,
		"token_type": "Bearer", "expires_in": int(security.AccessTokenTTL.Seconds()),
		"user": u, "has_password": hasPassword,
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
	if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": session.UserID}).Decode(&user); err != nil {
		security.RevokeSession(ctx, session.ID, session.UserID, "user_unavailable")
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not available"})
		return
	}
	if banned, msg := isUserBanned(&user); banned || user.Disabled {
		security.RevokeSession(ctx, session.ID, session.UserID, "user_banned")
		if msg == "" { msg = "User not available" }
		c.JSON(http.StatusUnauthorized, gin.H{"error": msg, "code": "account_banned"})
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

func (ac *AuthController) Logout(c *gin.Context) {
	userID, ok1 := c.Get("user_id")
	sessionID, ok2 := c.Get("session_id")
	if !ok1 || !ok2 {
		c.JSON(http.StatusOK, gin.H{"message": "Session closed"})
		return
	}
	if err := security.RevokeSession(c.Request.Context(), sessionID.(primitive.ObjectID), userID.(primitive.ObjectID), "logout"); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to close session"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Session closed"})
}

func (ac *AuthController) LogoutAll(c *gin.Context) {
	userID := c.MustGet("user_id").(primitive.ObjectID)
	if err := security.RevokeAllSessions(c.Request.Context(), userID, "logout_all"); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to close sessions"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "All sessions closed"})
}

func userPayload(c *gin.Context, user models.User) gin.H {
	user.PictureURL = absoluteURL(c, user.PictureURL)
	return gin.H{"user": user, "has_password": user.PasswordHash != ""}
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
	c.JSON(http.StatusOK, userPayload(c, user))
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
	pic := relativeURL(c, strings.TrimSpace(req.PictureURL))
	if pic != "" && !strings.HasPrefix(pic, "/uploads/") && !strings.HasPrefix(pic, "https://lh3.googleusercontent.com/") {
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
	c.JSON(http.StatusOK, userPayload(c, updatedUser))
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
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20)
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
	allowed := map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp"}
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
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read image"})
		return
	}
	if err := saveUpload(c.Request.Context(), filename, file, detectedType); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to store upload"})
		return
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
