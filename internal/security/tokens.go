package security

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	AccessTokenTTL  = 15 * time.Minute
	RefreshTokenTTL = 7 * 24 * time.Hour
	ChallengeTTL    = 5 * time.Minute

	PurposeAccess = "access"
	Purpose2FA    = "2fa"
)

// Claims: el rol NO viaja en el token; el middleware lo lee de la BD en cada petición.
type Claims struct {
	UserID    string `json:"user_id"`
	SessionID string `json:"sid"`
	Purpose   string `json:"purpose"`
	jwt.RegisteredClaims
}

func newToken(secret []byte, userID, sessionID, purpose string, ttl time.Duration) (string, error) {
	now := time.Now()
	claims := Claims{
		UserID:    userID,
		SessionID: sessionID,
		Purpose:   purpose,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
			IssuedAt:  jwt.NewNumericDate(now),
			ID:        RandomString(16),
		},
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(secret)
}

func NewAccessToken(secret []byte, userID, sessionID string) (string, error) {
	return newToken(secret, userID, sessionID, PurposeAccess, AccessTokenTTL)
}

// Token de un solo propósito para el paso intermedio del 2FA.
func NewChallengeToken(secret []byte, userID string) (string, error) {
	return newToken(secret, userID, "", Purpose2FA, ChallengeTTL)
}

func ParseToken(secret []byte, tokenString, purpose string) (*Claims, error) {
	claims := &Claims{}
	token, err := jwt.ParseWithClaims(tokenString, claims, func(t *jwt.Token) (interface{}, error) {
		return secret, nil
	}, jwt.WithValidMethods([]string{"HS256"}))
	if err != nil || !token.Valid {
		return nil, errors.New("invalid token")
	}
	if claims.ExpiresAt == nil {
		return nil, errors.New("token without expiration")
	}
	if claims.Purpose != purpose {
		return nil, errors.New("wrong token purpose")
	}
	return claims, nil
}

func RandomString(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// Solo se guarda el hash del refresh token, nunca el token en claro.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
