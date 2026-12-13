# rmia

`rmia` installs k3s on your servers over SSH and registers the cluster with RMIA Platform, for a
business unit or for a whole organization. The design and the commands still to come are in
[DESIGN.md](DESIGN.md).

## Install

```sh
curl -sfL https://github.com/cml-x/rmia-cli/releases/latest/download/install.sh | sh
```

The script picks the build of the machine, checks it against `checksums.txt` and places it in
`/usr/local/bin` (`RMIA_INSTALL_DIR` to change it, `RMIA_VERSION` to pin a version).

## Use

```sh
rmia login
rmia install k3s --host 198.51.100.7 --user ubuntu --ssh-key ~/.ssh/id_ed25519 --hub-cidr 203.0.113.10/32
rmia create cluster --name paris-1 --business-unit <id> --kubeconfig ~/.rmia/clusters/198.51.100.7.yaml
rmia add node --server-host 198.51.100.7 --host 198.51.100.8 --user ubuntu --ssh-key ~/.ssh/id_ed25519
rmia enable otel --cluster paris-1 --business-unit <id>
```

| Command | What it does |
|---|---|
| `rmia login` | Device sign-in: the CLI shows a code, you confirm it in a browser. Tokens go in `~/.rmia/credentials.json` (mode 600) and are renewed on their own |
| `rmia logout`, `rmia whoami` | Forget the session; print the user, the organization and the platform |
| `rmia install k3s` | Checks the host, writes `/etc/rancher/k3s/config.yaml`, runs the official k3s script, allows the hub on port 6443 with ufw, waits for the node and writes a kubeconfig on the public address |
| `rmia install private-link` | Installs your side of a private link from the file the console gives, WireGuard (key made and kept on the host) or IPsec (`--psk-file` for the shared key), and prints what to enter in the link |
| `rmia add node` | Joins a host to the cluster of a k3s server as an agent, at the server's version, over WireGuard; opens the ports k3s needs between the two |
| `rmia enable <addon>`, `rmia disable <addon>` | Add the cluster to an addon the platform has set up, such as `otel`, or remove it. The platform gives the settings and keeps the list of addons |
| `rmia create cluster` | Registers the cluster with `--business-unit` (that business unit only) or `--org` (every business unit of the organization), one of the two. The kubeconfig comes from `--kubeconfig` or from the host over SSH |

SSH takes a key only, from `--ssh-key` or the SSH agent, and checks `~/.ssh/known_hosts`. A host
that is not listed there is refused until you check its key and run again with `--accept-new-host`.
A user other than root needs `sudo` without password. Every command can be run again.

To use another platform than `rmia.io`, sign in with `--issuer`, `--api-url` and `--client-id`
(or `RMIA_ISSUER`, `RMIA_API_URL`, `RMIA_CLIENT_ID`). The platform is kept with the session.

## Code

Each package has one job, and the commands reach them through small interfaces, so that each part
is tested alone and can be replaced without touching the others.

| Package | Job |
|---|---|
| `cmd/rmia` | Composition root: builds the real collaborators and hands them to the commands |
| `internal/cli` | Cobra commands. They know the interfaces of `deps.go` only |
| `internal/auth` | Device sign-in, storage of the session, renewal of the access token |
| `internal/platform` | Calls to the API of the platform |
| `internal/remote` | `Runner` interface, SSH implementation, sudo wrapper, file helpers |
| `internal/k3s` | Installation of a k3s server as a list of steps over a `Runner` |
| `internal/kubeconfig` | Kubeconfig of k3s moved to the public address and renamed |

```sh
go vet ./... && go test ./...
go build -o rmia ./cmd/rmia
```

A tag `v*` publishes the builds for Linux, macOS and Windows (amd64, arm64) with GoReleaser. The
client id of the CLI in Zitadel comes from the repository variable `RMIA_CLIENT_ID`.
