# RecoFlow — low-latency recommendation serving

A Go backend, Python/gRPC ranker, PostgreSQL event pipeline, and Redis cache.
Includes deterministic data generation, failure demos, baseline comparisons,
Prometheus/Grafana monitoring, and AWS ECS/Terraform deployment files.

This version uses a transparent weighted ranking function, not a trained ML model.
The engineering focus is correctness, concurrency, latency, and failure behavior.

## Verified local results

The Docker Compose deployment passed the end-to-end demo and all four dependency
failure checks on a MacBook Air. A 60-second local test achieved 500 requests/sec
with 2.76 ms p99 latency, no observed HTTP errors, no fallbacks, and no dropped
iterations. The optimized cache hit rate was 98.64% over 100 synthetic user IDs.
These are local, cache-heavy measurements, not cloud or production results.

See [benchmark results](docs/BENCHMARKS.md) for both measured load levels,
including the 100 requests/sec run where optimized p99 was slower.
See [resume wording](docs/RESUME.md) for claims supported by the completed work.
AWS configuration is included as an optional, undeployed scaffold.

## Start on your Mac in VS Code

1. Install **Docker Desktop** and open it. Wait for the engine to start.
   If you use Homebrew: `brew install --cask docker` then `open -a Docker`.
2. Extract this project and open the **recoflow** folder in VS Code.
3. Open Terminal → New Terminal and run:

```sh
bash scripts/start.sh
```

You need Python 3 for the demo script (`brew install python` if missing).
You do **not** need Go, PostgreSQL, Redis, protoc, or Python packages installed on
your Mac to run the Docker application. The first build downloads dependencies.
Allocate roughly 4 GB or more to Docker if its default memory limit is small.

The startup command builds the containers, seeds **100,000 content items and
10,000 synthetic users**, starts all services, and runs the end-to-end smoke test.
Look for `PASS`. This starts only local containers; it creates no AWS resources.
If port 8080, 15432, or 16379 is occupied, stop the conflicting local service first.

## Try the API

```sh
export RECO_TOKEN="$(python3 scripts/make_token.py)"
curl -s -H "Authorization: Bearer $RECO_TOKEN" 'http://localhost:8080/v1/recommendations?limit=20' | python3 -m json.tool
```

Change this user's preferences:

```sh
curl -s -X PUT http://localhost:8080/v1/preferences \
  -H "Authorization: Bearer $RECO_TOKEN" -H 'Content-Type: application/json' \
  -d '{"categories":[3,11]}'
```

Record a click (use a new event ID for each distinct logical event):

```sh
curl -s -X POST http://localhost:8080/v1/events \
  -H "Authorization: Bearer $RECO_TOKEN" -H 'Content-Type: application/json' \
  -d '{"event_id":"my-first-click","item_id":123,"kind":"click"}'
```

Repeat the identical event to see `duplicate: true`. Reuse its ID with a changed
payload to receive HTTP 409. If a submission times out, retry its **same** ID and
payload; a timeout does not prove the transaction rolled back.

Supported event types: `view`, `click`, `like`, `dismiss`. Categories are integers
1–20; preferences accept at most five unique categories. Recommendation limits
are 1–50. Tokens expire after one hour; generate a new token when needed.

## Run the checks

```sh
python3 scripts/demo.py
python3 scripts/failures.py
```

`demo.py` checks auth, validation, personalized responses, cache hits, duplicate
events, conflicting payload rejection, asynchronous feature updates, dismissal
filtering, and cache invalidation through profile revisions. It modifies only the
synthetic demo user. Run it without other writers to that user.

`failures.py` stops and restores ranker, Redis, worker, and PostgreSQL containers
to demonstrate fallback responses, uncached serving, durable backlog recovery,
and a clear 503 when the authoritative profile cannot be read. It uses graceful
service stops, not simulated machine crashes. It restores services in `finally`.

To inject a slow ranker instead of stopping it:

```sh
RANK_DELAY_MS=200 docker compose up -d --no-deps ranker
# Change preferences to create a cache miss, then request recommendations.
RANK_DELAY_MS=0 docker compose up -d --no-deps ranker
```

For Go and Python unit/integration tests, install Go 1.27.3+, then:

```sh
python3 -m venv .venv
source .venv/bin/activate
pip install -r ranker/requirements.txt
go test -race ./...
python3 -m unittest discover -s ranker -v
```

The database integration test is skipped unless `TEST_DATABASE_URL` points to a
**dedicated test database**. See `.github/workflows/ci.yml` for the native
PostgreSQL CI setup. Do not aim it at a database with production events: it runs
workers that consume pending events. The test leaves synthetic profiles/items.

## Measure the optimization

```sh
RATE=100 DURATION=30s USERS=100 bash scripts/compare.sh
```

This compares the same indexed database and scoring algorithm in two modes:

- **Baseline:** sequential candidate queries, no response cache or shared fills.
- **Optimized:** concurrent candidate queries, versioned Redis response caching,
  and per-process coalescing of concurrent fills for the same key.

Both modes use one batched gRPC ranking call. The comparison does not pretend
that batching or indexes were experimentally isolated. To isolate improvements,
add individual feature flags and repeat identical workloads.

Results land in `reports/baseline.json` and `reports/optimized.json`. The script
runs a warm-up first, keeps interaction writes disabled, and restores optimized
mode even if a benchmark fails. It does not erase the database.

Additional examples:

