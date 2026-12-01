package security

import (
	"context"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"huasteca-backend/internal/database"
)

type LockoutPolicy struct {
	MaxAttempts int
	Window      time.Duration
	LockFor     time.Duration
}

var (
	// Para cuentas (códigos 2FA): estricto.
	DefaultLockout = LockoutPolicy{MaxAttempts: 5, Window: 15 * time.Minute, LockFor: 15 * time.Minute}
	// Para IPs: más holgado (varias personas pueden compartir IP).
	IPLockout = LockoutPolicy{MaxAttempts: 20, Window: 15 * time.Minute, LockFor: 15 * time.Minute}
)

type attemptDoc struct {
	Key         string    `bson:"_id"`
	Count       int       `bson:"count"`
	LockedUntil time.Time `bson:"locked_until"`
	ExpiresAt   time.Time `bson:"expires_at"`
}

func attempts() *mongo.Collection { return database.GetCollection("login_attempts") }

// ¿Está bloqueada la clave? Devuelve el tiempo restante.
func IsLocked(ctx context.Context, key string) (bool, time.Duration) {
	var d attemptDoc
	if err := attempts().FindOne(ctx, bson.M{"_id": key}).Decode(&d); err != nil {
		return false, 0
	}
	if remaining := time.Until(d.LockedUntil); remaining > 0 {
		return true, remaining
	}
	return false, 0
}

// Registra un fallo; al llegar al máximo bloquea la clave. Devuelve true si quedó bloqueada.
func RegisterFailure(ctx context.Context, key string, p LockoutPolicy) bool {
	now := time.Now()
	var d attemptDoc
	err := attempts().FindOneAndUpdate(ctx,
		bson.M{"_id": key},
		bson.M{
			"$inc": bson.M{"count": 1},
			"$set": bson.M{"expires_at": now.Add(p.Window + p.LockFor)},
		},
		options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After),
	).Decode(&d)
	if err != nil {
		return false
	}
	if d.Count >= p.MaxAttempts {
		attempts().UpdateOne(ctx, bson.M{"_id": key}, bson.M{
			"$set": bson.M{"locked_until": now.Add(p.LockFor), "count": 0},
		})
		return true
	}
	return false
}

func ResetFailures(ctx context.Context, key string) {
	attempts().DeleteOne(ctx, bson.M{"_id": key})
}
