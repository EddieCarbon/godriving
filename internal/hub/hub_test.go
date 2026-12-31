package hub

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/jakubtomiczek/godriving/internal/domain"
)

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

type pipeListener struct {
	ch     chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{ch: make(chan net.Conn, 8), closed: make(chan struct{})}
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

func dialTestNode(t *testing.T, h *Hub, userID int64) (*Node, *websocket.Conn, func()) {
	t.Helper()
	nodeCh := make(chan *Node, 1)

	ln := newPipeListener()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		node := h.RegisterNode(userID, 1, conn)
		nodeCh <- node
		go h.WritePump(r.Context(), node)
		for {
			if _, _, err := conn.Read(r.Context()); err != nil {
				return
			}
		}
	}))
	srv.Listener = ln
	srv.Start()

	httpClient := &http.Client{
		Transport: &http.Transport{DialContext: ln.DialContext},
	}
	clientConn, _, err := websocket.Dial(t.Context(), "ws://pipe.local", &websocket.DialOptions{
		HTTPClient: httpClient,
	})
	if err != nil {
		srv.Close()
		t.Fatalf("websocket.Dial: %v", err)
	}

	node := <-nodeCh
	cleanup := func() {
		_ = clientConn.CloseNow()
		h.UnregisterNode(node)
		srv.CloseClientConnections()
		srv.Close()
	}
	return node, clientConn, cleanup
}

func TestHubWebSocketLifecycleAndMessageDelivery(t *testing.T) {
	h := New(slog.New(slog.DiscardHandler))
	sse := h.SubscribeSSE(10)
	defer h.UnsubscribeSSE(sse)

	node, clientConn, cleanup := dialTestNode(t, h, 10)
	defer cleanup()

	// SSE client should receive node_status online event.
	select {
	case frame := <-sse.Ch:
		if !strings.Contains(frame, "event: node_status") || !strings.Contains(frame, `"online":true`) {
			t.Fatalf("unexpected SSE frame: %q", frame)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for SSE node_status")
	}

	node.UpdateHello(domain.HelloPayload{
		Version:            "0.1.0",
		Category:           "B",
		ContributeScanning: true,
		SessionActive:      true,
		AutoConfirmEnabled: true,
		RateLimitRemaining: 7,
		RateLimitResetUnix: time.Now().Add(time.Hour).Unix(),
	})

	connected, scanners := h.Counts()
	if connected != 1 || scanners != 1 {
		t.Fatalf("Counts = (%d, %d), want (1, 1)", connected, scanners)
	}
	if !h.HasActiveUserNode(10) || h.HasActiveUserNode(999) {
		t.Fatalf("HasActiveUserNode mismatch")
	}
	if snaps := h.UserNodeSnapshots(10); len(snaps) != 1 || snaps[0].Category != "B" {
		t.Fatalf("unexpected UserNodeSnapshots: %+v", snaps)
	}

	// SendToNode and SendToUser should deliver JSON frames over WebSocket.
	if !h.SendToNode(node.ID, domain.WSMessage{Type: "welcome", Payload: "hi"}) {
		t.Fatalf("expected SendToNode to succeed")
	}
	_, raw, err := clientConn.Read(t.Context())
	if err != nil {
		t.Fatalf("client Read 1: %v", err)
	}
	var got domain.WSMessage
	if err := json.Unmarshal(raw, &got); err != nil || got.Type != "welcome" {
		t.Fatalf("unexpected ws message 1: %s (%v)", raw, err)
	}

	if !h.SendToUser(10, domain.WSMessage{Type: "book_slot", Payload: "slot-1"}) {
		t.Fatalf("expected SendToUser to succeed")
	}
	_, raw, err = clientConn.Read(t.Context())
	if err != nil {
		t.Fatalf("client Read 2: %v", err)
	}
	if !strings.Contains(string(raw), "book_slot") {
		t.Fatalf("unexpected ws message 2: %s", raw)
	}

	// Unknown node / user returns false cleanly.
	if h.SendToNode("missing", domain.WSMessage{Type: "x"}) {
		t.Fatalf("expected SendToNode(missing) = false")
	}
	if h.SendToUser(999, domain.WSMessage{Type: "x"}) {
		t.Fatalf("expected SendToUser(999) = false")
	}
}

func TestHubEligibleScannerNodesRoundRobinAndRateLimits(t *testing.T) {
	h := New(slog.New(slog.DiscardHandler))
	n1, _, c1 := dialTestNode(t, h, 1)
	defer c1()
	n2, _, c2 := dialTestNode(t, h, 2)
	defer c2()
	n3, _, c3 := dialTestNode(t, h, 3)
	defer c3()

	now := time.Now()
	n1.UpdateHello(domain.HelloPayload{Category: "B", ContributeScanning: true, SessionActive: true, RateLimitRemaining: 5})
	n2.UpdateHello(domain.HelloPayload{Category: "B", ContributeScanning: true, SessionActive: true, RateLimitRemaining: 5})
	n3.UpdateHello(domain.HelloPayload{Category: "A", ContributeScanning: true, SessionActive: true, RateLimitRemaining: 5})

	// Mark n1 as scanned more recently than n2 -> n2 must be selected first (LRU).
	h.MarkNodeScanDispatched(n1.ID, now.Add(-10*time.Minute))
	h.MarkNodeScanDispatched(n2.ID, now.Add(-20*time.Minute))

	eligible := h.EligibleScannerNodes("B", now, 6*time.Minute)
	if len(eligible) != 2 || eligible[0].NodeID != n2.ID || eligible[1].NodeID != n1.ID {
		t.Fatalf("expected LRU order [n2, n1], got %+v", eligible)
	}

	// Dispatching n2 right now puts it within minInterval (6m) -> excluded next tick.
	h.MarkNodeScanDispatched(n2.ID, now)
	eligible = h.EligibleScannerNodes("B", now.Add(time.Minute), 6*time.Minute)
	if len(eligible) != 1 || eligible[0].NodeID != n1.ID {
		t.Fatalf("expected only n1 eligible while n2 is cooling down, got %+v", eligible)
	}

	// 429 rate-limit response marks node unavailable until reset.
	n1.UpdateRateLimit(429, 0, now.Add(30*time.Minute).Unix())
	eligible = h.EligibleScannerNodes("B", now.Add(time.Minute), 6*time.Minute)
	if len(eligible) != 0 {
		t.Fatalf("expected 0 eligible after 429 on n1, got %d", len(eligible))
	}

	// 401/403/500 marks session inactive.
	n3.UpdateRateLimit(401, 5, 0)
	if n3.Snapshot().SessionActive {
		t.Fatalf("expected n3 session to become inactive after 401")
	}

	// 200 updates remaining & reset cleanly.
	n2.UpdateRateLimit(200, 3, now.Add(time.Hour).Unix())
	if n2.Snapshot().RateLimitRemaining != 3 {
		t.Fatalf("expected remaining=3, got %d", n2.Snapshot().RateLimitRemaining)
	}
}
