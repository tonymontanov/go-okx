/*
FILE: swap/trading_batch_results.go

DESCRIPTION:
Batch trade calls with the outcome of every row (commontypes.BatchResult):
  - CreateBatchOrdersWithResults : POST /api/v5/trade/batch-orders
  - ModifyBatchOrdersWithResults : POST /api/v5/trade/amend-batch-orders
  - CancelBatchOrdersWithResults : POST /api/v5/trade/cancel-batch-orders

Same endpoints, bodies and request metadata as CreateBatchOrders /
ModifyBatchOrders / CancelBatchOrders. Differences:
  - an invalid request is reported in BatchResult.NotSent and the other rows
    are sent (CancelBatchOrders stops the whole chunk on an invalid request);
  - only valid bodies are chunked, so every HTTP request carries up to
    MaxBatchSize bodies;
  - the answer is not matched to the requests: each BatchRequestResult holds
    the input indexes sent in body order and the data array as answered;
  - every chunk is sent even when an earlier one failed.

The local ID indexes are kept as by the aggregated methods: a succeeded
create row adds a mapping, a succeeded cancel row removes it (no-op with
Config.DisableOrderIDMappings).

DEPENDENCIES:
  - internal/rest: transport.
  - swap/types, types: domain structs.
*/

package swap

import (
	"context"
	"time"

	okx "github.com/tonymontanov/go-okx/v2"
	"github.com/tonymontanov/go-okx/v2/internal/rest"
	"github.com/tonymontanov/go-okx/v2/swap/types"
	commontypes "github.com/tonymontanov/go-okx/v2/types"
)

/*
CreateBatchOrdersWithResults places a batch of orders and reports every row
(see the file header). Requests are validated as by CreateOrder.
*/
func (t *TradingClient) CreateBatchOrdersWithResults(ctx context.Context, reqs []types.CreateOrderRequest) commontypes.BatchResult {
	var result commontypes.BatchResult
	var bodies []map[string]any = make([]map[string]any, 0, len(reqs))
	var indexes []int = make([]int, 0, len(reqs))
	var i int
	for i = 0; i < len(reqs); i++ {
		var body map[string]any
		var err error
		body, err = t.buildCreateOrderBody(reqs[i])
		if err != nil {
			result.NotSent = append(result.NotSent, commontypes.BatchNotSent{Index: i, Err: err})
			continue
		}
		bodies = append(bodies, body)
		indexes = append(indexes, i)
	}
	result.Requests = t.sendBatchBodies(ctx, "/api/v5/trade/batch-orders", okx.RateLimitCategoryPlace, bodies, indexes,
		func(sent []int) []string {
			var chunk []types.CreateOrderRequest = make([]types.CreateOrderRequest, 0, len(sent))
			var k int
			for k = 0; k < len(sent); k++ {
				chunk = append(chunk, reqs[sent[k]])
			}
			return uniqSortedInstIDsCreate(chunk)
		})
	var now int64 = time.Now().UnixMilli()
	var r, k int
	for r = 0; r < len(result.Requests); r++ {
		for k = 0; k < len(result.Requests[r].Rows); k++ {
			var row commontypes.BatchAnswerRow = result.Requests[r].Rows[k]
			if row.Succeeded() {
				t.rememberMapping(row.ClientOrderID, row.OrderID, now)
			}
		}
	}
	return result
}

/*
ModifyBatchOrdersWithResults amends a batch of orders and reports every row
(see the file header). Requests are validated as by ModifyOrder.
*/
func (t *TradingClient) ModifyBatchOrdersWithResults(ctx context.Context, reqs []types.ModifyOrderRequest) commontypes.BatchResult {
	var result commontypes.BatchResult
	var bodies []map[string]any = make([]map[string]any, 0, len(reqs))
	var indexes []int = make([]int, 0, len(reqs))
	var i int
	for i = 0; i < len(reqs); i++ {
		var body map[string]any
		var err error
		body, err = buildAmendOrderBody(reqs[i])
		if err != nil {
			result.NotSent = append(result.NotSent, commontypes.BatchNotSent{Index: i, Err: err})
			continue
		}
		bodies = append(bodies, body)
		indexes = append(indexes, i)
	}
	result.Requests = t.sendBatchBodies(ctx, "/api/v5/trade/amend-batch-orders", okx.RateLimitCategoryAmend, bodies, indexes,
		func(sent []int) []string {
			var chunk []types.ModifyOrderRequest = make([]types.ModifyOrderRequest, 0, len(sent))
			var k int
			for k = 0; k < len(sent); k++ {
				chunk = append(chunk, reqs[sent[k]])
			}
			return uniqSortedInstIDsModify(chunk)
		})
	return result
}

