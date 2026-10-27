# Local verification results

Recorded October 27, 2026 from the owner's terminal output. These are measured
results from Docker Compose on a MacBook Air, using native PostgreSQL and Redis.
Docker reported 10 available CPUs and approximately 7.57 GB memory capacity;
those are resource limits, not measured peak utilization. Chip and host RAM were
not recorded. The load generator and services shared the same computer.

## Workload and comparison

k6 constant-arrival-rate workload; 20 recommendations per request; 100 synthetic
user IDs; no interaction writes during measurement. The comparison script runs
a 10-second warm-up before each measured run. Synthetic users are not concurrent
users or real adoption. The 500 requests/sec run used at most three active VUs;
50 VUs were preallocated, with a configured maximum of 300.

Both modes use the same indexed data and one batched gRPC ranking call.
Baseline uses sequential candidate retrieval without response caching or shared
fills. Optimized mode uses concurrent retrieval, Redis response caching and
per-process request coalescing. This compares the combined configuration; it
does not isolate the causal contribution of any one optimization.

| Requested rate | Duration per mode | Baseline p99 | Optimized p99 | Optimized cache hit rate | HTTP errors / fallbacks / dropped iterations (both modes) |
|---|---|---|---|---|---|
| 100 requests/sec | 30 seconds | 4.97 ms | 8.51 ms | 93.14% | 0 / 0 / 0 |
| 500 requests/sec | 60 seconds | 9.93 ms | 2.76 ms | 98.64% | 0 / 0 / 0 |

At 500 requests/sec, the optimized run completed 30,001 requests, averaging
500.02 requests/sec. Median HTTP duration was 0.394 ms, p95 was 0.616 ms, mean
was 0.458 ms and maximum was 15.763 ms. All 60,002 configured checks passed.
There were 29,592 cache hits and 409 misses.

The p99 reduction at 500 requests/sec was approximately 72%. At 100 requests/sec,
optimized p99 was approximately 71% worse. Each row is a single comparison;
there are no repeated-run confidence intervals, capacity ceiling, or explanation
proven for the lower-rate regression. Cache-heavy reads do not establish ranking
capacity under cache misses, mixed read/write performance, or recommendation
quality. HTTP duration excludes connection setup; this local run used no TLS.

## Functional and failure checks

The owner reran `python3 scripts/demo.py` after renaming the token helper to
`make_token.py`. Status: PASS, timestamp 2026-10-27T06:27:34Z.

Verified authentication, input validation, personalized recommendations, unique
items, response caching, durable event acceptance, duplicate recognition,
payload conflict rejection, worker feature updates, dismissal filtering and
cache revision invalidation. One event became visible in 0.122 seconds. This is
a single observed event, not an event-processing latency percentile or SLA.

`python3 scripts/failures.py` reported:

| Scenario | Observed behavior |
|---|---|
| Ranker unavailable | Popularity fallback, with no personalized-result claim |
| Redis unavailable | Uncached response |
| Worker restart | Durable backlog processed after restart |
| Database unavailable | Request fails closed without authoritative profile |

These tests gracefully stop and restart dependencies. They do not establish
behavior under disk loss, network partitions, abrupt host crashes or multi-AZ
failover. The local system is not a highly available deployment.

## Evidence and reproduction

The owner's raw reports remain on their Mac under `reports/100rps/`,
`reports/500rps/`, `reports/demo.json` and `reports/failures.json` where saved.
This bundle contains a transcription of the shared measurements, not fabricated
raw k6 files. Original `validation-*.json` files in this bundle are separate
PGlite-based load-script checks and must not be substituted for these results.

To reproduce, run each comparison and copy its reports before the next run:

```sh
RATE=100 DURATION=30s USERS=100 bash scripts/compare.sh
mkdir -p reports/100rps
cp reports/baseline.json reports/optimized.json reports/100rps/
RATE=500 DURATION=60s USERS=100 bash scripts/compare.sh
mkdir -p reports/500rps
cp reports/baseline.json reports/optimized.json reports/500rps/
python3 scripts/demo.py
python3 scripts/failures.py
```

No rerun is required merely to install the documentation update. AWS deployment,
cloud benchmarking and GitHub-hosted CI execution remain unverified.
