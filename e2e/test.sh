#!/usr/bin/env bash
# Runs the level 1 scenarios on the bench made by setup.sh: what the CLI does on servers over SSH,
# without the platform. Usage: ./test.sh [step ...]  (default every step, in order)
# Writes results/<date>/ (one log per step and summary.md) and copies the summary to results/LATEST.md.
set -uo pipefail
cd "$(dirname "$0")"
export MSYS_NO_PATHCONV=1
. ./bench.env

RUN=results/$(date +%Y-%m-%d_%H%M%S)
mkdir -p "$RUN"
SSH="--user $SSH_USER --ssh-key /root/.ssh/id_ed25519 --accept-new-host"
STEP_LOG=
STEP_FAILED=0

cli() { echo "\$ rmia $*" >>"$STEP_LOG"; docker exec "$CLIENT" rmia "$@" >>"$STEP_LOG" 2>&1; }
on() { local host=$1; shift; docker exec "$host" sh -c "$*" 2>>"$STEP_LOG"; }

# check <what> <command>: the command runs on this machine; its failure fails the step.
check() {
  local what=$1; shift
  if eval "$*" >>"$STEP_LOG" 2>&1; then
    echo "  ok      $what" >>"$STEP_LOG"
  else
    echo "  FAILED  $what" >>"$STEP_LOG"
    STEP_FAILED=1
  fi
}

# ---------------------------------------------------------------- steps

step_version() {
  check "rmia answers with its version" cli version
}

step_config_default() {
  check "config init writes the default region" cli config init
  check "config show gives platform.rmia.io" "docker exec $CLIENT rmia config show | grep -q 'https://platform.rmia.io'"
}

step_config_region() {
  check "a region without platform is refused" "! cli config init --region zz"
  check "the refusal names its platform" "grep -q 'zz.platform.rmia.io' $STEP_LOG"
  check "config init --region eu" cli config init --region eu
  check "the context points at eu.platform.rmia.io" "docker exec $CLIENT cat /root/.rmia/config.json | tee -a $STEP_LOG | grep -q 'eu.platform.rmia.io'"
  check "config init without a region goes back to the default" cli config init
  check "the context no longer names eu" "! docker exec $CLIENT cat /root/.rmia/config.json | grep -q 'eu\.'"
}

step_install_k3s() {
  check "install k3s on the server" cli remote cluster init --host "$SERVER_IP" $SSH --hub-cidr "$SUBNET" --node-label rmia.io/test=e2e
  check "the kubeconfig is written, pointing at the public address" \
    "docker exec $CLIENT grep -q 'server: https://$SERVER_IP:6443' /root/.rmia/clusters/$SERVER_IP.yaml"
  check "k3s runs" "on $SERVER systemctl is-active k3s"
  check "the node is Ready" "on $SERVER 'k3s kubectl get nodes --no-headers' | grep -q ' Ready'"
  check "Traefik is turned off and the address is in tls-san" \
    "on $SERVER cat /etc/rancher/k3s/config.yaml | tee -a $STEP_LOG | grep -q traefik && on $SERVER grep -q $SERVER_IP /etc/rancher/k3s/config.yaml"
  check "the node carries its label" "on $SERVER 'k3s kubectl get nodes --show-labels' | grep -q 'rmia.io/test=e2e'"
}

step_install_k3s_again() {
  local before
  before=$(on "$SERVER" 'systemctl show k3s -p ActiveEnterTimestamp')
  check "a second run succeeds" cli remote cluster init --host "$SERVER_IP" $SSH --hub-cidr "$SUBNET" --node-label rmia.io/test=e2e
  check "the node is still Ready" "on $SERVER 'k3s kubectl get nodes --no-headers' | grep -q ' Ready'"
  echo "k3s started at, before: $before; after: $(on "$SERVER" 'systemctl show k3s -p ActiveEnterTimestamp')" >>"$STEP_LOG"
}

step_add_node() {
  check "add the agent to the server's cluster" cli remote server add --host "$AGENT_IP" --server-host "$SERVER_IP" $SSH --node-label rmia.io/role=worker
  check "the agent runs" "on $AGENT systemctl is-active k3s-agent"
  check "two nodes are Ready" "[ \$(on $SERVER 'k3s kubectl get nodes --no-headers' | tee -a $STEP_LOG | grep -c ' Ready') -eq 2 ]"
  check "flannel runs over WireGuard" "on $SERVER grep -q wireguard-native /etc/rancher/k3s/config.yaml.d/10-nodes.yaml"
  check "the agent carries its label" "on $SERVER 'k3s kubectl get node $AGENT --show-labels' | grep -q 'rmia.io/role=worker'"
  check "the agent has the server's version" \
    "[ \"\$(on $SERVER 'k3s --version | head -1')\" = \"\$(on $AGENT 'k3s --version | head -1')\" ]"
}

step_add_node_again() {
  check "a second run succeeds" cli remote server add --host "$AGENT_IP" --server-host "$SERVER_IP" $SSH --node-label rmia.io/role=worker
  check "two nodes are still Ready" "[ \$(on $SERVER 'k3s kubectl get nodes --no-headers' | grep -c ' Ready') -eq 2 ]"
}

