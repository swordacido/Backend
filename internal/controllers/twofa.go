package controllers

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pquerna/otp/totp"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"huasteca-backend/internal/database"
	"huasteca-backend/internal/models"
	"huasteca-backend/internal/security"
)

const totpPeriod = 30

// Verifica un código TOTP (con protección anti-replay) o un código de recuperación (de un solo uso).
func (ac *AuthController) verifySecondFactor(ctx context.Context, user *models.User, code, recovery string) bool {
	users := database.GetCollection("users")

	if code != "" {
		if user.TOTPSecretEnc == "" {
			return false
		}
		secret, err := security.Decrypt(ac.cfg.GetTOTPKey(), user.TOTPSecretEnc)
		if err != nil || !totp.Validate(strings.TrimSpace(code), secret) {
			return false
		}
		// Anti-replay: un mismo código no puede usarse dos veces en la misma ventana de 30 s.
		step := time.Now().Unix() / totpPeriod
		res, err := users.UpdateOne(ctx, bson.M{
			"_id": user.ID,
			"$or": []bson.M{
				{"totp_last_step": bson.M{"$exists": false}},
				{"totp_last_step": bson.M{"$lt": step}},
			},
		}, bson.M{"$set": bson.M{"totp_last_step": step}})
		return err == nil && res.MatchedCount > 0
	}

	if recovery != "" {
		h := security.HashToken(security.NormalizeRecoveryCode(recovery))
		res, err := users.UpdateOne(ctx,
			bson.M{"_id": user.ID, "recovery_hashes": h},
			bson.M{"$pull": bson.M{"recovery_hashes": h}},
		)
		return err == nil && res.ModifiedCount > 0
	}

	return false
}

// Paso 1 (autenticado): genera el secreto y lo guarda CIFRADO como "pendiente".
func (ac *AuthController) Setup2FA(c *gin.Context) {
	userID := c.MustGet("user_id").(primitive.ObjectID)
	ctx := c.Request.Context()

	user, err := ac.loadUser(ctx, userID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return
	}
	if user.TOTPEnabled {
		c.JSON(http.StatusBadRequest, gin.H{"error": "2FA already enabled"})
		return
	}

	key, err := totp.Generate(totp.GenerateOpts{Issuer: "Huasteca", AccountName: user.Email})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate secret"})
		return
	}
	enc, err := security.Encrypt(ac.cfg.GetTOTPKey(), key.Secret())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to protect secret"})
		return
	}

	if _, err := database.GetCollection("users").UpdateOne(ctx, bson.M{"_id": userID},
		bson.M{"$set": bson.M{"totp_pending_enc": enc}}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save secret"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"secret": key.Secret(), "otpauth_url": key.URL()})
}

// Paso 2 (autenticado): confirma con un código y activa el 2FA. Devuelve los códigos de recuperación (una sola vez).
func (ac *AuthController) Enable2FA(c *gin.Context) {
	userID := c.MustGet("user_id").(primitive.ObjectID)
	ctx := c.Request.Context()

	var req struct {
		Code string `json:"code" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "code required"})
		return
	}

	lockKey := "totp:" + userID.Hex()
	if locked, wait := security.IsLocked(ctx, lockKey); locked {
		tooManyRequests(c, wait)
		return
	}

	user, err := ac.loadUser(ctx, userID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return
	}
	if user.TOTPPendingEnc == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Run /auth/2fa/setup first"})
		return
	}

	secret, err := security.Decrypt(ac.cfg.GetTOTPKey(), user.TOTPPendingEnc)
	if err != nil || !totp.Validate(strings.TrimSpace(req.Code), secret) {
		security.RegisterFailure(ctx, lockKey, security.DefaultLockout)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid code"})
		return
	}
	security.ResetFailures(ctx, lockKey)

	plain, hashes := security.NewRecoveryCodes(8)
	_, err = database.GetCollection("users").UpdateOne(ctx, bson.M{"_id": userID}, bson.M{
		"$set": bson.M{
			"totp_enabled":    true,
			"totp_secret_enc": user.TOTPPendingEnc,
			"recovery_hashes": hashes,
			"totp_last_step":  time.Now().Unix() / totpPeriod,
			"updated_at":      time.Now(),
		},
		"$unset": bson.M{"totp_pending_enc": ""},
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to enable 2FA"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"message":        "2FA enabled",
		"recovery_codes": plain,
		"warning":        "Save these codes now. They will not be shown again.",
	})
}

// Desactivar 2FA exige un código válido (TOTP o de recuperación).
func (ac *AuthController) Disable2FA(c *gin.Context) {
	userID := c.MustGet("user_id").(primitive.ObjectID)
	ctx := c.Request.Context()

	var req struct {
		Code         string `json:"code"`
		RecoveryCode string `json:"recovery_code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Code == "" && req.RecoveryCode == "") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "code or recovery_code required"})
		return
	}

	lockKey := "totp:" + userID.Hex()
	if locked, wait := security.IsLocked(ctx, lockKey); locked {
		tooManyRequests(c, wait)
		return
	}

	user, err := ac.loadUser(ctx, userID)
	if err != nil || !user.TOTPEnabled {
		c.JSON(http.StatusBadRequest, gin.H{"error": "2FA is not enabled"})
		return
	}

	if !ac.verifySecondFactor(ctx, user, req.Code, req.RecoveryCode) {
		security.RegisterFailure(ctx, lockKey, security.DefaultLockout)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid code"})
		return
	}
	security.ResetFailures(ctx, lockKey)

	_, err = database.GetCollection("users").UpdateOne(ctx, bson.M{"_id": userID}, bson.M{
		"$set": bson.M{"totp_enabled": false, "updated_at": time.Now()},
		"$unset": bson.M{
			"totp_secret_enc":  "",
			"totp_pending_enc": "",
			"recovery_hashes":  "",
			"totp_last_step":   "",
		},
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to disable 2FA"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "2FA disabled"})
}

// Paso 2 del LOGIN (público): challenge_token + código -> tokens definitivos.
func (ac *AuthController) Verify2FA(c *gin.Context) {
	var req struct {
		ChallengeToken string `json:"challenge_token" binding:"required"`
		Code           string `json:"code"`
		RecoveryCode   string `json:"recovery_code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Code == "" && req.RecoveryCode == "") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "challenge_token and code (or recovery_code) required"})
		return
	}

	ctx := c.Request.Context()

	claims, err := security.ParseToken(ac.cfg.GetJWTKey(), req.ChallengeToken, security.Purpose2FA)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid or expired challenge"})
		return
	}
	userID, err := primitive.ObjectIDFromHex(claims.UserID)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid challenge"})
		return
	}

	userKey := "totp:" + claims.UserID
	ipKey := "totp:ip:" + c.ClientIP()
	if locked, wait := security.IsLocked(ctx, userKey); locked {
		tooManyRequests(c, wait)
		return
	}
	if locked, wait := security.IsLocked(ctx, ipKey); locked {
		tooManyRequests(c, wait)
		return
	}

	user, err := ac.loadUser(ctx, userID)
	if err != nil || user.Disabled || !user.TOTPEnabled {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid challenge"})
		return
	}

	if !ac.verifySecondFactor(ctx, user, req.Code, req.RecoveryCode) {
		security.RegisterFailure(ctx, userKey, security.DefaultLockout)
		security.RegisterFailure(ctx, ipKey, security.IPLockout)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid code"})
		return
	}
	security.ResetFailures(ctx, userKey)

	ac.issueTokens(c, user)
}
