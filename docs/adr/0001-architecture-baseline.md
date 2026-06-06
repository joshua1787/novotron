# ADR 0001: Architecture Baseline

Date: 2026-06-05
Status: Accepted

## Context

Novotron AI is a self-hosted, offline-first restaurant operations platform. The
system must support tenant isolation, append-only financial records, local POS
continuity during network loss, deterministic leakage rules, validated AI
summaries, and production deployment to a Linux VPS.

This ADR records the baseline stack and non-negotiable operating rules from
`NOVOTRON_AI_CODEX_MILESTONES.md`. Future deviations from these decisions require
a new ADR before implementation.

## Decision

- Backend: Go latest stable, modular monolith, with `cmd/api`, `cmd/worker`, and
  `cmd/migrate`.
- HTTP: stdlib-first HTTP; `chi` is allowed when routing complexity warrants it.
- Database: PostgreSQL 16+, migrations via goose, typed queries via sqlc.
- Event and job bus: PostgreSQL only, using an `outbox` table and `jobs` table
  with `SELECT ... FOR UPDATE SKIP LOCKED`.
- External broker rule: no NATS or Redis until a measured bottleneck is recorded
  in a later ADR.
- Outbox reliability: the database is the source of truth. Outbox rows are
  dispatched to consumer jobs with a durable `outbox_dispatches` idempotency
  record, and poison jobs are moved to `DEAD` with a `job_dead_letters` record
  for alerting and operator follow-up.
- Object storage: MinIO using the S3 API.
- Reverse proxy and TLS: Caddy with automatic Let's Encrypt certificates.
- Mobile and desktop client: Flutter with Drift over SQLite for local storage.
- AI: pluggable gateway, default provider Anthropic Claude Haiku, with a fully
  deterministic fallback path.
- Observability: Loki and Grafana for logs first, Uptime Kuma for uptime,
  GlitchTip for errors, and optional OpenTelemetry traces.
- Containers: Docker and docker-compose for development and production overlays.

## Global Rules

| Rule | Rationale |
| --- | --- |
| Append-only money | Financial records must preserve auditability; corrections are new reversal events, never destructive updates. |
| Tenant safety | Every tenant table uses `org_id` and Postgres RLS so cross-tenant leakage is blocked at the database boundary. |
| AI never concludes | AI may summarize deterministic numbers, but must not assert theft, fraud, guilt, or unsupported conclusions. |
| Offline-first | The POS must complete sales without network access, then sync idempotently when connectivity returns. |
| Secrets stay out of git | Secrets belong in env or secret stores; committed examples must contain placeholders only. |
| Deterministic tests | Tests must not depend on network, wall-clock time, or live AI so failures are reproducible. |
| Every step ships green | From M0.4 onward, `make ci` must pass before a milestone is committed. |

## Consequences

- The first database migrations must include tenancy, RLS, append-only eventing,
  and outbox/job primitives because these are expensive to retrofit safely.
- The backend can scale as a modular monolith first, keeping operational burden
  low for a one-person team while preserving clear module boundaries.
- The system avoids extra runtime infrastructure until evidence justifies it.
- AI integration remains optional at runtime because deterministic rules and
  fallback narratives are the source of truth.
- A broker such as NATS or Redis is deliberately deferred. Today the workload is
  single-cluster, tenant-safe ordering matters more than raw throughput, and
  Postgres already participates in the same transaction boundary as events,
  alerts, and jobs. Promoting to an external broker is appropriate only after
  production metrics show sustained queue lag or lock contention that cannot be
  fixed with indexes, batching, or worker concurrency.

## Review Triggers

- Postgres outbox or jobs polling becomes a measured production bottleneck.
- Queue depth remains above the configured SLO for more than one business peak
  after worker concurrency and batch-size tuning.
- Outbox dispatch lock waits or dead tuples materially affect API write latency.
- A new integration requires fan-out, delayed delivery, or cross-region
  messaging semantics that Postgres polling cannot provide cleanly.
- The mobile sync model cannot meet offline sales or conflict-resolution needs.
- Compliance, billing, or deployment requirements force a stack change.
- A proposed dependency adds a new required production service.
