/*
FILE: swap/trading_batch_results_test.go

DESCRIPTION:
Tests of CreateBatchOrdersWithResults / ModifyBatchOrdersWithResults /
CancelBatchOrdersWithResults against a local HTTP server: an invalid request
is reported as not sent and the others go out, every HTTP request carries the
input indexes in body order and the data array exactly as answered (reordered,
short, with a stray row), request-level errors are kept per request, valid
bodies are chunked by MaxBatchSize, the local ID indexes follow succeeded rows.
*/

package swap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	okx "github.com/tonymontanov/go-okx/v2"
	"github.com/tonymontanov/go-okx/v2/swap/types"
	commontypes "github.com/tonymontanov/go-okx/v2/types"
)

// batchResultsServer answers every POST with answer(bodies) and records the
// bodies of each request.
type batchResultsServer struct {
	mu     sync.Mutex
	bodies [][]map[string]any
}

func (s *batchResultsServer) sent() [][]map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bodies
}

func newBatchResultsClient(t *testing.T, answer func(w http.ResponseWriter, bodies []map[string]any)) (*TradingClient, *batchResultsServer) {
	t.Helper()
	var rec *batchResultsServer = &batchResultsServer{}
	var srv *httptest.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var bodies []map[string]any
		if err := json.NewDecoder(r.Body).Decode(&bodies); err != nil {
			t.Errorf("decode body: %v", err)
		}
		rec.mu.Lock()
		rec.bodies = append(rec.bodies, bodies)
		rec.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		answer(w, bodies)
	}))
	t.Cleanup(srv.Close)
	var cfg okx.Config = okx.DefaultConfig()
	cfg.REST.BaseURL = srv.URL
	cfg.APIKey, cfg.SecretKey, cfg.Passphrase = "k", "s", "p"
	cfg.REST.RequestTimeout = 3 * time.Second
	var client *okx.Client
	var err error
	client, err = okx.NewClient(cfg)
	if err != nil {
		t.Fatalf("okx.NewClient: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return swapOf(client).Trading(), rec
}

func batchCreate(clOrdID string, price string) types.CreateOrderRequest {
	return types.CreateOrderRequest{
		InstID: "BTC-USDT-SWAP", Side: types.SideTypeBuy, OrderType: types.OrderTypeLimit,
		Size: mustDec("1"), Price: mustDec(price), ClientOrderID: clOrdID,
	}
}

func TestCreateBatchOrdersWithResults_ReportsRowsAsAnswered(t *testing.T) {
	var trader *TradingClient
	var rec *batchResultsServer
	trader, rec = newBatchResultsClient(t, func(w http.ResponseWriter, bodies []map[string]any) {
		// Reversed order, plus a row nobody asked for.
		fmt.Fprint(w, `{"code":"2","data":[`+
			`{"ordId":"","clOrdId":"c3","sCode":"51008","sMsg":"insufficient"},`+
			`{"ordId":"101","clOrdId":"c1","sCode":"0","sMsg":""},`+
			`{"ordId":"999","clOrdId":"zz","sCode":"0","sMsg":""}]}`)
	})
	var reqs []types.CreateOrderRequest = []types.CreateOrderRequest{
		batchCreate("c1", "100"),
		batchCreate("c2", "0"), // LIMIT without price: not sent
		batchCreate("c3", "99"),
	}
	var res commontypes.BatchResult = trader.CreateBatchOrdersWithResults(context.Background(), reqs)
	if len(res.NotSent) != 1 || res.NotSent[0].Index != 1 || res.NotSent[0].Err == nil {
		t.Fatalf("NotSent = %+v", res.NotSent)
	}
	if len(res.Requests) != 1 {
		t.Fatalf("requests = %d", len(res.Requests))
	}
	var r commontypes.BatchRequestResult = res.Requests[0]
	if r.Err != nil || fmt.Sprint(r.Indexes) != "[0 2]" || len(r.Rows) != 3 {
		t.Fatalf("request = %+v", r)
	}
	if r.Rows[0].ClientOrderID != "c3" || r.Rows[0].Succeeded() || r.Rows[0].SCode != "51008" {
		t.Fatalf("row 0 = %+v", r.Rows[0])
	}
	if r.Rows[1].OrderID != "101" || !r.Rows[1].Succeeded() || r.Rows[2].ClientOrderID != "zz" {
		t.Fatalf("rows = %+v", r.Rows)
	}
	var sent [][]map[string]any = rec.sent()
	if len(sent) != 1 || len(sent[0]) != 2 || sent[0][0]["clOrdId"] != "c1" || sent[0][1]["clOrdId"] != "c3" {
		t.Fatalf("bodies = %v", sent)
	}
	if ord, ok := trader.OrderIDByClientID("c1"); !ok || ord != "101" {
		t.Fatalf("mapping c1 = %q, %v", ord, ok)
	}
	if _, ok := trader.OrderIDByClientID("c3"); ok {
		t.Fatal("rejected row mapped")
	}
}

func TestCreateBatchOrdersWithResults_ShortAnswerKeepsRows(t *testing.T) {
	var trader *TradingClient
	trader, _ = newBatchResultsClient(t, func(w http.ResponseWriter, bodies []map[string]any) {
		fmt.Fprint(w, `{"code":"0","data":[{"ordId":"102","clOrdId":"c2","sCode":"0"}]}`)
	})
	var res commontypes.BatchResult = trader.CreateBatchOrdersWithResults(context.Background(),
		[]types.CreateOrderRequest{batchCreate("c1", "100"), batchCreate("c2", "99")})
	if len(res.Requests) != 1 || res.Requests[0].Err != nil || len(res.Requests[0].Rows) != 1 ||
		fmt.Sprint(res.Requests[0].Indexes) != "[0 1]" || res.Requests[0].Rows[0].ClientOrderID != "c2" {
		t.Fatalf("result = %+v", res)
	}
}

func TestBatchWithResults_RequestErrorsPerRequest(t *testing.T) {
	var calls int
	var mu sync.Mutex
	var trader *TradingClient
	var rec *batchResultsServer
	trader, rec = newBatchResultsClient(t, func(w http.ResponseWriter, bodies []map[string]any) {
		mu.Lock()
		calls++
		var n int = calls
		mu.Unlock()
		switch n {
		case 1:
			fmt.Fprint(w, `{"code":"50013","msg":"Systems are busy","data":[]}`)
		default:
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprint(w, `<html>bad gateway</html>`)
		}
	})
	var reqs []types.CancelOrderRequest
	var i int
	for i = 0; i < MaxBatchSize+3; i++ {
		reqs = append(reqs, types.CancelOrderRequest{InstID: "BTC-USDT-SWAP", ClientOrderID: fmt.Sprintf("c%d", i)})
	}
	reqs = append(reqs, types.CancelOrderRequest{InstID: "BTC-USDT-SWAP"}) // no id: not sent
	var res commontypes.BatchResult = trader.CancelBatchOrdersWithResults(context.Background(), reqs)
	if len(res.NotSent) != 1 || res.NotSent[0].Index != MaxBatchSize+3 {
		t.Fatalf("NotSent = %+v", res.NotSent)
	}
	if len(res.Requests) != 2 || len(res.Requests[0].Indexes) != MaxBatchSize || len(res.Requests[1].Indexes) != 3 {
		t.Fatalf("requests = %+v", res.Requests)
	}
	var e *okx.Error
	if !errors.As(res.Requests[0].Err, &e) || e.OKXCode != "50013" || res.Requests[0].Rows != nil {
		t.Fatalf("request 0 err = %v", res.Requests[0].Err)
	}
	if !errors.As(res.Requests[1].Err, &e) || e.HTTPStatus != http.StatusBadGateway {
		t.Fatalf("request 1 err = %v", res.Requests[1].Err)
	}
	if len(rec.sent()) != 2 {
		t.Fatalf("http requests = %d", len(rec.sent()))
	}
}

func TestModifyAndCancelBatchWithResults(t *testing.T) {
	var trader *TradingClient
	var rec *batchResultsServer
	trader, rec = newBatchResultsClient(t, func(w http.ResponseWriter, bodies []map[string]any) {
		fmt.Fprint(w, `{"code":"1","data":[{"ordId":"101","clOrdId":"","sCode":"51400","sMsg":"gone"}]}`)
	})
	trader.rememberMapping("c1", "101", 1)
	var res commontypes.BatchResult = trader.ModifyBatchOrdersWithResults(context.Background(), []types.ModifyOrderRequest{
		{InstID: "BTC-USDT-SWAP", OrderID: "101", NewPrice: mustDec("100")},
		{InstID: "BTC-USDT-SWAP", OrderID: "102"}, // neither size nor price: not sent
	})
	if len(res.NotSent) != 1 || res.NotSent[0].Index != 1 || len(res.Requests) != 1 || len(res.Requests[0].Rows) != 1 {
		t.Fatalf("modify = %+v", res)
	}
	res = trader.CancelBatchOrdersWithResults(context.Background(), []types.CancelOrderRequest{{InstID: "BTC-USDT-SWAP", OrderID: "101"}})
	if len(res.Requests) != 1 || res.Requests[0].Err != nil || res.Requests[0].Rows[0].SCode != "51400" {
		t.Fatalf("cancel = %+v", res)
	}
	if _, ok := trader.OrderIDByClientID("c1"); !ok {
		t.Fatal("a rejected cancel row removed the mapping")
	}
	if len(rec.sent()) != 2 {
		t.Fatalf("http requests = %d", len(rec.sent()))
	}
}
