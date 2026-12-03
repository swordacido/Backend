package controllers

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"huasteca-backend/internal/database"
	"huasteca-backend/internal/models"
)

type ProductController struct{}

func NewProductController() *ProductController {
	return &ProductController{}
}

func requestScheme(c *gin.Context) string {
	if forwarded := c.GetHeader("X-Forwarded-Proto"); forwarded != "" {
		return strings.TrimSpace(strings.Split(forwarded, ",")[0])
	}
	if c.Request.TLS != nil {
		return "https"
	}
	return "http"
}

func absoluteURL(c *gin.Context, path string) string {
	if path == "" || path[0] != '/' {
		return path
	}
	// Keep upload paths relative so Vercel/local proxy can serve them same-origin.
	if strings.HasPrefix(path, "/uploads/") {
		return path
	}
	return requestScheme(c) + "://" + c.Request.Host + path
}

func relativeURL(c *gin.Context, value string) string {
	if value == "" {
		return value
	}
	prefix := requestScheme(c) + "://" + c.Request.Host
	if strings.HasPrefix(value, prefix+"/") {
		return strings.TrimPrefix(value, prefix)
	}
	if idx := strings.Index(value, "/uploads/"); idx >= 0 {
		return value[idx:]
	}
	return value
}

func displayProduct(c *gin.Context, product *models.Product) {
	if product.ImagenURL == "" && len(product.Imagenes) > 0 {
		product.ImagenURL = product.Imagenes[0]
	}
	if len(product.Imagenes) == 0 && product.ImagenURL != "" {
		product.Imagenes = []string{product.ImagenURL}
	}
	product.ImagenURL = absoluteURL(c, product.ImagenURL)
	for i := range product.Imagenes {
		product.Imagenes[i] = absoluteURL(c, product.Imagenes[i])
	}
}

func normalizeImages(c *gin.Context, imagenURL string, imagenes []string) (string, []string) {
	clean := make([]string, 0, len(imagenes))
	seen := map[string]bool{}
	for _, img := range imagenes {
		img = strings.TrimSpace(relativeURL(c, img))
		if img == "" || seen[img] {
			continue
		}
		seen[img] = true
		clean = append(clean, img)
		if len(clean) >= MaxImagesPerProduct {
			break
		}
	}
	imagenURL = strings.TrimSpace(relativeURL(c, imagenURL))
	if len(clean) == 0 && imagenURL != "" {
		clean = []string{imagenURL}
	}
	if imagenURL == "" && len(clean) > 0 {
		imagenURL = clean[0]
	}
	if len(clean) > MaxImagesPerProduct {
		clean = clean[:MaxImagesPerProduct]
	}
	return imagenURL, clean
}

func (pc *ProductController) GetProducts(c *gin.Context) {
	page, limit := paginationParams(c, 12, 60)
	search := strings.TrimSpace(c.Query("search"))
	categoria := strings.TrimSpace(c.Query("categoria"))

	filter := bson.M{}
	activeFilter := bson.M{"$or": bson.A{
		bson.M{"activo": true},
		bson.M{"activo": bson.M{"$exists": false}},
	}}
	and := []bson.M{activeFilter}
	if search != "" {
		search = clampLen(search, MaxSearchLen)
		escaped := regexpQuote(search)
		and = append(and, bson.M{"$or": bson.A{
			bson.M{"nombre": bson.M{"$regex": escaped, "$options": "i"}},
			bson.M{"descripcion": bson.M{"$regex": escaped, "$options": "i"}},
			bson.M{"categoria": bson.M{"$regex": escaped, "$options": "i"}},
		}})
	}
	if categoria != "" {
		categoria = clampLen(categoria, MaxCategoryLen)
		and = append(and, bson.M{"categoria": bson.M{"$regex": "^" + regexpQuote(categoria) + "$", "$options": "i"}})
	}
	if len(and) > 0 {
		filter["$and"] = and
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	col := database.GetCollection("products")
	total, err := col.CountDocuments(ctx, filter)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch products"})
		return
	}

	opts := findOptions(page, limit, bson.D{{Key: "created_at", Value: -1}})
	cursor, err := col.Find(ctx, filter, opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch products"})
		return
	}
	defer cursor.Close(ctx)

	products := []models.Product{}
	if err := cursor.All(ctx, &products); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to decode products"})
		return
	}
	for i := range products {
		displayProduct(c, &products[i])
	}

	c.JSON(http.StatusOK, gin.H{
		"products":    products,
		"items":       products,
		"total":       total,
		"page":        page,
		"limit":       limit,
		"total_pages": totalPages(total, limit),
	})
}

