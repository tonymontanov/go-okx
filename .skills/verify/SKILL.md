---
name: verify
description: Verify a change to the OKX SDK before reporting it done — pick a contract test for the changed behaviour, run it, check the observation and state what remains unverified. Use before saying works, fixed or done.
---

# Verify a change

Read [docs/testing.md](../../docs/testing.md). Run from the module root.

## Steps

1. State the expected observation and the failure it must catch. For a bug, reproduce the case before the fix.
2. Run a targeted contract check, for example:
   `go test -count=1 -v ./swap -run '^TestContract_GetSymbolInfo_NotFound$'`
   The instrument lookup receives a successful envelope with an empty data array; the contract classifies the missing instrument as an invalid request.
3. Check the neighbouring case. For socket trading check [request/reply tests](../../swap/trading_ws_test.go) and the [orders stream](../../swap/stream_orders_test.go). Exercise [spot contracts](../../spot/contract_test.go) separately when a common type changes.
4. Formatting: `gofmt -l` on changed Go files. Vet: `go vet ./...`. Concurrency: `go test -race -count=1 <package>`.
5. Hot path: run the benchmark with `-run '^$' -bench` and `-benchmem -count=3` before and after; compare median `ns/op`, `B/op` and `allocs/op`.
6. Check that the selected tests ran: test names, assertions, skipped cases and exit status. No matching tests is no evidence.

## Report

Result first, then commands run, what they established, and any unverified property with its reason. A fixture verifies the implemented contract for those inputs; it cannot prove live venue behaviour.
