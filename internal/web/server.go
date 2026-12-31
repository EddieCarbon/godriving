package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/jakubtomiczek/godriving/internal/auth"
	"github.com/jakubtomiczek/godriving/internal/catalog"
	"github.com/jakubtomiczek/godriving/internal/config"
	"github.com/jakubtomiczek/godriving/internal/domain"
	"github.com/jakubtomiczek/godriving/internal/engine"
	"github.com/jakubtomiczek/godriving/internal/hub"
	"github.com/jakubtomiczek/godriving/internal/store"
)

//go:embed templates/*.html
var templateFS embed.FS

const sessionCookieName = "godriving_session"

type Server struct {
	cfg        config.Config
	repo       store.Repository
	cache      store.Cache
	catalog    *catalog.Catalog
	hub        *hub.Hub
	dispatcher *engine.Dispatcher
	logger     *slog.Logger
	templates  map[string]*template.Template
	partials   *template.Template
	mux        *http.ServeMux
}

func NewServer(
	cfg config.Config,
	repo store.Repository,
	cache store.Cache,
	cat *catalog.Catalog,
	wsHub *hub.Hub,
	dispatcher *engine.Dispatcher,
	logger *slog.Logger,
) (*Server, error) {
	funcMap := template.FuncMap{
		"centerName": cat.CenterName,
		"joinOrgs": func(ids []int) string {
			names := make([]string, 0, len(ids))
			for _, id := range ids {
				names = append(names, cat.CenterName(id))
			}
			return strings.Join(names, ", ")
		},
		"joinExamTypes": func(types []domain.ExamType) string {
			out := make([]string, 0, len(types))
			for _, t := range types {
				out = append(out, t.LabelPL())
			}
			return strings.Join(out, " + ")
		},
		"modeLabel": func(m domain.BookingMode) string {
			switch m {
			case domain.BookingModeNotifyOnly:
				return "Tylko powiadomienie"
			case domain.BookingModeAssist:
				return "Asysta (otwórz i zaznacz)"
			case domain.BookingModeAutoConfirm:
				return "Auto-rezerwacja (potwierdź)"
			default:
				return string(m)
			}
		},
		"claimBadge": func(st domain.ClaimStatus) string {
			switch st {
			case domain.ClaimStatusBooked:
				return "bg-emerald-500/20 text-emerald-300 border-emerald-500/40"
			case domain.ClaimStatusDispatched:
				return "bg-sky-500/20 text-sky-300 border-sky-500/40"
			case domain.ClaimStatusCancelled:
				return "bg-amber-500/20 text-amber-300 border-amber-500/40"
			default:
				return "bg-rose-500/20 text-rose-300 border-rose-500/40"
			}
		},
		"fmtTime": func(t time.Time) string {
			if t.IsZero() {
				return "—"
			}
			return t.Format("02.01 15:04")
		},
		"fmtTimePtr": func(t *time.Time) string {
			if t == nil || t.IsZero() {
				return "nigdy"
			}
			return t.Format("02.01 15:04")
		},
		"dict": func(values ...any) map[string]any {
			m := make(map[string]any, len(values)/2)
			for i := 0; i+1 < len(values); i += 2 {
				if k, ok := values[i].(string); ok {
					m[k] = values[i+1]
				}
			}
			return m
		},
	}

	pages := []string{"landing.html", "login.html", "register.html", "dashboard.html", "privacy.html"}
	parsedPages := make(map[string]*template.Template, len(pages))
	for _, p := range pages {
		t, err := template.New("layout.html").Funcs(funcMap).ParseFS(
			templateFS,
			"templates/layout.html",
			"templates/partials.html",
			"templates/"+p,
		)
		if err != nil {
			return nil, fmt.Errorf("parse template %s: %w", p, err)
		}
		parsedPages[p] = t
	}

	partials, err := template.New("partials.html").Funcs(funcMap).ParseFS(templateFS, "templates/partials.html")
	if err != nil {
		return nil, fmt.Errorf("parse partials: %w", err)
	}

	s := &Server{
		cfg:        cfg,
		repo:       repo,
		cache:      cache,
		catalog:    cat,
		hub:        wsHub,
		dispatcher: dispatcher,
		logger:     logger,
		templates:  parsedPages,
		partials:   partials,
		mux:        http.NewServeMux(),
	}
	s.registerRoutes()
	return s, nil
}

