# Changelog

All notable changes to this project are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project
adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- **Reserved Packet Identifiers and abandoned hand-backs, from MachMQTT
  v1.3.0.** The bridge page shows `machmqtt_packet_ids_reserved`,
  `machmqtt_delivery_handback_abandoned_total` and the `bindings_unread` reason of
  refused session resumes. A broker that predates them shows "—".
- **Shared messages returned, from MachMQTT v1.3.0.** The bridge page shows
  `machmqtt_shared_subscription_messages_returned_total`: shared messages given
  back to the group unsent because a member's send window stayed full. A broker
  that predates the counter shows "—".
- The bridge page shows the shared group consumers, their limit and the
  subscriptions refused at it (`nats.max_shared_groups`), and Wills dropped
  because 4 of their Client Identifier, or 256 MiB of Wills, were already
  waiting for a retry.

### Security
- **go-jose v4.1.9**, closing three reachable advisories `govulncheck` reported
  against v4.1.4: GO-2026-6813 and GO-2026-6812 (fixed in 4.1.5) and GO-2026-6810
  (fixed in 4.1.6). `govulncheck` v1.11.0 now reports no vulnerabilities for the
  default build and for `enterprise_integration`.
- **Built with Go 1.27.5**, with the Docker builder image pinned to the same
  release by digest, and `golangci-lint` v2.16.0 and `govulncheck` v1.11.0 in
  `scripts/verify.sh` and CI. Building from source with `GOTOOLCHAIN=local` now
  needs Go 1.27.5 or newer. Dependencies are updated, among them nats.go 1.56,
  nats-server 2.15.3 (the version the broker is tested against), modernc.org/sqlite
  1.64, golang-jwt 5.4, x/crypto 0.61 and go-ldap 3.4.15.
