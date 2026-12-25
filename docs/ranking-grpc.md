# LinkUp ranking: gRPC protocol and fallback (labs 5–6)

## Ownership and the wire boundary

The HTTP backend filters candidates (own profile, availability, city, at least one
common interest, outgoing likes, matches and blocks). Ranking does **not** make
those decisions and does not access PostgreSQL. Each RPC receives only the
target's interests and at most **100 unique** candidate IDs with their interests,
within a **64 KiB** message. The backend partitions the globally ordered
candidate list into contiguous batches, validates each response and applies
HTTP pagination to the combined result. User IDs identify the ordered results.

Schema: `proto/ranking/v1/ranking.proto`; checked-in Go bindings:
`internal/ranking/pb/`. To reproduce them, install `protoc` and run
`make proto`. The generation script pins the Go generator versions.
Commit regenerated bindings whenever the `.proto` contract changes.

## Deterministic ordering

1. Number of **unique** common interests, descending.
2. Jaccard coefficient = |intersection| / |union|, descending.
3. User ID, ascending.

Both paths trim whitespace and lowercase interests with `strings.ToLower`.
Duplicate interests count once during discovery. The RPC server rejects
duplicate input features. Both paths use `matching.ScoreCandidate` and
`CandidateScore.Before` to compare Jaccard fractions by cross-multiplication.

Example: target `{Go, Music}`, candidate **2** `{Go, Chess}` and candidate
**3** `{Go}`. Both share one interest, but candidate 3's Jaccard is `1/2`
versus candidate 2's `1/3`. Thus the order is **[3, 2]**, despite 2's
smaller ID. `matching.MatchCandidates` implements the same local order.

## Client and failure handling

`ranking.NewClient(address)` creates one reusable gRPC ClientConn. Each
`Ping` or complete `Rank` operation uses a 300 ms budget, shared by all
batches of the same ranking request. Parent cancellation takes precedence.
Backend owns the
connection, closes it during its existing reverse-order cleanup after HTTP
drain, and does not open a new connection on each request.

Even an RPC with status OK is accepted **only** if its `user_ids` list is
exactly a permutation of the candidate IDs. Missing, repeated or unknown IDs
are errors. The backend maps those IDs back to the original profile data;
ranking does not return or synthesize profiles.

For `LINKUP_RANKING_FALLBACK=true`, failure or an invalid RPC result uses
local deterministic ranking and returns `"fallback":true` in the HTTP
discovery response. Successful remote RPC returns `"fallback":false`.
`LINKUP_RANKING_ADDR=local` uses local ranking and reports `true`.
A canceled HTTP request **never** becomes a successful fallback. When
`LINKUP_RANKING_FALLBACK=false`, ranking errors propagate and strict readiness
includes a gRPC Ping. The `fallback` property is added only to runtime
discovery responses; older handler test stubs retain their previous JSON.

Profile edits accept up to 100 interests, each up to 128 bytes after
normalization. A legacy profile outside those bounds uses local ranking
for that discovery request and reports `"fallback":true`, also in strict
mode. Strict readiness still checks the ranking service.

## Running

- `RANKING_ADDR=127.0.0.1:8082` is the ranking listener address.
- `RANKING_SHUTDOWN_TIMEOUT=5s` is the grace period before forced gRPC Stop.
- `LINKUP_RANKING_ADDR=127.0.0.1:8082` selects the backend's remote ranking.
- `LINKUP_RANKING_FALLBACK=true` enables local failover.
- Plaintext gRPC is for the local educational deployment only.

The server caps received gRPC messages at 64 KiB, validates every input ID and
feature, and stops accepting new work on SIGTERM/SIGINT. It waits for active
RPCs using GracefulStop and falls back to Stop if the grace period expires.

Test with `go test ./internal/ranking ./internal/matching ./cmd/linkup -count=1 -v`,
then `make accept-mvp` with a running test PostgreSQL. The gRPC tests include
hold/release barriers, invalid ID permutations, server validation, deadline,
parent cancellation, refusal, and recovery on the same TCP address.
Shutdown tests use `internal/ranking/testutil.NewHeldRanking()`. They
wait for `Accepted` to close and call `Unblock()` to release the held RPC.

Course alignment: lecture 05 slides 23–28; lab 05 slides 13–17;
lecture 06 slides 4, 7, 9–12; lab 06 slides 13–15.