func (s *Server) Handler() http.Handler {
	csrf := http.NewCrossOriginProtection()
	if s.cfg.PublicURL != "" {
		_ = csrf.AddTrustedOrigin(s.cfg.PublicURL)
	}
	return csrf.Handler(s.mux)
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("GET /", s.handleHome)
	s.mux.HandleFunc("GET /privacy", s.handlePrivacy)
	s.mux.HandleFunc("GET /login", s.handleLoginPage)
	s.mux.HandleFunc("POST /login", s.handleLoginSubmit)
	s.mux.HandleFunc("GET /register", s.handleRegisterPage)
	s.mux.HandleFunc("POST /register", s.handleRegisterSubmit)
	s.mux.HandleFunc("POST /logout", s.handleLogout)

	// Authenticated Dashboard & HTMX Partials
	s.mux.HandleFunc("GET /dashboard", s.requireAuth(s.handleDashboard))
	s.mux.HandleFunc("GET /partials/stats", s.handleStatsPartial)
	s.mux.HandleFunc("GET /partials/slots", s.requireAuth(s.handleSlotsPartial))
	s.mux.HandleFunc("GET /partials/claims", s.requireAuth(s.handleClaimsPartial))
	s.mux.HandleFunc("GET /partials/nodes", s.requireAuth(s.handleNodesPartial))
	s.mux.HandleFunc("POST /rules", s.requireAuth(s.handleCreateRule))
	s.mux.HandleFunc("POST /rules/{id}/toggle", s.requireAuth(s.handleToggleRule))
	s.mux.HandleFunc("DELETE /rules/{id}", s.requireAuth(s.handleDeleteRule))
	s.mux.HandleFunc("POST /tokens", s.requireAuth(s.handleCreateToken))
	s.mux.HandleFunc("DELETE /tokens/{id}", s.requireAuth(s.handleDeleteToken))
	s.mux.HandleFunc("POST /settings/notifications", s.requireAuth(s.handleUpdateNotifications))

	// Public Catalog API (used by browser extension popup)
	s.mux.HandleFunc("GET /api/catalog", s.handleCatalogAPI)
	s.mux.HandleFunc("GET /api/stats", s.handleStatsAPI)

	// Realtime Streams
	s.mux.HandleFunc("GET /events", s.handleSSE)
	s.mux.HandleFunc("GET /ws/extension", s.handleExtensionWS)
}

func (s *Server) currentUser(r *http.Request) *domain.User {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return nil
	}
	u, err := s.repo.GetUserBySessionHash(r.Context(), auth.HashToken(c.Value))
	if err != nil {
		return nil
	}
	return u
}

