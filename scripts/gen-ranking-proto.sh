#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export GOBIN="$(mktemp -d)"
trap 'rm -rf "$GOBIN"' EXIT
(cd "$root" && go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.12)
(cd "$root" && go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.5.1)
PATH="$GOBIN:$PATH" protoc -I "$root/proto" \
  --go_out="$root/internal/ranking/pb" --go_opt=paths=source_relative \
  --go-grpc_out="$root/internal/ranking/pb" --go-grpc_opt=paths=source_relative \
  ranking/v1/ranking.proto
mv "$root/internal/ranking/pb/ranking/v1/ranking.pb.go" "$root/internal/ranking/pb/ranking.pb.go"
mv "$root/internal/ranking/pb/ranking/v1/ranking_grpc.pb.go" "$root/internal/ranking/pb/ranking_grpc.pb.go"
rmdir "$root/internal/ranking/pb/ranking/v1" "$root/internal/ranking/pb/ranking"
