#!/usr/bin/env bash
# Publish a new version for the panel's Update button:
#   deploy/make-release.sh v8 "what is new"
# Writes VERSION + RELEASE_NOTES.md and pushes to main and to the "release"
# branch; GitHub Actions (.github/workflows/release.yml) builds and publishes it.
set -euo pipefail
TAG=${1:?tag like v8}; NOTES=${2:-"tcpanel $TAG"}
cd "$(dirname "$0")/.."
echo "$TAG" > VERSION
printf '%s\n' "$NOTES" > RELEASE_NOTES.md
git add VERSION RELEASE_NOTES.md
git commit -m "Release $TAG"
git push origin HEAD:main
git push origin HEAD:release
