package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jakubtomiczek/godriving/internal/catalog"
	"github.com/jakubtomiczek/godriving/internal/config"
	"github.com/jakubtomiczek/godriving/internal/hub"
)

func TestTemplatesCompileAndHealthEndpointWorks(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	if len(cat.Centers) < 90 {
		t.Fatalf("expected >= 90 WORD centers, got %d", len(cat.Centers))
	}
	if !cat.ValidCategory("B") {
		t.Fatalf("expected category B to be valid")
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv, err := NewServer(config.Load(), nil, nil, cat, hub.New(logger), nil, logger)
	if err != nil {
		t.Fatalf("NewServer (template parsing): %v", err)
	}

	// Verify /healthz
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("unexpected /healthz response: %d %s", rec.Code, rec.Body.String())
	}

	// Verify /api/catalog
	req = httptest.NewRequest(http.MethodGet, "/api/catalog", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "WORD") {
		t.Fatalf("unexpected /api/catalog response: %d", rec.Code)
	}

	// Verify /login renders cleanly
	req = httptest.NewRequest(http.MethodGet, "/login", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Zaloguj") {
		t.Fatalf("unexpected /login response: %d", rec.Code)
	}
}