```sh
RATE=500 USERS=1000 DURATION=60s LABEL=larger docker compose run --rm load
RATE=100 USERS=100 EVENT_PERCENT=10 LABEL=mixed docker compose run --rm load
```

The k6 workload uses constant arrival rate. Compare p50/p95/p99 **together with**
successful requests, failures, fallback rate, cache hit rate, and dropped
iterations. Dropped iterations mean the generator did not deliver the intended
load. Increasing client concurrency is not the same as demonstrating higher
capacity. Increase rates gradually and record hardware/Docker CPU and memory.
The recorded results in `docs/BENCHMARKS.md` apply only to those workloads;
repeat the comparison before making claims about a different environment.
The mixed workload assumes the default 100,000-item seed.

## Monitor

```sh
docker compose --profile monitoring up -d
```

- Grafana: http://localhost:3000 — user `admin`, password `local-demo-only`.
- Prometheus: http://localhost:9090.
- Raw metrics: http://localhost:8080/metrics.

The provisioned RecoFlow dashboard shows request latency, throughput, error
statuses, cache behavior, result sources, and dependency latency. Labels avoid
per-user or per-item values. These are development credentials, and the ports
bind only to localhost. This version includes metrics, not distributed traces.

## Architecture and guarantees

The Go API retrieves a user's authoritative profile and revision from PostgreSQL.
The cache key includes user ID, profile revision, ranking version, and requested
result count. On a miss, it retrieves preferred, popular, and recent candidates,
deduplicates and filters dismissed items, then sends at most 300 candidates to
the ranker. Only successful personalized results enter Redis.

After a completed preference update, a newly started request reads the new
revision. An in-flight request may still complete using its earlier profile;
its cache entry cannot overwrite the new revision's entry. Derived popularity
changes from other users can remain cached for 12–18 seconds. Ranking uses wall
time for freshness, so scores can vary slightly across runs.

Events are acknowledged only after the insert commits. The worker claims one
pending event using `FOR UPDATE SKIP LOCKED`, locks its user's profile, changes
features/popularity, increments the profile revision, and marks the event
processed **in the same transaction**. A rolled-back transaction leaves the
event pending. Processing order across workers is not guaranteed to match arrival
order. Duplicate event IDs retain their original payload for retry checks.

The request budget is 150 ms; profile lookup has a 60 ms cap and ranking a 60 ms
cap within its parent deadline. Independent shared fills have a 120 ms lifetime
and separate capacity limit. A canceled waiter cannot cancel another waiter's
fill. Database connections, active handlers, ranker calls, and background fills
are bounded for recommendation serving. Limits and deadlines are initial engineering choices, not measured
SLOs. No automatic API retry storm is introduced on failures.

If the ranker fails, results use a local popularity ordering and are labeled
`fallback_ranker`. If candidate queries fail but a current profile is available,
a recent in-process popular-item snapshot may be used. If the profile cannot be
read, the API returns 503 instead of serving results that could violate the
user's dismissals. Readiness requires the database; liveness only checks the
process. The local deployment has one API, one ranker, one worker and single-node
databases; it does not claim high availability.

## Repository map

| Path | Contents |
|---|---|
| `cmd/recoflow` | API/worker/seed/token commands |
| `internal/server` | Auth, handlers, caching, retrieval, deadlines, metrics |
| `internal/db` | Schema, queries, event transactions, seed generation |
| `api/ranking.proto` | Shared Go/Python gRPC contract |
| `ranker` | Scoring service, generated bindings, tests |
| `scripts` | Startup, demos, failure checks, comparison, cloud publishing |
| `bench` | k6 constant-arrival-rate workload |
| `monitoring` | Prometheus and provisioned Grafana dashboard |
| `infra/aws` | ECS/RDS/ElastiCache/ALB/ECR Terraform configuration |

## AWS and completion status

The local implementation and demo/failure verification are complete. AWS is
optional and has not been deployed. Read [docs/AWS.md](docs/AWS.md) only if you
choose to create billable cloud resources later.
See [docs/BENCHMARKS.md](docs/BENCHMARKS.md) for the owner's native PostgreSQL
Docker results and [reports/VALIDATION.md](reports/VALIDATION.md) for the original
build-environment checks, which used a PostgreSQL-compatible validation runtime.
GitHub-hosted CI and AWS provider validation are not claimed as completed.

For a resume, describe only completed stages. Use measured workload-qualified
results instead of synthetic user counts presented as real adoption. Cloud
deployment files alone do not justify "deployed on AWS."

## Boundaries and next improvements

- Demo HMAC tokens use one shared secret and have no revocation/rotation service.
  Local gRPC is plaintext and must not be exposed publicly. No frontend is needed.
- The seeded catalog is immutable through the API; there is no item removal or
  moderation workflow. Dismissal history retains the most recent 200 distinct IDs.
- Event/receipt retention is unbounded. Add archival and a documented retry window
  before long-running operation. There is no queue poison-message isolation.
- Redis stores response caches only; database retrieval happens on misses. There
  is no shared candidate cache, cross-replica fill lock, Kafka, Kubernetes, ML
  training, model-quality evaluation, or tracing in this version.
- The API reads one indexed profile row even on a response cache hit. This is an
  intentional freshness tradeoff and a potential scaling bottleneck to measure.
- AWS initially places API/ranker/worker together in each replicated ECS task;
  separate ECS services are a later option for independent scaling.

## Stop

```sh
docker compose --profile monitoring down
```

The PostgreSQL volume persists. `docker compose down -v` permanently deletes local
data. No command in the local startup/demo/benchmark flow deploys to AWS.
