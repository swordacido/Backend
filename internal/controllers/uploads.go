package controllers

import (
	"context"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo/gridfs"
	"go.mongodb.org/mongo-driver/mongo/options"

	"huasteca-backend/internal/database"
)

const uploadsBucketName = "uploads"

func newUploadsBucket() (*gridfs.Bucket, error) {
	return gridfs.NewBucket(database.DB, options.GridFSBucket().SetName(uploadsBucketName))
}

func saveUpload(ctx context.Context, filename string, source io.Reader, contentType string) error {
	bucket, err := newUploadsBucket()
	if err != nil {
		return err
	}

	stream, err := bucket.OpenUploadStream(filename, options.GridFSUpload().SetMetadata(bson.M{
		"content_type": contentType,
	}))
	if err != nil {
		return err
	}

	if _, err := io.Copy(stream, source); err != nil {
		_ = stream.Close()
		return err
	}
	return stream.Close()
}

func uploadContentType(filename string, stored string) string {
	if stored != "" {
		return stored
	}
	if detected := mime.TypeByExtension(filepath.Ext(filename)); detected != "" {
		return detected
	}
	return "application/octet-stream"
}

func ServeUpload(c *gin.Context) {
	filename := filepath.Base(c.Param("filename"))
	if filename == "" || filename == "." || filename == ".." || strings.ContainsAny(filename, `/\`) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid filename"})
		return
	}

	bucket, err := newUploadsBucket()
	if err == nil {
		stream, err := bucket.OpenDownloadStreamByName(filename)
		if err == nil {
			defer stream.Close()
			file := stream.GetFile()
			stored := ""
			metadata := bson.M{}
			if len(file.Metadata) > 0 {
				if err := bson.Unmarshal(file.Metadata, &metadata); err == nil {
					if value, ok := metadata["content_type"].(string); ok {
						stored = value
					}
				}
			}
			c.Header("X-Content-Type-Options", "nosniff")
			c.Header("Cache-Control", "public, max-age=86400, stale-while-revalidate=604800")
			c.DataFromReader(http.StatusOK, file.Length, uploadContentType(filename, stored), stream, nil)
			return
		}
	}

	localPath := filepath.Join("./public/uploads", filename)
	info, err := os.Stat(localPath)
	if err != nil || info.IsDir() {
		c.JSON(http.StatusNotFound, gin.H{"error": "File not found"})
		return
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "public, max-age=86400, stale-while-revalidate=604800")
	http.ServeFile(c.Writer, c.Request, localPath)
}
