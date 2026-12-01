package config

import (
	"encoding/base64"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/joho/godotenv"
)

type Config struct {
	MongoURI            string
	JWT_SECRET          string
	GOOGLE_CLIENT_ID    string
	PORT                string
	CORS_ORIGINS        string
	RENDER_EXTERNAL_URL string
	TOTPEncKey          string
	DevLogin            bool
	TrustedProxies      string
}

func LoadConfig() *Config {
	err := godotenv.Load()
	if err != nil {
		log.Println("Warning: .env file not found, using environment variables")
	}

	cfg := &Config{
		MongoURI:            getEnv("MONGO_URI", "mongodb://localhost:27017/huasteca"),
		JWT_SECRET:          getEnv("JWT_SECRET", ""),
		GOOGLE_CLIENT_ID:    getEnv("GOOGLE_CLIENT_ID", "115265766797-ui4mvgcbub7cj61oo5s1js6ijhj6vlna.apps.googleusercontent.com"),
		PORT:                getEnv("PORT", "8080"),
		CORS_ORIGINS:        getEnv("CORS_ORIGINS", "http://localhost:4200"),
		RENDER_EXTERNAL_URL: getEnv("RENDER_EXTERNAL_URL", ""),
		TOTPEncKey:          getEnv("TOTP_ENC_KEY", ""),
		DevLogin:            getEnv("DEV_LOGIN", "") == "true",
		TrustedProxies:      getEnv("TRUSTED_PROXIES", ""),
	}

	// Sin secreto por defecto: si falta o es débil, el servidor no arranca.
	if len(cfg.JWT_SECRET) < 32 {
		log.Fatal("JWT_SECRET must be set and at least 32 characters long")
	}
	key, err := base64.StdEncoding.DecodeString(cfg.TOTPEncKey)
	if err != nil || len(key) != 32 {
		log.Fatal("TOTP_ENC_KEY must be a base64 string that decodes to exactly 32 bytes")
	}

	return cfg
}

func getEnv(key, defaultValue string) string {
	if value, exists := os.LookupEnv(key); exists {
		return value
	}
	return defaultValue
}

func (c *Config) GetMongoURI() string {
	return c.MongoURI
}

func (c *Config) GetJWTKey() []byte {
	return []byte(c.JWT_SECRET)
}

func (c *Config) GetTOTPKey() []byte {
	key, _ := base64.StdEncoding.DecodeString(c.TOTPEncKey)
	return key
}

func (c *Config) GetGoogleClientID() string {
	return c.GOOGLE_CLIENT_ID
}

func (c *Config) GetServerAddress() string {
	return fmt.Sprintf(":%s", c.PORT)
}

// El login de desarrollo solo existe si DEV_LOGIN=true y NO estamos en modo release.
func (c *Config) DevLoginEnabled() bool {
	return c.DevLogin && os.Getenv("GIN_MODE") != "release"
}

// Proxies de confianza para c.ClientIP(). Vacío = no confiar en X-Forwarded-For.
func (c *Config) GetTrustedProxies() []string {
	var proxies []string
	for _, p := range strings.Split(c.TrustedProxies, ",") {
		if p = strings.TrimSpace(p); p != "" {
			proxies = append(proxies, p)
		}
	}
	return proxies
}

func (c *Config) GetCORSOrigins() []string {
	origins := []string{}
	seen := map[string]bool{}
	add := func(origin string) {
		origin = strings.TrimSpace(origin)
		if origin == "" || seen[origin] {
			return
		}
		seen[origin] = true
		origins = append(origins, origin)
	}

	for _, origin := range strings.Split(c.CORS_ORIGINS, ",") {
		add(origin)
	}
	add(c.RENDER_EXTERNAL_URL)

	if len(origins) == 0 {
		add("http://localhost:4200")
	}
	return origins
}
