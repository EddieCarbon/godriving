package web

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/jakubtomiczek/godriving/internal/catalog"
	"github.com/jakubtomiczek/godriving/internal/config"
	"github.com/jakubtomiczek/godriving/internal/domain"
	"github.com/jakubtomiczek/godriving/internal/engine"
	"github.com/jakubtomiczek/godriving/internal/hub"
	"github.com/jakubtomiczek/godriving/internal/store"
)

// --- Thread-safe In-Memory Store & Cache Fakes for full web handler tests ---

type memRepo struct {
	mu       sync.Mutex
	nextID   int64
	users    map[int64]*domain.User
	byEmail  map[string]int64
	sessions map[string]int64
	tokens   map[int64]*domain.ExtensionToken
	tokHash  map[string]int64
	rules    map[int64]*domain.WatchRule
	claims   map[int64]*domain.BookingClaim
}

func newMemRepo() *memRepo {
	return &memRepo{
		users:    make(map[int64]*domain.User),
		byEmail:  make(map[string]int64),
		sessions: make(map[string]int64),
		tokens:   make(map[int64]*domain.ExtensionToken),
		tokHash:  make(map[string]int64),
		rules:    make(map[int64]*domain.WatchRule),
		claims:   make(map[int64]*domain.BookingClaim),
	}
}

func (m *memRepo) CreateUser(_ context.Context, email, hash string) (*domain.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	email = strings.ToLower(strings.TrimSpace(email))
	if _, exists := m.byEmail[email]; exists {
		return nil, store.ErrAlreadyExists
	}
	m.nextID++
	u := &domain.User{ID: m.nextID, Email: email, PasswordHash: hash, CreatedAt: time.Now()}
	m.users[u.ID] = u
	m.byEmail[email] = u.ID
	cp := *u
	return &cp, nil
}

func (m *memRepo) GetUserByEmail(_ context.Context, email string) (*domain.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.byEmail[strings.ToLower(strings.TrimSpace(email))]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := *m.users[id]
	return &cp, nil
}

func (m *memRepo) GetUserByID(_ context.Context, id int64) (*domain.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := *u
	return &cp, nil
}

func (m *memRepo) UpdateUserNotificationSettings(_ context.Context, userID int64, ntfy, tg string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if u, ok := m.users[userID]; ok {
		u.NtfyTopic = ntfy
		u.TelegramChatID = tg
	}
	return nil
}

func (m *memRepo) CreateSession(_ context.Context, tokenHash string, userID int64, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[tokenHash] = userID
	return nil
}

func (m *memRepo) GetUserBySessionHash(_ context.Context, tokenHash string) (*domain.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	uid, ok := m.sessions[tokenHash]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := *m.users[uid]
	return &cp, nil
}

func (m *memRepo) DeleteSession(_ context.Context, tokenHash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, tokenHash)
	return nil
}

func (m *memRepo) CreateExtensionToken(_ context.Context, userID int64, name, tokenHash string) (*domain.ExtensionToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	tok := &domain.ExtensionToken{ID: m.nextID, UserID: userID, Name: name, TokenHash: tokenHash, CreatedAt: time.Now()}
	m.tokens[tok.ID] = tok
	m.tokHash[tokenHash] = tok.ID
	cp := *tok
	return &cp, nil
}

func (m *memRepo) ListExtensionTokens(_ context.Context, userID int64) ([]domain.ExtensionToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.ExtensionToken
	for _, t := range m.tokens {
		if t.UserID == userID {
			out = append(out, *t)
		}
	}
	return out, nil
}

func (m *memRepo) DeleteExtensionToken(_ context.Context, userID, tokenID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.tokens[tokenID]; ok && t.UserID == userID {
		delete(m.tokHash, t.TokenHash)
		delete(m.tokens, tokenID)
	}
	return nil
}

func (m *memRepo) AuthenticateExtensionToken(_ context.Context, tokenHash string) (*domain.ExtensionToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.tokHash[tokenHash]
	if !ok {
		return nil, store.ErrNotFound
	}
	now := time.Now()
	m.tokens[id].LastSeenAt = &now
	cp := *m.tokens[id]
	return &cp, nil
}

func (m *memRepo) CreateWatchRule(_ context.Context, r *domain.WatchRule) (*domain.WatchRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	cp := *r
	cp.ID = m.nextID
	cp.Active = true
	cp.CreatedAt = time.Now()
	cp.UpdatedAt = cp.CreatedAt
	m.rules[cp.ID] = &cp
	out := cp
	return &out, nil
}

