package engine

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/jakubtomiczek/godriving/internal/catalog"
	"github.com/jakubtomiczek/godriving/internal/config"
	"github.com/jakubtomiczek/godriving/internal/domain"
	"github.com/jakubtomiczek/godriving/internal/store"
)

// --- Minimal In-Memory Fakes for fast deterministic unit tests ---

type fakeRepo struct {
	mu      sync.Mutex
	rules   []domain.WatchRule
	targets []domain.ScanTarget
	claims  []domain.BookingClaim
	nextID  int64
}

func (f *fakeRepo) CreateUser(context.Context, string, string) (*domain.User, error) { return nil, nil }
func (f *fakeRepo) GetUserByEmail(context.Context, string) (*domain.User, error)     { return nil, store.ErrNotFound }
func (f *fakeRepo) GetUserByID(context.Context, int64) (*domain.User, error)         { return nil, store.ErrNotFound }
func (f *fakeRepo) UpdateUserNotificationSettings(context.Context, int64, string, string) error {
	return nil
}
func (f *fakeRepo) CreateSession(context.Context, string, int64, time.Time) error         { return nil }
func (f *fakeRepo) GetUserBySessionHash(context.Context, string) (*domain.User, error)    { return nil, store.ErrNotFound }
func (f *fakeRepo) DeleteSession(context.Context, string) error                           { return nil }
func (f *fakeRepo) CreateExtensionToken(context.Context, int64, string, string) (*domain.ExtensionToken, error) {
	return nil, nil
}
func (f *fakeRepo) ListExtensionTokens(context.Context, int64) ([]domain.ExtensionToken, error) { return nil, nil }
func (f *fakeRepo) DeleteExtensionToken(context.Context, int64, int64) error                    { return nil }
func (f *fakeRepo) AuthenticateExtensionToken(context.Context, string) (*domain.ExtensionToken, error) {
	return nil, store.ErrNotFound
}
func (f *fakeRepo) CreateWatchRule(context.Context, *domain.WatchRule) (*domain.WatchRule, error) { return nil, nil }
func (f *fakeRepo) ListUserWatchRules(context.Context, int64) ([]domain.WatchRule, error)         { return nil, nil }
func (f *fakeRepo) ListActiveWatchRulesByCategory(_ context.Context, cat string) ([]domain.WatchRule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.WatchRule
	for _, r := range f.rules {
		if r.Active && r.Category == cat {
			out = append(out, r)
		}
	}
	return out, nil
}
func (f *fakeRepo) ListActiveScanTargets(context.Context) ([]domain.ScanTarget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]domain.ScanTarget(nil), f.targets...), nil
}
func (f *fakeRepo) CountActiveWatchRules(context.Context) (int, error)         { return len(f.rules), nil }
func (f *fakeRepo) ToggleWatchRule(context.Context, int64, int64, bool) error  { return nil }
func (f *fakeRepo) DeleteWatchRule(context.Context, int64, int64) error        { return nil }
func (f *fakeRepo) CreateBookingClaim(_ context.Context, c *domain.BookingClaim) (*domain.BookingClaim, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	cp := *c
	cp.ID = f.nextID
	f.claims = append(f.claims, cp)
	return &cp, nil
}
func (f *fakeRepo) UpdateBookingClaim(_ context.Context, claimID int64, status domain.ClaimStatus, reservationID, detail string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.claims {
		if f.claims[i].ID == claimID {
			f.claims[i].Status = status
			f.claims[i].ReservationID = reservationID
			f.claims[i].Detail = detail
		}
	}
	return nil
}
func (f *fakeRepo) ListUserBookingClaims(context.Context, int64, int) ([]domain.BookingClaim, error) {
	return nil, nil
}

type fakeCache struct {
	mu        sync.Mutex
	slots     map[string][]domain.Slot
	scanned   map[string]time.Time
	scanLocks map[string]bool
	claims    map[string]int64
	attempted map[string]bool
	notified  map[string]bool
}

func newFakeCache() *fakeCache {
	return &fakeCache{
		slots:     make(map[string][]domain.Slot),
		scanned:   make(map[string]time.Time),
		scanLocks: make(map[string]bool),
		claims:    make(map[string]int64),
		attempted: make(map[string]bool),
		notified:  make(map[string]bool),
	}
}