func regexpQuote(s string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `.`, `\.`, `+`, `\+`, `*`, `\*`, `?`, `\?`, `(`, `\(`, `)`, `\)`, `[`, `\[`, `]`, `\]`, `{`, `\{`, `}`, `\}`, `^`, `\^`, `$`, `\$`, `|`, `\|`)
	return replacer.Replace(s)
}

func (pc *ProductController) GetMyProducts(c *gin.Context) {
	userID, exists := c.Get("user_id")
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}
	vendorID, ok := userID.(primitive.ObjectID)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid user"})
		return
	}
	page, limit := paginationParams(c, 20, 100)

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	filter := bson.M{"vendedor_id": vendorID}
	col := database.GetCollection("products")
	total, err := col.CountDocuments(ctx, filter)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch products"})
		return
	}

	cursor, err := col.Find(ctx, filter, findOptions(page, limit, bson.D{{Key: "created_at", Value: -1}}))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch products"})
		return
	}
	defer cursor.Close(ctx)

	products := []models.Product{}
	if err := cursor.All(ctx, &products); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to decode products"})
		return
	}
	for i := range products {
		displayProduct(c, &products[i])
	}

	c.JSON(http.StatusOK, gin.H{"products": products, "items": products, "total": total, "page": page, "limit": limit, "total_pages": totalPages(total, limit)})
}

func (pc *ProductController) GetProduct(c *gin.Context) {
	productID, ok := objectIDParam(c, "id")
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	var product models.Product
	err := database.GetCollection("products").FindOne(ctx, bson.M{"_id": productID}).Decode(&product)
	if err != nil {
		if err == mongo.ErrNoDocuments {
			c.JSON(http.StatusNotFound, gin.H{"error": "Product not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch product"})
		return
	}
	displayProduct(c, &product)

	var seller *models.SellerInfo
	if !product.VendedorID.IsZero() {
		var user models.User
		if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": product.VendedorID}).Decode(&user); err == nil {
			seller = &models.SellerInfo{
				ID:         user.ID,
				Name:       user.Name,
				PictureURL: absoluteURL(c, user.PictureURL),
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"product": product, "vendedor": seller})
}

type productInput struct {
	Nombre      string   `json:"nombre"`
	Descripcion string   `json:"descripcion"`
	Precio      float64  `json:"precio"`
	Stock       int      `json:"stock"`
	Categoria   string   `json:"categoria"`
	ImagenURL   string   `json:"imagen_url"`
	Imagenes    []string `json:"imagenes"`
	Activo      *bool    `json:"activo"`
}

func (pc *ProductController) CreateProduct(c *gin.Context) {
	userID, exists := c.Get("user_id")
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}
	roleVal, _ := c.Get("role")
	userRole, _ := roleVal.(models.Role)
	if userRole != models.RoleADMIN && userRole != models.RoleVENDEDOR {
		c.JSON(http.StatusForbidden, gin.H{"error": "Only sellers or admins can create products"})
		return
	}

	var input productInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}
	input.Nombre = clampLen(input.Nombre, MaxProductNameLen)
	input.Descripcion = clampLen(input.Descripcion, MaxProductDescLen)
	input.Categoria = clampLen(input.Categoria, MaxCategoryLen)
	if input.Nombre == "" || input.Precio <= 0 || input.Precio > MaxProductPrice || input.Stock < 0 || input.Stock > MaxProductStock {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Datos de producto inválidos"})
		return
	}
	if input.Categoria == "" {
		input.Categoria = "Artesanías"
	}
	if len(input.Imagenes) > MaxImagesPerProduct {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Máximo %d imágenes por producto", MaxImagesPerProduct)})
		return
	}

	vendorID := userID.(primitive.ObjectID)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	count, err := database.GetCollection("products").CountDocuments(ctx, bson.M{"vendedor_id": vendorID})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to validate product limit"})
		return
	}
	if count >= MaxProductsPerVendor {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Límite alcanzado: máximo %d productos por vendedor", MaxProductsPerVendor)})
		return
	}

	imagenURL, imagenes := normalizeImages(c, input.ImagenURL, input.Imagenes)
	activo := true
	if input.Activo != nil {
		activo = *input.Activo
	}

	now := time.Now()
	newProduct := models.Product{
		ID:          primitive.NewObjectID(),
		Nombre:      input.Nombre,
		Descripcion: input.Descripcion,
		Precio:      math.Round(input.Precio*100) / 100,
		Stock:       input.Stock,
		Categoria:   input.Categoria,
		ImagenURL:   imagenURL,
		Imagenes:    imagenes,
		VendedorID:  vendorID,
		Activo:      activo,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	if _, err := database.GetCollection("products").InsertOne(ctx, newProduct); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create product"})
		return
	}
	displayProduct(c, &newProduct)
	c.JSON(http.StatusCreated, gin.H{"product": newProduct})
}

