# ADR 0002 — Use chi for HTTP routing

- **Status:** Accepted
- **Date:** 2026-11-22
- **Deciders:** Engineering

## Context

The HTTP layer previously routed with the Go 1.22 `net/http.ServeMux` using
method-pattern strings:

```go
mux.HandleFunc("POST /v1/topups", d.handleTopUp)
```

That worked and is dependency-free. Two needs pushed against it:

1. **Route-scoped middleware.** The webhook is the only unauthenticated write
   endpoint and must be rate limited, but the rest of the API must not be. A
   `ServeMux` has no per-route middleware; you either wrap the single handler at
   registration time or hand-roll filtering inside a global middleware.
2. **Route groups.** The `/v1` prefix is repeated on every registration and will
   repeat more as the API grows.

`AGENTS.md` §8 already approves `github.com/go-chi/chi/v5` and §7 warns against
gold-plating and heavy frameworks. chi is deliberately small and composes with
the same `func(http.Handler) http.Handler` middleware shape we already use.

## Decision

Adopt chi in `internal/api/router.go`:

- `r.Use(...)` for the global chain (RequestID → Recover → Logging →
  Idempotency), preserving the existing order.
- `r.Route("/v1", ...)` to declare the prefix once.
- `r.With(d.WebhookLimiter.Middleware()).Post("/webhooks/paystack", ...)` to scope
  the rate limiter to exactly that route.
- `chi.URLParam(r, "id")` replaces `r.PathValue("id")` in `handleGetPayment`.

The migration is behaviour-preserving: same paths, same methods, same middleware
order, same status codes. It is covered by the existing `internal/api` tests
(top-up→transfer, insufficient funds, auth, idempotent replay, bad webhook
signature) which all still pass, plus a new test that proves the limiter is
scoped to the webhook route.

## Consequences

**Positive**

- The rate limiter attaches to one route with no global branching.
- The `/v1` group is declared once; adding endpoints is one line each.
- Middleware stays in the idiomatic `net/http` shape; no framework lock-in.

**Negative / costs**

- One more dependency in the request path (chi is tiny and widely used).
- chi's own 404/405 defaults differ slightly from `ServeMux`; not user-visible in
  our contract and not asserted by tests.

## Alternatives considered

- **Keep `ServeMux` and wrap the webhook handler inline.** Minimal and valid, but
  it does not solve route grouping and puts middleware wiring at the call site.
- **A full framework (Echo, Gin, Fiber).** Rejected by §7 ("heavy frameworks");
  chi + stdlib is the approved ceiling.

## References

- [`../DEPENDENCIES.md`](../DEPENDENCIES.md)
- ADR 0001 (dependency adoption)
- `internal/api/router.go`, `internal/api/ratelimit_test.go`