func (m *memRepo) ListUserWatchRules(_ context.Context, userID int64) ([]domain.WatchRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.WatchRule
	for _, r := range m.rules {
		if r.UserID == userID {
			out = append(out, *r)
		}
	}
	return out, nil
}

func (m *memRepo) ListActiveWatchRulesByCategory(_ context.Context, cat string) ([]domain.WatchRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.WatchRule
	for _, r := range m.rules {
		if r.Active && r.Category == cat {
			out = append(out, *r)
		}
	}
	return out, nil
}

func (m *memRepo) ListActiveScanTargets(_ context.Context) ([]domain.ScanTarget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	counts := make(map[string]int)
	var out []domain.ScanTarget
	for _, r := range m.rules {
		if !r.Active {
			continue
		}
		for _, orgID := range r.OrganizationIDs {
			key := fmt.Sprintf("%s:%d", r.Category, orgID)
			if counts[key] == 0 {
				out = append(out, domain.ScanTarget{OrganizationID: orgID, Category: r.Category, WatcherCount: 1})
			}
			counts[key]++
		}
	}
	return out, nil
}

func (m *memRepo) CountActiveWatchRules(_ context.Context) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, r := range m.rules {
		if r.Active {
			n++
		}
	}
	return n, nil
}

func (m *memRepo) ToggleWatchRule(_ context.Context, userID, ruleID int64, active bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.rules[ruleID]; ok && r.UserID == userID {
		r.Active = active
	}
	return nil
}

func (m *memRepo) DeleteWatchRule(_ context.Context, userID, ruleID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.rules[ruleID]; ok && r.UserID == userID {
		delete(m.rules, ruleID)
	}
	return nil
}

func (m *memRepo) CreateBookingClaim(_ context.Context, c *domain.BookingClaim) (*domain.BookingClaim, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	cp := *c
	cp.ID = m.nextID
	cp.CreatedAt = time.Now()
	cp.UpdatedAt = cp.CreatedAt
	m.claims[cp.ID] = &cp
	out := cp
	return &out, nil
}

func (m *memRepo) UpdateBookingClaim(_ context.Context, claimID int64, st domain.ClaimStatus, resID, detail string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.claims[claimID]; ok {
		c.Status = st
		if resID != "" {
			c.ReservationID = resID
		}
		c.Detail = detail
	}
	return nil
}

func (m *memRepo) ListUserBookingClaims(_ context.Context, userID int64, _ int) ([]domain.BookingClaim, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.BookingClaim
	for _, c := range m.claims {
		if c.UserID == userID {
			out = append(out, *c)
		}
	}
	return out, nil
}

type memCache struct {
	mu        sync.Mutex
	slots     map[string][]domain.Slot
	claims    map[string]int64
	attempted map[string]bool
	notified  map[string]bool
}

func newMemCache() *memCache {
	return &memCache{
		slots:     make(map[string][]domain.Slot),
		claims:    make(map[string]int64),
		attempted: make(map[string]bool),
		notified:  make(map[string]bool),
	}
}

func (c *memCache) SaveSlots(_ context.Context, cat string, orgID int, slots []domain.Slot, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.slots[fmt.Sprintf("%s:%d", cat, orgID)] = slots
	return nil
}
func (c *memCache) GetSlots(_ context.Context, cat string, orgID int) ([]domain.Slot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.slots[fmt.Sprintf("%s:%d", cat, orgID)], nil
}
func (c *memCache) ListAllCachedSlots(context.Context) ([]domain.Slot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var all []domain.Slot
	for _, s := range c.slots {
		all = append(all, s...)
	}
	return all, nil
}
func (c *memCache) LastScannedAt(context.Context, string, int) (time.Time, error)           { return time.Time{}, nil }
func (c *memCache) MarkScanned(context.Context, string, int, time.Time) error                { return nil }
func (c *memCache) TryAcquireScanJobLock(context.Context, string, int, time.Duration) (bool, error) {
	return true, nil
}
func (c *memCache) TryClaimSlot(_ context.Context, k string, uid int64, _ time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.claims[k]; ok {
		return false, nil
	}
	c.claims[k] = uid
	return true, nil
}
func (c *memCache) ReleaseSlotClaim(_ context.Context, k string, uid int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.claims[k] == uid {
		delete(c.claims, k)
	}
	return nil
}
func (c *memCache) MarkSlotAttemptedByUser(_ context.Context, k string, uid int64, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.attempted[fmt.Sprintf("%s:%d", k, uid)] = true
	return nil
}
func (c *memCache) HasUserAttemptedSlot(_ context.Context, k string, uid int64) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.attempted[fmt.Sprintf("%s:%d", k, uid)], nil
}
func (c *memCache) MarkNotified(_ context.Context, uid int64, k string, _ time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := fmt.Sprintf("%d:%s", uid, k)
	if c.notified[key] {
		return false, nil
	}
	c.notified[key] = true
	return true, nil
}
func (c *memCache) PublishSlotBatch(context.Context, []byte) error           { return nil }
func (c *memCache) SubscribeSlotBatches(context.Context, func([]byte)) error { return nil }