- **Reachable standard-library advisories closed.** `govulncheck` reported
  seventeen against Go 1.26.6 that the 1.27.5 toolchain fixes: GO-2026-6809
  (`crypto/x509` now refuses known compromised intermediate certificates;
  `govulncheck` traces it through the LDAP provider's StartTLS); ten across
  `net/http` (HTTP/2 server crash, memory and CPU exhaustion, HTTP/1 connection
  desynchronization, unbounded `Range` parsing), `net/textproto` and `crypto/tls`;
  and GO-2026-7052, GO-2026-7051, GO-2026-7049, GO-2026-7037 and GO-2026-6859 in
  `net/http` plus GO-2026-7039 in `mime/multipart`, traced through server
  start-up and the OIDC callback.
- **Every GitHub Actions dependency is pinned to an immutable commit SHA.** The
  CI and release workflows referenced floating tags such as `@v7` and `@v0`, so a
  moved or compromised tag would have run unreviewed code in the build — in the
  release workflow's case holding `contents: write`. Dependabot still proposes
  upgrades and rewrites the version comment alongside each SHA.
- **Filesystem paths are no longer settable through the cluster admin API**
  (CodeQL `go/path-injection`). `tls.ca_file`, `nats_conn.tls.ca_file` and
  `nats_conn.creds_file` name files on the dashboard host, and the resulting
  error was returned verbatim to the caller — so anyone holding the `admin` role
  (often an LDAP/OIDC-mapped identity with no shell on the host) could tell
  "permission denied" from "no such file" and enumerate the filesystem, or stall
  and OOM the process by naming a device file such as `/dev/zero`. These fields
  are now config-file-only: the stored value always wins and a request that tries
  to change one is rejected. Pin a custom CA over the API with the new inline
  `tls.ca_pem` instead. CA bundles must now be regular files of at most 1 MiB.
  A CA path is resolved to its PEM bytes once, in a trusted context — when the
  config file is loaded, and when a cluster row is read out of the store — so no
  request-derived config can reach the filesystem at all. Building a TLS pool
  from a path that was never resolved is now an error rather than a silent
  fall back to the system roots, which would have dropped a pinned CA.
- **A CA bundle that contains no usable certificates is now an error.** The
  monitoring-endpoint fetcher discarded `AppendCertsFromPEM`'s result, so a
  malformed `ca_file` installed an empty trust pool and every TLS connection
  failed later with an opaque verification error instead of at config time.
- **`GET /metrics` is no longer anonymous.** The endpoint discloses environment
  names, collector endpoint names, configured auth provider names, and runtime
  internals. It now requires either the new `metrics_token` (sent by the scraper
  as `Authorization: Bearer <token>`) or an authenticated dashboard session.
  `/livez` and `/readyz` remain open for probes. **Breaking for existing
  Prometheus scrapes** — configure `metrics_token`/`metrics_token_file` and set
  `authorization.credentials_file` on the scrape job.
- **Removed the default `admin`/`admin` credential.** The initial administrator
  password must be supplied explicitly, and the account is flagged
  must-change-password on first login.
- **Login rate limiter no longer fails closed at its key bound.** Reaching the
  tracked-key cap previously rejected every unseen client, so anyone able to vary
  their source address could lock all users out of logging in. The table now
  evicts expired and least-recently-active entries instead, and never evicts a
  key that is currently blocked (which would have reset its budget). Evictions
  are exported as `nats_dashboard_authentication_rate_limiter_evictions_total`.
- **Upgraded `react-router` 7.18.2 → 8.5.4**, clearing GHSA-qwww-vcr4-c8h2 (high:
  RSC-mode CSRF bypass). The lockfile had been pinned inside the affected range.
  A transitive `brace-expansion` advisory in the lint toolchain was also cleared;
  `npm audit` now reports zero vulnerabilities.
- **Patched flagged Go dependencies** — `klauspost/compress` 1.18.6 → 1.18.7
  (GO-2026-5841) and `Azure/go-ntlmssp` 0.1.0 → 0.1.1 (GO-2026-5543). Neither is
  reachable from this codebase, but `go-ntlmssp` sits in the LDAP dependency
  path. One advisory remains outstanding with no upstream fix available:
  GO-2026-5932 in `golang.org/x/crypto`, which `govulncheck` confirms is not
  called by this module.

### Added
- **Retained messages not loaded are shown (MachMQTT v1.3.0).** The bridge detail
  page shows amber while a broker has not loaded its stored retained messages.
- **A broker that needs a restart to use JetStream is shown (MachMQTT v1.3.0),**
  in amber on the bridge detail page.
- **Subscription load and limits (MachMQTT v1.3.0).** The bridge detail page shows
  the queue, busy workers and size of the pool that serves SUBSCRIBE and
  UNSUBSCRIBE (amber while packets wait and every worker is busy), connections
  shed by that pool and by re-authentication, consumer changes and deletes given
  up, consumer deletes not tracked, and retained messages refused for a limit (amber).
- **A broker that has fenced itself is shown as such (MachMQTT v1.3.0).** The overview
  and bridge detail pages carry a red *Fenced* badge, and the detail page shows the
  fence state and how often the broker has fenced. The fixture follows the broker's
  help texts.
- **NATS limit metrics from MachMQTT v1.2.1.** The bridge detail page shows whether
  the connected NATS server meets the broker's minimum version (an amber
  *Unsupported* chip when it does not: the broker keeps serving) and each
  JetStream stream's consumer limit, with an unset limit shown as *unset* and
  MaxInt32 as *unlimited*.
- **Token revocation, licence-lapse and NATS-close metrics from MachMQTT v1.2.1.**
  The bridge detail page shows the revoked-token list (entries, malformed
  entries, sweep failures, and the active/synced pair behind a red banner that
  appears only when a list is expected and has not loaded: with JetStream
  disabled both read 0, which is configuration, not a fault), the new
  *Token Revoked* authentication-failure reason, clients disconnected because
  their own per-client NATS connection closed, a banner naming each licensed
  capability still running after its licence stopped granting it, and the
  broker's *Unknown Metric Reason* canary (red when non-zero). The fixture's help
  text for four existing families is refreshed from the broker.
- **Completed-delivery ledger metrics from MachMQTT v1.2.1.** The bridge detail
  page shows how many completed QoS 1/2 delivery records the broker holds and how
  many it dropped early because `mqtt.max_completed_delivery_records` was full.
  The evicted count is expected to be zero and is flagged, in amber with a
  warning marker and screen-reader text, when it is not: a dropped record lets a
  JetStream redelivery of an acknowledged message reach the client as a
  duplicate, which a QoS 2 client cannot detect. A broker that predates the
  ledger reports neither value, and both show as "—" rather than a healthy 0.
