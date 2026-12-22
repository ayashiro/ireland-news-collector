// Package store defines the Firestore documents shared by the collector, the
// bots and the dashboard, and a Firestore-backed implementation.
package store

import (
	"context"
	"errors"
	"time"
)

// Edition statuses.
const (
	StatusReady = "ready" // the edition has at least one item
	StatusEmpty = "empty" // no new item was found
)

// Item categories. CategoryWeatherWarning is used by the Threads bot to keep
// warnings from the morning edition only.
const (
	CategoryWeatherWarning = "weather_warning"
	CategoryTransport      = "transport"
	CategoryLiving         = "living"
	CategoryVisa           = "visa"
	CategoryEvent          = "event"
	CategoryOther          = "other"
)

// TTL is how long editions are kept before Firestore TTL deletes them.
const TTL = 30 * 24 * time.Hour

// Edition is stored at editions/{editionId}.
type Edition struct {
	EditionID      string    `firestore:"editionId" json:"editionId"`
	Status         string    `firestore:"status" json:"status"`
	CreatedAt      time.Time `firestore:"createdAt" json:"createdAt"`
	WindowStart    time.Time `firestore:"windowStart" json:"windowStart"`
	WindowEnd      time.Time `firestore:"windowEnd" json:"windowEnd"`
	Provider       string    `firestore:"provider" json:"provider"`
	Model          string    `firestore:"model" json:"model"`
	InputTokens    int64     `firestore:"inputTokens" json:"inputTokens"`
	OutputTokens   int64     `firestore:"outputTokens" json:"outputTokens"`
	ThinkingTokens int64     `firestore:"thinkingTokens" json:"thinkingTokens"`
	SearchQueries  []string  `firestore:"searchQueries" json:"searchQueries"`
	Attempts       int64     `firestore:"attempts" json:"attempts"`
	Items          []Item     `firestore:"items" json:"items"`
	MaxValidUntil  *time.Time `firestore:"maxValidUntil,omitempty" json:"maxValidUntil,omitempty"`
	ExpireAt       time.Time  `firestore:"expireAt" json:"expireAt"`
}

// Item is one news entry inside an edition.
type Item struct {
	ID          string `firestore:"id" json:"id"`
	Priority    int64  `firestore:"priority" json:"priority"` // 1 (highest) to 4
	Category    string `firestore:"category" json:"category"`
	Source      string `firestore:"source" json:"source"`
	URL         string `firestore:"url" json:"url"` // normalized; "" when not verified
	URLVerified bool   `firestore:"urlVerified" json:"urlVerified"`
	Headline      string    `firestore:"headline" json:"headline"` // <= 15 chars
	Lead          string    `firestore:"lead" json:"lead"`         // <= 55 chars
	Detail        string    `firestore:"detail" json:"detail"`     // <= 125 chars
	ValidUntil    time.Time `firestore:"validUntil,omitempty" json:"validUntil,omitempty"`
	ValidityBasis string    `firestore:"validityBasis,omitempty" json:"validityBasis,omitempty"`
}

// ErrAlreadyExists is returned by CreateEdition when the edition already exists.
var ErrAlreadyExists = errors.New("edition already exists")

// Store is what the collector needs from the database.
type Store interface {
	// EditionExists reports whether editions/{id} exists.
	EditionExists(ctx context.Context, id string) (bool, error)
	// RecentEditions returns up to n editions, newest first.
	RecentEditions(ctx context.Context, n int) ([]Edition, error)
	// CreateEdition writes e, failing with ErrAlreadyExists if it exists.
	CreateEdition(ctx context.Context, e Edition) error
}
