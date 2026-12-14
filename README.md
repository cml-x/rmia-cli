# rmia

`rmia` installs k3s on your servers over SSH and registers the cluster with RMIA Platform, for a
business unit or for a whole organization. The design and the commands still to come are in
[DESIGN.md](DESIGN.md).

## Install

```sh
curl -sfL https://github.com/cml-x/rmia-cli/releases/latest/download/install.sh | sh
curl -sfL https://github.com/cml-x/rmia-cli/releases/latest/download/install.sh | sh -s -- --region eu
```

The script picks the build of the machine, checks it against `checksums.txt` and places it in
`/usr/local/bin` (`--dir` to change it, `--version` to pin a version). It then writes the region
in `~/.rmia/config.json`, `https://<region>.platform.rmia.io` with `--region`, otherwise
`https://platform.rmia.io`.

## Use

```sh
rmia login
rmia set-bu payments
rmia install k3s --host 198.51.100.7 --user ubuntu --ssh-key ~/.ssh/id_ed25519 --hub-cidr 203.0.113.10/32
rmia create cluster --name paris-1 --kubeconfig ~/.rmia/clusters/198.51.100.7.yaml
rmia add node --server-host 198.51.100.7 --host 198.51.100.8 --user ubuntu --ssh-key ~/.ssh/id_ed25519
rmia enable otel --cluster paris-1
```

| Command | What it does |
|---|---|
| `rmia login` | Opens the sign-in page of the platform in the browser (authorization code with PKCE), records your organization, then prints who you are. The browser comes back on `127.0.0.1:53682`. `--no-browser` shows a code to confirm from another device. Tokens go in `~/.rmia/credentials.json` (mode 600) and are renewed on their own |
| `rmia set-bu <business unit>` | Records the business unit, by id or name, that the next commands act in |
| `rmia logout`, `rmia whoami` | Forget the session; print the user, the region, the organization and the business unit |
| `rmia config init`, `rmia config show` | Write the region (the install script does it), print `~/.rmia/config.json` |
| `rmia install k3s` | Checks the host, writes `/etc/rancher/k3s/config.yaml`, runs the official k3s script, allows the hub on port 6443 with ufw, waits for the node and writes a kubeconfig on the public address |
| `rmia install private-link` | Installs your side of a private link from the file the console gives, WireGuard (key made and kept on the host) or IPsec (`--psk-file` for the shared key), and prints what to enter in the link |
| `rmia add node` | Joins a host to the cluster of a k3s server as an agent, at the server's version, over WireGuard; opens the ports k3s needs between the two |
| `rmia enable <addon>`, `rmia disable <addon>` | Add the cluster to an addon the platform has set up, such as `otel`, or remove it. The platform gives the settings and keeps the list of addons |
| `rmia create cluster` | Registers the cluster for the business unit of `set-bu`, or of `--business-unit`, or for the whole organization with `--org`. The kubeconfig comes from `--kubeconfig` or from the host over SSH |
| `rmia set-env <environment>` | Records the environment the next commands act in; `--env` changes it for one command |
| `rmia cluster`, `rmia target`, `rmia env` | List the clusters, create and delete targets and environments, read the state of an environment |
| `rmia service`, `rmia link`, `rmia policy`, `rmia log` | Activate, apply, follow, recycle and delete the parts of an environment, as its pages in the console |
| `rmia capacity` | List, enable and disable the capacities of a part, with the fields of their forms |
| `rmia app` | Read the KubeVela application behind a part: state, components, resources, pods, endpoints, revisions, workflow, deployments |
| `rmia project` | List the projects and templates of the business unit, create a project and write its files here, fetch one, choose the Git source |

SSH takes a key only, from `--ssh-key` or the SSH agent, and checks `~/.ssh/known_hosts`. A host
that is not listed there is refused until you check its key and run again with `--accept-new-host`.
A user other than root needs `sudo` without password. Every command can be run again.

`--business-unit` and `--org` replace the business unit of `set-bu` for one command. To sign in
elsewhere than the region of the file, `rmia login` takes `--issuer` and `--api-url`.

## Code

Each package has one job, and the commands reach them through small interfaces, so that each part
is tested alone and can be replaced without touching the others.

| Package | Job |
|---|---|
| `cmd/rmia` | Composition root: builds the real collaborators and hands them to the commands |
| `internal/cli` | Cobra commands. They know the interfaces of `deps.go` only |
| `internal/auth` | Browser sign-in with PKCE, device sign-in, storage of the session, renewal of the access token |
| `internal/config` | `~/.rmia/config.json` and the address of each region |
| `internal/platform` | Calls to the API of the platform |
| `internal/remote` | `Runner` interface, SSH implementation, sudo wrapper, file helpers |
| `internal/k3s` | Installation of a k3s server as a list of steps over a `Runner` |
| `internal/kubeconfig` | Kubeconfig of k3s moved to the public address and renamed |

```sh
go vet ./... && go test ./...
go build -o rmia ./cmd/rmia
```

A tag `v*` publishes the builds for Linux, macOS and Windows (amd64, arm64) with GoReleaser.
