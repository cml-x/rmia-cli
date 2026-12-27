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

On Windows, the same command runs in Git Bash. From PowerShell, `install.ps1` does the same:

```powershell
irm https://github.com/cml-x/rmia-cli/releases/latest/download/install.ps1 | iex
iex "& { $(irm https://github.com/cml-x/rmia-cli/releases/latest/download/install.ps1) } -Region eu"
```

Both place `rmia.exe` in `%LOCALAPPDATA%\Programs\rmia` and add that folder to the PATH of the
user; a terminal opened afterwards finds it.

## Use

```sh
rmia login
rmia set-bu payments
rmia remote init
rmia remote cluster init --host 198.51.100.7 --user ubuntu --hub-cidr 203.0.113.10/32
rmia remote kubectl get node
rmia cluster create --name paris-1 --kubeconfig ~/.rmia/clusters/198.51.100.7.yaml
rmia remote server add --host 198.51.100.8
rmia cluster enable otel --cluster paris-1
```

| Command | What it does |
|---|---|
| `rmia login` | Opens the sign-in page of the platform in the browser (authorization code with PKCE), records your organization and its business units, then chooses where the commands act, as the console does: the business unit already chosen, else the only one, else one picked in a list (name, id); with none, the name you give a first one, created in capitals. The environment is chosen the same way. Without a terminal nothing is asked and rmia says what to run. The browser comes back on `127.0.0.1:53682`. `--no-browser` shows a code to confirm from another device. Tokens go in `~/.rmia/credentials.json` (mode 600) and are renewed on their own |
| `rmia set-bu [<business unit>]`, `rmia switch-bu` | Records the business unit, by id or name, that the next commands act in; without one, a list to choose from |
| `rmia bu list`, `rmia bu create <name>` | List the business units of your organization (the current one marked `*`); create one, its name in capitals, 12 characters at most, made current with `--use` or when none is |
| `rmia logout`, `rmia whoami` | Forget the session; print the user, the region, the organization and the business unit |
| `rmia config init`, `rmia config show` | Write the region (the install script does it), print `~/.rmia/config.json` |
| `rmia remote init` | Makes the SSH key of rmia in `~/.rmia/ssh/id_ed25519` when there is none, and prints its public key to add to `authorized_keys` on your servers. Every `rmia remote` command uses it when `--ssh-key` is not given |
| `rmia remote cluster init` | Checks the host, writes `/etc/rancher/k3s/config.yaml`, runs the official k3s script, allows the hub on port 6443 with ufw (never turned on; a warning says when it is inactive), waits for the node and writes a kubeconfig on the public address |
| `rmia remote kubectl <arguments>` | Runs `sudo k3s kubectl` with these arguments on the current server, or on the one of `--host` given first, over SSH, and prints what it prints: `rmia remote kubectl get node`. Commands that wait for input (`exec -it`, `edit`, `logs -f`) do not work, and a file of `-f` is read on the server |
| `rmia remote use <host>`, `rmia remote list` | Choose the current server, the one the `rmia remote` commands act on without `--host`; list the servers recorded on this machine with their user and key, the current one marked `*`. `remote cluster init` makes the server it installs current; `--user` and `--ssh-key` are needed once per server |
| `rmia remote private-link create` | Installs your side of a private link from the file the console gives, WireGuard (key made and kept on the host) or IPsec (`--psk-file` for the shared key), and prints what to enter in the link |
| `rmia remote server add` | Joins a host to the cluster of a k3s server as an agent, at the server's version, over WireGuard; opens the ports k3s needs between the two |
| `rmia cluster enable <addon>`, `rmia cluster disable <addon>` | Add the cluster to an addon the platform has set up, such as `otel`, or remove it. The platform gives the settings and keeps the list of addons |
| `rmia cluster create` | Registers the cluster for the business unit of `set-bu`, or of `--business-unit`, or for the whole organization with `--org`. The kubeconfig is given with `--kubeconfig`, such as the one `rmia remote cluster init` wrote. The platform then installs on the cluster what environments need |
| `rmia cluster status`, `rmia cluster upgrade` | Reads the base of a cluster (Flux, Envoy Gateway, the CRDs of Camel K, the operators of the configurations and of the logs), or installs it, brings it to the versions of the platform, or tries again after a failure. Both tell whether the environments of the cluster can read their configurations; `upgrade` registers the public keys of the cluster for that |
| `rmia cluster delete` | Removes a cluster from the platform, with `--yes`; its environments can no longer read their configurations, and nothing is removed on the servers. Refused while targets are placed on it |
| `rmia set-env [<environment>]`, `rmia switch-env` | Records the environment the next commands act in; without one, a list to choose from. `--env` changes it for one command |
| `rmia cluster`, `rmia target`, `rmia env` | List the clusters, create and delete targets and environments, read the state of an environment. `env events` lists what happened lately to what runs there, `env usage` the CPU and the memory reserved and used |
| `rmia build` | `queue` lists the builds of the integrations waiting and running, with why they wait; `logs` reads what the last build of an integration wrote |
| `rmia service`, `rmia link`, `rmia policy`, `rmia log` | Activate, apply, follow, recycle and delete the parts of an environment, as its pages in the console |
| `rmia capacity` | List, enable and disable the capacities of a part, with the fields of their forms |
| `rmia app` | Read the KubeVela application behind a part: state, components, resources, pods, endpoints, revisions, workflow, deployments |
| `rmia integration`, `rmia group` | List, read, create, change, apply, recycle and delete the integrations and integration groups, as the Runtime pages do. `create` takes routes inline (`--routes`, repeatable) or a project at a tag or branch (`--project`, `--ref`) and applies with `--apply`. `apply --last-build` starts the last image built again without building, and `rollback <name> <revision>` puts back an earlier revision. `source` shows the routes deployed, and `scale` changes the number of instances, the CPU and the memory (also for `api gateway`, `api auth-gateway`, `ai gateway` and `stream cluster`). `status` shows the page of the console, its details in words and tables; `--verbose` adds the conditions one by one and what a diagnosis needs |
| `rmia integration\|api gateway\|stream cluster` `health\|logs\|errors\|metric` | What RMIA Observe keeps of one object of the environment: `health` sums up its state, its errors and the likely cause; `logs` reads its lines, also those of an instance that is gone (`--previous`) or around a time (`--around`); `errors` groups them; `metric list` and `metric show` read its metrics. The last 24 hours unless `--since` says otherwise, 7 days at most. Passwords, tokens and keys are masked |
| `rmia integration routes`, `rmia integration\|api gateway traces`, `rmia trace show` | The Camel routes of a running integration with their messages, failures and mean time; the traces of the calls handled, and the steps of one |
| `rmia api gateway\|upstream\|instance\|auth-gateway\|group` | The same commands for the objects of API Manager, with the policies the console adds on creation |
| `rmia api gateway listener` | `options` gives the domains and the certificates an access point can use, those of the platform included on a shared cluster; `add` adds one beside those of the gateway; `list` gives how an API instance reaches each |
| `rmia stream cluster\|user\|topic` | The same commands for RMIA Event Streams, refused while it is not active in the environment |
| `rmia ai gateway\|provider\|model\|tool` | The same commands for the objects of RMIA Agent Router: the AI gateways, the providers of models, the models applications call and the tool servers agents use. `list --gateway` keeps the models or the tool servers of one gateway; `ai gateway` also has `listener`, `scale`, `health`, `logs`, `errors`, `metric` and `traces`. The key of a provider stays in a configuration, named in its settings |
| `rmia secret` | Templates, configurations and their distributions in Secret Manager. Values come from `--file` or `--stdin`, never from the command line; `distribute` sends a configuration to every target of the environment |
| `rmia project` | List the projects and templates of the business unit, create a project and write its files here, fetch one, choose the Git source |
| `rmia project files`, `rmia project read`, `rmia project write` | List, read and change the files of a project in its repository, without a local copy; `write` puts `--file <path>=<file>`, `--move <old>=<new>` and `--remove <path>` in one commit |
| `rmia project validate` | Checks a project without deploying it: files that cannot be read, components and kamelets the catalog lacks, files a route names, `pom.xml`, routes that are not loaded, schemas and operations of a contract. Each problem comes with its file and its line |
| `rmia project history`, `rmia project diff` | The commits of a project, with their author and their files; what changed between two branches, tags or commits, or since a release |
| `rmia project wiki list`, `read`, `write`, `delete` | The Markdown pages of the wiki of a project; `write` sends a file as a page, and `--if-revision` only when nobody changed it since |
| `rmia project push` | Sends the files of a folder that differ from the project in one commit, `-m` for its message; `--file` for some files only, `--delete` to remove those absent from the folder, `--dry-run` to list the changes first. `--regenerate-pom` first adds to `pom.xml` the dependencies the routes, the Java code and `.camel.json` need, and adds a `.camel.json` to a project without one, for its metrics, traces and JSON logs; `--prune-pom` also removes the Camel components none of them names. A `.rmiaignore` at the top of the folder names the paths to leave out |
| `rmia project init` | Creates a project from Blank Routes, named after the current folder unless a name is given, and writes its files in that folder, which must be empty |
| `rmia schema` | Lists, reads, checks and publishes the schemas of the business unit: OpenAPI, AsyncAPI, JSON Schema, Avro, Protobuf. `check` says each problem without keeping anything; `publish` checks, then publishes a new version; `create`, `version create` and `draft update` work on drafts; `rules` sets what is checked |
| `rmia project schema` | `link` copies a published schema into the resources of a project, with those it refers to; `update` replaces the copy by another version. `rmia-schemas.json` says which version and which fingerprint each copy comes from |
| `rmia route from-schema`, `rmia project from-schema` | Adds to a project, or to a new one, the routes that serve an OpenAPI contract: one per operation, with the checks of the requests. The routes the project has are not changed |
| `rmia route init [<file>]` | Writes a basic route in the YAML DSL, `routes.yaml` unless named: it starts from `--from` (a timer by default) and logs each body. The route takes the name of the file, else that of its endpoint (`timer-tick`). Nothing is sent to the platform; `--print` prints it instead of writing a file |
| `rmia project release` / `releases` | Publishes a release on a tag, given with `--tag` or computed with `--next patch\|minor\|major` as the editor suggests it; `--ref` names the branch or commit of a new tag. `releases` lists them |
| `rmia project catalog` | Reads the catalog of the integration editor: runtimes and versions of Camel, components, kamelets and processors searched as in the editor, and the properties of one of them (`--query` keeps some). Paginated. Files kept in `~/.rmia/catalog` |

