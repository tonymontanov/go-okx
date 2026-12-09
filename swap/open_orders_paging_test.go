/*
FILE: swap/open_orders_paging_test.go

DESCRIPTION:
Tests of the paginated GetOpenOrders listing and of the rounds of
CancelAllOrders. A fake venue keeps a book of pending orders (newest first,
ordIds decreasing) and serves:
  - GET  /api/v5/trade/orders-pending      — `limit` (max 100) and `after`
    ("records earlier than the requested ordId") as the OKX docs describe;
  - POST /api/v5/trade/cancel-batch-orders — removes the rows it accepts.

Coverage:
  - more than one page is listed completely, the cursor is the last ordId;
  - a book of exactly N·100 orders ends on an empty page;
  - a cursor that does not advance and a listing beyond the page bound are
    errors, never a truncated list;
  - ctx done between pages stops the listing;
  - CancelAllOrders cancels beyond the first page, repeats rounds until the
    snapshot is empty, and reports orders that are still listed after the
    last round with a first element that is not a row error.

Tests use a local httptest.Server; no network calls are made.
*/

package swap

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	okx "github.com/tonymontanov/go-okx/v2"
	"github.com/tonymontanov/go-okx/v2/swap/types"
)

const pagingTestInstID string = "BTC-USDT-SWAP"

// fakePendingVenue — in-memory book of pending orders behind the two endpoints.
type fakePendingVenue struct {
	mu sync.Mutex

	// ids — pending order ids, newest first (strictly decreasing).
	ids []int64
	// nextID — id of the next order added by addOrders (greater than any id).
	nextID int64

	// ignoreAfter — serve every page as if `after` were absent (a cursor that
	// does not advance).
	ignoreAfter bool
	// refuse — ordId → sCode the cancel answers for that row; the order stays
	// in the book unless removeRefused is set.
	refuse        map[string]string
	removeRefused bool
	// onCancel — called (under mu) after each cancel-batch request.
	onCancel func(v *fakePendingVenue)
	// onPage — called (outside mu) after each served page.
	onPage func(page int)

	pageRequests   int
	afters         []string
	limits         []string
	cancelRequests int
}

// addOrdersLocked prepends n newer orders to the book.
func (v *fakePendingVenue) addOrdersLocked(n int) {
	var fresh []int64 = make([]int64, 0, n)
	var i int
	for i = 0; i < n; i++ {
		v.nextID++
		fresh = append(fresh, v.nextID)
	}
	// Newest first.
	var j int
	for i, j = 0, len(fresh)-1; i < j; i, j = i+1, j-1 {
		fresh[i], fresh[j] = fresh[j], fresh[i]
	}
	v.ids = append(fresh, v.ids...)
}

func newFakePendingVenue(n int) *fakePendingVenue {
	var v *fakePendingVenue = &fakePendingVenue{nextID: 1_000_000}
	v.addOrdersLocked(n)
	return v
}

func (v *fakePendingVenue) handle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/api/v5/trade/orders-pending":
		v.servePage(w, r)
	case "/api/v5/trade/cancel-batch-orders":
		v.serveCancel(w, r)
	default:
		http.Error(w, `{"code":"404","msg":"no fixture","data":[]}`, http.StatusNotFound)
	}
}

func (v *fakePendingVenue) servePage(w http.ResponseWriter, r *http.Request) {
	var q = r.URL.Query()
	v.mu.Lock()
	v.pageRequests++
	var page int = v.pageRequests
	v.afters = append(v.afters, q.Get("after"))
	v.limits = append(v.limits, q.Get("limit"))

	var limit int = 100
	if s := q.Get("limit"); s != "" {
		var n, err = strconv.Atoi(s)
		if err == nil && n > 0 && n < 100 {
			limit = n
		}
	}
	var after int64
	if s := q.Get("after"); s != "" && !v.ignoreAfter {
		after, _ = strconv.ParseInt(s, 10, 64)
	}

	var rows []string
	var i int
	for i = 0; i < len(v.ids) && len(rows) < limit; i++ {
		if after != 0 && v.ids[i] >= after {
			continue
		}
		var id string = strconv.FormatInt(v.ids[i], 10)
		rows = append(rows, `{"instId":"`+pagingTestInstID+`","ordId":"`+id+`","clOrdId":"c`+id+
			`","side":"buy","ordType":"limit","px":"100","sz":"1","accFillSz":"0","state":"live",`+
			`"cTime":"1700000000000","uTime":"1700000000000"}`)
	}
	v.mu.Unlock()

	_, _ = w.Write([]byte(`{"code":"0","msg":"","data":[` + strings.Join(rows, ",") + `]}`))
	if v.onPage != nil {
		v.onPage(page)
	}
}

