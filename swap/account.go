/*
FILE: swap/account.go

DESCRIPTION:
Domain sub-client for SWAP account/position operations. Implements:
  - GetBalance                       : GET /api/v5/account/balance[?ccy=...]
  - GetPosition / GetSymbolPosition  : GET /api/v5/account/positions?instType=SWAP&instId=...
  - GetOpenOrders                    : GET /api/v5/trade/orders-pending?instType=SWAP&instId=...
                                       (all pages: limit=100, after=<last ordId>)
  - ClosePosition                    : POST /api/v5/trade/close-position (market close)
  - SetLeverage                      : POST /api/v5/account/set-leverage
  - SetPositionMode                  : POST /api/v5/account/set-position-mode

OKX SPECIFICS:
  - In net-mode (default) an instrument can have at most one position:
    the sign of Position indicates direction (+long/-short). PosSide is always "net".
  - In hedge-mode (long_short_mode) one instrument can have up to two
    positions (long + short). In v1 we return an array; the GetSymbolPosition
    helper with the default (net) mode picks the first entry.
  - ClosePosition allows a market close without needing to know the size.
*/

package swap

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	okx "github.com/tonymontanov/go-okx/v2"
	"github.com/tonymontanov/go-okx/v2/internal/codec"
	"github.com/tonymontanov/go-okx/v2/internal/rest"
	"github.com/tonymontanov/go-okx/v2/swap/types"
)

// AccountClient — account/positions sub-client.
type AccountClient struct {
	c *Client
}

func newAccountClient(c *Client) *AccountClient {
	return &AccountClient{c: c}
}

// rawBalanceDetail — raw format of a per-currency entry from /account/balance.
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

// rawBalance — raw format of the top-level entry from /account/balance.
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
GetBalance returns the unified-account balance. If currencies are provided,
the OKX response is filtered by them (ccy=BTC,USDT parameter). Without
arguments all currencies with any balance/position are returned.

ENDPOINT: GET /api/v5/account/balance[?ccy=BTC,USDT]

NOTE:
  - The endpoint returns an array of exactly one element (by OKX design).
  - In Demo mode (Config.Demo=true) the balance comes from the sandbox, not
    the real portfolio.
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
			// Symbols empty: balance is not per-instrument.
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

// rawPositionEntry — raw response from /account/positions (used fields only).
type rawPositionEntry struct {
	InstID  string `json:"instId"`
	PosSide string `json:"posSide"`
	Pos     string `json:"pos"`
	AvgPx   string `json:"avgPx"`
	Upl     string `json:"upl"`
	LiqPx   string `json:"liqPx"`
	UTime   string `json:"uTime"`
}

/*
GetPositions returns all open positions for a SWAP instrument (1 in net-mode,
up to 2 in hedge-mode). If there is no position — returns an empty slice, not an error.
*/
func (a *AccountClient) GetPositions(ctx context.Context, instID string) ([]types.PositionInfo, error) {
	if instID == "" {
		return nil, okx.NewError(okx.ErrorKindInvalidRequest, "", "account.GetPositions: InstID is empty", nil)
	}

	var q url.Values = url.Values{}
	q.Set("instType", string(types.InstTypeSWAP))
	q.Set("instId", instID)

	var resp rest.Response
	var err error
	resp, _, err = a.c.rest().Do(ctx, rest.Options{
		Method: "GET",
		Path:   "/api/v5/account/positions",
		Query:  q,
		Signed: true,
		Meta: rest.RequestMeta{
			Symbols:  []string{instID},
			Category: string(okx.RateLimitCategoryQuery),
		},
	})
	if err != nil {
		return nil, err
	}

	var raws []rawPositionEntry
	if err = resp.UnmarshalData(&raws); err != nil {
		return nil, okx.NewError(okx.ErrorKindUnknown, "", "account.GetPositions: parse", err)
	}

	var out []types.PositionInfo = make([]types.PositionInfo, 0, len(raws))
	var i int
	for i = 0; i < len(raws); i++ {
		var r rawPositionEntry = raws[i]
		var info types.PositionInfo = types.PositionInfo{InstID: r.InstID, PosSide: types.PosSide(r.PosSide)}
		info.Position, err = codec.ParseDecimal(r.Pos)
		if err != nil {
			a.c.logger().Warn("account.GetPositions: parse pos", okx.Str("instId", r.InstID), okx.Err(err))
		}
		info.AvgEntryPrice, _ = codec.ParseDecimal(r.AvgPx)
		info.UnrealizedPnL, _ = codec.ParseDecimal(r.Upl)
		info.LiqPrice, _ = codec.ParseDecimal(r.LiqPx)
		info.UpdatedAtMs, _ = codec.ParseInt64(r.UTime)
		out = append(out, info)
	}
	return out, nil
}