SSH takes a key only, from `--ssh-key` or the SSH agent, and checks `~/.ssh/known_hosts`. A host
that is not listed there is refused until you check its key and run again with `--accept-new-host`.
A user other than root needs `sudo` without password. Every command can be run again.

`--business-unit` and `--org` replace the business unit of `set-bu` for one command. To sign in
elsewhere than the region of the file, `rmia login` takes `--issuer` and `--api-url`.

## Addons

An addon is a command-line tool that `rmia` installs with the official script of its project. The
first is `camel`, the Camel CLI (Camel JBang), which needs Java 21 or later.

```sh
rmia addon enable camel            # Camel 4.22, the version of the platform, with https://camel.apache.org/install.sh (install.ps1 on Windows)
rmia addon enable camel --version 4.22.2
rmia init hello.yaml               # camel init hello.yaml
camel run hello.yaml --dev         # the other commands are those of the tool
rmia addon list
rmia addon disable camel           # the tool stays installed
```

`init` is the only command of Camel `rmia` passes on, so that no command of Camel hides one of
`rmia`. Without the addon it is refused, with the command that enables it, and it ends with the exit
status of Camel. The addons are not served over MCP.

## Agents

Many `rmia` can run at once on one machine, dozens of agents included. Each change of
`~/.rmia/config.json` is made under a lock on the file as it is at that moment, so that none is
lost; files are replaced whole, and a reader never sees half of one. The session is renewed by one
of them under a lock, the others reading its tokens: the sign-in service refuses a refresh token
once it has given the next one. Agents that share a machine but not a business unit or an
environment give `--business-unit` and `--env` on each command rather than `set-bu` and `set-env`,
which change them for all; or each gets its own folder with `RMIA_HOME`.


