/*
FILE: spot/account.go

DESCRIPTION:
Domain sub-client for SPOT profile account/balance operations.

Implemented methods:
  - GetBalance      : GET /api/v5/account/balance[?ccy=...]
  - GetOpenOrders   : GET /api/v5/trade/orders-pending?instType=SPOT&instId=...
                      (all pages: limit=100, after=<last ordId>)

WHAT IS NOT HERE AND WHY:
  - GetPositions / GetSymbolPosition: on spot OKX does NOT return positions
    via /account/positions. The "what do I hold" state on cash spot is simply
    Balance.Details. Therefore these methods are absent from spot/account.go;
    a caller that needs a "position" on cash spot derives it from the balance
    row of the base currency (Balance.Details).
  - SetLeverage / SetPositionMode: not applicable to cash spot. If spot margin
    (cross/isolated) is added in the future, the methods will go into a separate
    spot/margin/* sub-package to keep the cash-only API uncluttered.
  - ClosePosition: the concept of "a position to close" does not exist on cash spot.

BALANCE ENDPOINT IS SHARED BETWEEN SPOT AND SWAP:
OKX uses unified-account — the balance is not split by instType. Therefore
parsing is identical to swap/account.go and the Balance type is shared
(see spot/types/aliases.go → Balance = swaptypes.Balance).
*/

package spot

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	okx "github.com/tonymontanov/go-okx/v2"
	"github.com/tonymontanov/go-okx/v2/internal/codec"
	"github.com/tonymontanov/go-okx/v2/internal/rest"
	"github.com/tonymontanov/go-okx/v2/spot/types"
)

// AccountClient — SPOT account sub-client.
type AccountClient struct {
	c *Client
}

func newAccountClient(c *Client) *AccountClient {
	return &AccountClient{c: c}
}

// rawBalanceDetail — raw format of a per-currency element from /account/balance.
// Full set of fields; see spot/types/aliases.go (Balance = swaptypes.Balance).
type rawBalanceDetail struct {
	Ccy       string `json:"ccy"`
	Eq        string `json:"eq"`
	CashBal   string `json:"cashBal"`
	AvailEq   string `json:"availEq"`
	AvailBal  string `json:"availBal"`
	FrozenBal string `json:"frozenBal"`
	OrdFrozen string `json:"ordFrozen"`
	Upl       string `json:"upl"`
	IsoUpl    string `json:"isoUpl"`
	DisEq     string `json:"disEq"`
	EqUsd     string `json:"eqUsd"`
	MgnRatio  string `json:"mgnRatio"`
	UTime     string `json:"uTime"`
}

// rawBalance — raw format of the top-level element from /account/balance.
type rawBalance struct {
	TotalEq     string             `json:"totalEq"`
	AdjEq       string             `json:"adjEq"`
	IsoEq       string             `json:"isoEq"`
	OrdFroz     string             `json:"ordFroz"`
	Imr         string             `json:"imr"`
	Mmr         string             `json:"mmr"`
	MgnRatio    string             `json:"mgnRatio"`
	NotionalUsd string             `json:"notionalUsd"`
	UTime       string             `json:"uTime"`
	Details     []rawBalanceDetail `json:"details"`
}

/*
GetBalance returns the unified-account balance. If currencies are provided, the
OKX response is filtered by them (ccy=BTC,USDT query parameter). Without arguments,
all currencies with any balance/position on the account are returned.

ENDPOINT: GET /api/v5/account/balance[?ccy=BTC,USDT]
*/
func (a *AccountClient) GetBalance(ctx context.Context, ccy ...string) (types.Balance, error) {
	var q url.Values
	if len(ccy) > 0 {
		q = url.Values{}
		q.Set("ccy", strings.Join(ccy, ","))
	}

	var resp rest.Response
	var err error
	resp, _, err = a.c.rest().Do(ctx, rest.Options{
		Method: "GET",
		Path:   "/api/v5/account/balance",
		Query:  q,
		Signed: true,
		Meta: rest.RequestMeta{
			Category: string(okx.RateLimitCategoryQuery),
		},
	})
	if err != nil {
		return types.Balance{}, err
	}

	var raws []rawBalance
	if err = resp.UnmarshalData(&raws); err != nil {
		return types.Balance{}, okx.NewError(okx.ErrorKindUnknown, "", "account.GetBalance: parse", err)
	}
	if len(raws) == 0 {
		return types.Balance{}, nil
	}
	return convertBalance(raws[0]), nil
}