func (pc *ProductController) UpdateProduct(c *gin.Context) {
	userID, exists := c.Get("user_id")
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}
	productID, ok := objectIDParam(c, "id")
	if !ok {
		return
	}

	var input productInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	col := database.GetCollection("products")

	var existing models.Product
	if err := col.FindOne(ctx, bson.M{"_id": productID}).Decode(&existing); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Product not found"})
		return
	}
	roleVal, _ := c.Get("role")
	userRole, _ := roleVal.(models.Role)
	if userRole != models.RoleADMIN && existing.VendedorID != userID.(primitive.ObjectID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "Not authorized to update this product"})
		return
	}

	if len(input.Imagenes) > MaxImagesPerProduct {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Máximo %d imágenes por producto", MaxImagesPerProduct)})
		return
	}

	set := bson.M{"updated_at": time.Now()}
	if strings.TrimSpace(input.Nombre) != "" {
		set["nombre"] = clampLen(input.Nombre, MaxProductNameLen)
	}
	if input.Descripcion != "" || c.Request.ContentLength > 0 {
		set["descripcion"] = clampLen(input.Descripcion, MaxProductDescLen)
	}
	if input.Precio > 0 {
		if input.Precio > MaxProductPrice {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Precio inválido"})
			return
		}
		set["precio"] = math.Round(input.Precio*100) / 100
	}
	if input.Stock >= 0 && (input.Stock != 0 || c.Request.ContentLength > 0) {
		if input.Stock > MaxProductStock {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Stock inválido"})
			return
		}
		set["stock"] = input.Stock
	}
	if strings.TrimSpace(input.Categoria) != "" {
		set["categoria"] = clampLen(input.Categoria, MaxCategoryLen)
	}
	if input.Activo != nil {
		set["activo"] = *input.Activo
	}
	if input.Imagenes != nil || input.ImagenURL != "" {
		imagenURL, imagenes := normalizeImages(c, input.ImagenURL, input.Imagenes)
		if input.Imagenes == nil && input.ImagenURL != "" {
			imagenes = []string{imagenURL}
		}
		set["imagen_url"] = imagenURL
		set["imagenes"] = imagenes
	}

	filter := bson.M{"_id": productID}
	if userRole != models.RoleADMIN {
		filter["vendedor_id"] = userID.(primitive.ObjectID)
	}

	result, err := col.UpdateOne(ctx, filter, bson.M{"$set": set})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update product"})
		return
	}
	if result.MatchedCount == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Product not found"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Product updated"})
}

func (pc *ProductController) DeleteProduct(c *gin.Context) {
	userID, exists := c.Get("user_id")
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}
	productID, ok := objectIDParam(c, "id")
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	col := database.GetCollection("products")

	roleVal, _ := c.Get("role")
	userRole, _ := roleVal.(models.Role)

	filter := bson.M{"_id": productID}
	if userRole != models.RoleADMIN {
		filter["vendedor_id"] = userID.(primitive.ObjectID)
	}

	result, err := col.DeleteOne(ctx, filter)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete product"})
		return
	}
	if result.DeletedCount == 0 {
		// Diferenciar 404 vs 403 sin consulta extra costosa en el camino feliz
		if err := col.FindOne(ctx, bson.M{"_id": productID}).Err(); err == mongo.ErrNoDocuments {
			c.JSON(http.StatusNotFound, gin.H{"error": "Product not found"})
		} else {
			c.JSON(http.StatusForbidden, gin.H{"error": "Not authorized to delete this product"})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Product deleted"})
}

func (pc *ProductController) UploadImage(c *gin.Context) {
	userID, exists := c.Get("user_id")
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}
	roleVal, _ := c.Get("role")
	userRole, _ := roleVal.(models.Role)
	if userRole != models.RoleADMIN && userRole != models.RoleVENDEDOR {
		c.JSON(http.StatusForbidden, gin.H{"error": "Not authorized to upload product images"})
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 5<<20) // 5MB

	file, _, err := c.Request.FormFile("image")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "No image file provided"})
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
	allowed := map[string]string{
		"image/jpeg": ".jpg",
		"image/png":  ".png",
		"image/webp": ".webp",
		"image/gif":  ".gif",
	}
	ext, ok := allowed[detectedType]
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Only JPG, PNG, WEBP or GIF images are allowed"})
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid image"})
		return
	}

	filename := fmt.Sprintf("prod_%s_%d%s", userID.(primitive.ObjectID).Hex()[:8], time.Now().UnixNano(), ext)
	uploadDir := "./public/uploads"
	if err := os.MkdirAll(uploadDir, 0755); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create upload directory"})
		return
	}
	dst := filepath.Join(uploadDir, filename)
	out, err := os.Create(dst)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save file"})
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

	c.JSON(http.StatusOK, gin.H{"url": "/uploads/" + filename})
}

