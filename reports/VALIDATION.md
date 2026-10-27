# Validation scope

## Owner's Docker verification — October 27, 2026

After the original build checks below, the owner successfully ran the full
Docker Compose application on a Mac with native PostgreSQL and Redis. The demo
and all four dependency failure checks passed. Local k6 comparisons at 100 and
500 requests/sec are recorded in [BENCHMARKS.md](../docs/BENCHMARKS.md), including
the lower-rate p99 regression. The token helper was renamed to `make_token.py`
to fix a standard-library module collision observed on Python 3.14.

The final packaging check verified the demo CLI, standard-library imports, token
generation, silent helper import and script syntax. It did not rerun the Mac's
Docker workload. AWS deployment and GitHub-hosted CI remain unverified.

## Original build-environment record

This bundle was prepared in a Linux amd64 environment. The normal deployment
target is Docker Compose on your machine, using native PostgreSQL and Redis.

## Executed here

- Go 1.27.3 compilation, `go test -race ./...`, and `go vet ./...`.
- Python ranker unit tests and compilation of all Python scripts.
- Bash and JavaScript syntax checks.
- Docker image manifest availability, including amd64 and arm64 variants.
- Parsing Compose, dashboard, and provisioning files; checking localhost bindings.
- Terraform's own HCL formatting/syntax check.
- The actual Go API, Python gRPC service, Redis 7.4.6 process, event worker, and
  PostgreSQL-compatible PGlite/WASM engine communicating over local TCP.
- End-to-end auth, personalized response, cache hit, event deduplication,
  conflicting payload rejection, feature update, dismissal filtering, revision
  invalidation, ranker outage/deadline, Redis outage, worker restart, and database
  outage behavior. See `demo.json` and `native-validation.json`.
- Database integration tests against PGlite, including concurrent workers and
  a check that each accepted event increments the profile revision once.

PGlite multiplexes connections onto a PostgreSQL/WASM engine. It is not a native
PostgreSQL deployment, so these results do not establish native lock contention,
disk durability, multi-host behavior, or production latency. The test harness uses
pgx's unprepared execution mode to suit that adapter; normal Compose uses pgx's
default prepared statements. Rerun CI or the provided integration test against
native PostgreSQL before making stronger claims.

## Not executed here

- Docker image builds and the complete Compose runtime.
- The GitHub Actions workflow on GitHub or native PostgreSQL service tests.
- AWS provisioning/deployment, RDS/ElastiCache behavior, or ALB failover.
- A production-scale performance study, soak test, or model-quality evaluation.
- Machine crashes, lost disks, or network partitions.

The included native harness uses graceful process termination for dependency
failures. Test names do not imply destructive cloud experiments. `failures.py`
contains the equivalent Compose checks for your local Docker deployment.

Terraform initialization and formatting passed. Provider-schema validation was
blocked because the AWS provider process failed to initialize its plugin
handshake in this environment. The exact output is in `terraform-validate.txt`.
Run `terraform validate` locally before planning; no schema-validation success
or cloud deployment is claimed.

Any `validation-baseline.json` / `validation-optimized.json` reports are short
**load-script validation runs against PGlite**, not results to quote as native
PostgreSQL/AWS performance. Run `scripts/compare.sh` with documented hardware,
duration, user distribution and load levels for project performance evidence.