/*
CancelBatchOrdersWithResults cancels a batch of orders and reports every row
(see the file header). Requests are validated as by CancelOrder.
*/
func (t *TradingClient) CancelBatchOrdersWithResults(ctx context.Context, reqs []types.CancelOrderRequest) commontypes.BatchResult {
	var result commontypes.BatchResult
	var bodies []map[string]any = make([]map[string]any, 0, len(reqs))
	var indexes []int = make([]int, 0, len(reqs))
	var i int
	for i = 0; i < len(reqs); i++ {
		var body map[string]any
		var err error
		body, err = buildCancelOrderBody(reqs[i])
		if err != nil {
			result.NotSent = append(result.NotSent, commontypes.BatchNotSent{Index: i, Err: err})
			continue
		}
		bodies = append(bodies, body)
		indexes = append(indexes, i)
	}
	result.Requests = t.sendBatchBodies(ctx, "/api/v5/trade/cancel-batch-orders", okx.RateLimitCategoryCancel, bodies, indexes,
		func(sent []int) []string {
			var chunk []types.CancelOrderRequest = make([]types.CancelOrderRequest, 0, len(sent))
			var k int
			for k = 0; k < len(sent); k++ {
				chunk = append(chunk, reqs[sent[k]])
			}
			return uniqSortedInstIDsCancel(chunk)
		})
	var r, k int
	for r = 0; r < len(result.Requests); r++ {
		for k = 0; k < len(result.Requests[r].Rows); k++ {
			var row commontypes.BatchAnswerRow = result.Requests[r].Rows[k]
			if row.Succeeded() {
				t.forgetMappingByClOrdOrOrd(row.ClientOrderID, row.OrderID)
			}
		}
	}
	return result
}

// sendBatchBodies sends the bodies in chunks of MaxBatchSize and returns one
// result per HTTP request. indexes are the input indexes of the bodies;
// symbols builds RequestMeta.Symbols from the input indexes of a chunk.
func (t *TradingClient) sendBatchBodies(
	ctx context.Context, path string, category okx.RateLimitCategory,
	bodies []map[string]any, indexes []int, symbols func(sent []int) []string,
) []commontypes.BatchRequestResult {
	if len(bodies) == 0 {
		return nil
	}
	var out []commontypes.BatchRequestResult = make([]commontypes.BatchRequestResult, 0, (len(bodies)+MaxBatchSize-1)/MaxBatchSize)
	var start int
	for start = 0; start < len(bodies); start += MaxBatchSize {
		var end int = start + MaxBatchSize
		if end > len(bodies) {
			end = len(bodies)
		}
		var request commontypes.BatchRequestResult = commontypes.BatchRequestResult{Indexes: indexes[start:end]}
		var resp rest.Response
		var err error
		resp, _, err = t.c.rest().Do(ctx, rest.Options{
			Method: "POST",
			Path:   path,
			Body:   bodies[start:end],
			Signed: true,
			Meta: rest.RequestMeta{
				OrderCount: end - start,
				Symbols:    symbols(indexes[start:end]),
				Category:   string(category),
			},
		})
		if err == nil {
			var entries []orderActionResponseEntry
			if parseErr := resp.UnmarshalData(&entries); parseErr != nil {
				err = okx.NewError(okx.ErrorKindUnknown, "", "trading: parse batch answer", parseErr)
			} else {
				request.Rows = make([]commontypes.BatchAnswerRow, len(entries))
				var k int
				for k = 0; k < len(entries); k++ {
					request.Rows[k] = commontypes.BatchAnswerRow{
						OrderID:       entries[k].OrdID,
						ClientOrderID: entries[k].ClOrdID,
						SCode:         entries[k].SCode,
						SMsg:          entries[k].SMsg,
					}
				}
			}
		}
		request.Err = err
		out = append(out, request)
	}
	return out
}
