package store

import (
	"context"
	"time"

	"github.com/jakubtomiczek/godriving/internal/domain"
)

// Repository abstracts PostgreSQL persistence for testability.
type Repository interface {
	// Users & Auth
	CreateUser(ctx context.Context, email, passwordHash string) (*domain.User, error)
	GetUserByEmail(ctx context.Context, email string) (*domain.User, error)
	GetUserByID(ctx context.Context, id int64) (*domain.User, error)
	UpdateUserNotificationSettings(ctx context.Context, userID int64, ntfyTopic, telegramChatID string) error

	// Web Sessions
	CreateSession(ctx context.Context, tokenHash string, userID int64, expiresAt time.Time) error
	GetUserBySessionHash(ctx context.Context, tokenHash string) (*domain.User, error)
	DeleteSession(ctx context.Context, tokenHash string) error

	// Extension Pairing Tokens
	CreateExtensionToken(ctx context.Context, userID int64, name, tokenHash string) (*domain.ExtensionToken, error)
	ListExtensionTokens(ctx context.Context, userID int64) ([]domain.ExtensionToken, error)
	DeleteExtensionToken(ctx context.Context, userID, tokenID int64) error
	AuthenticateExtensionToken(ctx context.Context, tokenHash string) (*domain.ExtensionToken, error)

	// Watch Rules
	CreateWatchRule(ctx context.Context, r *domain.WatchRule) (*domain.WatchRule, error)
	ListUserWatchRules(ctx context.Context, userID int64) ([]domain.WatchRule, error)
	ListActiveWatchRulesByCategory(ctx context.Context, category string) ([]domain.WatchRule, error)
	ListActiveScanTargets(ctx context.Context) ([]domain.ScanTarget, error)
	CountActiveWatchRules(ctx context.Context) (int, error)
	ToggleWatchRule(ctx context.Context, userID, ruleID int64, active bool) error
	DeleteWatchRule(ctx context.Context, userID, ruleID int64) error

	// Booking Claims
	CreateBookingClaim(ctx context.Context, c *domain.BookingClaim) (*domain.BookingClaim, error)
	UpdateBookingClaim(ctx context.Context, claimID int64, status domain.ClaimStatus, reservationID, detail string) error
	ListUserBookingClaims(ctx context.Context, userID int64, limit int) ([]domain.BookingClaim, error)
}

// Cache abstracts Redis operations (slot cache, scan freshness, anti-collision claim locks, Pub/Sub).
type Cache interface {
	// Slot Cache
	SaveSlots(ctx context.Context, category string, orgID int, slots []domain.Slot, ttl time.Duration) error
	GetSlots(ctx context.Context, category string, orgID int) ([]domain.Slot, error)
	ListAllCachedSlots(ctx context.Context) ([]domain.Slot, error)

	// Scan Freshness & Scheduling Locks
	LastScannedAt(ctx context.Context, category string, orgID int) (time.Time, error)
	MarkScanned(ctx context.Context, category string, orgID int, at time.Time) error
	TryAcquireScanJobLock(ctx context.Context, category string, orgID int, ttl time.Duration) (bool, error)

	// Anti-Collision Fair Dispatch Locks
	// TryClaimSlot exclusively locks a slot for a single user for ttl (SETNX).
	TryClaimSlot(ctx context.Context, slotKey string, userID int64, ttl time.Duration) (bool, error)
	ReleaseSlotClaim(ctx context.Context, slotKey string, userID int64) error
	MarkSlotAttemptedByUser(ctx context.Context, slotKey string, userID int64, ttl time.Duration) error
	HasUserAttemptedSlot(ctx context.Context, slotKey string, userID int64) (bool, error)

	// Notification Deduplication
	MarkNotified(ctx context.Context, userID int64, slotKey string, ttl time.Duration) (bool, error)

	// Pub/Sub for horizontal scaling across multiple Go backend replicas
	PublishSlotBatch(ctx context.Context, payload []byte) error
	SubscribeSlotBatches(ctx context.Context, handler func([]byte)) error
}