- **Shared-subscription released counter from MachMQTT v1.2.1.** The bridge detail
  page shows `machmqtt_shared_subscription_messages_released_total`: shared
  messages a member held unacknowledged when its connection ended, which go back
  to the group and reach a member again after `nats.consumer_ack_wait`. It is
  plain, not an anomaly; a sustained rate means members disconnect while holding
  work. A broker that predates the counter shows "—".
- **Will-restore outcomes from MachMQTT v1.2.1.** The Will Messages section shows
  `machmqtt_will_restore_total` by outcome: stored wills an instance's restore
  passes (at start-up, and when an instance is found dead) claimed for publishing (`fired`; see
  `machmqtt_will_published_total` and `machmqtt_will_dropped_total` for what
  became of it), re-armed, left to a running owner (`owner_live`), left because
  the owner could not be asked (`owner_undetermined`), or found already taken
  (`not_claimed`). Only `owner_undetermined` carries a warning marker when above
  zero, because it means a due will stays unpublished; `not_claimed` is expected
  when several instances start together. A broker that predates the counter
  shows "—".
- **SCRAM refusals and outbound control-reserve use.** The Metrics tab shows
  `machmqtt_scram_sessions_refused_total` (SCRAM exchanges refused with CONNACK
  0x89 because the session table was full) beside the SCRAM sessions gauge, and
  `machmqtt_outbound_control_reserve_used_total` (replies queued from the fixed
  control reserve because a client's data queue was full) beside the outbound
  queue counters. Both carry a warning marker when above zero: sustained growth in
  refusals means a flood of half-open exchanges or a cap below
  `mqtt.max_connections`, and reserve
  use means a client is draining slowly, not necessarily that it stopped. A broker
  that predates either counter shows "—".
- **Subscription-replace loss and duplicate counters.** The Session & Consumer
  Persistence section shows `machmqtt_replace_owed_unconfirmed_total`
  (core-push-to-durable subscription replaces whose wait for the old
  subscription to deliver what it had queued ended in a broker panic, a possible
  loss under MQTT 5.0 section 3.8.4; a slow drain is not counted) and
  `machmqtt_replace_overlap_dedupe_overflow_total` (messages delivered while a
  replace's duplicate-suppression set was full, so a duplicate is possible but
  nothing is lost). A possible loss carries the critical marker when above zero,
  a possible duplicate the warning marker. A broker that predates either counter
  shows "—".
- **Session resume, persistence, sweep and shared-group counters.** The Metrics
  tab shows the remaining MachMQTT v1.2.1 snapshot fields. Lost messages and
  lost session changes (resume messages lost, changes acknowledged before they
  were saved, handovers without the latest state, unfinished teardowns, takeover
  release timeouts, abandoned Clean Start discards) carry the critical marker
  above zero. Unproven resume losses, owed and refused discards, refused or
  failed resumes, and sweeps or shared groups left because the store did not
  answer carry the warning marker. Routine outcomes are plain. A new Session
  Sweep & Shared Groups section holds the sweep and group rows. Message stream
  headroom is critical below the NATS max payload (NATS's 1 MiB default when the
  value isn't known) and "—" when no limit is set. A broker that predates a
  field shows "—".
- **Anomaly rows no longer rely on colour alone.** Every metric the page tints
  amber or red now also carries a warning marker and screen-reader text.
- **Distinct bridge readiness states** — a broker whose `/readyz` answers 503
  with a state body is no longer treated as unreachable: `draining`,
  `jetstream-degraded` and `not ready` are parsed, kept by discovery, counted as
  reachable, and rendered as amber badges (with a banner explaining that a
  JetStream-degraded broker still serves MQTT). New relay endpoint
  `GET /api/environments/{env}/mqtt/{bridge}/readyz`.
- **License status severity** — `tampered` and `expired` render red with a
  banner, `grace` amber, `valid` green.
- **Fleet freshness** — every fleet entry carries `last_seen` (push receipt,
  connz snapshot, or probe time); stale cards are flagged in the UI. Push
  bridges now report real in/out byte rates derived from pool-slot byte deltas.
- **Honest connection totals** — `/connz` reports the server-reported total and
  a `truncated` flag when the per-server fetch cap was hit; the Connections page
  says "showing first N of M" instead of presenting the cap as the total. The
  subscriptions detail path carries the same flag.
- **Full MachMQTT v1.2 metrics parity** — `MQTTMetrics` now mirrors the broker's
  metrics snapshot field-for-field on both ingestion paths. New on the collector:
  the license, I/O-reactor and NATS-connection-pool groups (including per-slot
  publish backlog and message counts) as nested objects; per-source cluster HMAC
  verification failures; raw histogram bucket arrays for all eight latency
  histograms; the `suback_rejected_by_reason` code map; the `qos2_sync_persist`
  histogram; and the new counters and gauges for peak connections, memory-budget
  rejections, hook panics/vetoes, `$SYS` tree publishes and spoof blocks, inbound
  byte volume, credential-expiry disconnects, mTLS identity fallbacks, WebSocket
  protocol violations, will/retain persistence failures, will and subscribe
  verification failures, lease revision regressions, cluster heartbeat publish
  failures, session-persist panics, OAuth2 token-cache evictions, and the
  credential-lockout tracker size.
- **Parity with the v1.2 tag tip** — the four counters the broker added after
  the previous sync: `outbound_over_ceiling_sweeps` and
  `outbound_evict_no_candidate_sweeps` (the aggregate outbound-memory backstop's
  diagnostic pair), `topic_levels_exceeded` and `qos2_await_rel_expired` (the
  topic-depth and PUBREL-timeout resource policies). All four render on the
  bridge Metrics tab.

### Changed
- The bridge `/metrics` parser now resolves Prometheus label escapes (`\\`, `\"`,
  `\n`), matches label keys whole (so `instance_id` no longer matches
  `source_instance_id`), accepts every exposition float form for counters
  (`1e+06`, `1.5`), and ignores an optional trailing sample timestamp.
- **A new label value on a curated family is no longer dropped.** Every
  label switch in the bridge `/metrics` parser now routes an unrecognised
  value (a `reason=` the broker added after this build, say) into `uncurated`
  under `family{label="value"}`, the same capture unknown families already
  get. Previously such a series fell through the switch and vanished, so a
  broker-side addition read as "never happened" on the dashboard.
- Drained bridges stay on the fleet as **Draining** (with their live session
  counts) until their metrics publishes stop, instead of vanishing the moment
  the drain begins.
- MQTT fleet trend charts aggregate one point per time bucket across bridges
  (sum of per-bridge bucket averages) instead of drawing every bridge's row on
  one line.
- Fleet listing cost no longer scales with viewers: the response body is cached
  per environment, and probes of configured-but-undiscovered bridges run in the
  background (single-flight, bounded timeout) so an unreachable bridge cannot
  stall the fleet page. A configured bridge whose broker reports a different
  instance name merges into the discovered entry instead of double-counting.

### Fixed
- Changing your password sent two `Set-Cookie` headers, one carrying a session
  invalidated by the password change itself. Only the fresh session is issued
  now, and a failure to re-issue reports 500 instead of silently logging the
  user out.
- Schema migrations ran through three overlapping paths: the versioned ledger,
  an unconditional users-schema pass on every boot, and inline DDL that
  duplicated migrations 2-4. All schema changes now live in the single numbered
  ledger, including the previously unversioned `clusters` table and the
  `mqtt_bridge_metrics` gauge columns.
- `/metrics` formatted its response to the network while holding the mutex every
  request handler needs, so a slow scraper stalled the server. Counters are now
  snapshotted under the lock and formatted after releasing it.
- The subscriptions single-flight fetch ran on the winning caller's request
  context, so one client disconnecting cancelled the shared fetch and cached the
  empty result for a full TTL. It now runs on a detached, separately bounded
  context.
- Auth middleware returned 401 for database failures, logging every user out
  during a transient outage; genuine "user not found" is still 401, other errors
  are 500 and logged.
- `NewMetricsWriter` took `any` and panicked at runtime on an unsupported
  source; the union is now enforced at compile time.
- The OIDC flow cookie hardcoded `Secure`, breaking the callback binding check
  on `http://` deployments; it is now derived from the configured public URL.
  The flow-expiry sweep is amortized rather than scanning every entry per login.
- `scripts/test-mutation-go.sh` defaulted its baseline to `HEAD`, so a clean
  checkout produced an empty diff and reported success without mutating
  anything. It now defaults to the merge base and fails on an empty diff.
- Frontend mutation testing no longer excludes `StringLiteral` mutants, which
  had been hiding role- and path-string mutations in the auth-critical files.
- A data race in the bridge cache: the fleet read path mutated cached metrics
  under a read lock while API handlers marshalled the same structs. Envelope
  fixups now happen once at ingest; cached messages are immutable.
- Link health for the metrics subscriber and the `$SYS` collector reported
  "connected" whenever a client existed, even while NATS was unreachable.
- NATS server rate computations clamp counter resets, so a server restart no
  longer writes large negative rates into charts and stored history.
- Subscription callbacks are panic-contained and the initial subscribe retries
  with backoff instead of dying permanently.

### Security
- Content-Security-Policy `connect-src` no longer allows WebSocket connections
  to arbitrary hosts; the data directory (SQLite with credential material) is
  created and re-secured as `0700`; requires Go 1.26.5 (crypto/tls fix for
  GO-2026-5856 — govulncheck reports zero reachable vulnerabilities).

## [1.0.0] - 2026-07-13

First stable release. Read-only monitoring for NATS clusters and MachMQTT
bridges, with a Go backend, an embedded React UI, SQLite-backed time series, and
live updates over WebSocket.

### Added
- **NATS monitoring** — cluster overview, per-server `varz`, connections
  (`connz`), routes, gateways, leaf nodes, subscriptions (`subsz`), JetStream
  (`jsz`), and accounts (`accountz`), plus a force-graph topology view with
  persisted node/camera positions.
- **`$SYS` collection with permanent HTTP-poll fallback** — when a cluster is
  configured with `nats_conn` + `sys_collection`, server stats are collected
  from `$SYS` events (with a request/reply bootstrap so the first poll is never
  blank); collection automatically falls back to the HTTP monitoring endpoints
  when `$SYS` is unavailable and resumes when events return.
- **MachMQTT bridge monitoring** — fleet overview, per-bridge connections,
  NATS/pool/license diagnostics, and time-series metrics, sourced from the
  bridge's NATS metrics push (`<prefix>.metrics.>`) with connz-scan HTTP
  discovery as a fallback while push is warming up or unavailable.
- **MachMQTT admin actions** (admin role) — kick client(s), drain/undrain, and
  reload, gated by an explicit action allowlist and audited.
- **Cluster management** — create/update/delete monitored clusters from the
  admin UI; secrets (bearer tokens, NATS credentials) are never returned in API
  responses.
- **Config-driven cluster seeding** — an `environments:` block in the config
  file is idempotently seeded into the database on startup (matched by name;
  existing clusters are never overwritten), so `docker compose up` polls the
  configured servers with no manual step.
- **Time-series metrics** — env/server/bridge history in SQLite with configurable
  retention, served to trend charts with server-side downsampling.
- **Authentication** — session-cookie auth (`HttpOnly`, `SameSite=Strict`),
  bcrypt password storage, a per-IP login rate limiter, and a forced
  password-change flow for the bootstrap admin.

### Security
- Sessions are revocable: JWTs carry a token version that is re-checked against
  the database on every request, so logout, password change, and account
  deletion invalidate outstanding sessions, and role changes take effect
  immediately.
- The forced password change for the bootstrap `admin` account is enforced
  server-side (not only in the UI).
- Auto-discovery only sends a cluster's admin token to loopback, configured, or
  operator-listed (`mqtt_discovery.trusted_hosts`) addresses — never to an
  arbitrary discovered host.
- NATS connection URLs are credential-redacted before logging; cluster and NATS
  secrets are stored at rest in the local database and should be protected
  accordingly (see the deployment guide).
- Login timing is equalized against username enumeration, per-account lockout
  complements the per-IP limiter, a minimum password length is enforced, and the
  app warns at startup when `secure_cookies` is disabled.

### Reliability & performance
- Every collector goroutine recovers from panics, so a fault in one cluster's
  collection cannot crash the process; goroutines are joined on shutdown.
- Bridge diagnostic reads are served from the cached NATS-push snapshot before
  falling back to a live fetch, with a short-lived cache for the remaining live
  reads, so dashboard viewers don't amplify load on monitored bridges.
- Retention pruning runs off the metrics-ingestion path, per-server subscription
  fetches run concurrently, time-series queries are point-bounded, and SQLite
  uses `synchronous=normal` with a bounded connection pool and incremental
  `auto_vacuum` (freed space is reclaimed after retention pruning).
- A WebSocket client that stays backed up (a stalled or backgrounded viewer) is
  force-closed after a sustained run of dropped messages so the browser
  reconnects and resyncs, rather than showing permanently-frozen data.
