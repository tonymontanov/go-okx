# Design principles: go-okx

The invariants are in [AGENTS.md](../AGENTS.md); this page names the boundaries to preserve.

## Layering

- Inspect [NewClient](../client.go) and choose [swap](../swap/) or [spot](../spot/) before editing.
- Keep shared protocol types in [types](../types/), section fields in their own packages and transport handling in [internal/rest](../internal/rest/) or [internal/ws](../internal/ws/).
- Implement a shared operation once in the common layer and specialize it in each section. Never import one product section into another. Preserve factory registration, lazy initialization and section-specific types.

## Contract

- Preserve instrument IDs and instrument type, contract quantity versus asset size, and client versus venue order identifiers.
- Verify whether an operation uses [REST trading](../swap/trading.go) or [WebSocket trading](../swap/trading_ws.go). Check both top-level and per-item outcomes.
- Preserve request signing, demo selection, pagination and cursor termination where applicable. An empty successful response needs the handling defined by that operation; check both the decoded value and the SDK error classification.
- Follow the [README](../README.md) for typed declarations and English headers. Use [codec](../internal/codec/) for hot-path JSON. Pass the caller's context through every layer.

## Hot path

- Do not add reflection or allocations to hot paths; measure the affected operation before and after under identical conditions.
- Keep the module path, supported Go version and public signatures unless the task specifically changes them.