/*
GetSymbolPosition returns the position for a single instrument in net-mode (or
the first one if multiple arrived for some reason). In hedge-mode use
GetPositions and filter by PosSide yourself.
*/
func (a *AccountClient) GetSymbolPosition(ctx context.Context, instID string) (types.PositionInfo, error) {
	var positions []types.PositionInfo
	var err error
	positions, err = a.GetPositions(ctx, instID)
	if err != nil {
		return types.PositionInfo{}, err
	}
	if len(positions) == 0 {
		return types.PositionInfo{InstID: instID, PosSide: types.PosSideNet}, nil
	}
	return positions[0], nil
}

// rawOpenOrderEntry — raw response from /trade/orders-pending. Fields match
// /trade/order-history (the same struct is used there too).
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
GetOpenOrders returns ALL active orders for an instrument. The endpoint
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
	q.Set("instType", string(types.InstTypeSWAP))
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

/*
ClosePosition closes a position at market. Uses
POST /api/v5/trade/close-position. mgnMode defaults to cross.

If there is no position — OKX returns error 51400/51169; returned as-is,
the caller decides whether this is a "normal" situation.
*/
func (a *AccountClient) ClosePosition(ctx context.Context, instID string) error {
	if instID == "" {
		return okx.NewError(okx.ErrorKindInvalidRequest, "", "account.ClosePosition: InstID is empty", nil)
	}

	var body map[string]any = map[string]any{
		"instId":  instID,
		"mgnMode": string(types.TdModeCross),
	}

	var resp rest.Response
	var err error
	resp, _, err = a.c.rest().Do(ctx, rest.Options{
		Method: "POST",
		Path:   "/api/v5/trade/close-position",
		Body:   body,
		Signed: true,
		Meta: rest.RequestMeta{
			// close-position sends a market-order internally — counted as
			// Place (charged against sub-account 1000/2s budget and
			// per-symbol budget). OrderCount=1 because one market-close.
			OrderCount: 1,
			Symbols:    []string{instID},
			Category:   string(okx.RateLimitCategoryPlace),
		},
	})
	if err != nil {
		return err
	}
	_ = resp
	return nil
}

/*
SetLeverage sets the leverage for an instrument and mgnMode. Default for
SWAP is cross. In hedge-mode (long_short_mode) posSide is additionally required;
the SDK sets leverage for both sides here.
*/
func (a *AccountClient) SetLeverage(ctx context.Context, instID string, leverage int64) error {
	if instID == "" {
		return okx.NewError(okx.ErrorKindInvalidRequest, "", "account.SetLeverage: InstID is empty", nil)
	}
	if leverage <= 0 {
		return okx.NewError(okx.ErrorKindInvalidRequest, "", "account.SetLeverage: leverage must be positive", nil)
	}

	var body map[string]any = map[string]any{
		"instId":  instID,
		"lever":   leverage,
		"mgnMode": string(types.TdModeCross),
	}
	var resp rest.Response
	var err error
	resp, _, err = a.c.rest().Do(ctx, rest.Options{
		Method: "POST",
		Path:   "/api/v5/account/set-leverage",
		Body:   body,
		Signed: true,
		Meta: rest.RequestMeta{
			Symbols:  []string{instID},
			Category: string(okx.RateLimitCategoryQuery),
		},
	})
	if err != nil {
		return err
	}
	_ = resp
	return nil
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

/*
SetPositionMode sets the account position mode (net_mode / long_short_mode).
Applies to the entire account. The SDK defaults to net_mode.
*/
func (a *AccountClient) SetPositionMode(ctx context.Context, oneWay bool) error {
	var mode types.PositionMode = types.PositionModeNet
	if !oneWay {
		mode = types.PositionModeLongShort
	}
	var body map[string]any = map[string]any{"posMode": string(mode)}
	var resp rest.Response
	var err error
	resp, _, err = a.c.rest().Do(ctx, rest.Options{
		Method: "POST",
		Path:   "/api/v5/account/set-position-mode",
		Body:   body,
		Signed: true,
		Meta: rest.RequestMeta{
			// set-position-mode is account-wide, instId is not passed.
			Category: string(okx.RateLimitCategoryQuery),
		},
	})
	if err != nil {
		return err
	}
	_ = resp
	return nil
}