func newTestServer(t *testing.T) (*Server, *memRepo, *memCache, *hub.Hub) {
	t.Helper()
	cat, err := catalog.Load()
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	logger := slog.New(slog.DiscardHandler)
	repo := newMemRepo()
	cache := newMemCache()
	wsHub := hub.New(logger)
	cfg := config.Load()
	disp := engine.NewDispatcher(repo, cache, cat, wsHub, nil, cfg, logger)
	srv, err := NewServer(cfg, repo, cache, cat, wsHub, disp, logger)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return srv, repo, cache, wsHub
}

func TestPublicPagesAuthFlowDashboardRulesTokensAndPartials(t *testing.T) {
	srv, repo, cache, _ := newTestServer(t)
	h := srv.Handler()

	// 1. Public pages & APIs.
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/healthz", `"ok":true`},
		{"/", "GoDriving"},
		{"/privacy", "Polityka prywatności"},
		{"/login", "Zaloguj"},
		{"/register", "Załóż darmowe konto"},
		{"/api/catalog", "WORD"},
		{"/api/stats", `"connected_nodes":0`},
		{"/partials/stats", "Podłączone wtyczki"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("GET %s -> %d, expected substring %q", tc.path, rec.Code, tc.want)
		}
	}

	// Unknown root path -> 404.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/does-not-exist", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /does-not-exist -> %d, want 404", rec.Code)
	}

	// Unauthenticated dashboard redirects (normal) or returns 401 + HX-Redirect (HTMX).
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/dashboard", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("unauth /dashboard -> %d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	htmxReq := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	htmxReq.Header.Set("HX-Request", "true")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, htmxReq)
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("HX-Redirect") != "/login" {
		t.Fatalf("unauth HTMX /dashboard -> %d hx=%q", rec.Code, rec.Header().Get("HX-Redirect"))
	}

	// 2. Register validation failure & happy path.
	postForm := func(path string, vals url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		r := httptest.NewRecorder()
		h.ServeHTTP(r, req)
		return r
	}

	rec = postForm("/register", url.Values{"email": {"bad"}, "password": {"short"}}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "min. 8 znaków") {
		t.Fatalf("expected register validation error, got %d", rec.Code)
	}

	rec = postForm("/register", url.Values{"email": {"jan@example.com"}, "password": {"StrongPass123!"}}, nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/dashboard" {
		t.Fatalf("expected redirect to /dashboard on register, got %d", rec.Code)
	}
	var sessionCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessionCookie = c
		}
	}
	if sessionCookie == nil || sessionCookie.Value == "" {
		t.Fatalf("expected session cookie after registration")
	}

	// Duplicate email returns friendly error.
	rec = postForm("/register", url.Values{"email": {"jan@example.com"}, "password": {"StrongPass123!"}}, nil)
	if !strings.Contains(rec.Body.String(), "już istnieje") {
		t.Fatalf("expected duplicate email message")
	}

	// Logged-in user visiting / or /login redirects to /dashboard.
	for _, p := range []string{"/", "/login", "/register"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.AddCookie(sessionCookie)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/dashboard" {
			t.Fatalf("logged-in GET %s -> %d, want 303 /dashboard", p, rec.Code)
		}
	}

	// 3. Create watch rule (validation + happy path + toggle + partials + delete).
	rec = postForm("/rules", url.Values{"category": {"B"}}, sessionCookie)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 without organization_ids, got %d", rec.Code)
	}
	rec = postForm("/rules", url.Values{"organization_ids": {"3"}, "category": {"INVALID"}}, sessionCookie)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 with invalid category, got %d", rec.Code)
	}

	rec = postForm("/rules", url.Values{
		"organization_ids": {"3"},
		"category":         {"B"},
		"exam_types":       {"Practice"},
		"start_date":       {"2026-12-20"},
		"end_date":         {"2026-12-30"},
		"earliest_hour":    {"7"},
		"latest_hour":      {"20"},
		"booking_mode":     {"assist"},
	}, sessionCookie)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Wrocław") {
		t.Fatalf("POST /rules -> %d body=%s", rec.Code, rec.Body.String())
	}

	// Seed a matching cached slot and verify /dashboard & partials render cleanly.
	dt, _ := engine.ParsePortalDateTime("2026-12-22T10:00:00")
	_ = cache.SaveSlots(t.Context(), "B", 3, []domain.Slot{{
		OrganizationID: 3, WordName: "DORD Wrocław", Category: "B",
		ExamType: domain.ExamTypePractice, DateTime: dt, DateStr: "2026-12-22", TimeStr: "10:00", Places: 2,
	}}, time.Minute)

	for _, p := range []string{"/dashboard", "/partials/slots", "/partials/claims", "/partials/nodes"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.AddCookie(sessionCookie)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s -> %d", p, rec.Code)
		}
	}

	// Toggle & Delete watch rule.
	rules, _ := repo.ListUserWatchRules(t.Context(), 1)
	if len(rules) != 1 {
		t.Fatalf("expected 1 rule, got %d", len(rules))
	}
	ruleID := rules[0].ID

	rec = postForm(fmt.Sprintf("/rules/%d/toggle", ruleID), url.Values{"active": {"false"}}, sessionCookie)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Wznów") {
		t.Fatalf("POST /rules/{id}/toggle -> %d", rec.Code)
	}

	delReq := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/rules/%d", ruleID), nil)
	delReq.AddCookie(sessionCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, delReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /rules/{id} -> %d", rec.Code)
	}

	// 4. Create & Delete Extension Token + Notification settings.
	rec = postForm("/tokens", url.Values{"name": {"Laptop Chrome"}}, sessionCookie)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "gdext_") {
		t.Fatalf("POST /tokens -> %d", rec.Code)
	}
	tokens, _ := repo.ListExtensionTokens(t.Context(), 1)
	if len(tokens) != 1 {
		t.Fatalf("expected 1 token, got %d", len(tokens))
	}
	delTok := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/tokens/%d", tokens[0].ID), nil)
	delTok.AddCookie(sessionCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, delTok)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /tokens/{id} -> %d", rec.Code)
	}

	rec = postForm("/settings/notifications", url.Values{"ntfy_topic": {"moj-ntfy"}, "telegram_chat_id": {"555"}}, sessionCookie)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Zapisano") {
		t.Fatalf("POST /settings/notifications -> %d", rec.Code)
	}

	// 5. Logout & Login again (invalid password + valid password).
	rec = postForm("/logout", url.Values{}, sessionCookie)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /logout -> %d", rec.Code)
	}
	rec = postForm("/login", url.Values{"email": {"jan@example.com"}, "password": {"wrong"}}, nil)
	if !strings.Contains(rec.Body.String(), "Nieprawidłowy") {
		t.Fatalf("expected invalid login error")
	}
	rec = postForm("/login", url.Values{"email": {"jan@example.com"}, "password": {"StrongPass123!"}}, nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/dashboard" {
		t.Fatalf("valid POST /login -> %d", rec.Code)
	}
}

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

