# RecoFlow — Low-Latency Recommendation Serving Platform

- Built a distributed recommendation platform in Go and Python using gRPC, PostgreSQL, and Redis, implementing parallel candidate retrieval, batched ranking, and revision-based cache invalidation.
- Achieved 2.76 ms p99 latency at 500 requests/sec in a 60-second local load test with zero HTTP errors; validated dependency fallbacks, retry-safe event processing, and recovery after worker restarts.

## Interview context

The benchmark was cache-heavy (98.64% hits) with 100 synthetic user IDs, a
read-only workload, and services and load generator on one Mac. The 500 RPS
comparison showed a 72% p99 reduction, while the 100 RPS comparison regressed.
Discuss both if asked about optimization effectiveness. See BENCHMARKS.md.

The ranking function is deterministic weighted scoring, not a trained ML model.
Event acceptance and processing are distinct: committed event inserts survive
worker downtime; transactions atomically update features and processed state.
Failure checks used graceful container stops, not simulated disk loss.

Completed deployment: local Docker Compose. AWS ECS/Terraform configuration is
an optional scaffold, not a deployed cloud service. Provider validation and
account-specific planning have not been completed. Do not claim AWS deployment,
multi-AZ availability, Kafka, Kubernetes, trained ML, real users, or cloud latency.