An agent with a shell uses `rmia` as a person does. [skills/rmia/SKILL.md](skills/rmia/SKILL.md)
tells it how: check the session with `rmia whoami`, learn each command from its help, read with
`-o json`, write then apply, and ask before a deletion. For Claude Code, copy the folder
`skills/rmia` into `~/.claude/skills/`, or into `.claude/skills/` of a repository.

An agent without a shell reaches the same commands through the Model Context Protocol. Its
application starts `rmia mcp serve`, which serves the commands as 124 tools over the standard input
and output, with the session of `rmia login`:

```json
{ "mcpServers": { "rmia": { "command": "rmia", "args": ["mcp", "serve"] } } }
```

A tool is one command, named after it (`service_status` for `rmia service status`), described by
the help of the command and answering what `-o json` prints. The integrations, the objects of API
Manager, of RMIA Event Streams and of RMIA Agent Router share their tools: `resource_status` takes a `kind`, such
as `integration` or `stream-topic`. A tool that deletes or undeploys is marked as destructive, so
that the application can ask first. The commands of `rmia remote`, which open an SSH access
to a server, and `cluster create` are never served to an agent.

The tools are in three groups. On the hosted server, `?toolsets=` in the address announces the
groups named, separated by commas, and all of them without it:

| Address | Tools |
|---|---|
| `/mcp` | All of them |
| `/mcp?toolsets=projects` | The code of the projects: files, releases, templates, the Camel catalog, and the schemas they use |
| `/mcp?toolsets=operations` | What runs in an environment: integrations, API objects, messaging objects, AI gateways with their models and tool servers, configurations |
| `/mcp?toolsets=infra` | The environments themselves: clusters, targets, services, capacities, links, policies, log routing |