func (s *Server) requireAuth(next func(http.ResponseWriter, *http.Request, *domain.User)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := s.currentUser(r)
		if u == nil {
			if r.Header.Get("HX-Request") == "true" {
				w.Header().Set("HX-Redirect", "/login")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		next(w, r, u)
	}
}

func (s *Server) renderPage(w http.ResponseWriter, name string, data map[string]any) {
	t := s.templates[name]
	if t == nil {
		http.Error(w, "template missing", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := t.ExecuteTemplate(w, "layout.html", data); err != nil {
		s.logger.Error("render page failed", "page", name, "err", err)
	}
}

func (s *Server) renderPartial(w http.ResponseWriter, block string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.partials.ExecuteTemplate(w, block, data); err != nil {
		s.logger.Error("render partial failed", "block", block, "err", err)
	}
}

func (s *Server) getNetworkStats(ctx context.Context) domain.NetworkStats {
	connected, scanners := s.hub.Counts()
	activeRules, _ := s.repo.CountActiveWatchRules(ctx)
	targets, _ := s.repo.ListActiveScanTargets(ctx)
	slots, _ := s.cache.ListAllCachedSlots(ctx)
	return domain.NetworkStats{
		ConnectedNodes:       connected,
		ActiveScannerNodes:   scanners,
		ActiveWatchRules:     activeRules,
		UniqueTargetsWatched: len(targets),
		CachedSlotsCount:     len(slots),
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if u := s.currentUser(r); u != nil {
		http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
		return
	}
	s.renderPage(w, "landing.html", map[string]any{
		"Title": "GoDriving — Darmowy Auto-Rezerwator Terminów WORD",
		"Stats": s.getNetworkStats(r.Context()),
	})
}

func (s *Server) handlePrivacy(w http.ResponseWriter, r *http.Request) {
	s.renderPage(w, "privacy.html", map[string]any{
		"Title": "Polityka prywatności — GoDriving",
		"User":  s.currentUser(r),
	})
}

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if s.currentUser(r) != nil {
		http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
		return
	}
	s.renderPage(w, "login.html", map[string]any{
		"Title": "Logowanie — GoDriving",
	})
}

func (s *Server) handleLoginSubmit(w http.ResponseWriter, r *http.Request) {
	email := strings.TrimSpace(r.FormValue("email"))
	password := r.FormValue("password")

	user, err := s.repo.GetUserByEmail(r.Context(), email)
	if err != nil || !auth.VerifyPassword(password, user.PasswordHash) {
		s.renderPage(w, "login.html", map[string]any{
			"Title": "Logowanie — GoDriving",
			"Error": "Nieprawidłowy email lub hasło.",
			"Email": email,
		})
		return
	}

	if err := s.issueSessionCookie(r.Context(), w, user.ID); err != nil {
		http.Error(w, "błąd sesji", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
}

func (s *Server) handleRegisterPage(w http.ResponseWriter, r *http.Request) {
	if s.currentUser(r) != nil {
		http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
		return
	}
	s.renderPage(w, "register.html", map[string]any{
		"Title": "Rejestracja — GoDriving",
	})
}

func (s *Server) handleRegisterSubmit(w http.ResponseWriter, r *http.Request) {
	email := strings.TrimSpace(r.FormValue("email"))
	password := r.FormValue("password")

	if !strings.Contains(email, "@") || len(password) < 8 {
		s.renderPage(w, "register.html", map[string]any{
			"Title": "Rejestracja — GoDriving",
			"Error": "Podaj poprawny email oraz hasło (min. 8 znaków).",
			"Email": email,
		})
		return
	}

	hash, err := auth.HashPassword(password)
	if err != nil {
		http.Error(w, "błąd hashowania", http.StatusInternalServerError)
		return
	}

	user, err := s.repo.CreateUser(r.Context(), email, hash)
	if err != nil {
		msg := "Nie udało się utworzyć konta."
		if errors.Is(err, store.ErrAlreadyExists) {
			msg = "Konto z tym adresem email już istnieje."
		}
		s.renderPage(w, "register.html", map[string]any{
			"Title": "Rejestracja — GoDriving",
			"Error": msg,
			"Email": email,
		})
		return
	}

	if err := s.issueSessionCookie(r.Context(), w, user.ID); err != nil {
		http.Error(w, "błąd sesji", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		_ = s.repo.DeleteSession(r.Context(), auth.HashToken(c.Value))
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) issueSessionCookie(ctx context.Context, w http.ResponseWriter, userID int64) error {
	raw, hash, err := auth.GenerateOpaqueToken("gds_")
	if err != nil {
		return err
	}
	expires := time.Now().Add(30 * 24 * time.Hour)
	if err := s.repo.CreateSession(ctx, hash, userID, expires); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    raw,
		Path:     "/",
		Expires:  expires,
		HttpOnly: true,
		Secure:   s.cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
	})
	return nil
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request, user *domain.User) {
	ctx := r.Context()
	rules, _ := s.repo.ListUserWatchRules(ctx, user.ID)
	tokens, _ := s.repo.ListExtensionTokens(ctx, user.ID)
	claims, _ := s.repo.ListUserBookingClaims(ctx, user.ID, 20)
	matchingSlots := s.matchingCachedSlots(ctx, rules)

	minStart := engine.MinPortalStartDate(time.Now())
	defaultEnd := time.Now().AddDate(0, 1, 0).Format("2006-01-02")

	s.renderPage(w, "dashboard.html", map[string]any{
		"Title":         "Panel — GoDriving",
		"User":          user,
		"Stats":         s.getNetworkStats(ctx),
		"Centers":       s.catalog.Centers,
		"Categories":    s.catalog.Categories,
		"Rules":         rules,
		"Tokens":        tokens,
		"Claims":        claims,
		"Nodes":         s.hub.UserNodeSnapshots(user.ID),
		"MatchingSlots": matchingSlots,
		"MinStartDate":  minStart,
		"DefaultEnd":    defaultEnd,
		"PublicURL":     s.cfg.PublicURL,
	})
}

func (s *Server) matchingCachedSlots(ctx context.Context, rules []domain.WatchRule) []domain.Slot {
	all, err := s.cache.ListAllCachedSlots(ctx)
	if err != nil || len(all) == 0 || len(rules) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	var out []domain.Slot
	for _, slot := range all {
		if seen[slot.Key()] {
			continue
		}
		for _, rule := range rules {
			if engine.MatchesRule(slot, rule) {
				seen[slot.Key()] = true
				out = append(out, slot)
				break
			}
		}
	}
	slices.SortFunc(out, func(a, b domain.Slot) int {
		return a.DateTime.Compare(b.DateTime)
	})
	return out
}

func (s *Server) handleStatsPartial(w http.ResponseWriter, r *http.Request) {
	s.renderPartial(w, "network_stats", s.getNetworkStats(r.Context()))
}

func (s *Server) handleSlotsPartial(w http.ResponseWriter, r *http.Request, user *domain.User) {
	rules, _ := s.repo.ListUserWatchRules(r.Context(), user.ID)
	s.renderPartial(w, "slots_list", s.matchingCachedSlots(r.Context(), rules))
}

func (s *Server) handleClaimsPartial(w http.ResponseWriter, r *http.Request, user *domain.User) {
	claims, _ := s.repo.ListUserBookingClaims(r.Context(), user.ID, 20)
	s.renderPartial(w, "claims_list", claims)
}

func (s *Server) handleNodesPartial(w http.ResponseWriter, _ *http.Request, user *domain.User) {
	s.renderPartial(w, "nodes_status", s.hub.UserNodeSnapshots(user.ID))
}

func (s *Server) handleCreateRule(w http.ResponseWriter, r *http.Request, user *domain.User) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "niepoprawny formularz", http.StatusBadRequest)
		return
	}

	var orgIDs []int
	for _, raw := range r.Form["organization_ids"] {
		if id, err := strconv.Atoi(raw); err == nil && s.catalog.ValidCenter(id) {
			orgIDs = append(orgIDs, id)
		}
	}
	if len(orgIDs) == 0 {
		http.Error(w, "Wybierz przynajmniej jeden ośrodek WORD.", http.StatusBadRequest)
		return
	}

	category := r.FormValue("category")
	if !s.catalog.ValidCategory(category) {
		http.Error(w, "Nieprawidłowa kategoria prawa jazdy.", http.StatusBadRequest)
		return
	}

	var examTypes []domain.ExamType
	for _, raw := range r.Form["exam_types"] {
		et := domain.ExamType(raw)
		if et == domain.ExamTypePractice || et == domain.ExamTypeTheoretical {
			examTypes = append(examTypes, et)
		}
	}
	if len(examTypes) == 0 {
		examTypes = []domain.ExamType{domain.ExamTypePractice}
	}

	startDate := r.FormValue("start_date")
	if startDate == "" {
		startDate = engine.MinPortalStartDate(time.Now())
	}
	endDate := r.FormValue("end_date")
	if endDate == "" {
		endDate = time.Now().AddDate(0, 2, 0).Format("2006-01-02")
	}

	earliestHour, _ := strconv.Atoi(r.FormValue("earliest_hour"))
	latestHour, _ := strconv.Atoi(r.FormValue("latest_hour"))
	if earliestHour < 0 || earliestHour > 23 {
		earliestHour = 6
	}
	if latestHour <= earliestHour || latestHour > 24 {
		latestHour = 21
	}

	mode := domain.BookingMode(r.FormValue("booking_mode"))
	switch mode {
	case domain.BookingModeNotifyOnly, domain.BookingModeAssist, domain.BookingModeAutoConfirm:
	default:
		mode = domain.BookingModeAssist
	}

	_, err := s.repo.CreateWatchRule(r.Context(), &domain.WatchRule{
		UserID:          user.ID,
		OrganizationIDs: orgIDs,
		Category:        category,
		ExamTypes:       examTypes,
		StartDate:       startDate,
		EndDate:         endDate,
		EarliestHour:    earliestHour,
		LatestHour:      latestHour,
		BookingMode:     mode,
		Active:          true,
	})
	if err != nil {
		http.Error(w, "błąd zapisu reguły", http.StatusInternalServerError)
		return
	}

	rules, _ := s.repo.ListUserWatchRules(r.Context(), user.ID)
	s.renderPartial(w, "rules_list", rules)
}

func (s *Server) handleToggleRule(w http.ResponseWriter, r *http.Request, user *domain.User) {
	ruleID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "złe ID", http.StatusBadRequest)
		return
	}
	active := r.FormValue("active") == "true"
	_ = s.repo.ToggleWatchRule(r.Context(), user.ID, ruleID, active)
	rules, _ := s.repo.ListUserWatchRules(r.Context(), user.ID)
	s.renderPartial(w, "rules_list", rules)
}

