package notify

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jakubtomiczek/godriving/internal/domain"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestNotifySlotMatchSendsNtfyAndTelegram(t *testing.T) {
	t.Setenv("NTFY_BASE_URL", "https://ntfy.example")
	t.Setenv("TELEGRAM_BOT_TOKEN", "test-bot-token")

	n := New(slog.New(slog.DiscardHandler))

	var mu sync.Mutex
	var gotPath, gotTitle, gotPriority, gotBody string
	var tgChatID, tgText string

	n.httpClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		switch req.URL.Host {
		case "ntfy.example":
			body, _ := io.ReadAll(req.Body)
			gotPath = req.URL.Path
			gotTitle = req.Header.Get("Title")
			gotPriority = req.Header.Get("Priority")
			gotBody = string(body)
		case "api.telegram.org":
			var payload map[string]string
			_ = json.NewDecoder(req.Body).Decode(&payload)
			tgChatID = payload["chat_id"]
			tgText = payload["text"]
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
			Header:     make(http.Header),
		}, nil
	})

	user := &domain.User{
		ID:             42,
		Email:          "jan@example.com",
		NtfyTopic:      "tajny-temat",
		TelegramChatID: "987654",
	}
	slot := domain.Slot{
		OrganizationID: 3,
		WordName:       "DORD Wrocław",
		Category:       "B",
		ExamType:       domain.ExamTypePractice,
		DateStr:        "2026-12-22",
		TimeStr:        "09:30",
		Places:         2,
	}

	n.NotifySlotMatch(t.Context(), user, slot, true)

	mu.Lock()
	defer mu.Unlock()
	if gotPath != "/tajny-temat" {
		t.Fatalf("ntfy path = %q, want /tajny-temat", gotPath)
	}
	if !strings.Contains(gotTitle, "DORD Wrocław") || gotPriority != "high" {
		t.Fatalf("unexpected ntfy headers: title=%q priority=%q", gotTitle, gotPriority)
	}
	if !strings.Contains(gotBody, "Wysłano komendę rezerwacji") {
		t.Fatalf("expected claimed body text, got %q", gotBody)
	}
	if tgChatID != "987654" || !strings.Contains(tgText, "09:30") {
		t.Fatalf("unexpected telegram payload: chat=%q text=%q", tgChatID, tgText)
	}
}

func TestNotifyBookingResultAndGuards(t *testing.T) {
	t.Setenv("NTFY_BASE_URL", "https://ntfy.example")
	t.Setenv("TELEGRAM_BOT_TOKEN", "bot-tok")
	n := New(slog.New(slog.DiscardHandler))

	var mu sync.Mutex
	var ntfyHits, tgHits int
	var lastPriority string

	n.httpClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		if req.URL.Host == "ntfy.example" {
			ntfyHits++
			lastPriority = req.Header.Get("Priority")
			if ntfyHits == 2 {
				return &http.Response{
					StatusCode: http.StatusInternalServerError,
					Body:       io.NopCloser(strings.NewReader("err")),
					Header:     make(http.Header),
				}, nil
			}
		} else if req.URL.Host == "api.telegram.org" {
			tgHits++
			if tgHits == 2 {
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Body:       io.NopCloser(strings.NewReader("err")),
					Header:     make(http.Header),
				}, nil
			}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("ok")),
			Header:     make(http.Header),
		}, nil
	})

	// Nil user/claim must not panic or hit transport.
	n.NotifySlotMatch(t.Context(), nil, domain.Slot{}, false)
	n.NotifyBookingResult(t.Context(), nil, nil)

	user := &domain.User{ID: 1, NtfyTopic: "topic-1", TelegramChatID: "111"}
	claim := &domain.BookingClaim{
		WordName:     "WORD Warszawa",
		ExamType:     domain.ExamTypePractice,
		SlotDateTime: time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC),
		Status:       domain.ClaimStatusFailed,
	}
	// Non-booked claim should not notify.
	n.NotifyBookingResult(t.Context(), user, claim)
	if ntfyHits != 0 || tgHits != 0 {
		t.Fatalf("expected 0 hits for non-booked claim, got ntfy=%d tg=%d", ntfyHits, tgHits)
	}

	// Booked claim sends urgent push to both ntfy and Telegram.
	claim.Status = domain.ClaimStatusBooked
	n.NotifyBookingResult(t.Context(), user, claim)
	if ntfyHits != 1 || tgHits != 1 || lastPriority != "urgent" {
		t.Fatalf("expected 1 urgent hit each, got ntfy=%d tg=%d priority=%q", ntfyHits, tgHits, lastPriority)
	}

	// HTTP 500/400 errors are handled gracefully without panicking.
	n.NotifySlotMatch(t.Context(), user, domain.Slot{WordName: "WORD", Category: "B"}, false)
	if ntfyHits != 2 || tgHits != 2 {
		t.Fatalf("expected 2nd hit on error path, got ntfy=%d tg=%d", ntfyHits, tgHits)
	}
}