func (pc *ProductController) GetProductReviews(c *gin.Context) {
	productID, ok := objectIDParam(c, "id")
	if !ok {
		return
	}
	page, limit := paginationParams(c, 10, 50)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	col := database.GetCollection("reviews")
	filter := bson.M{"product_id": productID}
	total, err := col.CountDocuments(ctx, filter)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to count reviews"})
		return
	}

	cursor, err := col.Find(ctx, filter, findOptions(page, limit, bson.D{{Key: "created_at", Value: -1}}))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch reviews"})
		return
	}
	defer cursor.Close(ctx)

	reviews := []models.Review{}
	if err := cursor.All(ctx, &reviews); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to decode reviews"})
		return
	}

	var stats struct {
		Average float64 `bson:"avg"`
		Count   int     `bson:"count"`
	}
	pipeline := []bson.M{
		{"$match": filter},
		{"$group": bson.M{"_id": nil, "avg": bson.M{"$avg": "$rating"}, "count": bson.M{"$sum": 1}}},
	}
	statsCursor, err := col.Aggregate(ctx, pipeline)
	if err == nil {
		defer statsCursor.Close(ctx)
		if statsCursor.Next(ctx) {
			_ = statsCursor.Decode(&stats)
		}
	}
	average := math.Round(stats.Average*10) / 10
	if stats.Count > 0 {
		total = int64(stats.Count)
	}

	c.JSON(http.StatusOK, gin.H{
		"reviews":        reviews,
		"items":          reviews,
		"total":          total,
		"average_rating": average,
		"rating_count":   stats.Count,
		"page":           page,
		"limit":          limit,
		"total_pages":    totalPages(total, limit),
	})
}

type reviewInput struct {
	Rating  int    `json:"rating"`
	Comment string `json:"comment"`
}

func (pc *ProductController) CreateReview(c *gin.Context) {
	productID, ok := objectIDParam(c, "id")
	if !ok {
		return
	}
	userID, exists := c.Get("user_id")
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return
	}

	var req reviewInput
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}
	req.Rating = clampInt(req.Rating, 1, 5)
	comment := clampLen(req.Comment, MaxReviewCommentLen)
	if comment == "" {
		comment = "Sin comentario"
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	var user models.User
	if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": userID}).Decode(&user); err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "User not found"})
		return
	}
	if err := database.GetCollection("products").FindOne(ctx, bson.M{"_id": productID}).Err(); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Product not found"})
		return
	}

	now := time.Now()
	filter := bson.M{"product_id": productID, "user_id": userID}
	update := bson.M{
		"$set": bson.M{
			"rating":     req.Rating,
			"comment":    comment,
			"user_name":  user.Name,
			"updated_at": now,
		},
		"$setOnInsert": bson.M{"created_at": now},
	}
	col := database.GetCollection("reviews")
	if _, err := col.UpdateOne(ctx, filter, update, options.Update().SetUpsert(true)); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save review"})
		return
	}

	var review models.Review
	if err := col.FindOne(ctx, filter).Decode(&review); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load review"})
		return
	}
	c.JSON(http.StatusCreated, gin.H{"review": review, "message": "Review saved"})
}

func (pc *ProductController) DeleteReview(c *gin.Context) {
	reviewID, ok := objectIDParam(c, "id")
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	result, err := database.GetCollection("reviews").DeleteOne(ctx, bson.M{"_id": reviewID})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete review"})
		return
	}
	if result.DeletedCount == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Review not found"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Review deleted"})
}
