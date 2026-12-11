package wsutil

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestSetSafePingHandlerRepliesWithMatchingPong(t *testing.T) {
	serverErr := make(chan error, 1)
	var writeMu sync.Mutex

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			serverErr <- err
			return
		}
		defer func() { _ = conn.Close() }()

		SetSafePingHandler(conn, &writeMu)

		// Read until client closes so the ping handler runs on incoming control frames.
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				break
			}
		}
		serverErr <- nil
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	client, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	defer func() { _ = client.Close() }()

	pongCh := make(chan string, 1)
	client.SetPongHandler(func(appData string) error {
		pongCh <- appData
		return nil
	})

	doneRead := make(chan struct{})
	go func() {
		defer close(doneRead)
		for {
			if _, _, err := client.ReadMessage(); err != nil {
				return
			}
		}
	}()

	if err := client.WriteControl(websocket.PingMessage, []byte("keepalive-42"), time.Now().Add(2*time.Second)); err != nil {
		t.Fatalf("write ping: %v", err)
	}

	select {
	case got := <-pongCh:
		if got != "keepalive-42" {
			t.Fatalf("pong payload = %q, want %q", got, "keepalive-42")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for pong reply")
	}

	_ = client.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	_ = client.Close()
	<-doneRead

	if err := <-serverErr; err != nil {
		t.Fatalf("server handler error: %v", err)
	}
}

func TestStartPingStopsOnContextCancel(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	client, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	defer func() { _ = client.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	var writeMu sync.Mutex
	StartPing(ctx, client, &writeMu, "test-ping")
	cancel()

	// Canceling context must leave the connection usable.
	if err := client.WriteMessage(websocket.TextMessage, []byte("still-open")); err != nil {
		t.Fatalf("expected connection to stay open after context cancel: %v", err)
	}
}