func convertBalance(r rawBalance) types.Balance {
	var out types.Balance
	out.TotalEquityUSD, _ = codec.ParseDecimal(r.TotalEq)
	out.AdjustedEquityUSD, _ = codec.ParseDecimal(r.AdjEq)
	out.IsolatedEquityUSD, _ = codec.ParseDecimal(r.IsoEq)
	out.OrderFrozenUSD, _ = codec.ParseDecimal(r.OrdFroz)
	out.InitialMarginUSD, _ = codec.ParseDecimal(r.Imr)
	out.MaintenanceMarginUSD, _ = codec.ParseDecimal(r.Mmr)
	out.MarginRatio, _ = codec.ParseDecimal(r.MgnRatio)
	out.NotionalUSD, _ = codec.ParseDecimal(r.NotionalUsd)
	out.UpdatedAtMs, _ = codec.ParseInt64(r.UTime)

	out.Details = make([]types.BalanceDetail, 0, len(r.Details))
	var i int
	for i = 0; i < len(r.Details); i++ {
		var d rawBalanceDetail = r.Details[i]
		var bd types.BalanceDetail = types.BalanceDetail{Ccy: d.Ccy}
		bd.Equity, _ = codec.ParseDecimal(d.Eq)
		bd.CashBalance, _ = codec.ParseDecimal(d.CashBal)
		bd.AvailableEquity, _ = codec.ParseDecimal(d.AvailEq)
		bd.AvailableBalance, _ = codec.ParseDecimal(d.AvailBal)
		bd.FrozenBalance, _ = codec.ParseDecimal(d.FrozenBal)
		bd.OrderFrozen, _ = codec.ParseDecimal(d.OrdFrozen)
		bd.UnrealizedPnL, _ = codec.ParseDecimal(d.Upl)
		bd.IsolatedUnrealizedPnL, _ = codec.ParseDecimal(d.IsoUpl)
		bd.DiscountEquity, _ = codec.ParseDecimal(d.DisEq)
		bd.EquityUSD, _ = codec.ParseDecimal(d.EqUsd)
		bd.MarginRatio, _ = codec.ParseDecimal(d.MgnRatio)
		bd.UpdatedAtMs, _ = codec.ParseInt64(d.UTime)
		out.Details = append(out.Details, bd)
	}
	return out
}

// rawOpenOrderEntry — raw response from /trade/orders-pending. OKX uses a
// single format for SPOT/SWAP; parsing is identical.
type rawOpenOrderEntry struct {
	InstID    string `json:"instId"`
	OrdID     string `json:"ordId"`
	ClOrdID   string `json:"clOrdId"`
	OrdType   string `json:"ordType"`
	Side      string `json:"side"`
	Px        string `json:"px"`
	Sz        string `json:"sz"`
	FillSz    string `json:"fillSz"`
	AccFillSz string `json:"accFillSz"`
	State     string `json:"state"`
	CTime     string `json:"cTime"`
	UTime     string `json:"uTime"`
}

// openOrdersPageLimit — page size of GET /api/v5/trade/orders-pending: the
// documented maximum of the `limit` parameter ("The maximum is 100; The
// default is 100").
const openOrdersPageLimit int = 100

// openOrdersMaxPages — upper bound on the pages one GetOpenOrders call walks.
// The venue keeps at most 500 pending orders per instrument (OKX docs,
// "General Info"), i.e. 5 full pages and one short; the bound only stops a
// listing that would otherwise run away (a cursor that keeps returning full
// pages) and turns it into an error instead of a truncated list.
const openOrdersMaxPages int = 50

