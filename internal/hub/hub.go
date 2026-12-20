package hub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/jakubtomiczek/godriving/internal/domain"
)

type Node struct {
	ID       string
	UserID   int64
	TokenID  int64
	conn     *websocket.Conn
	sendCh   chan []byte
	closed   chan struct{}
	closeOne sync.Once

	mu                 sync.RWMutex
	category           string
	contributeScanning bool
	sessionActive      bool
	autoConfirmEnabled bool
	rateLimitRemaining int
	rateLimitReset     time.Time
	lastScanAt         time.Time
	connectedAt        time.Time
}

func (n *Node) Snapshot() domain.NodeSnapshot {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return domain.NodeSnapshot{
		NodeID:             n.ID,
		UserID:             n.UserID,
		Category:           n.category,
		ContributeScanning: n.contributeScanning,
		SessionActive:      n.sessionActive,
		AutoConfirmEnabled: n.autoConfirmEnabled,
		RateLimitRemaining: n.rateLimitRemaining,
		RateLimitReset:     n.rateLimitReset,
		LastScanAt:         n.lastScanAt,
		ConnectedAt:        n.connectedAt,
	}
}

func (n *Node) UpdateHello(p domain.HelloPayload) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if p.Category != "" {
		n.category = p.Category
	}
	n.contributeScanning = p.ContributeScanning
	n.sessionActive = p.SessionActive
	n.autoConfirmEnabled = p.AutoConfirmEnabled
	n.rateLimitRemaining = p.RateLimitRemaining
	if p.RateLimitResetUnix > 0 {
		n.rateLimitReset = time.Unix(p.RateLimitResetUnix, 0)
	}
}

func (n *Node) UpdateRateLimit(httpStatus, remaining int, resetUnix int64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if httpStatus == 401 || httpStatus == 403 || httpStatus == 500 {
		n.sessionActive = false
	}
	if httpStatus == 429 {
		n.rateLimitRemaining = 0
		if resetUnix > 0 {
			n.rateLimitReset = time.Unix(resetUnix, 0)
		} else {
			n.rateLimitReset = time.Now().Add(65 * time.Minute)
		}
		return
	}
	if remaining >= 0 {
		n.rateLimitRemaining = remaining
	}
	if resetUnix > 0 {
		n.rateLimitReset = time.Unix(resetUnix, 0)
	}
}

func (n *Node) enqueue(data []byte) bool {
	select {
	case <-n.closed:
		return false
	default:
	}
	select {
	case n.sendCh <- data:
		return true
	default:
		return false
	}
}

func (n *Node) Close() {
	n.closeOne.Do(func() {
		close(n.closed)
		_ = n.conn.Close(websocket.StatusNormalClosure, "closing")
	})
}

type SSEClient struct {
	UserID int64 // 0 for anonymous landing viewers
	Ch     chan string
}

// Hub manages thousands of concurrent browser extension WebSocket connections
// and live SSE dashboard subscribers.
type Hub struct {
	mu          sync.RWMutex
	nodesByID   map[string]*Node
	nodesByUser map[int64]map[string]*Node

	sseMu      sync.RWMutex
	sseClients map[*SSEClient]struct{}

	logger *slog.Logger
}

func New(logger *slog.Logger) *Hub {
	return &Hub{
		nodesByID:   make(map[string]*Node),
		nodesByUser: make(map[int64]map[string]*Node),
		sseClients:  make(map[*SSEClient]struct{}),
		logger:      logger,
	}
}

func (h *Hub) RegisterNode(userID, tokenID int64, conn *websocket.Conn) *Node {
	node := &Node{
		ID:                 newNodeID(),
		UserID:             userID,
		TokenID:            tokenID,
		conn:               conn,
		sendCh:             make(chan []byte, 64),
		closed:             make(chan struct{}),
		rateLimitRemaining: 8,
		connectedAt:        time.Now(),
	}

	h.mu.Lock()
	h.nodesByID[node.ID] = node
	if h.nodesByUser[userID] == nil {
		h.nodesByUser[userID] = make(map[string]*Node)
	}
	h.nodesByUser[userID][node.ID] = node
	h.mu.Unlock()

	h.logger.Info("extension node connected", "node_id", node.ID, "user_id", userID)
	h.BroadcastSSE("node_status", map[string]any{"user_id": userID, "online": true})
	return node
}

func (h *Hub) UnregisterNode(node *Node) {
	h.mu.Lock()
	delete(h.nodesByID, node.ID)
	if set, ok := h.nodesByUser[node.UserID]; ok {
		delete(set, node.ID)
		if len(set) == 0 {
			delete(h.nodesByUser, node.UserID)
		}
	}
	h.mu.Unlock()

	node.Close()
	h.logger.Info("extension node disconnected", "node_id", node.ID, "user_id", node.UserID)
	h.BroadcastSSE("node_status", map[string]any{"user_id": node.UserID, "online": false})
}

