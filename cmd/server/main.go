package main

import (
	"context"
	"log"
	"net/http"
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
	if err := r.SetTrustedProxies(cfg.GetTrustedProxies()); err != nil {
		log.Fatalf("Invalid TRUSTED_PROXIES: %v", err)
	}
	r.Use(middleware.SecurityHeadersMiddleware())
	r.Use(middleware.NewRateLimiter(120, time.Minute).ByIP())

	corsConfig := cors.DefaultConfig()
	allowedOrigins := cfg.GetCORSOrigins()
	corsConfig.AllowOrigins = allowedOrigins
	corsConfig.AllowOriginFunc = nil
	corsConfig.AllowMethods = []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}
	corsConfig.AllowHeaders = []string{"Origin", "Content-Type", "Accept", "Authorization"}
	corsConfig.AllowCredentials = true
	corsConfig.MaxAge = 12 * 60 * 60
	r.Use(cors.New(corsConfig))

	r.GET("/uploads/:filename", controllers.ServeUpload)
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

	r.GET("/health", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) })

	authController := controllers.NewAuthController(cfg)
	adminUsersController := controllers.NewAdminUsersController()
	sellerAppsController := controllers.NewSellerApplicationsController()
	productController := controllers.NewProductController()
	ventasController := controllers.NewVentasController()
	chatController := controllers.NewChatController()

	authLimiter := middleware.NewRateLimiter(10, time.Minute).ByIP()
	writeLimiter := middleware.NewRateLimiter(30, time.Minute).ByUserOrIP()

	api := r.Group("/api/v1")
	{
		auth := api.Group("/auth")
		auth.Use(authLimiter)
		{
			auth.POST("/register", authController.Register)
			auth.POST("/login", authController.Login)
			auth.POST("/google", authController.GoogleAuth)
			auth.POST("/refresh", authController.Refresh)
			auth.POST("/2fa/verify", authController.Verify2FA)
		}

		products := api.Group("/products")
		{
			products.GET("", productController.GetProducts)
			products.GET("/:id", productController.GetProduct)
			products.GET("/:id/reviews", productController.GetProductReviews)
		}

		authenticated := api.Group("")
		authenticated.Use(middleware.AuthMiddleware(cfg.JWT_SECRET))
		authenticated.Use(writeLimiter)
		{
			authenticated.POST("/auth/logout", authController.Logout)
			authenticated.POST("/auth/logout-all", authController.LogoutAll)
			authenticated.POST("/auth/2fa/setup", authController.Setup2FA)
			authenticated.POST("/auth/2fa/enable", authController.Enable2FA)
			authenticated.POST("/auth/2fa/disable", authController.Disable2FA)
			authenticated.GET("/me", authController.GetCurrentUser)
			authenticated.PUT("/me", authController.UpdateProfile)
			authenticated.POST("/me/upload", authController.UploadProfileImage)

			authenticatedProducts := authenticated.Group("/products")
			{
				authenticatedProducts.GET("/mine", middleware.RBACMiddleware(models.RoleVENDEDOR, models.RoleADMIN), productController.GetMyProducts)
				authenticatedProducts.POST("", middleware.RBACMiddleware(models.RoleVENDEDOR, models.RoleADMIN), productController.CreateProduct)
				authenticatedProducts.PUT("/:id", productController.UpdateProduct)
				authenticatedProducts.DELETE("/:id", productController.DeleteProduct)
				authenticatedProducts.POST("/upload", middleware.RBACMiddleware(models.RoleVENDEDOR, models.RoleADMIN), productController.UploadImage)
				authenticatedProducts.POST("/:id/reviews", productController.CreateReview)
			}

			ventas := authenticated.Group("/ventas")
			{
				ventas.GET("", ventasController.GetVentas)
				ventas.POST("", ventasController.CreateVenta)
			}

			orders := authenticated.Group("/orders")
			{
				orders.GET("", ventasController.GetOrders)
				orders.POST("", ventasController.CreateOrder)
				orders.GET("/:id", ventasController.GetOrderByID)
				orders.POST("/:id/returns", ventasController.CreateReturnRequest)
			}

			returns := authenticated.Group("/returns")
			returns.Use(middleware.RBACMiddleware(models.RoleADMIN, models.RoleVENDEDOR))
			{
				returns.GET("", ventasController.GetReturnRequests)
				returns.PATCH("/:id/review", ventasController.ReviewReturnRequest)
			}

			chat := authenticated.Group("/chat")
			{
				chat.GET("", chatController.GetMessages)                                                                      // legacy
				chat.POST("", middleware.RBACMiddleware(models.RoleCLIENTE, models.RoleVENDEDOR), chatController.SendMessage) // legacy
				chat.PUT("/:id/reply", middleware.RBACMiddleware(models.RoleADMIN), chatController.ReplyMessage)              // legacy

				chat.GET("/conversations", chatController.GetConversations)
				chat.POST("/conversations", middleware.RBACMiddleware(models.RoleCLIENTE, models.RoleVENDEDOR), chatController.CreateConversation)
				chat.GET("/conversations/:id/messages", chatController.GetConversationMessages)
				chat.POST("/conversations/:id/messages", chatController.SendConversationMessage)
				chat.PUT("/conversations/:id/read", chatController.MarkConversationRead)
				chat.GET("/unread-count", chatController.UnreadCount)
			}

			authenticated.POST("/seller-applications", sellerAppsController.Create)
			authenticated.GET("/seller-applications/mine", sellerAppsController.Mine)

			admin := authenticated.Group("/admin")
			admin.Use(middleware.RBACMiddleware(models.RoleADMIN))
			{
				admin.GET("/ventas", ventasController.GetVentas)
				admin.GET("/users", authController.GetUsers)
				admin.PATCH("/users/:id/role", adminUsersController.UpdateUserRole)
				admin.POST("/users/:id/ban", adminUsersController.BanUser)
				admin.POST("/users/:id/unban", adminUsersController.UnbanUser)
				admin.DELETE("/users/:id", adminUsersController.DeleteUser)
				admin.GET("/seller-applications", sellerAppsController.AdminList)
				admin.PATCH("/seller-applications/:id/review", sellerAppsController.Review)
				admin.GET("/orders", ventasController.GetOrders)
				admin.PATCH("/orders/:id/status", ventasController.UpdateOrderStatus)
				admin.DELETE("/reviews/:id", productController.DeleteReview)
			}
		}
	}

	srv := &http.Server{
		Addr:              cfg.GetServerAddress(),
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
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
