package config

import (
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
}

func LoadConfig() *Config {
	err := godotenv.Load()
	if err != nil {
		log.Println("Warning: .env file not found, using environment variables")
	}

	return &Config{
		MongoURI:            getEnv("MONGO_URI", "mongodb://localhost:27017/huasteca"),
		JWT_SECRET:          getEnv("JWT_SECRET", "default-secret"),
		GOOGLE_CLIENT_ID:    getEnv("GOOGLE_CLIENT_ID", "115265766797-ui4mvgcbub7cj61oo5s1js6ijhj6vlna.apps.googleusercontent.com"),
		PORT:                getEnv("PORT", "8080"),
		CORS_ORIGINS:        getEnv("CORS_ORIGINS", "http://localhost:4200"),
		RENDER_EXTERNAL_URL: getEnv("RENDER_EXTERNAL_URL", ""),
	}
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

func (c *Config) GetGoogleClientID() string {
	return c.GOOGLE_CLIENT_ID
}

func (c *Config) GetServerAddress() string {
	return fmt.Sprintf(":%s", c.PORT)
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
