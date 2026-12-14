/*
FILE: types/batch-result.go

DESCRIPTION:
BatchResult — what is known about every row of a batch trade call
(batch-orders / amend-batch-orders / cancel-batch-orders), reported per HTTP
request. Returned by the *WithResults methods of spot.TradingClient and
swap.TradingClient; the type is profile-agnostic, so it lives in the neutral
types/ package.

Why a separate result: the aggregated error of CreateBatchOrders /
ModifyBatchOrders / CancelBatchOrders (errors.Join of the rejected rows)
cannot tell which request a rejected row belongs to, does not show a request
without an answer row (a shorter data array), and the []OrderInfo of the
create / amend methods is aligned with the input by position even when an
invalid body was dropped before sending. BatchResult keeps the facts apart:
which input rows were not sent and why, which input rows went into each HTTP
request (in body order), and the data array exactly as the venue answered it.
Matching answer rows to requests is left to the caller.

The data array of a batch answer: OKX documents one element per request body
with ordId / clOrdId / sCode / sMsg; whether the elements always follow the
body order and always echo clOrdId is not stated explicitly.
*/

package types

// BatchAnswerRow — one element of the data array of a batch answer, as the
// venue sent it.
type BatchAnswerRow struct {
	// OrderID — ordId of the row (may be empty, e.g. in a rejected row).
	OrderID string
	// ClientOrderID — clOrdId of the row (may be empty).
	ClientOrderID string
	// SCode / SMsg — row status: "0" (or empty) — the row succeeded.
	SCode string
	SMsg  string
}

// Succeeded reports whether the venue accepted the row (sCode "0" or empty).
func (r BatchAnswerRow) Succeeded() bool {
	return r.SCode == "" || r.SCode == "0"
}

// BatchRequestResult — one HTTP request of a batch call.
type BatchRequestResult struct {
	// Indexes — input indexes of the requests whose bodies were sent in this
	// HTTP request, in body order.
	Indexes []int
	// Rows — the data array of the answer, in the venue's order. Nil when Err
	// is set.
	Rows []BatchAnswerRow
	// Err — error of the request as a whole: transport, context, non-2xx
	// answer, top-level code other than "0" / "1" / "2" (*okx.Error with
	// OKXCode set), unparsable body. Nil when the venue answered with a
	// parsable data array (top-level code "1" / "2" included: the rows carry
	// their own sCode).
	Err error
}

// BatchNotSent — an input row dropped before sending because its request is
// invalid.
type BatchNotSent struct {
	// Index — input index of the request.
	Index int
	// Err — why the request was dropped (*okx.Error, ErrorKindInvalidRequest).
	Err error
}

// BatchResult — outcome of a batch trade call.
type BatchResult struct {
	// NotSent — input rows dropped before sending, in input order.
	NotSent []BatchNotSent
	// Requests — the HTTP requests sent (up to 20 bodies each), in order.
	Requests []BatchRequestResult
}
