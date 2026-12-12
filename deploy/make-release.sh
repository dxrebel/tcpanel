#!/usr/bin/env bash
# Build a release for the panel's Update button.
#   deploy/make-release.sh v7 "what is new"
# Needs: go, gh (logged in with push access to the repo).
set -euo pipefail
TAG=${1:?tag like v7}; NOTES=${2:-"tcpanel $TAG"}
cd "$(dirname "$0")/.."
OUT=dist; rm -rf "$OUT"; mkdir -p "$OUT"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w -X main.version=$TAG" -o "$OUT/tcpanel-agent-linux-amd64" ./cmd/agent
[ "$("$OUT/tcpanel-agent-linux-amd64" version)" = "$TAG" ]
(cd "$OUT" && sha256sum tcpanel-agent-linux-amd64 > tcpanel-agent-linux-amd64.sha256)
gh release create "$TAG" "$OUT/tcpanel-agent-linux-amd64" "$OUT/tcpanel-agent-linux-amd64.sha256" --title "$TAG" --notes "$NOTES"