step_pods_across_nodes() {
  on "$SERVER" 'k3s kubectl delete pod e2e-ping --ignore-not-found --wait' >>"$STEP_LOG"
  check "a pod starts on the agent" \
    "on $SERVER \"k3s kubectl run e2e-ping --image=busybox:1.36 --restart=Never --overrides='{\\\"spec\\\":{\\\"nodeName\\\":\\\"$AGENT\\\"}}' -- sleep 300\" && on $SERVER 'k3s kubectl wait --for=condition=Ready pod/e2e-ping --timeout=180s'"
  check "the pod on the agent reaches the cluster DNS on the server's network" \
    "on $SERVER 'k3s kubectl exec e2e-ping -- nslookup kubernetes.default.svc.cluster.local'"
  on "$SERVER" 'k3s kubectl delete pod e2e-ping --wait=false' >>"$STEP_LOG"
}

step_private_link_wireguard() {
  check "install the WireGuard side of the link erp" cli remote private-link create --host "$EDGE_IP" $SSH --file /root/fixtures/prod-erp-wireguard.conf
  check "the private key stays on the host" "on $EDGE test -s /etc/wireguard/erp.key"
  check "the key is in the configuration" "on $EDGE \"grep -Eq '^PrivateKey = [A-Za-z0-9+/]{43}=$' /etc/wireguard/erp.conf\""
  check "wg-quick@erp is enabled and active" "on $EDGE 'systemctl is-enabled wg-quick@erp && systemctl is-active wg-quick@erp'"
  on "$EDGE" 'wg show erp public-key' >"$RUN/.erp-public-key"
  check "the public key printed is the interface's" "[ -s $RUN/.erp-public-key ] && grep -qF \"\$(cat $RUN/.erp-public-key)\" $STEP_LOG"
}

step_private_link_wireguard_again() {
  check "a second run succeeds" cli remote private-link create --host "$EDGE_IP" $SSH --file /root/fixtures/prod-erp-wireguard.conf
  check "the public key did not change" "[ -s $RUN/.erp-public-key ] && [ \"\$(on $EDGE wg show erp public-key)\" = \"\$(cat $RUN/.erp-public-key)\" ]"
}

step_private_link_ipsec() {
  check "install the IPsec side of the link billing" \
    cli remote private-link create --host "$SERVER_IP" $SSH --file /root/fixtures/prod-billing-ipsec.conf --psk-file /root/fixtures/psk.txt
  check "the file is readable by root only" "[ \"\$(on $SERVER stat -c %a /etc/swanctl/conf.d/billing.conf)\" = 600 ]"
  check "the shared key is in base64 form" "on $SERVER grep -q 'secret = 0s' /etc/swanctl/conf.d/billing.conf"
  check "the connection is loaded" "on $SERVER swanctl --list-conns | tee -a $STEP_LOG | grep -q billing"
}

step_private_link_unfilled() {
  check "a file with values left to fill is refused" \
    "! docker exec $CLIENT rmia remote private-link create --host $SERVER_IP $SSH --file /root/fixtures/prod-crm-ipsec-unfilled.conf --psk-file /root/fixtures/psk.txt >>$STEP_LOG 2>&1"
  check "the refusal names what is missing" "grep -q 'identity of the remote side' $STEP_LOG"
  check "nothing was installed" "! on $SERVER test -e /etc/swanctl/conf.d/crm.conf"
}

STEPS=(version config_default config_region install_k3s install_k3s_again add_node add_node_again
       pods_across_nodes private_link_wireguard private_link_wireguard_again private_link_ipsec private_link_unfilled)

# ---------------------------------------------------------------- run

[ $# -gt 0 ] && STEPS=("$@")
docker inspect "$CLIENT" >/dev/null 2>&1 || { echo "No bench: run ./setup.sh first" >&2; exit 1; }

{
  echo "# rmia-cli, level 1"
  echo
  echo "Run of $(date '+%Y-%m-%d %H:%M'), binary \`$(docker exec "$CLIENT" rmia version 2>&1 | head -1)\`."
  echo
  echo "| No. | Step | Result | Time | Log |"
  echo "|---|---|---|---|---|"
} >"$RUN/summary.md"

failed=0
n=0
for step in "${STEPS[@]}"; do
  n=$((n + 1))
  STEP_LOG="$RUN/$(printf %02d $n)-${step//_/-}.log"
  STEP_FAILED=0
  start=$(date +%s)
  echo "== $step" | tee "$STEP_LOG"
  "step_$step"
  took=$(( $(date +%s) - start ))
  result=passed
  [ $STEP_FAILED -eq 0 ] || { result=FAILED; failed=$((failed + 1)); }
  grep -E '^  (ok|FAILED) ' "$STEP_LOG"
  echo "| $n | ${step//_/ } | $result | ${took} s | [log]($(basename "$STEP_LOG")) |" >>"$RUN/summary.md"
done

{
  echo
  echo "$((n - failed)) of $n steps passed."
} >>"$RUN/summary.md"
sed "s#(\([0-9][0-9]-[^)]*\.log\))#($(basename "$RUN")/\1)#" "$RUN/summary.md" >results/LATEST.md
echo "== $((n - failed))/$n steps passed, results in e2e/$RUN"
[ $failed -eq 0 ]
