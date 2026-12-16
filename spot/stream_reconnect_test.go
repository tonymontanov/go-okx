/*
FILE: spot/stream_reconnect_test.go

DESCRIPTION:
Tests of StreamClient.ReconnectPrivate / ReconnectPublic. A mock WS server
counts connections, logins and subscribe requests; a forced reconnect of the
private connection must re-dial, log in again and resend the private
subscription, while the public connection stays untouched.

Tests use a local httptest.Server; no network calls are made.
*/

package spot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	okx "github.com/tonymontanov/go-okx/v2"
	"github.com/tonymontanov/go-okx/v2/spot/types"
)

// reconnectMockCounters — what the mock WS server saw.
type reconnectMockCounters struct {
	closed      atomic.Int64
	connections atomic.Int64
	logins      atomic.Int64
	subscribes  atomic.Int64
}

// startReconnectMockWS answers login and subscribe requests and counts them.
func startReconnectMockWS(t *testing.T) (string, *reconnectMockCounters) {
	t.Helper()
	var upgrader websocket.Upgrader = websocket.Upgrader{
		CheckOrigin: func(*http.Request) bool { return true },
	}
	var counters *reconnectMockCounters = &reconnectMockCounters{}
	var srv *httptest.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var c *websocket.Conn
		var err error
		c, err = upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		defer counters.closed.Add(1)
		counters.connections.Add(1)
		for {
			var message []byte
			_, message, err = c.ReadMessage()
			if err != nil {
				return
			}
			var s string = string(message)
			switch {
			case s == "ping":
				_ = c.WriteMessage(websocket.TextMessage, []byte("pong"))
			case strings.Contains(s, `"op":"login"`):
				counters.logins.Add(1)
				_ = c.WriteMessage(websocket.TextMessage, []byte(`{"event":"login","code":"0","msg":""}`))
			case strings.Contains(s, `"op":"subscribe"`):
				counters.subscribes.Add(1)
				_ = c.WriteMessage(websocket.TextMessage, []byte(`{"event":"subscribe","arg":{"channel":"account"}}`))
			}
		}
	}))
	t.Cleanup(srv.Close)
	return strings.Replace(srv.URL, "http://", "ws://", 1), counters
}

func newReconnectTestClient(t *testing.T, url string) *Client {
	t.Helper()
	var cfg okx.Config = okx.DefaultConfig()
	cfg.APIKey, cfg.SecretKey, cfg.Passphrase = "k", "s", "p"
	cfg.WS.PublicURL = url
	cfg.WS.PrivateURL = url
	cfg.WS.HandshakeTimeout = 2 * time.Second
	cfg.WS.ReadTimeout = 2 * time.Second
	cfg.WS.WriteTimeout = 1 * time.Second
	cfg.WS.PingInterval = 200 * time.Millisecond
	cfg.WS.ReconnectInitialBackoff = 20 * time.Millisecond
	cfg.WS.ReconnectMaxBackoff = 100 * time.Millisecond
	var oc *okx.Client
	var err error
	oc, err = okx.NewClient(cfg)
	if err != nil {
		t.Fatalf("okx.NewClient: %v", err)
	}
	t.Cleanup(func() { _ = oc.Close() })
	return oc.Spot().(*Client)
}

// waitCounter polls until the counter reaches want or the deadline passes.
func waitCounter(t *testing.T, what string, c *atomic.Int64, want int64) {
	t.Helper()
	var deadline time.Time = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if c.Load() >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s: got %d, want ≥ %d", what, c.Load(), want)
}

func TestStream_ReconnectPrivate_RedialsLogsInAndResubscribes(t *testing.T) {
	var url string
	var counters *reconnectMockCounters
	url, counters = startReconnectMockWS(t)
	var sc *Client = newReconnectTestClient(t, url)

	var ctx context.Context
	var cancel context.CancelFunc
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()

	var err error = sc.Stream().WatchAccount(ctx, func(types.Balance) {}, nil)
	if err != nil {
		t.Fatalf("WatchAccount: %v", err)
	}
	waitCounter(t, "subscribes before reconnect", &counters.subscribes, 1)
	if counters.connections.Load() != 1 || counters.logins.Load() != 1 {
		t.Fatalf("before reconnect: connections %d, logins %d; want 1 and 1",
			counters.connections.Load(), counters.logins.Load())
	}

	err = sc.Stream().ReconnectPrivate("test: private stream silent")
	if err != nil {
		t.Fatalf("ReconnectPrivate: %v", err)
	}
	waitCounter(t, "connections after reconnect", &counters.connections, 2)
	waitCounter(t, "logins after reconnect", &counters.logins, 2)
	waitCounter(t, "subscribes after reconnect", &counters.subscribes, 2)
}

func TestStream_ReconnectPrivate_WithoutConnectionIsNoop(t *testing.T) {
	var url string
	var counters *reconnectMockCounters
	url, counters = startReconnectMockWS(t)
	var sc *Client = newReconnectTestClient(t, url)

	if err := sc.Stream().ReconnectPrivate("test"); err != nil {
		t.Fatalf("ReconnectPrivate without a connection: got %v, want nil", err)
	}
	if err := sc.Stream().ReconnectPublic("test"); err != nil {
		t.Fatalf("ReconnectPublic without a connection: got %v, want nil", err)
	}
	time.Sleep(50 * time.Millisecond)
	if n := counters.connections.Load(); n != 0 {
		t.Fatalf("no dial expected, got %d connections", n)
	}
}

// Verify that both sockets are closed on the local server side.
func TestCloseStopsPublicAndPrivate(t *testing.T) {
	var url string
	var counters *reconnectMockCounters
	url, counters = startReconnectMockWS(t)
	var client *Client = newReconnectTestClient(t, url)
	client.publicConn().Start(context.Background())
	client.privateConn().Start(context.Background())
	waitCounter(t, "dial", &counters.connections, 2)
	waitCounter(t, "login", &counters.logins, 1)
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	waitCounter(t, "closed", &counters.closed, 2)
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
}
