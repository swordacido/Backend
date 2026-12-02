package models

import (
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"
)

type Session struct {
	ID            primitive.ObjectID `bson:"_id,omitempty" json:"id"`
	UserID        primitive.ObjectID `bson:"user_id" json:"user_id"`
	RefreshHash   string             `bson:"refresh_hash" json:"-"`
	UsedHashes    []string           `bson:"used_hashes" json:"-"`
	Revoked       bool               `bson:"revoked" json:"revoked"`
	RevokedReason string             `bson:"revoked_reason,omitempty" json:"-"`
	UserAgent     string             `bson:"user_agent" json:"user_agent"`
	IP            string             `bson:"ip" json:"ip"`
	CreatedAt     time.Time          `bson:"created_at" json:"created_at"`
	LastUsedAt    time.Time          `bson:"last_used_at" json:"last_used_at"`
	ExpiresAt     time.Time          `bson:"expires_at" json:"expires_at"`
}
