#!/bin/bash
# Baut die Images für die Fail-to-Pass-Läufe: build.sh [go|node|all] (Standard: go).
# Tags: $REPLAY_IMAGE (Go, Standard replay-go:local) und $REPLAY_NODE_IMAGE (Node, Standard replay-node:local).
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
what=${1:-go}
if [ "$what" = go ] || [ "$what" = all ]; then
  tag=${REPLAY_IMAGE:-replay-go:local}
  docker build -f "$here/go.Dockerfile" -t "$tag" "$here"
  echo "Image $tag gebaut"
fi
if [ "$what" = node ] || [ "$what" = all ]; then
  tag=${REPLAY_NODE_IMAGE:-replay-node:local}
  docker build -f "$here/node.Dockerfile" -t "$tag" "$here"
  echo "Image $tag gebaut"
fi
