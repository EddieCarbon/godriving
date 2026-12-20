package domain

import (
	"fmt"
	"time"
)

type ExamType string

const (
	ExamTypeTheoretical ExamType = "Theoretical"
	ExamTypePractice    ExamType = "Practice"
)

func (e ExamType) LabelPL() string {
	switch e {
	case ExamTypeTheoretical:
		return "Teoretyczny"
	case ExamTypePractice:
		return "Praktyczny"
	default:
		return string(e)
	}
}

type BookingMode string

const (
	BookingModeNotifyOnly  BookingMode = "notify_only"  // Alert only (WebSocket/SSE/ntfy/Telegram)
	BookingModeAssist      BookingMode = "assist"       // Extension opens reservation flow & selects slot, stops before final confirm
	BookingModeAutoConfirm BookingMode = "auto_confirm" // Extension verifies summary & clicks final confirm, leaves payment tab open
)

type User struct {
	ID             int64     `json:"id"`
	Email          string    `json:"email"`
	PasswordHash   string    `json:"-"`
	NtfyTopic      string    `json:"ntfy_topic"`
	TelegramChatID string    `json:"telegram_chat_id"`
	CreatedAt      time.Time `json:"created_at"`
}

// ExtensionToken pairs a user's browser extension to their account without ever
// storing info-kierowca.pl or Profil Zaufany credentials on the server.
type ExtensionToken struct {
	ID         int64      `json:"id"`
	UserID     int64      `json:"user_id"`
	Name       string     `json:"name"`
	TokenHash  string     `json:"-"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

// WatchRule defines what exam slots a user is hunting for.
type WatchRule struct {
	ID              int64       `json:"id"`
	UserID          int64       `json:"user_id"`
	OrganizationIDs []int       `json:"organization_ids"`
	Category        string      `json:"category"`   // e.g. "B"
	ExamTypes       []ExamType  `json:"exam_types"` // Theoretical, Practice
	StartDate       string      `json:"start_date"` // YYYY-MM-DD (earliest acceptable)
	EndDate         string      `json:"end_date"`   // YYYY-MM-DD (latest acceptable / current booking cutoff)
	EarliestHour    int         `json:"earliest_hour"`
	LatestHour      int         `json:"latest_hour"`
	BookingMode     BookingMode `json:"booking_mode"`
	Active          bool        `json:"active"`
	CreatedAt       time.Time   `json:"created_at"`
	UpdatedAt       time.Time   `json:"updated_at"`
}

// Slot represents a single available exam slot observed on info-kierowca.pl.
type Slot struct {
	OrganizationID int       `json:"organization_id"`
	WordName       string    `json:"word_name"`
	Category       string    `json:"category"`
	ExamType       ExamType  `json:"exam_type"`
	ExamID         string    `json:"exam_id"`
	DateTime       time.Time `json:"datetime"` // Local Warsaw time parsed from portal ISO timestamp
	DateStr        string    `json:"date"`     // YYYY-MM-DD
	TimeStr        string    `json:"time"`     // HH:MM
	Places         int       `json:"places"`
	ObservedAt     time.Time `json:"observed_at"`
}

// Key uniquely identifies a slot ignoring volatile `Places` count (mirrors push_signature in reference repo).
func (s Slot) Key() string {
	return fmt.Sprintf("%d:%s:%s:%s", s.OrganizationID, s.Category, s.ExamType, s.DateTime.Format("2006-01-02T15:04"))
}

// ScanTarget is a deduplicated (organization_id, category) pair needed by 1..N users.
type ScanTarget struct {
	OrganizationID int    `json:"organization_id"`
	Category       string `json:"category"`
	WatcherCount   int    `json:"watcher_count"`
}

type ClaimStatus string

const (
	ClaimStatusDispatched ClaimStatus = "dispatched"
	ClaimStatusBooked     ClaimStatus = "booked"
	ClaimStatusFailed     ClaimStatus = "failed"
	ClaimStatusExpired    ClaimStatus = "expired"
	ClaimStatusCancelled  ClaimStatus = "cancelled"
)

// BookingClaim records an anti-collision exclusive assignment of a slot to a user.
type BookingClaim struct {
	ID               int64       `json:"id"`
	SlotKey          string      `json:"slot_key"`
	UserID           int64       `json:"user_id"`
	WatchRuleID      int64       `json:"watch_rule_id"`
	OrganizationID   int         `json:"organization_id"`
	WordName         string      `json:"word_name"`
	Category         string      `json:"category"`
	ExamType         ExamType    `json:"exam_type"`
	SlotDateTime     time.Time   `json:"slot_datetime"`
	BookingMode      BookingMode `json:"booking_mode"`
	Status           ClaimStatus `json:"status"`
	ReservationID    string      `json:"reservation_id,omitempty"`
	Detail           string      `json:"detail,omitempty"`
	CreatedAt        time.Time   `json:"created_at"`
	UpdatedAt        time.Time   `json:"updated_at"`
}

// --- WebSocket Protocol between Go Backend and Browser Extensions ---

type WSMessage struct {
	Type    string `json:"type"`
	Payload any    `json:"payload,omitempty"`
}

// Extension -> Server: Hello / Capability advertisement
type HelloPayload struct {
	Version            string   `json:"version"`
	Category           string   `json:"category"`            // Category user's PKK supports (e.g., "B")
	ContributeScanning bool     `json:"contribute_scanning"` // Opt-in crowdsourced scanning
	SessionActive      bool     `json:"session_active"`      // Whether user is logged in to info-kierowca.pl
	AutoConfirmEnabled bool     `json:"auto_confirm_enabled"`
	RateLimitRemaining int      `json:"rate_limit_remaining"`
	RateLimitResetUnix int64    `json:"rate_limit_reset_unix"`
	SupportedModes     []string `json:"supported_modes,omitempty"`
}

// Server -> Extension: Assigned deduplicated 5-WORD scan job
type ScanJobPayload struct {
	JobID           string `json:"job_id"`
	Category        string `json:"category"`
	OrganizationIDs []int  `json:"organization_ids"` // Always exactly 5 for MultipleCentersExams
	StartDate       string `json:"start_date"`       // YYYY-MM-DD (>= today + 2 days)
}

// Extension -> Server: Raw parsed slots from MultipleCentersExams (never contains user PII/PKK!)
type ScanResultPayload struct {
	JobID              string        `json:"job_id"`
	Category           string        `json:"category"`
	OrganizationIDs    []int         `json:"organization_ids"`
	HTTPStatus         int           `json:"http_status"`
	RateLimitRemaining int           `json:"rate_limit_remaining"`
	RateLimitResetUnix int64         `json:"rate_limit_reset_unix"`
	Slots              []IncomingSlot `json:"slots"`
	Error              string        `json:"error,omitempty"`
}

type IncomingSlot struct {
	OrganizationID int      `json:"organization_id"`
	WordName       string   `json:"word_name"`
	ExamType       ExamType `json:"exam_type"`
	ExamID         string   `json:"exam_id"`
	DateTime       string   `json:"datetime"` // ISO-8601 from portal e.g. "2026-12-22T08:30:00"
	Places         int      `json:"places"`
}

// Server -> Extension: Exclusive slot booking command from Fair Dispatch Queue
type BookSlotPayload struct {
	ClaimID        int64       `json:"claim_id"`
	SlotKey        string      `json:"slot_key"`
	OrganizationID int         `json:"organization_id"`
	WordName       string      `json:"word_name"`
	Category       string      `json:"category"`
	ExamType       ExamType    `json:"exam_type"`
	ExamID         string      `json:"exam_id"`
	DateStr        string      `json:"date"`     // YYYY-MM-DD
	TimeStr        string      `json:"time"`     // HH:MM
	DateTime       string      `json:"datetime"` // ISO
	BookingMode    BookingMode `json:"booking_mode"`
	ExpiresAtUnix  int64       `json:"expires_at_unix"`
}

// Extension -> Server: Result of local booking attempt
type BookResultPayload struct {
	ClaimID       int64  `json:"claim_id"`
	SlotKey       string `json:"slot_key"`
	Status        string `json:"status"` // "booked" | "slot_lost" | "auth_expired" | "assist_opened" | "failed"
	ReservationID string `json:"reservation_id,omitempty"`
	Detail        string `json:"detail,omitempty"`
}

// NodeSnapshot is a live status summary of a connected extension node.
type NodeSnapshot struct {
	NodeID             string    `json:"node_id"`
	UserID             int64     `json:"user_id"`
	Category           string    `json:"category"`
	ContributeScanning bool      `json:"contribute_scanning"`
	SessionActive      bool      `json:"session_active"`
	AutoConfirmEnabled bool      `json:"auto_confirm_enabled"`
	RateLimitRemaining int       `json:"rate_limit_remaining"`
	RateLimitReset     time.Time `json:"rate_limit_reset"`
	LastScanAt         time.Time `json:"last_scan_at"`
	ConnectedAt        time.Time `json:"connected_at"`
}

// NetworkStats summarizes live crowd-scanner health for the UI.
type NetworkStats struct {
	ConnectedNodes       int `json:"connected_nodes"`
	ActiveScannerNodes   int `json:"active_scanner_nodes"`
	ActiveWatchRules     int `json:"active_watch_rules"`
	UniqueTargetsWatched int `json:"unique_targets_watched"`
	CachedSlotsCount     int `json:"cached_slots_count"`
}
