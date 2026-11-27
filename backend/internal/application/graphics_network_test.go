package application

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"puppeteer/backend/internal/modules/session"
)

func TestGraphicsWriteSurvivesTemporaryBackpressure(t *testing.T) {
	payload := strings.Repeat("x", 2<<20)
	ready := make(chan struct{})
	done := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			done <- err
			return
		}
		defer ws.Close()
		if tcp, ok := ws.UnderlyingConn().(*net.TCPConn); ok {
			_ = tcp.SetWriteBuffer(1024)
		}
		live := &liveSession{ws: ws, clientWriteTimeout: 30 * time.Second}
		close(ready)
		done <- live.send('7', payload)
	}))
	defer server.Close()
	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	<-ready
	// Exceed the old three-second deadline while the small send buffer fills.
	time.Sleep(3500 * time.Millisecond)
	_ = client.SetReadDeadline(time.Now().Add(15 * time.Second))
	_, data, err := client.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, []byte("7"+payload)) {
		t.Fatal("graphics payload corrupted")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestGraphicsNetworkReason(t *testing.T) {
	for _, op := range []string{"read", "write"} {
		if got := graphicsClientFailure(op, fmt.Errorf("wrapped: %w", context.DeadlineExceeded)); got != "client_"+op+"_timeout" {
			t.Fatal(got)
		}
	}
	if got := graphicsClientFailure("read", &websocket.CloseError{Code: websocket.CloseNormalClosure}); got != "client_disconnected" {
		t.Fatal(got)
	}
}

func TestRDPReconnectRequiresOwnerAndRecoverableOutcome(t *testing.T) {
	now := time.Now()
	closed := session.Session{Protocol: "rdp", ActorID: "owner", ClosedAt: &now, ConnectedAt: &now}
	for _, reason := range []string{"idle_timeout", "authorization_lost", "authorization_or_lease_lost",
		"lease_expired", "terminated", "graphics_remote_error", "credential_unavailable", "remote_session_closed",
		"recording_failed", "client_disconnected", "graphics_route_failed", "unknown"} {
		closed.Reason = reason
		if got := rdpReconnect(closed, "owner"); got != "stop" {
			t.Errorf("reason %s produced %s", reason, got)
		}
	}
	closed.Reason = "graphics_transport_lost"
	if got := rdpReconnect(closed, "other"); got != "stop" {
		t.Fatalf("foreign session = %s", got)
	}
	closed.Terminate = true
	if got := rdpReconnect(closed, "owner"); got != "stop" {
		t.Fatalf("transport interrupted during administrative termination = %s", got)
	}
	closed.Terminate = false
	closed.ConnectedAt = nil
	for _, reason := range []string{"guacd_unavailable", "graphics_target_unavailable"} {
		closed.Reason = reason
		if got := rdpReconnect(closed, "owner"); got != "retry" {
			t.Fatalf("temporary failure %s before handshake = %s", reason, got)
		}
	}
	closed.Reason = "client_transport_lost"
	if got := rdpReconnect(closed, "owner"); got != "stop" {
		t.Fatalf("unconfirmed browser connection = %s", got)
	}
}