`readonly=true` keeps only the tools that read. A client that drops the parameters of an address
sends the header `X-RMIA-Toolsets` instead.

`discovery=true` announces a few tools only: `whoami`, `bu_list`, `env_list`, `env_status`,
`resource_list`, `resource_status` and `health_check`, with `tool_search`, which finds the others by
what they do and gives their arguments, and `tool_call`, which runs one. It goes with the other two
parameters, and suits an agent that works with many servers at once.

Every tool acts through the API of the platform and nothing else. Signing in, the context of the machine (`set-bu`, `set-env`, `remote use`)
and the commands that work on the files of a project on the machine (`project init`, `fetch`, `push`) stay in the terminal;
`project_create` makes the project without writing its files, and `route_init` gives the text of a route
without writing it. `bu_list` gives the business units and `bu_create` makes one, on both servers. So do `rmia secret reveal`, `create` and `set`: the values of a configuration do not
pass through an agent.

## Code

Each package has one job, and the commands reach them through small interfaces, so that each part
is tested alone and can be replaced without touching the others.

| Package | Job |
|---|---|
| `cmd/rmia` | Composition root: builds the real collaborators and hands them to the commands |
| `internal/cli` | Cobra commands. They know the interfaces of `deps.go` only |
| `internal/auth` | Browser sign-in with PKCE, device sign-in, storage of the session, renewal of the access token |
| `internal/config` | `~/.rmia/config.json` and the address of each region; `remote/servers.json` and `addons/addons.json`, the files of this machine |
| `internal/platform` | Calls to the API of the platform |
| `internal/mcpserver` | MCP server: turns a list of commands into tools and runs them in the process |
| `hosted` | The same MCP server over HTTP, on the token of each caller, with its traces and logs through OpenTelemetry; the only package other modules import |
| `internal/remote` | `Runner` interface, SSH implementation, sudo wrapper, file helpers |
| `internal/k3s` | Installation of a k3s server as a list of steps over a `Runner` |
| `internal/kubeconfig` | Kubeconfig of k3s moved to the public address and renamed |

```sh
go vet ./... && go test ./...
go build -o rmia ./cmd/rmia
```

The code is kept on GitHub (`origin`) and on GitLab (`gitlab`,
`gitlab.com:intergrations/cmlx/rmia-cli`); push to both. The pipeline of GitLab
(`.gitlab-ci.yml`) checks and tests each push. On a tag `v*` it builds Linux, macOS and Windows
(amd64, arm64) with GoReleaser and publishes the archives, `checksums.txt` and `install.sh` as a
release of GitHub, where the install command downloads them. It includes `build-args.yml` of
`pipeline-core` and pushes with the GitHub credentials of the group, `EXTERNAL_REGISTRY_USER`
and `EXTERNAL_REGISTRY_PASSWORD`.

```sh
git tag v0.3.0 && git push gitlab v0.3.0
```