func (h *Hub) WritePump(ctx context.Context, node *Node) {
	pingTicker := time.NewTicker(25 * time.Second)
	defer pingTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-node.closed:
			return
		case msg := <-node.sendCh:
			wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := node.conn.Write(wctx, websocket.MessageText, msg)
			cancel()
			if err != nil {
				return
			}
		case <-pingTicker.C:
			pctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			err := node.conn.Ping(pctx)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

// EligibleScannerNodes returns connected nodes opted into crowdsourced scanning
// for the given category that have quota available, ordered least-recently-used first.
func (h *Hub) EligibleScannerNodes(category string, now time.Time, minInterval time.Duration) []domain.NodeSnapshot {
	h.mu.RLock()
	defer h.mu.RUnlock()

	var eligible []domain.NodeSnapshot
	for _, node := range h.nodesByID {
		snap := node.Snapshot()
		if !snap.ContributeScanning || !snap.SessionActive {
			continue
		}
		if snap.Category != "" && snap.Category != category {
			continue
		}
		if snap.RateLimitRemaining <= 0 && now.Before(snap.RateLimitReset) {
			continue
		}
		if !snap.LastScanAt.IsZero() && now.Sub(snap.LastScanAt) < minInterval {
			continue
		}
		eligible = append(eligible, snap)
	}

	// Fair round-robin across crowd scanners: pick the node that waited longest.
	sort.Slice(eligible, func(i, j int) bool {
		return eligible[i].LastScanAt.Before(eligible[j].LastScanAt)
	})
	return eligible
}

func (h *Hub) HasActiveUserNode(userID int64) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, n := range h.nodesByUser[userID] {
		if n.Snapshot().SessionActive {
			return true
		}
	}
	return false
}

func (h *Hub) UserNodeSnapshots(userID int64) []domain.NodeSnapshot {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out []domain.NodeSnapshot
	for _, n := range h.nodesByUser[userID] {
		out = append(out, n.Snapshot())
	}
	return out
}

func (h *Hub) SendToNode(nodeID string, msg domain.WSMessage) bool {
	data, err := json.Marshal(msg)
	if err != nil {
		return false
	}
	h.mu.RLock()
	node := h.nodesByID[nodeID]
	h.mu.RUnlock()
	if node == nil {
		return false
	}
	return node.enqueue(data)
}

func (h *Hub) SendToUser(userID int64, msg domain.WSMessage) bool {
	data, err := json.Marshal(msg)
	if err != nil {
		return false
	}
	h.mu.RLock()
	var target *Node
	for _, n := range h.nodesByUser[userID] {
		if n.Snapshot().SessionActive {
			target = n
			break
		}
	}
	h.mu.RUnlock()
	if target == nil {
		return false
	}
	return target.enqueue(data)
}

func (h *Hub) MarkNodeScanDispatched(nodeID string, at time.Time) {
	h.mu.RLock()
	node := h.nodesByID[nodeID]
	h.mu.RUnlock()
	if node == nil {
		return
	}
	node.mu.Lock()
	node.lastScanAt = at
	if node.rateLimitRemaining > 0 {
		node.rateLimitRemaining--
	}
	node.mu.Unlock()
}

func (h *Hub) Counts() (connected int, activeScanners int) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	connected = len(h.nodesByID)
	for _, n := range h.nodesByID {
		s := n.Snapshot()
		if s.ContributeScanning && s.SessionActive {
			activeScanners++
		}
	}
	return connected, activeScanners
}

// --- SSE Hub for HTMX Live Dashboard Updates ---

func (h *Hub) SubscribeSSE(userID int64) *SSEClient {
	c := &SSEClient{
		UserID: userID,
		Ch:     make(chan string, 32),
	}
	h.sseMu.Lock()
	h.sseClients[c] = struct{}{}
	h.sseMu.Unlock()
	return c
}

func (h *Hub) UnsubscribeSSE(c *SSEClient) {
	h.sseMu.Lock()
	delete(h.sseClients, c)
	h.sseMu.Unlock()
	close(c.Ch)
}

func (h *Hub) BroadcastSSE(event string, data any) {
	raw, err := json.Marshal(data)
	if err != nil {
		return
	}
	frame := fmt.Sprintf("event: %s\ndata: %s\n\n", event, string(raw))

	h.sseMu.RLock()
	defer h.sseMu.RUnlock()
	for client := range h.sseClients {
		select {
		case client.Ch <- frame:
		default:
		}
	}
}

func newNodeID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "node_" + hex.EncodeToString(b)
}
