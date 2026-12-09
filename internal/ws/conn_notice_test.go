/*
FILE: internal/ws/conn_notice_test.go

DESCRIPTION:
A service notice (`{"event":"notice","code":"64008",...}`, OKX docs
"Notification") is logged at warn with its code and text, and does not touch
the connection: no reconnect, the subscription keeps receiving pushes.
*/

package ws

import (
	"context"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tonymontanov/go-okx/v2/internal/okxlog"
)

// captureLogger keeps warn lines with their fields.
type captureLogger struct {
	mu    sync.Mutex
	warns []capturedLine
}

type capturedLine struct {
	msg    string
	fields map[string]string
}

func (l *captureLogger) Debug(string, ...okxlog.Field) {}
func (l *captureLogger) Info(string, ...okxlog.Field)  {}
func (l *captureLogger) Error(string, ...okxlog.Field) {}
func (l *captureLogger) Warn(msg string, fields ...okxlog.Field) {
	var m map[string]string = make(map[string]string, len(fields))
	var i int
	for i = 0; i < len(fields); i++ {
		m[fields[i].Key] = fields[i].Str
	}
	l.mu.Lock()
	l.warns = append(l.warns, capturedLine{msg: msg, fields: m})
	l.mu.Unlock()
}

func (l *captureLogger) find(msg string) (capturedLine, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var i int
	for i = 0; i < len(l.warns); i++ {
		if l.warns[i].msg == msg {
			return l.warns[i], true
		}
	}
	return capturedLine{}, false
}

func TestConn_NoticeIsLoggedAndConnectionKept(t *testing.T) {
	const notice string = `{"event":"notice","code":"64008","msg":"The connection will soon be closed for a service upgrade. Please reconnect.","connId":"a4d3ae55"}`
	var got atomic.Int64
	var url string
	var srv *httptest.Server
	url, srv = startWsServer(t, serverScript{
		onSubscribe: func(arg subscribeArg) []string {
			var push string = `{"arg":{"channel":"` + arg.Channel + `","instId":"` + arg.InstID + `"},"data":[{"foo":"bar"}]}`
			return []string{notice, push}
		},
	})
	defer srv.Close()

	var log *captureLogger = &captureLogger{}
	var f *testFactory = newTestFactory()
	var c *Conn = NewConn(defaultCfg(url, false), nil, log, f)
	var ctx context.Context
	var cancel context.CancelFunc
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	c.Start(ctx)
	defer func() { _ = c.Close() }()

	var err error = c.Subscribe(&Subscription{
		Channel: "tickers",
		InstID:  "BTC-USDT",
		Handler: func(_ string, _ []byte) { got.Add(1) },
	})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if !waitFor(2*time.Second, func() bool { return got.Load() >= 1 }) {
		t.Fatal("the push after the notice did not arrive")
	}

	var line capturedLine
	var ok bool
	line, ok = log.find("ws: server notice")
	if !ok {
		t.Fatal(`no warn "ws: server notice" logged`)
	}
	if line.fields["code"] != "64008" {
		t.Fatalf("code: got %q, want 64008", line.fields["code"])
	}
	if line.fields["msg"] == "" || line.fields["url"] != url {
		t.Fatalf("msg / url not logged: %v", line.fields)
	}
	if n := f.Get("okx_ws_reconnects_total"); n != 0 {
		t.Fatalf("a notice must not reconnect, reconnects: %d", n)
	}
	if n := f.Get("okx_ws_messages_dropped_total"); n != 0 {
		t.Fatalf("a notice is not a dropped message, dropped: %d", n)
	}
}