func (c *fakeCache) SaveSlots(_ context.Context, cat string, orgID int, slots []domain.Slot, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.slots[cat+":"+string(rune(orgID))] = slots
	return nil
}
func (c *fakeCache) GetSlots(_ context.Context, cat string, orgID int) ([]domain.Slot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.slots[cat+":"+string(rune(orgID))], nil
}
func (c *fakeCache) ListAllCachedSlots(context.Context) ([]domain.Slot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []domain.Slot
	for _, s := range c.slots {
		out = append(out, s...)
	}
	return out, nil
}
func (c *fakeCache) LastScannedAt(_ context.Context, cat string, orgID int) (time.Time, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.scanned[cat+":"+string(rune(orgID))], nil
}
func (c *fakeCache) MarkScanned(_ context.Context, cat string, orgID int, at time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.scanned[cat+":"+string(rune(orgID))] = at
	return nil
}
func (c *fakeCache) TryAcquireScanJobLock(_ context.Context, cat string, orgID int, _ time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := cat + ":" + string(rune(orgID))
	if c.scanLocks[k] {
		return false, nil
	}
	c.scanLocks[k] = true
	return true, nil
}
func (c *fakeCache) TryClaimSlot(_ context.Context, slotKey string, userID int64, _ time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.claims[slotKey]; exists {
		return false, nil
	}
	c.claims[slotKey] = userID
	return true, nil
}
func (c *fakeCache) ReleaseSlotClaim(_ context.Context, slotKey string, userID int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.claims[slotKey] == userID {
		delete(c.claims, slotKey)
	}
	return nil
}
func (c *fakeCache) MarkSlotAttemptedByUser(_ context.Context, slotKey string, userID int64, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.attempted[slotKey+":"+string(rune(userID))] = true
	return nil
}
func (c *fakeCache) HasUserAttemptedSlot(_ context.Context, slotKey string, userID int64) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.attempted[slotKey+":"+string(rune(userID))], nil
}
func (c *fakeCache) MarkNotified(_ context.Context, userID int64, slotKey string, _ time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := slotKey + ":" + string(rune(userID))
	if c.notified[k] {
		return false, nil
	}
	c.notified[k] = true
	return true, nil
}
func (c *fakeCache) PublishSlotBatch(context.Context, []byte) error                  { return nil }
func (c *fakeCache) SubscribeSlotBatches(context.Context, func([]byte)) error        { return nil }

type fakeGateway struct {
	mu           sync.Mutex
	nodes        []domain.NodeSnapshot
	activeUsers  map[int64]bool
	sentToNode   map[string][]domain.WSMessage
	sentToUser   map[int64][]domain.WSMessage
}

func newFakeGateway() *fakeGateway {
	return &fakeGateway{
		activeUsers: make(map[int64]bool),
		sentToNode:  make(map[string][]domain.WSMessage),
		sentToUser:  make(map[int64][]domain.WSMessage),
	}
}

func (g *fakeGateway) EligibleScannerNodes(category string, _ time.Time, _ time.Duration) []domain.NodeSnapshot {
	var out []domain.NodeSnapshot
	for _, n := range g.nodes {
		if n.Category == category && n.ContributeScanning && n.SessionActive {
			out = append(out, n)
		}
	}
	return out
}
func (g *fakeGateway) HasActiveUserNode(userID int64) bool { return g.activeUsers[userID] }
func (g *fakeGateway) SendToNode(nodeID string, msg domain.WSMessage) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sentToNode[nodeID] = append(g.sentToNode[nodeID], msg)
	return true
}
func (g *fakeGateway) SendToUser(userID int64, msg domain.WSMessage) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.activeUsers[userID] {
		return false
	}
	g.sentToUser[userID] = append(g.sentToUser[userID], msg)
	return true
}
func (g *fakeGateway) MarkNodeScanDispatched(string, time.Time) {}
func (g *fakeGateway) BroadcastSSE(string, any)                 {}