func (v *fakePendingVenue) serveCancel(w http.ResponseWriter, r *http.Request) {
	var bodies []map[string]string
	if err := json.NewDecoder(r.Body).Decode(&bodies); err != nil {
		http.Error(w, `{"code":"50000","msg":"bad body","data":[]}`, http.StatusBadRequest)
		return
	}

	v.mu.Lock()
	v.cancelRequests++
	var rows []string
	var failed int
	var i int
	for i = 0; i < len(bodies); i++ {
		var ordID string = bodies[i]["ordId"]
		var code string = "0"
		if c, ok := v.refuse[ordID]; ok {
			code = c
			failed++
		}
		if code == "0" || v.removeRefused {
			v.removeLocked(ordID)
		}
		rows = append(rows, `{"ordId":"`+ordID+`","clOrdId":"","sCode":"`+code+`","sMsg":"fake `+code+`"}`)
	}
	if v.onCancel != nil {
		v.onCancel(v)
	}
	v.mu.Unlock()

	var top string = "0"
	if failed == len(bodies) && failed > 0 {
		top = "1"
	} else if failed > 0 {
		top = "2"
	}
	_, _ = w.Write([]byte(`{"code":"` + top + `","msg":"","data":[` + strings.Join(rows, ",") + `]}`))
}

func (v *fakePendingVenue) removeLocked(ordID string) {
	var id, err = strconv.ParseInt(ordID, 10, 64)
	if err != nil {
		return
	}
	var i int
	for i = 0; i < len(v.ids); i++ {
		if v.ids[i] == id {
			v.ids = append(v.ids[:i], v.ids[i+1:]...)
			return
		}
	}
}

func (v *fakePendingVenue) bookSize() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.ids)
}

// stats returns the request counters and copies of the page parameters.
func (v *fakePendingVenue) stats() (pages int, cancels int, afters []string, limits []string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.pageRequests, v.cancelRequests, append([]string(nil), v.afters...), append([]string(nil), v.limits...)
}

