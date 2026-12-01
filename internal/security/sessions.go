package security

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"huasteca-backend/internal/database"
	"huasteca-backend/internal/models"
)

var (
	ErrRefreshInvalid = errors.New("invalid refresh token")
	ErrRefreshReuse   = errors.New("refresh token reuse detected")
)

func sessions() *mongo.Collection { return database.GetCollection("sessions") }

// Crea una sesión nueva y devuelve el refresh token en claro (solo se muestra una vez).
func CreateSession(ctx context.Context, userID primitive.ObjectID, ip, userAgent string) (*models.Session, string, error) {
	refresh := RandomString(32)
	now := time.Now()
	s := &models.Session{
		ID:          primitive.NewObjectID(),
		UserID:      userID,
		RefreshHash: HashToken(refresh),
		UsedHashes:  []string{},
		UserAgent:   userAgent,
		IP:          ip,
		CreatedAt:   now,
		LastUsedAt:  now,
		ExpiresAt:   now.Add(RefreshTokenTTL),
	}
	if _, err := sessions().InsertOne(ctx, s); err != nil {
		return nil, "", err
	}
	return s, refresh, nil
}

// Rotación: el refresh token usado se invalida y se entrega uno nuevo.
// Si alguien presenta un refresh token YA usado, se revoca toda la sesión (robo detectado).
func RotateSession(ctx context.Context, oldRefresh string) (*models.Session, string, error) {
	oldHash := HashToken(oldRefresh)
	newRefresh := RandomString(32)
	now := time.Now()

	filter := bson.M{
		"refresh_hash": oldHash,
		"revoked":      false,
		"expires_at":   bson.M{"$gt": now},
	}
	update := bson.M{
		"$set": bson.M{
			"refresh_hash": HashToken(newRefresh),
			"last_used_at": now,
			"expires_at":   now.Add(RefreshTokenTTL),
		},
		"$push": bson.M{
			"used_hashes": bson.M{"$each": []string{oldHash}, "$slice": -20},
		},
	}
	opts := options.FindOneAndUpdate().SetReturnDocument(options.After)

	var s models.Session
	err := sessions().FindOneAndUpdate(ctx, filter, update, opts).Decode(&s)
	if err == nil {
		return &s, newRefresh, nil
	}
	if !errors.Is(err, mongo.ErrNoDocuments) {
		return nil, "", err
	}

	// No coincide con el token vigente: ¿es uno ya usado? -> reutilización
	res, uerr := sessions().UpdateOne(ctx,
		bson.M{"used_hashes": oldHash, "revoked": false},
		bson.M{"$set": bson.M{"revoked": true, "revoked_reason": "refresh_reuse"}},
	)
	if uerr == nil && res.ModifiedCount > 0 {
		return nil, "", ErrRefreshReuse
	}
	return nil, "", ErrRefreshInvalid
}

// La sesión debe existir, no estar revocada y no haber expirado.
func GetActiveSession(ctx context.Context, sessionID primitive.ObjectID) (*models.Session, error) {
	var s models.Session
	err := sessions().FindOne(ctx, bson.M{
		"_id":        sessionID,
		"revoked":    false,
		"expires_at": bson.M{"$gt": time.Now()},
	}).Decode(&s)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func RevokeSession(ctx context.Context, sessionID, userID primitive.ObjectID, reason string) error {
	_, err := sessions().UpdateOne(ctx,
		bson.M{"_id": sessionID, "user_id": userID},
		bson.M{"$set": bson.M{"revoked": true, "revoked_reason": reason}},
	)
	return err
}

func RevokeAllSessions(ctx context.Context, userID primitive.ObjectID, reason string) error {
	_, err := sessions().UpdateMany(ctx,
		bson.M{"user_id": userID, "revoked": false},
		bson.M{"$set": bson.M{"revoked": true, "revoked_reason": reason}},
	)
	return err
}
