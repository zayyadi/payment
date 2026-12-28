# ADR 0001 — Adopt the approved testing & platform dependencies

- **Status:** Accepted
- **Date:** 2026-11-22
- **Deciders:** Engineering (3-person team)

## Context

`AGENTS.md` §8 lists an approved dependency set, and §4.6 mandates specific
testing tools (`testcontainers-go` with Postgres, `pgregory.net/rapid` for
property tests). Until now `go.mod` contained only the Postgres driver
(`pgx`), so the mandated tooling could not actually be used: there were no
property tests on the state machine, no Postgres integration tests, and the
unauthenticated webhook was unthrottled.

Adding a dependency normally requires an ADR plus a licence/maintenance/CVE check
and human approval (§8). These modules were already on the approved list, so this
ADR records the actual adoption and the exact justification for each.

## Decision

Add the following to the build and wire each into a concrete place:

| Module | Why now |
|---|---|
| `github.com/google/uuid` | Request-ID generation (`RequestID` middleware). |
| `golang.org/x/time/rate` | Rate-limit the unauthenticated Paystack webhook (§9.9). |
| `github.com/stretchr/testify` | Readable assertions in the new DB/property tests. |
| `pgregory.net/rapid` | Property-based tests for the ledger and state machine (§4.6). |
| `github.com/testcontainers/testcontainers-go` + `.../modules/postgres` | Real-Postgres integration tests (§4.6 forbids DB mocks). |

Licences: uuid BSD-3-Clause; x/time BSD-3-Clause; testify MIT; rapid
BSD-3-Clause; testcontainers MIT. All permited by §8 (no GPL).

## Consequences

**Positive**

- The state machine is now checked against an independent specification over the
  whole edge space, with shrinking on failure.
- The ledger is exercised against a real Postgres (migrations, append-only
  behaviour, reversals), not just the in-memory store.
- The webhook has a per-client throttle with bounded memory.
- Test-only dependencies (`testcontainers`, and its Docker/OTel transitive tree)
  do **not** appear in the production binary — the integration tests sit behind
  the `integration` build tag.

**Negative / costs**

- `go.mod` grows a large `// indirect` block from testcontainers. Mitigated by
  keeping all testcontainer imports inside `//go:build integration` files.
- `make test` still needs **no** container or database; only
  `make test-integration` does.
- The rate limiter is in-process, so it is per-instance, not global. Accepted for
  a single-instance v1; see `ROADMAP.md` §4.5.

## Alternatives considered

- **Stdlib-only rate limiting** (a hand-rolled token bucket): reinvents a subtle,
  well-tested algorithm; rejected.
- **`math/rand` + hex for request IDs:** works but is not UUID-shaped and needs
  manual uniqueness reasoning; rejected once `uuid` was available anyway.
- **A CI service container instead of testcontainers:** viable, but the ADR's
  sibling mandate in §4.6 names testcontainers and developers can run the same
  tests locally with Podman; chosen over a CI-only service container.

## References

- [`../DEPENDENCIES.md`](../DEPENDENCIES.md)
- [`../ROADMAP.md`](../ROADMAP.md) §4.3 (Testing), §4.5 (Security & abuse)
- ADR 0002 (chi router)