func (s *Server) handleDeleteRule(w http.ResponseWriter, r *http.Request, user *domain.User) {
	ruleID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "złe ID", http.StatusBadRequest)
		return
	}
	_ = s.repo.DeleteWatchRule(r.Context(), user.ID, ruleID)
	rules, _ := s.repo.ListUserWatchRules(r.Context(), user.ID)
	s.renderPartial(w, "rules_list", rules)
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request, user *domain.User) {
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = "Moja przeglądarka"
	}
	rawToken, hash, err := auth.GenerateOpaqueToken("gdext_")
	if err != nil {
		http.Error(w, "błąd generowania tokenu", http.StatusInternalServerError)
		return
	}
	if _, err := s.repo.CreateExtensionToken(r.Context(), user.ID, name, hash); err != nil {
		http.Error(w, "błąd zapisu tokenu", http.StatusInternalServerError)
		return
	}
	tokens, _ := s.repo.ListExtensionTokens(r.Context(), user.ID)
	s.renderPartial(w, "tokens_panel", map[string]any{
		"Tokens":   tokens,
		"NewToken": rawToken,
	})
}

func (s *Server) handleDeleteToken(w http.ResponseWriter, r *http.Request, user *domain.User) {
	tokenID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "złe ID", http.StatusBadRequest)
		return
	}
	_ = s.repo.DeleteExtensionToken(r.Context(), user.ID, tokenID)
	tokens, _ := s.repo.ListExtensionTokens(r.Context(), user.ID)
	s.renderPartial(w, "tokens_panel", map[string]any{
		"Tokens": tokens,
	})
}