/*
GetOpenOrders returns ALL active orders for a SPOT instrument. The endpoint
returns at most openOrdersPageLimit rows per request, so the listing walks
pages: `limit=100`, then `after=<ordId of the last row of the previous page>`
("records earlier than the requested ordId", OKX docs) until a page shorter
than the limit. A row seen on an earlier page is not returned twice.

ERRORS:
  - any page fails → the error of that page, no partial list (a caller that
    cancels "everything" must not act on a truncated snapshot);
  - a full page whose last row has no ordId, or whose cursor does not move →
    ErrorKindUnknown;
  - more than openOrdersMaxPages pages → ErrorKindUnknown;
  - ctx done between pages → ErrorKindNetwork wrapping ctx.Err().

Every row carries the rate-limit headers of the page it came from.
*/
func (a *AccountClient) GetOpenOrders(ctx context.Context, instID string) ([]types.OrderInfo, error) {
	if instID == "" {
		return nil, okx.NewError(okx.ErrorKindInvalidRequest, "", "account.GetOpenOrders: InstID is empty", nil)
	}

	var out []types.OrderInfo
	var seen map[string]struct{}
	var after string
	var page int
	for page = 0; page < openOrdersMaxPages; page++ {
		if page > 0 {
			var ctxErr error = ctx.Err()
			if ctxErr != nil {
				return nil, okx.NewError(okx.ErrorKindNetwork, "", "account.GetOpenOrders: context done between pages", ctxErr)
			}
		}

		var raws []rawOpenOrderEntry
		var rateLimits map[string]string
		var err error
		raws, rateLimits, err = a.getOpenOrdersPage(ctx, instID, after)
		if err != nil {
			return nil, err
		}
		if out == nil {
			out = make([]types.OrderInfo, 0, len(raws))
		}

		var i int
		for i = 0; i < len(raws); i++ {
			var r rawOpenOrderEntry = raws[i]
			if r.OrdID != "" {
				if seen == nil {
					seen = make(map[string]struct{}, len(raws))
				}
				var dup bool
				_, dup = seen[r.OrdID]
				if dup {
					continue
				}
				seen[r.OrdID] = struct{}{}
			}
			out = append(out, openOrderInfo(r, rateLimits))
		}

		if len(raws) < openOrdersPageLimit {
			return out, nil
		}
		var next string = raws[len(raws)-1].OrdID
		if next == "" || next == after {
			return nil, okx.NewError(okx.ErrorKindUnknown, "",
				"account.GetOpenOrders: pagination cursor does not advance (last ordId "+strconv.Quote(next)+")", nil)
		}
		after = next
	}
	return nil, okx.NewError(okx.ErrorKindUnknown, "",
		"account.GetOpenOrders: more than "+strconv.Itoa(openOrdersMaxPages)+" pages of open orders", nil)
}

// getOpenOrdersPage — one request of the GetOpenOrders listing. after == ""
// asks for the newest page.
func (a *AccountClient) getOpenOrdersPage(ctx context.Context, instID string, after string) ([]rawOpenOrderEntry, map[string]string, error) {
	var q url.Values = url.Values{}
	q.Set("instType", string(types.InstTypeSpot))
	q.Set("instId", instID)
	q.Set("limit", strconv.Itoa(openOrdersPageLimit))
	if after != "" {
		q.Set("after", after)
	}

	var resp rest.Response
	var rateLimits map[string]string
	var err error
	resp, rateLimits, err = a.c.rest().Do(ctx, rest.Options{
		Method: "GET",
		Path:   "/api/v5/trade/orders-pending",
		Query:  q,
		Signed: true,
		Meta: rest.RequestMeta{
			Symbols:  []string{instID},
			Category: string(okx.RateLimitCategoryQuery),
		},
	})
	if err != nil {
		return nil, nil, err
	}

	var raws []rawOpenOrderEntry
	if err = resp.UnmarshalData(&raws); err != nil {
		return nil, nil, okx.NewError(okx.ErrorKindUnknown, "", "account.GetOpenOrders: parse", err)
	}
	return raws, rateLimits, nil
}

