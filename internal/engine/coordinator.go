package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	randv2 "math/rand/v2"
	"slices"
	"time"

	"github.com/jakubtomiczek/godriving/internal/catalog"
	"github.com/jakubtomiczek/godriving/internal/config"
	"github.com/jakubtomiczek/godriving/internal/domain"
	"github.com/jakubtomiczek/godriving/internal/store"
)

const multiCenterBatchSize = 5

// NodeGateway abstracts the WebSocket hub so engine has zero transport coupling.
type NodeGateway interface {
	EligibleScannerNodes(category string, now time.Time, minInterval time.Duration) []domain.NodeSnapshot
	HasActiveUserNode(userID int64) bool
	SendToNode(nodeID string, msg domain.WSMessage) bool
	SendToUser(userID int64, msg domain.WSMessage) bool
	MarkNodeScanDispatched(nodeID string, at time.Time)
	BroadcastSSE(event string, data any)
}

// Coordinator runs the deduplicated crowdsourced scan scheduler.
// Instead of N users hammering info-kierowca.pl for the same WORD center, it
// groups active demand by (category, organization_id), packs exactly 5 WORDs
// per MultipleCentersExams call, and assigns each batch to an eligible opted-in
// browser extension while staying strictly under the 10 req/h portal limit.
type Coordinator struct {
	repo    store.Repository
	cache   store.Cache
	catalog *catalog.Catalog
	gateway NodeGateway
	cfg     config.Config
	logger  *slog.Logger
	nowFn   func() time.Time
}

func NewCoordinator(
	repo store.Repository,
	cache store.Cache,
	cat *catalog.Catalog,
	gateway NodeGateway,
	cfg config.Config,
	logger *slog.Logger,
) *Coordinator {
	return &Coordinator{
		repo:    repo,
		cache:   cache,
		catalog: cat,
		gateway: gateway,
		cfg:     cfg,
		logger:  logger,
		nowFn:   time.Now,
	}
}

func (c *Coordinator) Run(ctx context.Context) {
	ticker := time.NewTicker(c.cfg.ScanTickInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.Tick(ctx)
		}
	}
}

// Tick performs one scheduling pass and returns how many scan jobs were dispatched.
func (c *Coordinator) Tick(ctx context.Context) int {
	now := c.nowFn()
	targets, err := c.repo.ListActiveScanTargets(ctx)
	if err != nil {
		c.logger.Warn("failed to list active scan targets", "err", err)
		return 0
	}
	if len(targets) == 0 {
		return 0
	}

	// Group stale targets by license category (e.g. "B", "A").
	staleByCategory := make(map[string][]domain.ScanTarget)
	for _, t := range targets {
		last, err := c.cache.LastScannedAt(ctx, t.Category, t.OrganizationID)
		if err != nil {
			continue
		}
		if !last.IsZero() && now.Sub(last) < c.cfg.SlotStaleAfter {
			continue
		}
		staleByCategory[t.Category] = append(staleByCategory[t.Category], t)
	}

	dispatched := 0
	startDate := MinPortalStartDate(now)

	for category, staleTargets := range staleByCategory {
		nodes := c.gateway.EligibleScannerNodes(category, now, c.cfg.NodeMinInterval)
		if len(nodes) == 0 {
			continue
		}

		// Lock and batch stale targets into groups of up to 5 WORDs.
		var lockedOrgs []int
		for _, t := range staleTargets {
			ok, err := c.cache.TryAcquireScanJobLock(ctx, category, t.OrganizationID, 45*time.Second)
			if err != nil || !ok {
				continue
			}
			lockedOrgs = append(lockedOrgs, t.OrganizationID)
			if len(lockedOrgs) >= len(nodes)*multiCenterBatchSize {
				break
			}
		}

		nodeIdx := 0
		for i := 0; i < len(lockedOrgs) && nodeIdx < len(nodes); i += multiCenterBatchSize {
			end := i + multiCenterBatchSize
			if end > len(lockedOrgs) {
				end = len(lockedOrgs)
			}
			batch := c.PadToFiveCenters(lockedOrgs[i:end])
			node := nodes[nodeIdx]
			nodeIdx++

			job := domain.ScanJobPayload{
				JobID:           newJobID(),
				Category:        category,
				OrganizationIDs: batch,
				StartDate:       startDate,
			}
			if c.gateway.SendToNode(node.NodeID, domain.WSMessage{
				Type:    "scan_job",
				Payload: job,
			}) {
				c.gateway.MarkNodeScanDispatched(node.NodeID, now)
				dispatched++
				c.logger.Info("dispatched deduplicated scan job",
					"job_id", job.JobID,
					"node_id", node.NodeID,
					"category", category,
					"orgs", batch,
				)
			}
		}
	}
	return dispatched
}

// PadToFiveCenters pads a 1..4 WORD slice to exactly 5 distinct valid WORD IDs,
// matching MultipleCentersExams's strict 5-center API requirement.
func (c *Coordinator) PadToFiveCenters(wanted []int) []int {
	out := make([]int, 0, multiCenterBatchSize)
	for _, id := range wanted {
		if !slices.Contains(out, id) && len(out) < multiCenterBatchSize {
			out = append(out, id)
		}
	}
	if len(out) == multiCenterBatchSize {
		return out
	}

	pool := c.catalog.AllCenterIDs()
	randv2.Shuffle(len(pool), func(i, j int) {
		pool[i], pool[j] = pool[j], pool[i]
	})
	for _, id := range pool {
		if !slices.Contains(out, id) {
			out = append(out, id)
			if len(out) == multiCenterBatchSize {
				break
			}
		}
	}
	return out
}

func newJobID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "job_" + hex.EncodeToString(b)
}
