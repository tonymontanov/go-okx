# Product: go-okx

High-performance Go SDK for the OKX exchange (REST v5 + WebSocket v5), targeting HFT / algorithmic trading.

- Module path: `github.com/tonymontanov/go-okx/v2`
- Project specification: [docs/TS-SINGLE-EXCHANGE-SDK.md](TS-SINGLE-EXCHANGE-SDK.md).

## Who it is for

Go engineers building trading connectors and low-latency services on OKX; the desk's trading core and sibling tools.

## What it provides

- REST v5 and WebSocket v5 primitives for [spot](../spot/) and [swap](../swap/) sections.
- Trading, Account, MarketData and Stream clients, including batch operations that report invalid requests, request indexes and venue responses (`types.BatchResult`).
- Shared protocol types in [types](../types/), transport in [internal/rest](../internal/rest/) or [internal/ws](../internal/ws/).

## Boundaries

- Single exchange: cross-exchange unification stays with the caller.
- REST trading and WebSocket trading are distinct paths; do not assume one covers the other.
- Live services, publication, tagging, committing and pushing require authorization ([SECURITY.md](SECURITY.md)).

## Success

A change preserves instrument identity and type, contract quantity versus asset size, client versus venue identifiers, request signing and per-item outcomes, and passes a local contract test.
