package engine

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"time"

	"github.com/jakubtomiczek/godriving/internal/catalog"
	"github.com/jakubtomiczek/godriving/internal/config"
	"github.com/jakubtomiczek/godriving/internal/domain"
	"github.com/jakubtomiczek/godriving/internal/notify"
	"github.com/jakubtomiczek/godriving/internal/store"
)

// Dispatcher ingests deduplicated scan results, updates the shared slot cache,
// fans out instant alerts, and runs the anti-collision FIFO booking queue.
type Dispatcher struct {
	repo     store.Repository
	cache    store.Cache
	catalog  *catalog.Catalog
	gateway  NodeGateway
	notifier *notify.Notifier
	cfg      config.Config
	logger   *slog.Logger
	nowFn    func() time.Time
}

func NewDispatcher(
	repo store.Repository,
	cache store.Cache,
	cat *catalog.Catalog,
	gateway NodeGateway,
	notifier *notify.Notifier,
	cfg config.Config,
	logger *slog.Logger,
) *Dispatcher {
	return &Dispatcher{
		repo:     repo,
		cache:    cache,
		catalog:  cat,
		gateway:  gateway,
		notifier: notifier,
		cfg:      cfg,
		logger:   logger,
		nowFn:    time.Now,
	}
}

// HandleScanResult processes a batch of slots returned by any browser extension node.
func (d *Dispatcher) HandleScanResult(ctx context.Context, reporterUserID int64, res domain.ScanResultPayload) error {
	now := d.nowFn()
	if res.HTTPStatus != 200 {
		d.logger.Info("non-200 scan result ignored for cache",
			"job_id", res.JobID,
			"user_id", reporterUserID,
			"http_status", res.HTTPStatus,
			"err", res.Error,
		)
		return nil
	}
	if !d.catalog.ValidCategory(res.Category) {
		return nil
	}

	// Group parsed slots by organization_id so even centers with 0 slots get marked fresh.
	byOrg := make(map[int][]domain.Slot, len(res.OrganizationIDs))
	for _, orgID := range res.OrganizationIDs {
		if d.catalog.ValidCenter(orgID) {
			byOrg[orgID] = nil
		}
	}

	var parsedAll []domain.Slot
	for _, raw := range res.Slots {
		if !d.catalog.ValidCenter(raw.OrganizationID) || raw.Places <= 0 {
			continue
		}
		if raw.ExamType != domain.ExamTypeTheoretical && raw.ExamType != domain.ExamTypePractice {
			continue
		}
		dt, err := ParsePortalDateTime(raw.DateTime)
		if err != nil {
			continue
		}
		wordName := raw.WordName
		if wordName == "" {
			wordName = d.catalog.CenterName(raw.OrganizationID)
		}
		slot := domain.Slot{
			OrganizationID: raw.OrganizationID,
			WordName:       wordName,
			Category:       res.Category,
			ExamType:       raw.ExamType,
			ExamID:         raw.ExamID,
			DateTime:       dt,
			DateStr:        dt.Format("2006-01-02"),
			TimeStr:        dt.Format("15:04"),
			Places:         raw.Places,
			ObservedAt:     now,
		}
		byOrg[raw.OrganizationID] = append(byOrg[raw.OrganizationID], slot)
		parsedAll = append(parsedAll, slot)
	}

	// Persist fresh snapshots per (category, orgID) into Redis.
	for orgID, slots := range byOrg {
		slices.SortFunc(slots, func(a, b domain.Slot) int {
			return a.DateTime.Compare(b.DateTime)
		})
		if err := d.cache.SaveSlots(ctx, res.Category, orgID, slots, 10*time.Minute); err != nil {
			d.logger.Warn("save slots failed", "org_id", orgID, "err", err)
		}
		_ = d.cache.MarkScanned(ctx, res.Category, orgID, now)
	}

	if len(parsedAll) == 0 {
		return nil
	}

	// Sort earliest slots first so users get the best slot before later ones.
	slices.SortFunc(parsedAll, func(a, b domain.Slot) int {
		return a.DateTime.Compare(b.DateTime)
	})

	// Broadcast to Redis Pub/Sub for multi-replica SSE fan-out.
	if b, err := json.Marshal(parsedAll); err == nil {
		_ = d.cache.PublishSlotBatch(ctx, b)
	}
	d.gateway.BroadcastSSE("slots_updated", map[string]any{
		"category": res.Category,
		"count":    len(parsedAll),
	})

	return d.matchAndDispatch(ctx, res.Category, parsedAll)
}