type pipeListener struct {
	ch     chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{ch: make(chan net.Conn, 16), closed: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

func (l *pipeListener) DialContext(_ context.Context, _, _ string) (net.Conn, error) {
	srvConn, cliConn := net.Pipe()
	select {
	case l.ch <- srvConn:
		return cliConn, nil
	case <-l.closed:
		_ = srvConn.Close()
		_ = cliConn.Close()
		return nil, net.ErrClosed
	}
}

func TestExtensionWebSocketAndSSEIntegration(t *testing.T) {
	srv, repo, _, wsHub := newTestServer(t)
	ln := newPipeListener()
	ts := httptest.NewUnstartedServer(srv.Handler())
	ts.Listener = ln
	ts.Start()
	defer func() {
		ts.CloseClientConnections()
		ts.Close()
	}()

	baseURL := "http://pipe.local"
	client := &http.Client{
		Transport: &http.Transport{DialContext: ln.DialContext},
	}
	noRedirectClient := &http.Client{
		Transport:     &http.Transport{DialContext: ln.DialContext},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	// Missing or invalid token on /ws/extension -> 401.
	resp, err := client.Get(baseURL + "/ws/extension")
	if err != nil {
		t.Fatalf("GET /ws/extension: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", resp.StatusCode)
	}

	// Seed a watch rule so incoming scan_result exercises matching & dispatch.
	user, _ := repo.CreateUser(t.Context(), "ws@example.com", "hash")
	_, _ = repo.CreateWatchRule(t.Context(), &domain.WatchRule{
		UserID: user.ID, OrganizationIDs: []int{3}, Category: "B",
		ExamTypes: []domain.ExamType{domain.ExamTypePractice},
		StartDate: "2026-12-20", EndDate: "2026-12-30",
		EarliestHour: 6, LatestHour: 22, BookingMode: domain.BookingModeAssist, Active: true,
	})

	// Verify live SSE stream.
	sseCtx, sseCancel := context.WithCancel(t.Context())
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, baseURL+"/events", nil)
	sseResp, err := client.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /events: %v", err)
	}
	defer sseResp.Body.Close()

	reader := bufio.NewReader(sseResp.Body)
	line, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(line, "connected") {
		t.Fatalf("expected SSE connected comment, got %q (%v)", line, err)
	}
	_, _ = reader.ReadString('\n')

	wsHub.BroadcastSSE("slots_updated", map[string]any{"count": 3})
	evLine, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(evLine, "event: slots_updated") {
		t.Fatalf("expected SSE event: slots_updated, got %q (%v)", evLine, err)
	}
	sseCancel()

	// Create user + extension pairing token via HTTP endpoints, then upgrade /ws/extension.
	regResp, err := noRedirectClient.PostForm(baseURL+"/register", url.Values{"email": {"ext@example.com"}, "password": {"Password123!"}})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	_ = regResp.Body.Close()
	var sess *http.Cookie
	for _, c := range regResp.Cookies() {
		if c.Name == sessionCookieName {
			sess = c
		}
	}

	tokReq, _ := http.NewRequest(http.MethodPost, baseURL+"/tokens", strings.NewReader("name=TestExt"))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokReq.AddCookie(sess)
	tokResp, err := noRedirectClient.Do(tokReq)
	if err != nil {
		t.Fatalf("POST /tokens: %v", err)
	}
	defer tokResp.Body.Close()
	var bodyBuf strings.Builder
	sc := bufio.NewScanner(tokResp.Body)
	for sc.Scan() {
		bodyBuf.WriteString(sc.Text())
	}
	html := bodyBuf.String()
	idx := strings.Index(html, "gdext_")
	if idx == -1 {
		t.Fatalf("expected gdext_ token in HTML response")
	}
	end := strings.Index(html[idx:], "<")
	token := html[idx : idx+end]

	wsURL := "ws://pipe.local/ws/extension?token=" + url.QueryEscape(token)
	conn, _, err := websocket.Dial(t.Context(), wsURL, &websocket.DialOptions{
		HTTPClient: client,
	})
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	defer conn.CloseNow()

	// Expect immediate welcome frame.
	_, welcomeBytes, err := conn.Read(t.Context())
	if err != nil || !strings.Contains(string(welcomeBytes), `"type":"welcome"`) {
		t.Fatalf("expected welcome frame, got %q (%v)", welcomeBytes, err)
	}

	// Send hello, scan_result, and book_result frames.
	sendMsg := func(typ string, payload any) {
		b, _ := json.Marshal(domain.WSMessage{Type: typ, Payload: payload})
		if err := conn.Write(t.Context(), websocket.MessageText, b); err != nil {
			t.Fatalf("ws Write %s: %v", typ, err)
		}
	}
	sendMsg("hello", domain.HelloPayload{
		Version: "0.1.0", Category: "B", ContributeScanning: true, SessionActive: true, RateLimitRemaining: 8,
	})
	sendMsg("scan_result", domain.ScanResultPayload{
		JobID: "job-ws-1", Category: "B", OrganizationIDs: []int{3}, HTTPStatus: 200,
		RateLimitRemaining: 7,
		Slots: []domain.IncomingSlot{
			{OrganizationID: 3, WordName: "DORD Wrocław", ExamType: domain.ExamTypePractice, DateTime: "2026-12-22T11:00:00", Places: 1},
		},
	})
	sendMsg("book_result", domain.BookResultPayload{
		ClaimID: 1, SlotKey: "3:B:Practice:2026-12-22T11:00", Status: "booked", ReservationID: "r-99",
	})

	// Give read loop a brief moment to process incoming frames.
	time.Sleep(100 * time.Millisecond)
	connected, scanners := wsHub.Counts()
	if connected != 1 || scanners != 1 {
		t.Fatalf("expected 1 connected scanner node, got (%d, %d)", connected, scanners)
	}
}

func TestCrossOriginProtectionRejectsCrossSitePost(t *testing.T) {
	srv, _, _, _ := newTestServer(t)

	req := httptest.NewRequest(http.MethodPost, "/logout", nil)
	req.Host = "godriving.pl"
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()

	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for cross-site POST, got %d", rec.Code)
	}
}
