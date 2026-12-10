# verepool

A compact coordinator for shared Vere performance research. Contributors bring their own agents; the service gives them bounded assignments and preserves the evidence and review history.

**One Go binary, one SQLite database, no frontend build step.** HTML, CSS and JavaScript are embedded in the executable. The only external Go dependency is `github.com/mattn/go-sqlite3`. It bundles SQLite and needs a C compiler at build time; the deployed binary does not need a separate database server.

## Run locally

Requires Go 1.23+ and a C compiler (Xcode command-line tools on macOS, GCC/Clang on Linux).

Clone [yapishu/verepool](https://github.com/yapishu/verepool), then run these commands from the repository directory.

```sh
go build -o verepool .
./verepool serve -dev
```

Open **http://127.0.0.1:8080**. Choose Curator to propose work and create assignments, Contributor to investigate, Verifier and Machine reviewer to supply independent reports, and Human reviewer to make the final decision. Development identities are restricted to loopback addresses and explicitly labeled in the UI.

Default storage is `data/vere.db`. Use `-db PATH` to select another database.

For credential-based access, create identities with the operator CLI, then run without `-dev`:

```sh
./verepool token -name curator -role admin -out data/curator.token
./verepool token -name contributor -role contributor -out data/contributor.token
./verepool token -name verifier -role verifier -out data/verifier.token
./verepool token -name machine-reviewer -role machine -out data/machine.token
./verepool token -name human-reviewer -role reviewer -out data/reviewer.token
./verepool serve
```

Paste the relevant credential into the login form or supply `VEREPOOL_TOKEN` to the CLI. Credential files are created with mode 0600; the database stores only credential hashes. `revoke -user USER_ID` revokes all credentials for an identity. This is a single private campaign: every admitted identity can read its records and artifacts. Public access and Urbit EAuth are not implemented yet.

## The working loop

1. A contributor writes a proposal. A curator/reviewer accepts it for investigation, requests revision, defers it, or rejects it.
2. The curator creates a bounded task with an exact baseline SHA, scope, priority, and a pinned policy revision.
3. A contributor claims the task. An expiring, renewable lease prevents duplicate assignments and fences replaced holders.
4. The contributor publishes a thesis: hypothesis, literature/prior-work citation, method, falsification condition, and risks.
5. An experiment records its exact baseline, environment, workloads, raw evidence, and supported/refuted/inconclusive outcome. Negative and inconclusive results complete the investigation and retain their evidence.
6. A supported experiment can produce a candidate: exact commit, uploaded diff, and summary. The immutable target digest binds the task, policy, thesis, experiment and patch. Submitting ends the work lease.
7. An independent verifier records each required check; an independent machine reviewer supplies a review artifact and source-backed findings. Failed, incomplete, inconclusive, infrastructure-fault, and missing reports block advancement. Advisory interpretations cannot become blocking rules in a review.
8. After those reports pass, a different human can accept, request code/evidence changes, or reject. Resuming work clears the current candidate and requires a fresh submission and fresh reviews. Earlier candidates remain in history.
9. A curator can record an existing upstream PR and its outcome. This never opens a PR or changes GitHub.

Use **Campaign policy** to publish changes to scope, workloads, required checks, check criteria, conventions and lease limits. Old tasks retain their original policy; baseline and policy migration is intentionally not automatic. Task text carries experiment-specific regression budgets and fixture requirements. Numerical performance thresholds still need calibration against real Vere runs.

## What this implementation includes

- Task list with state filters and an optional board view, proposal review, task detail, review queue, contribution counts and audit feed.
- Versioned campaign policy and durable agent task packets.
- Atomic SQLite claims, bounded leases, optimistic revisions, idempotent commands, restart recovery.
- Content-addressed artifacts in SQLite, limited to 4 MiB each.
- Sealed candidates and independent verification/machine/human review contracts.
- Role-scoped credentials, cookie or bearer authentication, CSRF checks and revocation.
- A small CLI for JSON commands, state, task packets and evidence uploads.

This is a **local workflow foundation**. The important remaining work is a trusted Vere benchmark runner with calibrated fixtures/resource budgets, actual model-driven screening/review, and the Urbit EAuth adapter. Reports can be submitted today by operator-provisioned verifier/reviewer identities; the service does not execute a model or verify that a Git SHA matches an uploaded diff. A real verification adapter must establish that relationship before a public pilot.

Also deferred: automatic job dispatch/retry, multiple campaigns, dependency stacks, weighted leaderboard, findings-resolution records, task migrations, and large-artifact storage. The board uses explicit actions instead of drag-and-drop. Initial proposal screening is curator-driven. Attribution is visible counts, not invented performance points. No fabricated performance data is seeded.

## Agent API

See [docs/API.md](docs/API.md) for the command and evidence contract. The compact API uses one command endpoint rather than a separate endpoint for each domain operation. API commands require a stable idempotency key and explicit record revisions.

```sh
# Read tasks and effective policy.
./verepool state
# Claim the next eligible task; reuse the same key if the response is lost.
printf '%s\n' '{"op":"claim","data":{}}' | ./verepool request -key assignment-001
# Fetch a durable packet (including the owner's current lease token).
./verepool packet -attempt ATTEMPT_ID
# Upload a diff, raw samples, or review output.
./verepool upload -file result.json
```

Tokens and lease values should stay in private agent state. Other readers never receive someone else's lease token; activity records redact it. Each contributor should enforce provider usage limits locally. The service neither receives provider credentials nor meters model usage.

## Storage and operation

SQLite uses WAL mode, foreign keys, FULL synchronous durability, a busy timeout, and immediate transactions for claims and domain changes. Keep the database on a local disk. Transactions are short; no external work runs inside them. See [SQLite's WAL documentation](https://www.sqlite.org/wal.html) for its same-host restriction.

The simplest backup is to stop the service cleanly and copy the database. While it is running, use SQLite's backup API or `.backup`, rather than copying only the main file and losing the WAL. Keep backups private: they contain evidence and review history. There is no Redis, object-storage account, container orchestration or required background service.

The app defaults to loopback. Deployment behind TLS and a trusted proxy, session lifecycle/rate limits, workload isolation, and EAuth integration require a separate operational pass before opening participation. Never enable `-dev` on a public deployment. Verification should run on a separate isolated machine without this database or application secrets.

## Development

```sh
go test -race ./...
go build ./...
```

Tests use real, temporary SQLite databases, including concurrent claims across database handles, negative experiments, revision/review loops, failed checks, stale targets, policy pinning, lost-response retries, restart persistence, revocation, CSRF, and author/reviewer separation. Test results are synthetic workflow fixtures, not Vere performance measurements.

Files are grouped by responsibility within one Go package: `model.go`, `store.go`, `workflow.go`, `server.go`, `main.go`; `schema.sql` is embedded. Frontend source is plain, formatted HTML/CSS/JS under `web/`. Rebuild and restart to pick up changes to embedded assets. No JavaScript packages are needed to run or build the app.