func startFakePendingVenue(t *testing.T, v *fakePendingVenue) *Client {
	t.Helper()
	var srv *httptest.Server = httptest.NewServer(http.HandlerFunc(v.handle))
	t.Cleanup(srv.Close)

	var cfg okx.Config = okx.DefaultConfig()
	cfg.REST.BaseURL = srv.URL
	cfg.APIKey = "k"
	cfg.SecretKey = "s"
	cfg.Passphrase = "p"
	cfg.REST.RequestTimeout = 3 * time.Second

	var client *okx.Client
	var err error
	client, err = okx.NewClient(cfg)
	if err != nil {
		t.Fatalf("okx.NewClient: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return swapOf(client)
}

func TestGetOpenOrders_WalksEveryPage(t *testing.T) {
	var v *fakePendingVenue = newFakePendingVenue(250)
	var c *Client = startFakePendingVenue(t, v)

	var orders []types.OrderInfo
	var err error
	orders, err = c.Account().GetOpenOrders(context.Background(), pagingTestInstID)
	if err != nil {
		t.Fatalf("GetOpenOrders: %v", err)
	}
	if len(orders) != 250 {
		t.Fatalf("orders: got %d, want 250", len(orders))
	}
	var seen map[string]bool = make(map[string]bool, len(orders))
	var i int
	for i = 0; i < len(orders); i++ {
		if seen[orders[i].OrderID] {
			t.Fatalf("order %s listed twice", orders[i].OrderID)
		}
		seen[orders[i].OrderID] = true
	}
	var pages int
	var afters, limits []string
	pages, _, afters, limits = v.stats()
	if pages != 3 {
		t.Fatalf("page requests: got %d, want 3", pages)
	}
	// The cursor of a page is the ordId of the last row of the previous one.
	var want []string = []string{"", orders[99].OrderID, orders[199].OrderID}
	for i = 0; i < len(want); i++ {
		if afters[i] != want[i] {
			t.Fatalf("after of page %d: got %q, want %q", i+1, afters[i], want[i])
		}
		if limits[i] != "100" {
			t.Fatalf("limit of page %d: got %q, want 100", i+1, limits[i])
		}
	}
}

func TestGetOpenOrders_FullLastPageEndsOnEmptyPage(t *testing.T) {
	var v *fakePendingVenue = newFakePendingVenue(200)
	var c *Client = startFakePendingVenue(t, v)

	var orders []types.OrderInfo
	var err error
	orders, err = c.Account().GetOpenOrders(context.Background(), pagingTestInstID)
	if err != nil {
		t.Fatalf("GetOpenOrders: %v", err)
	}
	if len(orders) != 200 {
		t.Fatalf("orders: got %d, want 200", len(orders))
	}
	if pages, _, _, _ := v.stats(); pages != 3 {
		t.Fatalf("page requests: got %d, want 3 (the third one empty)", pages)
	}
}

func TestGetOpenOrders_CursorDoesNotAdvance(t *testing.T) {
	var v *fakePendingVenue = newFakePendingVenue(150)
	v.ignoreAfter = true
	var c *Client = startFakePendingVenue(t, v)

	var orders []types.OrderInfo
	var err error
	orders, err = c.Account().GetOpenOrders(context.Background(), pagingTestInstID)
	if err == nil {
		t.Fatalf("expected an error, got %d orders", len(orders))
	}
	if orders != nil {
		t.Fatalf("no partial list expected, got %d orders", len(orders))
	}
	if !strings.Contains(err.Error(), "cursor does not advance") {
		t.Fatalf("unexpected error: %v", err)
	}
	if pages, _, _, _ := v.stats(); pages != 2 {
		t.Fatalf("page requests: got %d, want 2", pages)
	}
}

func TestGetOpenOrders_PageBound(t *testing.T) {
	var v *fakePendingVenue = newFakePendingVenue(openOrdersMaxPages*openOrdersPageLimit + 1)
	var c *Client = startFakePendingVenue(t, v)

	var orders []types.OrderInfo
	var err error
	orders, err = c.Account().GetOpenOrders(context.Background(), pagingTestInstID)
	if err == nil {
		t.Fatalf("expected an error, got %d orders", len(orders))
	}
	if orders != nil {
		t.Fatalf("no partial list expected, got %d orders", len(orders))
	}
	var e *okx.Error
	if !errors.As(err, &e) || e.Kind != okx.ErrorKindUnknown {
		t.Fatalf("want *okx.Error of kind Unknown, got %v", err)
	}
	if pages, _, _, _ := v.stats(); pages != openOrdersMaxPages {
		t.Fatalf("page requests: got %d, want %d", pages, openOrdersMaxPages)
	}
}

func TestGetOpenOrders_ContextDoneBetweenPages(t *testing.T) {
	var v *fakePendingVenue = newFakePendingVenue(250)
	var ctx context.Context
	var cancel context.CancelFunc
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	v.onPage = func(page int) {
		if page == 1 {
			cancel()
		}
	}
	var c *Client = startFakePendingVenue(t, v)

	var err error
	_, err = c.Account().GetOpenOrders(ctx, pagingTestInstID)
	if err == nil {
		t.Fatal("expected an error after ctx cancel")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled in the chain, got %v", err)
	}
	if pages, _, _, _ := v.stats(); pages != 1 {
		t.Fatalf("page requests: got %d, want 1", pages)
	}
}

func TestCancelAllOrders_CancelsBeyondFirstPage(t *testing.T) {
	var v *fakePendingVenue = newFakePendingVenue(250)
	var c *Client = startFakePendingVenue(t, v)

	var err error = c.Trading().CancelAllOrders(context.Background(), pagingTestInstID)
	if err != nil {
		t.Fatalf("CancelAllOrders: %v", err)
	}
	if n := v.bookSize(); n != 0 {
		t.Fatalf("book after cancel-all: %d orders left", n)
	}
	// 250 orders → 13 chunks of ≤ 20 in one round.
	if _, cancels, _, _ := v.stats(); cancels != 13 {
		t.Fatalf("cancel requests: got %d, want 13", cancels)
	}
}

func TestCancelAllOrders_RepeatsUntilSnapshotIsEmpty(t *testing.T) {
	var v *fakePendingVenue = newFakePendingVenue(30)
	// Three orders appear while the first round runs.
	var added bool
	v.onCancel = func(v *fakePendingVenue) {
		if !added {
			added = true
			v.addOrdersLocked(3)
		}
	}
	var c *Client = startFakePendingVenue(t, v)

	var err error = c.Trading().CancelAllOrders(context.Background(), pagingTestInstID)
	if err != nil {
		t.Fatalf("CancelAllOrders: %v", err)
	}
	if n := v.bookSize(); n != 0 {
		t.Fatalf("book after cancel-all: %d orders left", n)
	}
	// Round 1: 30 orders (2 chunks), round 2: 3 orders, then an empty snapshot.
	var pages, cancels int
	pages, cancels, _, _ = v.stats()
	if cancels != 3 {
		t.Fatalf("cancel requests: got %d, want 3", cancels)
	}
	if pages != 3 {
		t.Fatalf("snapshots: got %d, want 3", pages)
	}
}

func TestCancelAllOrders_GoneRowsThenEmptySnapshotIsSuccess(t *testing.T) {
	var v *fakePendingVenue = newFakePendingVenue(5)
	v.mu.Lock()
	var gone string = strconv.FormatInt(v.ids[0], 10)
	v.mu.Unlock()
	v.refuse = map[string]string{gone: "51400"}
	v.removeRefused = true
	var c *Client = startFakePendingVenue(t, v)

	var err error = c.Trading().CancelAllOrders(context.Background(), pagingTestInstID)
	if err != nil {
		t.Fatalf("CancelAllOrders: %v", err)
	}
	if pages, cancels, _, _ := v.stats(); cancels != 1 || pages != 2 {
		t.Fatalf("cancel requests %d, snapshots %d: want 1 and 2", cancels, pages)
	}
}

func TestCancelAllOrders_StillOpenAfterLastRound(t *testing.T) {
	var v *fakePendingVenue = newFakePendingVenue(3)
	v.mu.Lock()
	var stuck string = strconv.FormatInt(v.ids[1], 10)
	v.mu.Unlock()
	v.refuse = map[string]string{stuck: "51400"}
	var c *Client = startFakePendingVenue(t, v)

	var err error = c.Trading().CancelAllOrders(context.Background(), pagingTestInstID)
	if err == nil {
		t.Fatal("expected an error: one order is never cancelled")
	}
	var pages, cancels int
	pages, cancels, _, _ = v.stats()
	if cancels != cancelAllMaxRounds {
		t.Fatalf("cancel requests: got %d, want %d", cancels, cancelAllMaxRounds)
	}
	if pages != cancelAllMaxRounds+1 {
		t.Fatalf("snapshots: got %d, want %d", pages, cancelAllMaxRounds+1)
	}

	// The joined error starts with the "still open" element, which carries no
	// venue code: the row errors of the last round (here a "gone"-looking code)
	// never make the whole error look like "every row is already gone".
	var multi interface{ Unwrap() []error }
	if !errors.As(err, &multi) {
		t.Fatalf("want a joined error, got %T: %v", err, err)
	}
	var parts []error = multi.Unwrap()
	if len(parts) != 2 {
		t.Fatalf("joined parts: got %d, want 2", len(parts))
	}
	var first *okx.Error
	if !errors.As(parts[0], &first) || first.OKXCode != "" || !strings.Contains(first.Message, "still open") {
		t.Fatalf("first part must be the code-less still-open error, got %v", parts[0])
	}
	var row *okx.Error
	if !errors.As(parts[1], &row) || row.OKXCode != "51400" {
		t.Fatalf("second part must carry the row error of the last round, got %v", parts[1])
	}
}

func TestCancelAllOrders_SnapshotErrorAfterRoundKeepsCancelError(t *testing.T) {
	var v *fakePendingVenue = newFakePendingVenue(2)
	v.mu.Lock()
	var refused string = strconv.FormatInt(v.ids[0], 10)
	v.mu.Unlock()
	v.refuse = map[string]string{refused: "51000"}
	var srvCalls atomic.Int64
	var inner http.HandlerFunc = v.handle
	var srv *httptest.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v5/trade/orders-pending" {
			if srvCalls.Add(1) == 2 {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"code":"50001","msg":"service temporarily unavailable","data":[]}`))
				return
			}
		}
		inner(w, r)
	}))
	t.Cleanup(srv.Close)

	var cfg okx.Config = okx.DefaultConfig()
	cfg.REST.BaseURL = srv.URL
	cfg.APIKey = "k"
	cfg.SecretKey = "s"
	cfg.Passphrase = "p"
	cfg.REST.RequestTimeout = 3 * time.Second
	var client *okx.Client
	var err error
	client, err = okx.NewClient(cfg)
	if err != nil {
		t.Fatalf("okx.NewClient: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	err = swapOf(client).Trading().CancelAllOrders(context.Background(), pagingTestInstID)
	if err == nil {
		t.Fatal("expected an error from the failed second snapshot")
	}
	var codes []string
	var multi interface{ Unwrap() []error }
	if !errors.As(err, &multi) {
		t.Fatalf("want a joined error, got %T: %v", err, err)
	}
	var parts []error = multi.Unwrap()
	var i int
	for i = 0; i < len(parts); i++ {
		var e *okx.Error
		if errors.As(parts[i], &e) {
			codes = append(codes, e.OKXCode)
		}
	}
	if len(codes) != 2 || codes[0] != "50001" || codes[1] != "51000" {
		t.Fatalf("want [snapshot 50001, row 51000], got %v (%v)", codes, err)
	}
}