// matchAndDispatch matches slots against active FIFO WatchRules, sends alerts,
// and assigns exclusive booking claims to online extensions without collisions.
func (d *Dispatcher) matchAndDispatch(ctx context.Context, category string, slots []domain.Slot) error {
	rules, err := d.repo.ListActiveWatchRulesByCategory(ctx, category)
	if err != nil {
		return err
	}
	if len(rules) == 0 {
		return nil
	}

	now := d.nowFn()
	// Track users who already received a booking claim in this batch so one user
	// doesn't get flooded with 5 simultaneous browser tabs.
	dispatchedToUser := make(map[int64]bool)

	for _, slot := range slots {
		slotKey := slot.Key()
		slotClaimed := false

		for _, rule := range rules {
			if !MatchesRule(slot, rule) {
				continue
			}

			claimedForThisUser := false
			// Fair Exclusive Dispatch: only for assist / auto_confirm rules when extension is live.
			if !slotClaimed &&
				!dispatchedToUser[rule.UserID] &&
				(rule.BookingMode == domain.BookingModeAssist || rule.BookingMode == domain.BookingModeAutoConfirm) &&
				d.gateway.HasActiveUserNode(rule.UserID) {

				attempted, _ := d.cache.HasUserAttemptedSlot(ctx, slotKey, rule.UserID)
				if !attempted {
					locked, err := d.cache.TryClaimSlot(ctx, slotKey, rule.UserID, d.cfg.ClaimTTL)
					if err == nil && locked {
						claim, err := d.repo.CreateBookingClaim(ctx, &domain.BookingClaim{
							SlotKey:        slotKey,
							UserID:         rule.UserID,
							WatchRuleID:    rule.ID,
							OrganizationID: slot.OrganizationID,
							WordName:       slot.WordName,
							Category:       slot.Category,
							ExamType:       slot.ExamType,
							SlotDateTime:   slot.DateTime,
							BookingMode:    rule.BookingMode,
							Status:         domain.ClaimStatusDispatched,
							Detail:         "Wysłano do wtyczki przeglądarkowej",
						})
						if err == nil {
							sent := d.gateway.SendToUser(rule.UserID, domain.WSMessage{
								Type: "book_slot",
								Payload: domain.BookSlotPayload{
									ClaimID:        claim.ID,
									SlotKey:        slotKey,
									OrganizationID: slot.OrganizationID,
									WordName:       slot.WordName,
									Category:       slot.Category,
									ExamType:       slot.ExamType,
									ExamID:         slot.ExamID,
									DateStr:        slot.DateStr,
									TimeStr:        slot.TimeStr,
									DateTime:       slot.DateTime.Format(time.RFC3339),
									BookingMode:    rule.BookingMode,
									ExpiresAtUnix:  now.Add(d.cfg.ClaimTTL).Unix(),
								},
							})
							if sent {
								slotClaimed = true
								claimedForThisUser = true
								dispatchedToUser[rule.UserID] = true
								_ = d.cache.MarkSlotAttemptedByUser(ctx, slotKey, rule.UserID, 30*time.Minute)
								d.logger.Info("dispatched exclusive booking claim",
									"claim_id", claim.ID,
									"user_id", rule.UserID,
									"slot_key", slotKey,
									"mode", rule.BookingMode,
								)
							} else {
								_ = d.cache.ReleaseSlotClaim(ctx, slotKey, rule.UserID)
								_ = d.repo.UpdateBookingClaim(ctx, claim.ID, domain.ClaimStatusFailed, "", "Wtyczka rozłączyła się przed dostarczeniem")
							}
						} else {
							_ = d.cache.ReleaseSlotClaim(ctx, slotKey, rule.UserID)
						}
					}
				}
			}

			// Send deduplicated alert to matching users.
			if d.notifier != nil {
				shouldNotify, err := d.cache.MarkNotified(ctx, rule.UserID, slotKey, 30*time.Minute)
				if err == nil && shouldNotify {
					userID := rule.UserID
					slotCopy := slot
					wasClaimed := claimedForThisUser
					go func() {
						nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
						defer cancel()
						u, err := d.repo.GetUserByID(nctx, userID)
						if err != nil {
							return
						}
						d.notifier.NotifySlotMatch(nctx, u, slotCopy, wasClaimed)
					}()
				}
			}
		}
	}
	return nil
}

// HandleBookResult processes the outcome reported by a user's browser extension.
// If the user failed (e.g. expired session) while the slot may still be open,
// it immediately releases the Redis claim lock and cascades the slot to the
// next waiting user in the FIFO queue.
func (d *Dispatcher) HandleBookResult(ctx context.Context, userID int64, res domain.BookResultPayload) error {
	var status domain.ClaimStatus
	releaseAndCascade := false

	switch res.Status {
	case "booked":
		status = domain.ClaimStatusBooked
	case "assist_opened":
		status = domain.ClaimStatusDispatched
	case "slot_lost":
		status = domain.ClaimStatusCancelled
	case "auth_expired", "failed":
		status = domain.ClaimStatusFailed
		releaseAndCascade = true
	default:
		status = domain.ClaimStatusFailed
		releaseAndCascade = true
	}

	if err := d.repo.UpdateBookingClaim(ctx, res.ClaimID, status, res.ReservationID, res.Detail); err != nil {
		d.logger.Warn("update booking claim failed", "claim_id", res.ClaimID, "err", err)
	}

	d.gateway.BroadcastSSE("claim_updated", map[string]any{
		"user_id":  userID,
		"claim_id": res.ClaimID,
		"status":   status,
	})

	if status == domain.ClaimStatusBooked && d.notifier != nil {
		go func() {
			nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			u, err := d.repo.GetUserByID(nctx, userID)
			if err != nil {
				return
			}
			claims, err := d.repo.ListUserBookingClaims(nctx, userID, 5)
			if err != nil {
				return
			}
			for i := range claims {
				if claims[i].ID == res.ClaimID {
					d.notifier.NotifyBookingResult(nctx, u, &claims[i])
					break
				}
			}
		}()
	}

	if releaseAndCascade && res.SlotKey != "" {
		_ = d.cache.MarkSlotAttemptedByUser(ctx, res.SlotKey, userID, 30*time.Minute)
		_ = d.cache.ReleaseSlotClaim(ctx, res.SlotKey, userID)

		// Cascade immediately to the next eligible user in FIFO order.
		cached, err := d.cache.ListAllCachedSlots(ctx)
		if err == nil {
			for _, slot := range cached {
				if slot.Key() == res.SlotKey {
					d.logger.Info("cascading released slot to next FIFO user", "slot_key", res.SlotKey, "prev_user", userID)
					return d.matchAndDispatch(ctx, slot.Category, []domain.Slot{slot})
				}
			}
		}
	}
	return nil
}
