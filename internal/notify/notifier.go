package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/jakubtomiczek/godriving/internal/domain"
)

type Notifier struct {
	httpClient       *http.Client
	telegramBotToken string
	ntfyBaseURL      string
	logger           *slog.Logger
}

func New(logger *slog.Logger) *Notifier {
	base := os.Getenv("NTFY_BASE_URL")
	if base == "" {
		base = "https://ntfy.sh"
	}
	return &Notifier{
		httpClient:       &http.Client{Timeout: 10 * time.Second},
		telegramBotToken: strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN")),
		ntfyBaseURL:      strings.TrimRight(base, "/"),
		logger:           logger,
	}
}

func (n *Notifier) NotifySlotMatch(ctx context.Context, user *domain.User, slot domain.Slot, claimed bool) {
	if user == nil {
		return
	}
	title := fmt.Sprintf("Wolny termin: %s (%s)", slot.WordName, slot.Category)
	action := "Sprawdź i zarezerwuj na info-kierowca.pl"
	if claimed {
		action = "Wysłano komendę rezerwacji do Twojej wtyczki!"
	}
	body := fmt.Sprintf("%s %s · %s · wolnych miejsc: %d\n%s",
		slot.DateStr, slot.TimeStr, slot.ExamType.LabelPL(), slot.Places, action)

	if user.NtfyTopic != "" {
		if err := n.sendNtfy(ctx, user.NtfyTopic, title, body, "high"); err != nil {
			n.logger.Warn("ntfy push failed", "user_id", user.ID, "err", err)
		}
	}
	if user.TelegramChatID != "" && n.telegramBotToken != "" {
		if err := n.sendTelegram(ctx, user.TelegramChatID, title+"\n"+body); err != nil {
			n.logger.Warn("telegram push failed", "user_id", user.ID, "err", err)
		}
	}
}

func (n *Notifier) NotifyBookingResult(ctx context.Context, user *domain.User, claim *domain.BookingClaim) {
	if user == nil || claim == nil {
		return
	}
	var title, body, priority string
	switch claim.Status {
	case domain.ClaimStatusBooked:
		title = "ZAREZERWOWANO! Opłać termin w 30 min"
		body = fmt.Sprintf("%s · %s %s (%s)\nWejdź na https://info-kierowca.pl/cases aby opłacić egzamin.",
			claim.WordName, claim.SlotDateTime.Format("2006-01-02"), claim.SlotDateTime.Format("15:04"), claim.ExamType.LabelPL())
		priority = "urgent"
	default:
		return
	}

	if user.NtfyTopic != "" {
		if err := n.sendNtfy(ctx, user.NtfyTopic, title, body, priority); err != nil {
			n.logger.Warn("ntfy booking push failed", "user_id", user.ID, "err", err)
		}
	}
	if user.TelegramChatID != "" && n.telegramBotToken != "" {
		if err := n.sendTelegram(ctx, user.TelegramChatID, title+"\n"+body); err != nil {
			n.logger.Warn("telegram booking push failed", "user_id", user.ID, "err", err)
		}
	}
}

func (n *Notifier) sendNtfy(ctx context.Context, topic, title, body, priority string) error {
	endpoint := n.ntfyBaseURL + "/" + url.PathEscape(strings.TrimSpace(topic))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Title", title)
	req.Header.Set("Priority", priority)
	req.Header.Set("Tags", "car,calendar")
	req.Header.Set("Click", "https://info-kierowca.pl/cases")

	resp, err := n.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("ntfy status %d", resp.StatusCode)
	}
	return nil
}

func (n *Notifier) sendTelegram(ctx context.Context, chatID, text string) error {
	endpoint := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", n.telegramBotToken)
	payload, _ := json.Marshal(map[string]string{
		"chat_id": chatID,
		"text":    text,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := n.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("telegram status %d", resp.StatusCode)
	}
	return nil
}
