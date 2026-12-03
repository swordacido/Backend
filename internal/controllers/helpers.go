package controllers

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func paginationParams(c *gin.Context, defaultLimit, maxLimit int64) (int64, int64) {
	page, _ := strconv.ParseInt(c.DefaultQuery("page", "1"), 10, 64)
	limit, _ := strconv.ParseInt(c.DefaultQuery("limit", strconv.FormatInt(defaultLimit, 10)), 10, 64)
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = defaultLimit
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	return page, limit
}

func findOptions(page, limit int64, sort bson.D) *options.FindOptions {
	skip := (page - 1) * limit
	return options.Find().SetSort(sort).SetSkip(skip).SetLimit(limit)
}

func totalPages(total, limit int64) int64 {
	if limit <= 0 {
		return 1
	}
	pages := int64(math.Ceil(float64(total) / float64(limit)))
	if pages < 1 {
		return 1
	}
	return pages
}

func objectIDParam(c *gin.Context, name string) (primitive.ObjectID, bool) {
	id, err := primitive.ObjectIDFromHex(c.Param(name))
	if err != nil {
		c.JSON(400, gin.H{"error": "Invalid " + name})
		return primitive.NilObjectID, false
	}
	return id, true
}

func objectIDFromHex(hex string) (primitive.ObjectID, error) {
	return primitive.ObjectIDFromHex(strings.TrimSpace(hex))
}

func parseTimeOrNow(value string) time.Time {
	if value == "" {
		return time.Now()
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Now()
	}
	return t
}

func sanitizeString(s string) string {
	return strings.TrimSpace(s)
}

func clampLen(s string, max int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) > max {
		return string(runes[:max])
	}
	return s
}

func clampInt(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

const (
	MaxProductNameLen     = 120
	MaxProductDescLen     = 2000
	MaxCategoryLen        = 50
	MaxImagesPerProduct   = 10
	MaxProductsPerVendor  = 100
	MaxOrderItems         = 20
	MaxItemQuantity       = 99
	MaxChatMessageLen     = 1000
	MaxReviewCommentLen   = 500
	MaxShippingAddressLen = 300
	MaxOrderNotesLen      = 500
	MaxUserNameLen        = 100
	MaxUbicacionLen       = 120
	MaxSearchLen          = 50
	MaxProductPrice       = 1000000.0
	MaxProductStock       = 100000
	ReturnWindowMinutes   = 10
	MaxReturnReasonLen    = 500
)