func (s *Server) handleUpdateNotifications(w http.ResponseWriter, r *http.Request, user *domain.User) {
	ntfy := strings.TrimSpace(r.FormValue("ntfy_topic"))
	tg := strings.TrimSpace(r.FormValue("telegram_chat_id"))
	if err := s.repo.UpdateUserNotificationSettings(r.Context(), user.ID, ntfy, tg); err != nil {
		http.Error(w, "błąd zapisu ustawień", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(`<span class="text-xs text-emerald-400">Zapisano ustawienia powiadomień!</span>`))
}

func (s *Server) handleCatalogAPI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"centers":    s.catalog.Centers,
		"categories": s.catalog.Categories,
	})
}

func (s *Server) handleStatsAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.getNetworkStats(r.Context()))
}

// handleSSE streams real-time events to browser dashboards so HTMX refreshes automatically.
func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "SSE unsupported", http.StatusInternalServerError)
		return
	}

	var userID int64
	if u := s.currentUser(r); u != nil {
		userID = u.ID
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	client := s.hub.SubscribeSSE(userID)
	defer s.hub.UnsubscribeSSE(client)

	keepalive := time.NewTicker(20 * time.Second)
	defer keepalive.Stop()

	_, _ = w.Write([]byte(": connected\n\n"))
	flusher.Flush()

	for {
		select {
		case <-r.Context().Done():
			return
		case msg, ok := <-client.Ch:
			if !ok {
				return
			}
			_, _ = w.Write([]byte(msg))
			flusher.Flush()
		case <-keepalive.C:
			_, _ = w.Write([]byte(": ping\n\n"))
			flusher.Flush()
		}
	}
}

