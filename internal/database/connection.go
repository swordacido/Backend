package database

import (
	"context"
	"fmt"
	"log"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

var Client *mongo.Client
var DB *mongo.Database

func Connect(mongoURI string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	clientOptions := options.Client().ApplyURI(mongoURI)
	client, err := mongo.Connect(ctx, clientOptions)
	if err != nil {
		return fmt.Errorf("failed to connect to MongoDB: %w", err)
	}
	if err = client.Ping(ctx, nil); err != nil {
		return fmt.Errorf("failed to ping MongoDB: %w", err)
	}

	Client = client
	DB = client.Database("huasteca")
	log.Println("Connected to MongoDB")
	return nil
}

func GetCollection(name string) *mongo.Collection {
	return DB.Collection(name)
}

func CreateIndexes() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if _, err := GetCollection("users").Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "email", Value: 1}},
		Options: options.Index().SetUnique(true),
	}); err != nil {
		return fmt.Errorf("failed to create users email index: %w", err)
	}

	sessionSpecs := []struct {
		col   string
		model mongo.IndexModel
	}{
		{"sessions", mongo.IndexModel{Keys: bson.D{{Key: "refresh_hash", Value: 1}}, Options: options.Index().SetUnique(true)}},
		{"sessions", mongo.IndexModel{Keys: bson.D{{Key: "used_hashes", Value: 1}}}},
		{"sessions", mongo.IndexModel{Keys: bson.D{{Key: "user_id", Value: 1}}}},
		{"sessions", mongo.IndexModel{Keys: bson.D{{Key: "expires_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)}},
		{"login_attempts", mongo.IndexModel{Keys: bson.D{{Key: "expires_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)}},
	}
	for _, s := range sessionSpecs {
		if _, err := GetCollection(s.col).Indexes().CreateOne(ctx, s.model); err != nil {
			log.Printf("Warning: failed to create index on %s: %v", s.col, err)
		}
	}

	productIndexes := []mongo.IndexModel{
		{Keys: bson.D{{Key: "created_at", Value: -1}}},
		{Keys: bson.D{{Key: "vendedor_id", Value: 1}, {Key: "created_at", Value: -1}}},
		{Keys: bson.D{{Key: "categoria", Value: 1}}},
		{Keys: bson.D{{Key: "activo", Value: 1}}},
	}
	if _, err := GetCollection("products").Indexes().CreateMany(ctx, productIndexes); err != nil {
		log.Printf("Warning: failed to create product indexes: %v", err)
	}

	reviewIndexes := []mongo.IndexModel{
		{Keys: bson.D{{Key: "product_id", Value: 1}, {Key: "created_at", Value: -1}}},
		{Keys: bson.D{{Key: "product_id", Value: 1}, {Key: "user_id", Value: 1}}, Options: options.Index().SetUnique(true)},
	}
	if _, err := GetCollection("reviews").Indexes().CreateMany(ctx, reviewIndexes); err != nil {
		log.Printf("Warning: failed to create review indexes: %v", err)
	}

	orderIndexes := []mongo.IndexModel{
		{Keys: bson.D{{Key: "created_at", Value: -1}}},
		{Keys: bson.D{{Key: "comprador_id", Value: 1}, {Key: "created_at", Value: -1}}},
		{Keys: bson.D{{Key: "order_number", Value: 1}}, Options: options.Index().SetUnique(true)},
	}
	if _, err := GetCollection("orders").Indexes().CreateMany(ctx, orderIndexes); err != nil {
		log.Printf("Warning: failed to create order indexes: %v", err)
	}

	ventaIndexes := []mongo.IndexModel{
		{Keys: bson.D{{Key: "fecha", Value: -1}}},
		{Keys: bson.D{{Key: "comprador_id", Value: 1}, {Key: "fecha", Value: -1}}},
		{Keys: bson.D{{Key: "vendedor_id", Value: 1}, {Key: "fecha", Value: -1}}},
		{Keys: bson.D{{Key: "order_id", Value: 1}}},
	}
	if _, err := GetCollection("ventas").Indexes().CreateMany(ctx, ventaIndexes); err != nil {
		log.Printf("Warning: failed to create venta indexes: %v", err)
	}

	returnIndexes := []mongo.IndexModel{
		{Keys: bson.D{{Key: "created_at", Value: -1}}},
		{Keys: bson.D{{Key: "comprador_id", Value: 1}, {Key: "created_at", Value: -1}}},
		{Keys: bson.D{{Key: "vendedor_id", Value: 1}, {Key: "created_at", Value: -1}}},
		{Keys: bson.D{{Key: "order_id", Value: 1}, {Key: "producto_id", Value: 1}, {Key: "status", Value: 1}}},
	}
	if _, err := GetCollection("return_requests").Indexes().CreateMany(ctx, returnIndexes); err != nil {
		log.Printf("Warning: failed to create return request indexes: %v", err)
	}

	convIndexes := []mongo.IndexModel{
		{Keys: bson.D{{Key: "last_message_at", Value: -1}}},
		{Keys: bson.D{{Key: "customer_id", Value: 1}, {Key: "last_message_at", Value: -1}}},
		{Keys: bson.D{{Key: "status", Value: 1}}},
	}
	if _, err := GetCollection("conversations").Indexes().CreateMany(ctx, convIndexes); err != nil {
		log.Printf("Warning: failed to create conversation indexes: %v", err)
	}

	msgIndexes := []mongo.IndexModel{
		{Keys: bson.D{{Key: "conversation_id", Value: 1}, {Key: "created_at", Value: 1}}},
		{Keys: bson.D{{Key: "sender_id", Value: 1}, {Key: "created_at", Value: -1}}},
	}
	if _, err := GetCollection("chat").Indexes().CreateMany(ctx, msgIndexes); err != nil {
		log.Printf("Warning: failed to create chat indexes: %v", err)
	}

	log.Println("Indexes created/verified")
	return nil
}

func Disconnect(ctx context.Context) error {
	if Client != nil {
		return Client.Disconnect(ctx)
	}
	return nil
}
