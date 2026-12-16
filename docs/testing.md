# Verifying changes to the OKX SDK

## A local contract check

Run from the [module root](../go.mod). This [existing test](../swap/contract_test.go) illustrates a specific contract. Select a test that actually exercises the change.

```sh
go test -count=1 -v ./swap -run '^TestContract_GetSymbolInfo_NotFound$'
```

The instrument lookup receives a successful envelope with an empty data array. The existing contract classifies the missing instrument as an invalid request.

For socket trading, check [request/reply tests](../swap/trading_ws_test.go) and the [orders stream](../swap/stream_orders_test.go). Exercise [spot contracts](../spot/contract_test.go) separately when a common type changes.

## When changing behavior

- For a bug fix, confirm that the original case fails for the expected reason before the fix and passes afterwards. Add a focused regression case if needed. Include a nearby case that should remain unchanged. For a new operation test both valid and invalid input.
- Check that the selected tests ran. Inspect test names, assertions, skipped cases and the exit status. A run reporting no matching tests provides no evidence.
- Check formatting with `gofmt -l` on changed Go files. Run `go vet ./...` from the module root. For concurrent code use `go test -race -count=1 ./swap` when testing the example package, or substitute the package that owns the changed behavior. Inspect package tests for external dependencies first.
- For a hot path choose or add a benchmark for the changed operation. Use identical input, Go version, machine and settings. Select the benchmark by name with `-bench`, skip unrelated tests with `-run '^$'` and collect `-benchmem -count=3`. Compare median ns/op, B/op and allocs/op. Investigate increased allocations. Separate local processing costs from time spent waiting for a network response.
- Record the observed result and its limits. A fixture verifies the implemented contract for those inputs. It cannot prove the behavior of a live venue.
