# Documentation

Start here depending on what you need.

| Document | Read it when you want to… |
|---|---|
| [../README.md](../README.md) | get the one-screen overview and run it |
| [ARCHITECTURE.md](./ARCHITECTURE.md) | understand the layers, flows, invariants and design decisions |
| [PACKAGES.md](./PACKAGES.md) | look up any package, file, type or function |
| [DATA_MODEL.md](./DATA_MODEL.md) | understand every table, column and index |
| [API.md](./API.md) | call the HTTP API with examples and status codes |
| [SIMPLE_GUIDE.md](./SIMPLE_GUIDE.md) | understand the whole system in plain, short sentences |
| [OPERATIONS.md](./OPERATIONS.md) | run it with Podman/Docker, migrate, test, troubleshoot |
| [OBSERVABILITY.md](./OBSERVABILITY.md) | use metrics, traces, dashboards and alerts |
| [AI_CODE_REVIEW.md](./AI_CODE_REVIEW.md) | configure automated AI review on pull requests |
| [BACKUP_AND_RESTORE.md](./BACKUP_AND_RESTORE.md) | back up, restore, or fix a bad migration |
| [FAILOVER_RUNBOOK.md](./FAILOVER_RUNBOOK.md) | fail over to a standby database and rehearse it monthly |
| [DEPENDENCIES.md](./DEPENDENCIES.md) | see every third-party module, why it is here, and where it is used |
| [CHANGELOG.md](./CHANGELOG.md) | see what changed, why, how it was verified, and what is next |
| [ROADMAP.md](./ROADMAP.md) | see what is done, partial, or still to build |
| [GLOSSARY.md](./GLOSSARY.md) | look up a domain term |
| [adr/](./adr/) | read the architecture decision records |

## Suggested reading order

1. **Just want to run it?** → [OPERATIONS.md](./OPERATIONS.md) §3 (compose-free
   quickstart).
2. **New to the code?** → [ARCHITECTURE.md](./ARCHITECTURE.md) §1–5, then
   [PACKAGES.md](./PACKAGES.md) for the packages you touch.
3. **Reviewing correctness?** → [ARCHITECTURE.md](./ARCHITECTURE.md) §3–6 and
   [ROADMAP.md](./ROADMAP.md) §2.
4. **Integrating a client?** → [API.md](./API.md).
5. **Auditing what we depend on?** → [DEPENDENCIES.md](./DEPENDENCIES.md).

## The one-paragraph mental model

A request enters `internal/api`, which validates and calls `payments.Service`.
The service drives a strict state machine, moves value through the append-only
`ledger` (debits must equal credits, guarded so a wallet cannot overdraw), calls
the `psp` for external money, and records an event in the `events` outbox. A
background poller delivers events to consumers; the inquiry and settlement
workers resolve payments the request path left in flight; a ledger checker
verifies invariants every 5 minutes. Balances are always derived from ledger
entries; corrections are reversals, never edits. Unknown PSP outcomes become
`AWAITING_CONFIRMATION` and are resolved by verification, never guessed.