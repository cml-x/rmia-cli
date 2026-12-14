#!/usr/bin/env bash
# Builds the bench: the rmia binary for Linux, the host image, the network, two hosts running
# systemd and a client that runs the CLI. Running it again rebuilds the binary and keeps the rest.
set -euo pipefail
cd "$(dirname "$0")"
export MSYS_NO_PATHCONV=1
. ./bench.env

mkdir -p .work
echo "== rmia for linux/amd64"
(cd .. && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 \
  go build -ldflags "-s -w -X main.version=e2e-$(git rev-parse --short HEAD)" -o e2e/.work/rmia ./cmd/rmia)
[ -f .work/id_ed25519 ] || ssh-keygen -q -t ed25519 -N '' -C rmia-e2e -f .work/id_ed25519

echo "== image $IMAGE"
docker build -q -t "$IMAGE" -f host.Dockerfile . >/dev/null

docker network inspect "$NETWORK" >/dev/null 2>&1 || docker network create --subnet "$SUBNET" "$NETWORK" >/dev/null

# A host keeps the data of k3s on volumes: containerd does not run its overlays on the overlay of
# the container.
start_host() {
  local name=$1 ip=$2
  if docker inspect "$name" >/dev/null 2>&1; then
    echo "== $name already runs"
    return
  fi
  echo "== $name ($ip)"
  docker run -d --name "$name" --hostname "$name" --network "$NETWORK" --ip "$ip" --dns "$DNS" \
    --privileged --cgroupns=private --tmpfs /run --tmpfs /run/lock \
    -v /lib/modules:/lib/modules:ro \
    -v "$name-rancher:/var/lib/rancher" -v "$name-kubelet:/var/lib/kubelet" \
    "$IMAGE" >/dev/null
  docker cp .work/id_ed25519.pub "$name:/home/$SSH_USER/.ssh/authorized_keys"
  docker exec "$name" sh -c "chown $SSH_USER:$SSH_USER /home/$SSH_USER/.ssh/authorized_keys && chmod 600 /home/$SSH_USER/.ssh/authorized_keys"
}
start_host "$SERVER" "$SERVER_IP"
start_host "$AGENT" "$AGENT_IP"
start_host "$EDGE" "$EDGE_IP"

if ! docker inspect "$CLIENT" >/dev/null 2>&1; then
  echo "== $CLIENT ($CLIENT_IP)"
  docker run -d --name "$CLIENT" --hostname "$CLIENT" --network "$NETWORK" --ip "$CLIENT_IP" --dns "$DNS" \
    "$IMAGE" sleep infinity >/dev/null
  docker exec "$CLIENT" sh -c 'mkdir -p /root/.ssh /root/fixtures && chmod 700 /root/.ssh'
fi
docker cp .work/rmia "$CLIENT:/usr/local/bin/rmia"
docker cp .work/id_ed25519 "$CLIENT:/root/.ssh/id_ed25519"
docker exec "$CLIENT" chmod 600 /root/.ssh/id_ed25519
for f in fixtures/*; do docker cp "$f" "$CLIENT:/root/fixtures/"; done

for name in "$SERVER" "$AGENT" "$EDGE"; do
  for _ in $(seq 1 30); do
    state=$(docker exec "$name" systemctl is-system-running 2>/dev/null || true)
    case $state in running|degraded) break ;; esac
    sleep 1
  done
  docker exec "$name" systemctl is-active ssh.socket ssh.service 2>/dev/null | grep -q '^active' \
    || { echo "SSH does not run on $name" >&2; exit 1; }
  echo "== $name: systemd $state, SSH up"
done
docker exec "$CLIENT" rmia version