// openOrderInfo maps one orders-pending row into the domain struct.
func openOrderInfo(r rawOpenOrderEntry, rateLimits map[string]string) types.OrderInfo {
	var info types.OrderInfo = types.OrderInfo{
		OrderID:       r.OrdID,
		ClientOrderID: r.ClOrdID,
		InstID:        r.InstID,
		Side:          types.SideType(r.Side),
		OrderType:     types.OrderType(r.OrdType),
		State:         types.ParseOrderState(r.State),
		RateLimits:    rateLimits,
	}
	info.Price, _ = codec.ParseDecimal(r.Px)
	info.Size, _ = codec.ParseDecimal(r.Sz)
	if r.AccFillSz != "" {
		info.FilledSize, _ = codec.ParseDecimal(r.AccFillSz)
	} else {
		info.FilledSize, _ = codec.ParseDecimal(r.FillSz)
	}
	info.CreatedAtMs, _ = codec.ParseInt64(r.CTime)
	info.UpdatedAtMs, _ = codec.ParseInt64(r.UTime)
	return info
}

// rawAccountRateLimit — raw OKX format of GET /api/v5/account/rate-limit.
// All numerics arrive as strings; empty strings for fields that do not
// apply to the caller's VIP tier (FillRatio / MainFillRatio / NextAccRateLimit
// for sub-VIP5 accounts).
type rawAccountRateLimit struct {
	AccRateLimit     string `json:"accRateLimit"`
	NextAccRateLimit string `json:"nextAccRateLimit"`
	FillRatio        string `json:"fillRatio"`
	MainFillRatio    string `json:"mainFillRatio"`
	Ts               string `json:"ts"`
}

/*
GetAccountRateLimit returns the current live sub-account rate-limit numbers
for the authenticated user, including the upcoming-period value and the
fill-ratio metrics that drive OKX's VIP5+ dynamic-limit policy.

ENDPOINT: GET /api/v5/account/rate-limit (signed, "query" rate-limit category).

WHEN TO USE:
This is OKX's official replacement for response-header rate-limit hints — the
exchange does not return ratelimit-* headers, so an external rate-limiter
that wants to track the live sub-account budget must poll this endpoint.
OKX updates the underlying numbers once per day at 08:00 UTC, so a daily
refresh shortly after that is enough; more frequent polling is wasteful.

ERRORS:
Standard OKX error mapping via okxerr.Error. The endpoint requires SIGNED
credentials; an unauthenticated client will receive a 401-equivalent error.
*/
func (a *AccountClient) GetAccountRateLimit(ctx context.Context) (types.AccountRateLimitInfo, error) {
	var resp rest.Response
	var err error
	resp, _, err = a.c.rest().Do(ctx, rest.Options{
		Method: "GET",
		Path:   "/api/v5/account/rate-limit",
		Signed: true,
		Meta: rest.RequestMeta{
			Category: string(okx.RateLimitCategoryQuery),
		},
	})
	if err != nil {
		return types.AccountRateLimitInfo{}, err
	}

	var raws []rawAccountRateLimit
	if err = resp.UnmarshalData(&raws); err != nil {
		return types.AccountRateLimitInfo{}, okx.NewError(okx.ErrorKindUnknown, "", "account.GetAccountRateLimit: parse", err)
	}
	if len(raws) == 0 {
		return types.AccountRateLimitInfo{}, nil
	}
	return convertAccountRateLimit(raws[0]), nil
}

// convertAccountRateLimit parses the raw OKX response into a typed view.
// Empty strings yield zero values (decimal.Zero / int(0)), which is the
// expected behaviour for fields that do not apply to non-VIP5 accounts.
func convertAccountRateLimit(r rawAccountRateLimit) types.AccountRateLimitInfo {
	var out types.AccountRateLimitInfo
	var n int64
	n, _ = codec.ParseInt64(r.AccRateLimit)
	out.AccRateLimit = int(n)
	n, _ = codec.ParseInt64(r.NextAccRateLimit)
	out.NextAccRateLimit = int(n)
	out.FillRatio, _ = codec.ParseDecimal(r.FillRatio)
	out.MainFillRatio, _ = codec.ParseDecimal(r.MainFillRatio)
	out.Ts, _ = codec.ParseInt64(r.Ts)
	return out
}