func TestCoordinatorPadsToExactlyFiveCenters(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	repo := &fakeRepo{
		targets: []domain.ScanTarget{
			{OrganizationID: 3, Category: "B", WatcherCount: 120},
			{OrganizationID: 21, Category: "B", WatcherCount: 80},
		},
	}
	cache := newFakeCache()
	gw := newFakeGateway()
	gw.nodes = []domain.NodeSnapshot{
		{NodeID: "node-1", UserID: 1, Category: "B", ContributeScanning: true, SessionActive: true},
	}

	coord := NewCoordinator(repo, cache, cat, gw, config.Load(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	dispatched := coord.Tick(context.Background())
	if dispatched != 1 {
		t.Fatalf("expected 1 dispatched scan job, got %d", dispatched)
	}
	msgs := gw.sentToNode["node-1"]
	if len(msgs) != 1 || msgs[0].Type != "scan_job" {
		t.Fatalf("expected 1 scan_job message, got %+v", msgs)
	}
	job := msgs[0].Payload.(domain.ScanJobPayload)
	if len(job.OrganizationIDs) != 5 {
		t.Fatalf("expected MultipleCentersExams batch of exactly 5 org IDs, got %d (%v)", len(job.OrganizationIDs), job.OrganizationIDs)
	}
	if job.OrganizationIDs[0] != 3 || job.OrganizationIDs[1] != 21 {
		t.Fatalf("expected top watched orgs 3, 21 first, got %v", job.OrganizationIDs)
	}
}

func TestFairDispatchPreventsCollisionAndCascadesOnFailure(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	repo := &fakeRepo{
		rules: []domain.WatchRule{
			{
				ID: 10, UserID: 101, OrganizationIDs: []int{3}, Category: "B",
				ExamTypes: []domain.ExamType{domain.ExamTypePractice},
				StartDate: "2026-12-20", EndDate: "2026-12-30",
				EarliestHour: 7, LatestHour: 18, BookingMode: domain.BookingModeAutoConfirm, Active: true,
			},
			{
				ID: 11, UserID: 202, OrganizationIDs: []int{3}, Category: "B",
				ExamTypes: []domain.ExamType{domain.ExamTypePractice},
				StartDate: "2026-12-20", EndDate: "2026-12-30",
				EarliestHour: 7, LatestHour: 18, BookingMode: domain.BookingModeAutoConfirm, Active: true,
			},
		},
	}
	cache := newFakeCache()
	gw := newFakeGateway()
	gw.activeUsers[101] = true
	gw.activeUsers[202] = true

	disp := NewDispatcher(repo, cache, cat, gw, nil, config.Load(), slog.New(slog.NewTextHandler(io.Discard, nil)))

	err = disp.HandleScanResult(context.Background(), 999, domain.ScanResultPayload{
		JobID:           "job-1",
		Category:        "B",
		OrganizationIDs: []int{3},
		HTTPStatus:      200,
		Slots: []domain.IncomingSlot{
			{
				OrganizationID: 3,
				WordName:       "DORD Wrocław",
				ExamType:       domain.ExamTypePractice,
				ExamID:         "ex-1",
				DateTime:       "2026-12-22T09:30:00",
				Places:         1,
			},
		},
	})
	if err != nil {
		t.Fatalf("HandleScanResult: %v", err)
	}

	// Only User 101 (first in FIFO queue) should receive the exclusive book_slot command!
	if len(gw.sentToUser[101]) != 1 {
		t.Fatalf("expected user 101 to receive 1 book_slot, got %d", len(gw.sentToUser[101]))
	}
	if len(gw.sentToUser[202]) != 0 {
		t.Fatalf("expected user 202 to NOT collide on locked slot, got %d", len(gw.sentToUser[202]))
	}

	bookCmd := gw.sentToUser[101][0].Payload.(domain.BookSlotPayload)

	// Simulate User 101's extension reporting auth_expired -> must cascade immediately to User 202!
	err = disp.HandleBookResult(context.Background(), 101, domain.BookResultPayload{
		ClaimID: bookCmd.ClaimID,
		SlotKey: bookCmd.SlotKey,
		Status:  "auth_expired",
		Detail:  "Sesja wygasła",
	})
	if err != nil {
		t.Fatalf("HandleBookResult: %v", err)
	}

	if len(gw.sentToUser[202]) != 1 {
		t.Fatalf("expected slot to cascade immediately to user 202, got %d messages", len(gw.sentToUser[202]))
	}
}
