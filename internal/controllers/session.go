package controllers

import (
	"context"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"huasteca-backend/internal/database"
	"huasteca-backend/internal/models"
)

func (ac *AuthController) loadUser(ctx context.Context, id primitive.ObjectID) (*models.User, error) {
	var u models.User
	if err := database.GetCollection("users").FindOne(ctx, bson.M{"_id": id}).Decode(&u); err != nil {
		return nil, err
	}
	return &u, nil
}
