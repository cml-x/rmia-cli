#!/usr/bin/env bash
# Removes the bench: containers, their volumes and the network. The image and the results stay;
# --purge also removes the image and the work folder (binary, SSH key).
set -uo pipefail
cd "$(dirname "$0")"
export MSYS_NO_PATHCONV=1
. ./bench.env

docker rm -f "$SERVER" "$AGENT" "$EDGE" "$CLIENT" >/dev/null 2>&1
docker volume rm "$SERVER-rancher" "$SERVER-kubelet" "$AGENT-rancher" "$AGENT-kubelet" "$EDGE-rancher" "$EDGE-kubelet" >/dev/null 2>&1
docker network rm "$NETWORK" >/dev/null 2>&1
if [ "${1:-}" = --purge ]; then
  docker image rm "$IMAGE" >/dev/null 2>&1
  rm -rf .work
fi
echo "bench removed"
