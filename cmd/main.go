package main

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"

	"huasteca-backend/internal/config"
	"huasteca-backend/internal/controllers"
	"huasteca-backend/internal/database"
	"huasteca-backend/internal/middleware"
	"huasteca-backend/internal/models"
)

func main() {
	cfg := config.LoadConfig()

	if err := database.Connect(cfg.GetMongoURI()); err != nil {
		log.Fatalf("Failed to connect to MongoDB: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := database.Disconnect(ctx); err != nil {
			log.Printf("Error disconnecting from MongoDB: %v", err)
		}
	}()

	if err := database.CreateIndexes(); err != nil {
		log.Printf("Warning: Failed to create indexes: %v", err)
	}

	r := gin.Default()

	// c.ClientIP() solo confía en X-Forwarded-For si el proxy está en TRUSTED_PROXIES.
	// Vacío (local) = se usa la IP real de la conexión; así no se puede evadir el bloqueo falsificando el header.
	if err := r.SetTrustedProxies(cfg.GetTrustedProxies()); err != nil {
		log.Fatalf("Invalid TRUSTED_PROXIES: %v", err)
	}

	corsConfig := cors.DefaultConfig()
	allowedOrigins := cfg.GetCORSOrigins()
	corsConfig.AllowOrigins = nil
	corsConfig.AllowOriginFunc = func(origin string) bool {
		for _, allowed := range allowedOrigins {
			if origin == allowed {
				return true
			}
		}
		parsed, err := url.Parse(origin)
		if err != nil {
			return false
		}
		host := parsed.Hostname()
		return host == "localhost" || strings.HasSuffix(host, ".vercel.app") || strings.HasSuffix(host, ".onrender.com")
	}
	corsConfig.AllowMethods = []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"}
	corsConfig.AllowHeaders = []string{"Origin", "Content-Type", "Accept", "Authorization"}
	corsConfig.AllowCredentials = true
	corsConfig.MaxAge = 12 * 60 * 60
	r.Use(cors.New(corsConfig))

	r.GET("/uploads/:filename", controllers.ServeUpload)

	// Serve Angular production build
	r.Static("/assets", "./public/assets")
	r.StaticFile("/favicon.ico", "./public/favicon.ico")
	r.NoRoute(func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/api/") {
			c.JSON(http.StatusNotFound, gin.H{"error": "Not found"})
			return
		}

		relPath := strings.TrimPrefix(c.Request.URL.Path, "/")
		if relPath != "" && !strings.Contains(relPath, "..") {
			candidate := filepath.Join("./public", relPath)
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				c.File(candidate)
				return
			}
		}

		c.File("./public/index.html")
	})

	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	authController := controllers.NewAuthController(cfg)
	productController := controllers.NewProductController()
	ventasController := controllers.NewVentasController()
	chatController := controllers.NewChatController()

	api := r.Group("/api/v1")
	{
		auth := api.Group("/auth")
		{
			auth.POST("/google", authController.GoogleAuth)
			auth.POST("/refresh", authController.Refresh)
			auth.POST("/2fa/verify", authController.Verify2FA)

			// dev-login deshabilitado en build normal. Para habilitarlo, compila con -tags dev
			// y vuelve a registrar la ruta solo en entornos locales controlados.
		}

		products := api.Group("/products")
		{
			products.GET("", productController.GetProducts)
			products.GET("/:id", productController.GetProduct)
		}

		authenticated := api.Group("")
		authenticated.Use(middleware.AuthMiddleware(cfg.JWT_SECRET))
		{
			authenticated.GET("/me", authController.GetCurrentUser)
			authenticated.PUT("/me", authController.UpdateProfile)
			authenticated.POST("/me/upload", authController.UploadProfileImage)

			// Sesiones y 2FA
			authenticated.POST("/auth/logout", authController.Logout)
			authenticated.POST("/auth/logout-all", authController.LogoutAll)
			authenticated.POST("/auth/2fa/setup", authController.Setup2FA)
			authenticated.POST("/auth/2fa/enable", authController.Enable2FA)
			authenticated.POST("/auth/2fa/disable", authController.Disable2FA)

			authenticatedProducts := authenticated.Group("/products")
			{
				authenticatedProducts.GET("/mine", middleware.RBACMiddleware(models.RoleVENDEDOR, models.RoleADMIN), productController.GetMyProducts)
				authenticatedProducts.POST("", productController.CreateProduct)
				authenticatedProducts.PUT("/:id", productController.UpdateProduct)
				authenticatedProducts.DELETE("/:id", productController.DeleteProduct)
				authenticatedProducts.POST("/upload", productController.UploadImage)
			}

			ventas := authenticated.Group("/ventas")
			{
				ventas.GET("", ventasController.GetVentas)
				ventas.POST("", ventasController.CreateVenta)
			}

			chat := authenticated.Group("/chat")
			{
				chat.GET("", chatController.GetMessages)
				chat.POST("", middleware.RBACMiddleware(models.RoleCLIENTE, models.RoleVENDEDOR), chatController.SendMessage)
				chat.PUT("/:id/reply", middleware.RBACMiddleware(models.RoleADMIN), chatController.ReplyMessage)
			}

			admin := authenticated.Group("/admin")
			admin.Use(middleware.RBACMiddleware(models.RoleADMIN))
			{
				admin.GET("/ventas", ventasController.GetVentas)
				admin.GET("/users", authController.GetUsers)
			}
		}
	}

	srv := &http.Server{
		Addr:    cfg.GetServerAddress(),
		Handler: r,
	}

	go func() {
		log.Printf("Server starting on %s", cfg.GetServerAddress())
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Failed to start server: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("Shutting down server...")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Fatalf("Server forced to shutdown: %v", err)
	}

	log.Println("Server exited")
}