// handleExtensionWS upgrades a Zero-Trust Browser Extension connection.
func (s *Server) handleExtensionWS(w http.ResponseWriter, r *http.Request) {
	rawToken := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if rawToken == "" {
		rawToken = r.URL.Query().Get("token")
	}
	if rawToken == "" {
		http.Error(w, "missing extension token", http.StatusUnauthorized)
		return
	}

	extTok, err := s.repo.AuthenticateExtensionToken(r.Context(), auth.HashToken(rawToken))
	if err != nil {
		http.Error(w, "invalid extension token", http.StatusUnauthorized)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // Browser extensions connect from chrome-extension:// or moz-extension:// origins
	})
	if err != nil {
		s.logger.Warn("ws accept failed", "err", err)
		return
	}
	conn.SetReadLimit(512 * 1024)

	node := s.hub.RegisterNode(extTok.UserID, extTok.ID, conn)
	defer s.hub.UnregisterNode(node)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	go s.hub.WritePump(ctx, node)

	// Send immediate ack with node ID.
	s.hub.SendToNode(node.ID, domain.WSMessage{
		Type: "welcome",
		Payload: map[string]any{
			"node_id": node.ID,
			"user_id": node.UserID,
		},
	})

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var envelope struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(data, &envelope); err != nil {
			continue
		}

		switch envelope.Type {
		case "hello", "heartbeat":
			var p domain.HelloPayload
			if err := json.Unmarshal(envelope.Payload, &p); err == nil {
				node.UpdateHello(p)
				s.hub.BroadcastSSE("node_status", map[string]any{
					"user_id": node.UserID,
					"online":  true,
				})
			}

		case "scan_result":
			var p domain.ScanResultPayload
			if err := json.Unmarshal(envelope.Payload, &p); err == nil {
				node.UpdateRateLimit(p.HTTPStatus, p.RateLimitRemaining, p.RateLimitResetUnix)
				if err := s.dispatcher.HandleScanResult(ctx, node.UserID, p); err != nil {
					s.logger.Warn("handle scan result failed", "err", err)
				}
			}

		case "book_result":
			var p domain.BookResultPayload
			if err := json.Unmarshal(envelope.Payload, &p); err == nil {
				if err := s.dispatcher.HandleBookResult(ctx, node.UserID, p); err != nil {
					s.logger.Warn("handle book result failed", "err", err)
				}
			}
		}
	}
}
