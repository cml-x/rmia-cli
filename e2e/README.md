# End-to-end tests of rmia

Level 1 tests what the CLI does on servers over SSH, without the platform: the context file,
`remote cluster init`, `remote server add` and `remote private-link create`. Level 2, which joins a cluster to the platform
(`login`, `set-bu`, `cluster create`, `cluster enable`), needs public machines the hub can reach on port
6443 and is not here yet.

## The bench

Four containers on one network, run by the local container engine (Kiri on WSL2, or any Docker):

| Container | Address | Role |
|---|---|---|
| `rmia-e2e-server` | 172.31.99.10 | A server as a client hands it over: Ubuntu 24.04, systemd, SSH, user `rmia` with sudo |
| `rmia-e2e-agent` | 172.31.99.11 | A second server, to add as a node |
| `rmia-e2e-edge` | 172.31.99.12 | A server without k3s, the end of a WireGuard link |
| `rmia-e2e-client` | 172.31.99.5 | Runs the Linux build of the CLI, with the SSH key of the bench |

The three servers are privileged containers with their own cgroup namespace, systemd as their first
process, and the kernel modules of the engine's machine (WireGuard included). The data of k3s sits
on volumes, since containerd cannot lay its overlays on the container's own.

## Commands

From the root of the repository, in Git Bash or any POSIX shell:

```bash
./e2e/setup.sh                 # build the binary and the image, start the bench
./e2e/test.sh                  # every step, in order
./e2e/test.sh add_node         # one step, or several
./e2e/clean.sh                 # remove containers, volumes and network
./e2e/clean.sh --purge         # also the image, the binary and the SSH key
```

`setup.sh` can run again after a change to the code. It rebuilds the binary and copies it to the
client, and keeps the servers as they are. Run `clean.sh` first to start from blank servers.

## The addon camel

`./e2e/addon-camel.sh [rmia binary]` runs on the workstation itself, not on the bench: `rmia addon
enable camel`, then `rmia init`, `run`, `ps`, `get`, `stop` through rmia, and `rmia addon disable
camel`. It needs Java 21 or later and installs the Camel CLI if it is not there. Its context is a
folder of its own (`RMIA_HOME`), so the one of the user does not change.

## Results

Each run writes `e2e/results/<date>_<time>/`, with one log per step (the commands, their output and
each check) and `summary.md`. `e2e/results/LATEST.md` is the summary of the last run. The results
are not committed.

## Steps

| Step | What it checks |
|---|---|
| `version` | The binary answers |
| `config_default` | `config init` writes platform.rmia.io |
| `config_region` | A region without platform is refused, naming its address; `--region eu` writes the settings that eu.platform.rmia.io gives; a run without a region goes back to the default. Both steps need the `/api/cli` route deployed in those regions |
| `install_k3s` | k3s runs, the node is Ready with its label, Traefik runs on 80 and 443, the address is in `tls-san`, the kubeconfig points at the public address |
| `install_k3s_again` | A second run with the same options and version succeeds, leaves k3s running and the node Ready |
| `add_node` | The agent runs at the server's version, two nodes are Ready, flannel runs over WireGuard, the label is set |
| `add_node_again` | A second run succeeds |
| `pods_across_nodes` | A pod on the agent reaches the cluster DNS on the server, through the WireGuard network |
| `private_link_wireguard` | On the edge server: the private key stays on the host and fills the file, `wg-quick@erp` is enabled, the public key printed is the interface's |
| `private_link_wireguard_again` | A second run keeps the same key |
| `private_link_ipsec` | The swanctl file is root-only, the shared key is in base64 form, the connection is loaded |
| `private_link_unfilled` | A file with a value left to fill is refused, names it, and installs nothing |
| `traefik_off` | A run with `--traefik=false` restarts k3s, which removes Traefik and its CRDs; both nodes stay Ready |

The files of `fixtures/` follow the format the console gives (`private-link-setup.ts` of
environments-manager). The WireGuard key and the shared key in them are made for the bench.

## What the bench does not cover

- The firewall. As on a fresh server, ufw is installed but not active, so the rules are written
  and never enforced.
- Public addresses, since every machine is on the same private network.
- The tunnel itself, since no environment answers on the other side.
