# rmia CLI, design

`rmia` installs k3s on a client's servers, adds nodes to it, and registers the cluster with RMIA
Platform under an organization and a business unit. It replaces, for clients, what the operations
team does today with `vela cluster join` and the scripts of `onprime-infra/k3s-platform`.

The skeleton (`login`, `logout`, `whoami`, `remote cluster init`, `cluster create`, `remote server add`, `cluster enable`, `cluster disable`, `remote private-link create`) is written; the rest of
this page is still to build.

## Decisions taken

| Topic | Decision |
|---|---|
| Language, repository | Go (cobra), new repository `github.com/cml-x/rmia-cli`, one binary per OS |
| Access to the hub | Through the API of the platform with the user's token from the sign-in service. The CLI never holds a kubeconfig of the hub |
| Sign-in | `rmia login`, authorization code with PKCE in the browser, as the console; device code with `--no-browser` |
| Labels of a cluster | Prefixed keys, `rmia.io/org` and `rmia.io/business-unit` |
| Owner of a cluster | A business unit (`--business-unit`, its organization is deduced) or a whole organization (`--org` alone, every business unit of it sees the cluster). One of the two is required |
| Reaching the client's API | Public address, port 6443 open to the hub only |
| What `rmia remote` installs | k3s and the client side of a private link, on the host |
| Services of the platform | `rmia cluster enable <addon>` and `rmia cluster disable <addon>` add a cluster to an addon of the hub or remove it. `otel` first, other addons later |
| Traefik | Option of the CLI |
| `rmia remote server add` | Agents only |
| Settings of an addon | Set by the platform when it sets the addon up; the CLI never sends any |
| Shared clusters | `rmia.io/shared=true` offers a cluster of the platform to every business unit. The CLI cannot register one, and no business unit can change it |
| Value of `rmia.io/org` | The id of the organization in the sign-in service, which never changes; its name goes in the annotation `rmia.io/org-name` |
| `cluster create` and k3s | Separate commands. `cluster create` takes the kubeconfig only and never reaches a server; `rmia remote cluster init` writes the kubeconfig it takes |
| Release | GitHub releases with checksums, and an install script |

## Commands

```text
rmia login | logout | whoami
rmia remote cluster init           --host --user --ssh-key [--k3s-version | --channel] [--traefik=false] [--servicelb=false]
                           [--tls-san] [--node-label] [--hub-cidr] [--kubeconfig-out]
rmia remote private-link create  --host --user --ssh-key --file <environment>-<link>-wireguard.conf|-ipsec.conf
                           [--psk-file] [--name]
rmia cluster create        --name (--org | --business-unit) --kubeconfig [--endpoint]
rmia cluster delete <name> --yes
                           [--provider] [--region] [--endpoint]
rmia remote server add              --server-host --host --user --ssh-key [--node-label]
rmia cluster enable <addon>        --cluster (--org | --business-unit)
rmia cluster disable <addon>       --cluster (--org | --business-unit)

rmia set-bu [<bu>] | switch-bu; rmia bu list | create <name> [--use]
rmia set-env [<environment>] | switch-env
rmia cluster list
rmia target list [--cluster] | create --cluster --alias | delete <target>
rmia env list | create --alias --target [--type] | status | events [--warnings] [--resource] | usage | delete <environment>
rmia service list | status | activate | set | apply [--wait] | recycle | delete   <service>
rmia link list | create | set | apply [--wait] | status | file | recycle | delete   <link>
rmia policy list | create | rules <ingress|egress> | status | apply [--wait] | recycle | delete   <policy>
rmia log destination list | create <kind> | delete <name>
rmia log flow list | create --destination | delete <name>
rmia capacity list | show | enable | disable   <kind>/<name> [<capacity>]
rmia app show | components | resources | resource | instances | instance | endpoints
         | revisions | workflow | deployments | deployment   <kind>/<name> [...]
rmia integration|group list | status <name> | create <name> | set | apply [--last-build] | rollback <name> <revision> | recycle --yes | delete --yes
rmia integration create <name> --routes <file>... | --project <p> --ref <tag|branch> [--apply] [--wait]
rmia integration source <name>; rmia integration|api gateway|api auth-gateway|stream cluster|ai gateway scale <name>
rmia build queue | logs <integration> [--step] [--contains] [--tail]
rmia integration capacity list <name> [--capacity] | set | reset <name> <capacity>; rmia group bind|unbind <group> <component>
rmia api gateway|upstream|instance|auth-gateway|group <same commands>
rmia api gateway listener list | options | add --protocol [--domain] [--certificate] [--port] [--name]   <gateway>
rmia stream cluster|user|topic <same commands> [--cluster]
rmia ai gateway|provider|model|tool <same commands> [--gateway]; rmia ai gateway listener list | options | add <gateway>
rmia secret templates | template <t> | list | show | reveal | create <t> <name> --file|--stdin | set | delete --yes
rmia secret distribute | undistribute <name> [--env]; rmia secret distributions [<name>]
rmia project list | templates | create <name> [--template] [--no-fetch] | fetch <name> | delete <name> --yes
rmia project files <name> | read <name> <path> | write <name> -m [--file <path>=<file>]... [--move <old>=<new>]... [--remove <path>]... [--regenerate-pom]
rmia project push [<folder>] -m [--project] [--branch] [--file]... [--delete] [--dry-run] [--regenerate-pom [--prune-pom]]
rmia project init [<name>] [--dir] [--description]
rmia route init [<file>] [--from <uri>] [--id] [--print]
rmia route from-schema <project> <schema> [--version] [--operations <id>]... [--validation=false] [--branch] [-m]
rmia project from-schema <name> <schema> [--version] [--operations <id>]... [--validation=false] [--description]
rmia project schema link | update <project> <schema> [--version] [--branch] [-m]
rmia schema list [-q] [--type] [--label]... | show <name> [--version] | versions <name> | references <name>
rmia schema check | publish <name> --file [--type] | create <name> --type --file | version create <name> --file
rmia schema version publish <name> <version> | version state <name> <version> <state> | draft update <name> <version> --file [--based-on]
rmia schema metadata set <name> | rules show | set [<name>] | delete <name> [--version] --yes
rmia project release <project> --tag | --next patch|minor|major [--notes | --notes-file] [--ref] | releases <project>
rmia project catalog runtimes | list [--kind] [--query] [--tag]... [--provider]... [--page] [--page-size] | show <name> [--kind] [--query]
rmia project git-source show | set --provider
```

The commands from `set-env` on go through environment-service (`/cloud/v1`), which does what the
console does: same names, same payloads, same order of operations, same states. The CLI holds
none of that logic, so that a part made from the CLI is the one the console shows, and the
console can move to the same routes. Lists and statuses take `-o json`; the states carry the
label and the signal of the console (green, orange, red, gray). `--business-unit` and `--env`
replace, for one command, the business unit of `set-bu` and the environment of `set-env`.

What KubeVela calls a trait is a capacity for the CLI and its API: the routes, the answers and
the help say capacity, and only the identifier of a capacity (`cis-registry`) is the type of the
trait it writes.

`rmia app` reads the KubeVela application behind a part of an environment through
environment-service (`/cloud/v1/environments/<env>/apps/<kind>/<name>/...`), which resolves the
application and the component of the part, then reads what the detail pages of the console read:
the status of the application in the environment, its components, its applied resources, the
VelaQL views `component-pod-view`, `pod-view`, `service-endpoints-view` and
`application-resource-detail-view`, its revisions, workflows and records. The states are ported
from applications-manager (`application-status.ts`, `components-page.ts`, `pod-row.tsx`).

`rmia project` talks to the project service (`/assets/v1`) as the Projects pages do. The files
of a project come from `GET /assets/v1/repositories/<bu>/<repo>/archive`, a zip the Git provider
makes, extracted without its top folder into a folder that must be absent or empty.
`rmia project push` reads the tree of the branch with `GET .../contents`, one call per folder,
compares the Git blob SHA-1 of each local file with the `sha` the provider gives, and sends the
differences in one commit, `POST /assets/v1/<bu>/repositories/<repo>/contents`. Each update and
deletion carries the sha it was compared with, so a project changed in between is refused.

`rmia schema` talks to the schema registry through the project service
(`/assets/v1/<bu>/schemas`), as the Schemas pages do. A schema is named by its identifier; the
numbers and the group the registry keeps are not shown. `check` posts to `schema-checks`, which
tries the content on a copy the registry then drops. The platform keeps no list of the projects
that hold a copy of a schema: the helps say so where it matters.

| Choice | Reason |
|---|---|
| A project gets a copy of a published version, recorded in `rmia-schemas.json` with its fingerprints | The integration starts without the registry, and a new version changes nothing until it is asked for |
| A YAML content is written in JSON | The build reads the YAML files among the resources as routes; the integration editor writes JSON too |
| A copy changed by hand is not replaced | The change would be lost without a word |
| The routes of a contract carry the names and the files of the integration editor: `direct:<operationId>`, `route-<operationId>`, one file per tag, `rest-api.camel.yaml` | A project started here is continued there |
| The REST definition does not name the contract beside its verbs, and a verb does not repeat the id of its route | Camel 4.8 and 4.22 refuse to start with either one. Naming the contract alone starts, but Camel 4.22 answers 404 to every call when the contract has no base path |
| `clientRequestValidation` on, with the required body given as a parameter | Camel then refuses a request without a required parameter or body, or with a value, a content type or a JSON that is wrong. It does not compare the fields of the body with their schema |

`--regenerate-pom` finds the dependencies with `internal/pom`, a port of the inspection of
`@orsetra/camel-pom-gen`, which the Web IDE uses, on the same catalog file
(`camel-catalog-3.39.1.yaml`), which `scripts/generate-catalog.py` of that package makes from the
version of the Quarkus platform of `internal/pom/template.xml`. A change of the inspection or of the
catalog goes in both. A component the catalog does not have is named, not left out in silence. Both edit
the `pom.xml` in place and keep a component that no route names, since Java code, an endpoint
option or a stylesheet may need it; `--prune-pom` removes it, in the CLI only. A project without
`.camel.json` gets the one of `internal/pom/camel.json`, with the dependencies of the template
`blank`: the build of an integration takes the `pom.xml` as it is, and without them it sends neither
metrics nor traces, whatever the properties the platform gives it.

`rmia project validate` reads the files of the project as its archive gives them (`internal/validate`)
and runs no Maven: it answers in seconds, and the build stays the judge of the options of a
component. It takes the names of the components from the catalog of the integration editor, for
Quarkus, and the dependencies from the inspection above, so what it asks for is what
`--regenerate-pom` adds. What may be right in a way it cannot see is a warning: a `pom.xml` with a
parent or kept by hand, a component Java code may add. `rmia project diff` compares two archives,
since the Git sources do not all compare two refs through project-service.

SSH uses a key only (`--ssh-key`, or the SSH agent), with `known_hosts` checked; a host that is
not known is refused unless `--accept-new-host` is given. Every command can be run again and keeps
what is in place, like the scripts it replaces.

### The help of each command

People and agents learn the CLI from `rmia <command> --help`, so each command carries a full help,
written in the same change as the command:

- `Short`, `Long` and `Example`, each example a complete command starting with `rmia`;
- every option described, with its default when it has one; a required option ends its description
  with `(required)`, which `requireFlags` adds;
- the `Long` says what is needed first (`rmia login`, `set-bu`, `set-env`), what the command reads
  and writes, what it prints, whether running it again is safe, and which command comes next.

`internal/cli/help_test.go` fails when a command lacks any of it.

### rmia mcp serve

An agent with a shell runs `rmia` and reads its help; `skills/rmia/SKILL.md` tells it how. An agent
without a shell gets the same commands as MCP tools from `rmia mcp serve`, over the standard input
and output, with the session of `rmia login`.

A tool is a command, and nothing about it is written twice. `internal/mcpserver` takes a list of
command paths and builds each tool from the cobra command: the name is the path joined by
underscores, the description is `Short` and `Long`, the input has one property per positional
argument and per option, required when the option is. A call builds the command tree again,
passes the input as arguments and runs the command in the process; the answer is what it prints,
with `-o json` whenever the command has it. An error of the command is an error of the tool, with
its message, so that the agent can correct its call.

| Choice | Reason |
|---|---|
| Three groups of tools, `projects`, `operations` and `infra`, on one server | Past some forty tools an agent chooses less well, and each description takes room in its context. A tool belongs where its effect is: the code of a project, what runs in an environment, or the environment itself. `whoami`, `bu_list` and `env_list` are announced with any of them |
| One list for all, each tool declared with its group (`Entry.Toolset`, `Family.Toolset`) | `rmia mcp serve` and the hosted server read the same declaration, so they cannot differ. A tool without a group stops the start |
| A selection shows tools and gives no right (`internal/mcpserver/toolsets.go`) | The API applies the rights of the user. A tool left out is not run either: the answer names its group |
| `discovery=true` announces seven tools, with `tool_search` and `tool_call` (`internal/mcpserver/discovery.go`) | The definitions of all the tools take a large part of the context of an agent before it has done anything. The groups stay the usual way: a client asks the user about each tool it knows, and with `tool_call` it only knows one |
| `tool_call` becomes the call of the tool it names before anything else reads the request | The selection, the quota, the log and the checks of the arguments are those of a direct call, with no second list to keep |
| `tool_search` matches words, weighed by where they stand and how rare they are, with a short list of synonyms | It answers at once, without a model or an index to keep, and always the same. The helps are in English, so are the searches |
| A chosen list, `mcpTools` in `internal/cli/mcp_cmd.go` | Each tool takes room in the context of the agent on every request. The list holds what reads, changes and deletes an environment, its parts and its objects |
| One tool for the same command of every kind, `mcpFamilies` | Integrations, groups, API objects, messaging objects and those of Agent Router share their commands. `resource_status` with a `kind` stands for fourteen commands; one tool each would be about 135 tools instead of 52 |
| `gateway_listener_*` take a `kind`, `api-gateway` when none is given (`Family.Usual`) | They served API gateways alone before AI gateways came: the calls written then still work |
| An option some kinds lack says which kinds take it | `cluster` is for `stream-user` and `stream-topic`; given for another kind, the call is refused before the command runs |
| `--routes` takes files as a name and a content | Written to a temporary folder for the time of the call, under the name given, which sets the language of the route |
| `secret reveal`, `create` and `set` left out | The values of a configuration do not pass through an agent; it reads templates, lists, distributes and deletes |
| `login`, `set-bu`, `set-env`, every command of `remote` and `cluster create` left out | They open a browser, change the defaults of the machine, or open an SSH access to a server, which is for a person only. A tool acts through the API of the platform and nothing else |
| The tools that read RMIA Observe take an object, never a query (`internal/cli/observe*.go`) | The environment, then the object, are looked up in the business unit of the call before anything is asked of RMIA Observe, and the query is written by rmia. No answer names an organization of the store, a stream or its address, and there is no tool to list the streams |
| 60 readings of RMIA Observe a minute for each user, on each instance of the hosted server (`hosted/observing.go`) | A loop of an agent must not weigh on the store everyone shares. The business unit, the environment and the period of each reading are reported with its user; the text searched is not |
| A command that starts or stops one Camel route left out | The platform has no such order for a running integration |
| `project init`, `fetch`, `push` left out | They read or write the files of a project on the machine |
| `project_create` always with `--no-fetch`, without `--dir`, under a description of its own (`Entry.Always`, `Entry.Description`) | The project is made on the platform; its files are written nowhere, and the help of the command would promise a folder |
| `route_init` always with `--print`, under a description of its own | The route comes back as text, which the agent gives to `resource_create` as `routes`; nothing is written on the machine |
| `env_create` without `--use` (`Entry.Without`) | The option changes the environment of the machine; the hosted server keeps no context and would refuse it once the environment is made |
| `--file` and `--set` become one `settings` object | An agent without a shell has no file to give; the object goes through a temporary file |
| No `output` property | The answer is always the JSON of the platform |
| Positional arguments after `--` | A value starting with a dash is never read as an option |
| Hints: read-only, write, destructive | Set per entry of the list; `delete`, `recycle`, `unbind`, `undistribute`, `capacity disable` and `capacity reset` are destructive, so that the application can ask first |
| Answers and helps name the tools and their inputs, not the commands and their options | A text of a command reaches the agent in the words of the tools: "give --env" becomes "give env", and "rmia integration apply orders" becomes "resource_apply (kind integration, name orders)", an option being read with the command named before it. The help of a tool prints what `-o json` gives, since a tool always asks for JSON. On the hosted server, `rmia login`, `rmia set-bu`, `rmia set-env` and `~/.rmia` are left out of the answers and the helps, since its callers have none of them |
| `--yes` stays an input of the tools that have it | The agent states the confirmation of the user, as the command line does. Only `yes: true` confirms: `false`, like `--yes=false`, is refused before the platform is called |

A command added to the list needs its positional arguments named there; the server refuses to
start when their number differs from the usage line, and the tests of `mcp_test.go` start it. A
family has its description written in the list, since the help of each kind names its own.

The same list backs a server over HTTP, for the agents that cannot start a local command. The
package `hosted`, the only one outside `internal`, gives its handler; the service that deploys it is
`console-ui/apps/mcp-service`, which reads where to listen and which platform to serve, and starts the
export of the telemetry.

| Choice | Reason |
|---|---|
| A call runs over the token of its caller | Nothing is shared between two users. The token stands for the files of `~/.rmia`: it is the session, and the context holds the organization only |
| No business unit and no environment kept | The server has no session; the agent gives `business_unit` and `env` on each call, and the instructions of the server say so |
| The token is checked by asking the sign-in service who it belongs to | Works with a token that is not a JWT; the answer is kept one minute, and gives `whoami` the user and the organization |
| The token goes to the API as it is | The API applies the rights of the user, as for the console; the server holds no credential of its own |
| 401 with the address of `/.well-known/oauth-protected-resource/mcp` | It is how an MCP client learns where to sign in (RFC 9728) |
| The settings come from `<platform>/api/cli` | The same source as the CLI: sign-in service, API and scopes, per region |

The sign-in service knows one client for this server, with one return address, `<server>/mcp/callback`,
and it registers no application on demand. Each application of an agent has its own return
address, so the server stands between the two (`hosted/oauth.go`): an application registers at
`/mcp/register` and sends the user to `/mcp/authorize`; the server signs the user in to the
sign-in service as its one client, gets the code at `/mcp/callback`, and the application
exchanges at `/mcp/token` a code of the server for the tokens of the sign-in service.

| Choice | Reason |
|---|---|
| No table: a client id, a sign-in under way and a code are values sealed with the key of the server | Any instance reads what another wrote, and a restart loses nothing. Each value carries its kind and its end, so a client id is never taken for a code |
| A page names the application and where it sends the user back, before the sign-in | The sign-in service may sign in a user it already knows without showing anything. Without the page, a link could hand the code of that user to an application they never chose |
| The page is confirmed only from the browser that opened it | A value in a cookie and in the sealed request must match; another site cannot make the user confirm |
| PKCE on both sides | The application proves at `/token` that it started the sign-in; the server does the same with the sign-in service |
| The tokens are those of the sign-in service | The server issues none and holds none: the API checks them as it checks those of the console |
| The groups chosen in the address, `/mcp?toolsets=projects,operations`, or in the header `X-RMIA-Toolsets`; `readonly=true` keeps the tools that read (`hosted/toolsets.go`) | One address, one sign-in and one route to maintain, and no setting in the application. The address wins over the header, for the clients that keep no parameter. Without either, every tool is announced |
| An unknown group is a 400 that lists the valid ones, before the sign-in | Ignored, it would announce tools nobody asked for |
| Every address under `/mcp`, the metadata at `/.well-known/<name>/mcp` | The server shares the host of the console, which routes these paths to it; the standards look for the metadata at the root of the host, followed by the path of what they describe |
| Pages after the sign-in pages: same card, same theme cookie, English or French after the browser | A person passes from one to the other in the same sign-in |
| An application of the machine is named as such, a site by its host | A localhost address tells a person nothing; the host of a site is what lets them refuse a request they did not start |
| A return address is https, this machine over http, or a scheme of an application | What a hosted application, a local one and a desktop one use; `javascript:` and the like are refused |
| One MCP server for every caller, its tools read once (`mcpserver.Shared`); a call builds the one command it runs | A server built for each request cost 4 MiB and 25 ms a call, and 200 calls at once took the service down for lack of memory. Now a call under way holds about 100 KiB: the caller is read from the request, and of the commands of rmia only the one called is built. `RMIA_LOAD=1 go test ./hosted -run LoadByLevels -v` is the bench |
| Limits on the calls served together and on their size, connections kept open to the platform (`hosted/load.go`) | A few dozen agents call at the same moment. Over 1024 calls an agent is answered 503 with the time to wait, so the calls under way keep their memory; a call is 8 MiB at most. The client keeps 64 connections per host, where the default of two had each call open its own. The calls that arrive together with one token share one check with the sign-in service |
| Telemetry through the OpenTelemetry API, the exporters left to the service (`hosted/telemetry.go`) | The package reports one span and one line of log per request and per tool called, and carries the trace on to the API; the service installs the providers, so the CLI links no exporter. With no provider nothing is recorded |
| A span named after its route, the query of the address taken off, a tool by its name and how it ended | One route is one name. A sign-in returns its code in the query; what a tool is given or answers belongs to the user. Neither is reported, nor a token |

### rmia login

The CLI signs in the way the console does, authorization code with PKCE (S256). It listens on
`127.0.0.1:53682`, opens the sign-in page in the browser with the redirection
`http://127.0.0.1:53682/cli/callback`, checks `state` on the answer and trades the code for the
tokens. On a host without a browser, `--no-browser` falls back on the device code.

The tokens go in `~/.rmia/credentials.json` (mode 600) and are renewed on their own. The
organization of the user, read from the ID token, goes in `~/.rmia/config.json`, and `login` ends
by printing what `whoami` prints.

### What the services see of the CLI

The CLI exports no telemetry: it runs for seconds on the machines of the clients, and the services
it calls are the ones measured. Every request it sends carries the User-Agent
`rmia/<version> (<os>/<arch>)`, by which its calls and the versions in use are found in the traces
of the platform, and a W3C `traceparent`, sampled, with one trace for the run of a command and one
span per call. A process that serves several requests starts a trace for each with
`platform.WithTrace`.

### The context, ~/.rmia/config.json

| Key | Written by |
|---|---|
| `region`, `platformUrl`, `issuer`, `apiUrl`, `clientId`, `scopes` | `rmia config init`, which the install script runs, with `--region` or for the default region |
| `org` | `rmia login` |
| `businessUnit` | `rmia login`, `rmia set-bu [<id or name>]` or its list, `rmia bu create --use`, after checking it is one of the user's organization |
| `businessUnits` | `rmia login`, `set-bu`, `bu list`, `bu create`: those of the organization at the last reading |
| `environment` | `rmia login`, `rmia set-env [<name or alias>]` or its list, `env create --use` |

A region `eu` is `https://eu.platform.rmia.io`, signed in at `eu.auth.rmia.io`, with its API at
`eu.api.rmia.io`; without region, `platform.rmia.io`. `config init` takes only the region: it
asks the platform of that region, at `<platform>/api/cli`, for the sign-in service, the client id
of the CLI, its scopes and the API address. The route is public, since a native application has
no secret; its client id is `RMIA_CLI_CLIENT_ID` on the deployment of the platform app. The file
holds no secret.

`cluster create`, `cluster enable` and `cluster disable` act in the business unit of the file. `--business-unit`
or `--org` replace it for one command. Signing in to another organization drops the business unit,
and `config init` keeps the organization and business unit only when the platform stays the same.

### Choosing the business unit and the environment

`login` does what the console does after signing in. It reads the business units of the
organization (projects of the sign-in service) and keeps them; the one already chosen stays while it exists,
else the only one is taken, else the person chooses in a list. With none, the person names a first
one: the name, written in capitals, 12 characters at most, goes to `POST
<platform>/api/auth-server/business-units`, the route the console creates business units with.
A business unit newly chosen is prepared as the console prepares it: `POST
/core/setup/projects/<id>/provision`, then `POST /core/setup/users/self/ensure?check=vsc,velaux`.
The environment follows: the one chosen while it exists, the only one, a list, or, with none, an
alias given by the person and the target chosen. A command that needs a business unit or an
environment none was chosen for asks the same way. Questions are asked only when the input and
the output are a terminal (`Deps.Prompt`); `rmia mcp serve` and the hosted server never ask.

### Many rmia at once

Dozens of agents may run `rmia` together on one machine, and an MCP server runs its tool calls
together. `internal/filestore` keeps `~/.rmia` sound:

| Risk | Answer |
|---|---|
| Two writers of one file | Each writes a temporary file of its own, then renames it over the file |
| A reader seeing half a file | The rename replaces the file whole; on Windows, files are read with `FILE_SHARE_DELETE`, so a rename is not refused by a reader, and refusals of a file in use are tried again |
| A change lost between reading and writing `config.json` | `ContextFile.Update` applies the change under a lock between processes (`config.json.lock`), on the file as it is then. A person choosing in a list does it outside the lock |
| The session renewed by several at once | The sign-in service gives a new refresh token on each renewal and refuses the old one. The renewal holds a mutex and the lock `credentials.json.lock`, reads the file again once it has them, and renews only if no other did |
| A machine losing power | `credentials.json` is written to the disk before it is renamed (`WriteDurable`); the other files, which can be had again, are not, as a flush costs about 100 ms |

The tests run these cases in real processes: 12 writing one file under its lock while another
reads it, and 10 renewing an expired session, 4 calls each.

### rmia remote cluster init

1. Checks the host (OS, CPU, memory, free disk), as `install.sh` does.
2. Downloads `https://get.k3s.io` to the host, prints its sha256, runs it with
   `INSTALL_K3S_VERSION` or `INSTALL_K3S_CHANNEL`.
3. Writes `/etc/rancher/k3s/config.yaml` from the options: `tls-san` (the public address, always),
   `disable: [traefik]` with `--traefik=false`, `disable: [servicelb]` with `--servicelb=false`,
   `node-label`.
4. Opens 6443 to the addresses of the hub only (`--hub-cidr`, default given by the API) with ufw
   when it is active.
5. Restarts k3s when `config.yaml` is newer than its last start: the script leaves a running k3s
   of the same version as it is, so a new option would never apply otherwise. The dates decide,
   not the run, so a run stopped between the file and the restart is caught up by the next one.
6. Waits for the node to be `Ready`, writes a kubeconfig whose server is the public address
   (`--kubeconfig-out`, default `~/.rmia/clusters/<host>.yaml`).

Traefik is kept by default: on k3s, the gateway definition of the envoy-gateway addon leaves the
proxies of a public gateway in `ClusterIP` and counts on this Traefik to publish them on 80 and 443
(`IngressRoute`, `IngressRouteTCP`). Without it, a public gateway has no way in.

### rmia cluster enable and rmia cluster disable

A KubeVela addon is enabled once on the hub, with the list of clusters it is deployed to (its
argument `clusters`). `rmia cluster enable otel --cluster paris-1` adds the cluster to that list and
`rmia cluster disable` removes it; neither turns the addon on or off for the other clusters.

The CLI calls `POST /cloud/v1/clusters/<cluster>/addons/<addon>/enable` (or `disable`) of the
environment service, with the business unit or the organization as for `cluster create`. The
service:

1. finds the addon in its catalog (`src/constants/cluster-addons.js`, `otel` → `otel-collector`).
   A new addon is one more entry there; the CLI does not change;
2. checks that the cluster belongs to the business unit, or carries the id of the organization;
3. reads the status of the addon in VelaUX. An addon the platform has not set up is refused (409);
4. updates it with its own arguments, the new list of clusters and the installed version, so that
   a client never upgrades the addon of everyone. An empty list means every cluster to KubeVela:
   removing the last cluster disables the addon instead.

The arguments of an addon are the same for every cluster it runs on. For `otel-collector` today,
that is one OpenObserve organization and one account (`openobserveOrg`, `openobserveAuth`): the
telemetry of every client would land in the same place. Sending each organization's telemetry to
its own OpenObserve organization needs the addon to take settings per cluster, which is still to
decide.

### rmia remote private-link create

Installs the client side of a private link from the file the console gives (**Download the file**,
written by `environments-manager/app/lib/private-link-setup.ts`). The file names the link and its
environment in its first line, and leaves the secrets to fill. The environment opens the tunnel,
so this side sets no endpoint and waits.

A WireGuard file is installed in five steps.

1. `wireguard-tools` is installed with apt, dnf or yum when `wg` is missing.
2. The private key is made on the host with `wg genkey`, once, in `/etc/wireguard/<name>.key`, and
   put in `/etc/wireguard/<name>.conf`. It never leaves the host, and a second run keeps it, so the
   public key entered in the console stays right. `<name>` is the link's name cut to the 15
   characters of an interface, or `--name`.
3. ufw opens the `ListenPort` of the file in UDP.
4. `wg-quick@<name>` is enabled at boot, and restarted only when the file changed.
5. The command prints the public key and the address of the host, to enter in the link.

An IPsec file is installed with strongSwan (`strongswan-swanctl` and `charon-systemd`, or
`strongswan`). The shared key agreed with the environment comes from a local file (`--psk-file`),
goes in the `secrets` section in the `0s` (base64) form and reaches the host through standard input
only. The file lands in `/etc/swanctl/conf.d/<name>.conf` (mode 600), ufw opens UDP 500 and 4500,
the service is enabled and `swanctl --load-all` loads the connection.

Any other value the console left to fill, such as `<identity of the remote side>`, stops the command:
it is completed in the link, then the file is downloaded again. The state of the tunnel is read at
the end (`wg show <name> latest-handshakes`, `swanctl --list-sas`); a tunnel not yet open is not an
error, since the environment connects once the console has the answers.

The host here is the end of the tunnel. Reaching other machines of the client's network through it
(IP forwarding, routes) is left to the client's network team.

### rmia cluster create

The command follows `vela cluster join` without running it. The join stays on the hub, where VelaUX
does it (`joinClusterByKubeConfigString`).

1. Reads the kubeconfig (`--kubeconfig`), replaces `127.0.0.1` with the public address
   (`--endpoint`), renames the context, and
   validates it as `LoadKubeClusterConfigFromFile` does (one cluster, one user). The CLI does not
   try the server: port 6443 is open to the hub only, so the hub's join is the test.
2. Calls `POST /cloud/v1/clusters` of the environment service with the body
   `{ name, provider, region, kubeConfig, org }`, and the header `x-business-unit-id` when
   `--business-unit` is given.
3. For a business unit, the backend checks that the user may edit it, finds its organization in
   OpenFGA and sets `rmia.io/org` and `rmia.io/business-unit`. For an organization alone, it checks
   that the user is an admin of it and sets `rmia.io/org` only. It then passes the request to VelaUX.
4. Prints the cluster, its endpoint and its labels.

The labels are set by the backend from what it has checked. `--org` and `--business-unit` choose
among the user's memberships; they are never trusted as given. A business unit sees its own
clusters, those of its organization and the shared ones.

### rmia remote server add

The command follows `add-node.sh` and the k3s documentation (requirements, network options,
configuration) in seven steps.

1. Checks both hosts. The server must run k3s; the new node must not have the server's hostname,
   since k3s names a node after its host.
2. Loads the WireGuard kernel module on both, which the WireGuard backend of flannel needs on
   every node before it is turned on.
3. Opens the ports k3s lists, with ufw where it is installed. That is 6443/tcp from the agent to
   the server, 10250/tcp and 51820-51821/udp both ways.
4. Checks that the agent reaches `https://<server>:6443/cacerts`, the first request of a joining node.
5. Writes `/etc/rancher/k3s/config.yaml.d/10-nodes.yaml` on the server (`node-external-ip`,
   `flannel-backend: wireguard-native`, `flannel-external-ip: true`). Flannel options are set on
   servers only. Writing it the first time restarts k3s on the server once.
6. Installs the agent with the official script, at the k3s version of the server (servers are
   upgraded before agents), with `K3S_URL`, `--node-external-ip` and `K3S_TOKEN`. The token is
   read from `/var/lib/rancher/k3s/server/node-token` and passed on standard input, never on a
   command line. An agent already running is kept.
7. Waits for the node to be ready, then sets `--node-label` again with `kubectl label --overwrite`,
   since labels given at installation apply only when the node registers.

Server and agent are reached with the same `--user` and `--ssh-key`; host names are resolved to
their IP, which `node-external-ip` requires.

## Changes outside the CLI

| Where | Change |
|---|---|
| Sign-in service | One native application per region, authorization code with PKCE and device code, redirections `http://127.0.0.1:53682/cli/callback` and `http://localhost:53682/cli/callback` in development mode (`--callback-port` needs its own redirection) |
| environment-service `POST /clusters` | Accept `kubeConfig` and `org` in the body schema (today only `name`, `provider`, `region`, `config`; Fastify drops the rest), check the memberships, set `rmia.io/org` and `rmia.io/business-unit` |
| environment-service `GET /clusters` | Filter on the new keys. Today the list filters on `<organization>=yes` and `<region>=yes` (`label-builder.js`), while creation sets `project=<business unit>`: two conventions to retire together |
| Existing clusters | Relabel them once with the new keys before the old ones are removed |
| environment-service, addons | `POST /clusters/:id/addons/:addon/enable` and `/disable`, with the catalog of addons a client may use (done) |
| otel-collector addon | Settings per cluster, so that each organization's telemetry goes to its own OpenObserve organization |
| A new route or setting | Addresses of the hub to allow on port 6443 |
| environments-manager | Read the new keys wherever it shows or filters clusters |

## Order of work

1. Backend: labels and body schema of `POST /clusters`, listing on the new keys, relabelling.
2. CLI skeleton, `login`, `remote cluster init`, `cluster create`, tested on a k3s in a VM.
3. `remote server add` (done).
4. `cluster enable` and `cluster disable` (done), then settings per cluster in the otel-collector addon.
5. `remote private-link create` (done).

## Release

The pipeline of GitLab builds a release from a tag `v*`: GoReleaser makes the binaries for
Linux, macOS and Windows (amd64, arm64) and publishes them as a GitHub release with a checksums
file, `install.sh` and `install.ps1`. The job first pushes the tag to GitHub with its commit, and the release
names that commit, so that what is downloaded is what the pipeline tested. GitHub keeps the
downloads and the module path; GitLab runs the builds. An install script,
`curl -sfL https://github.com/cml-x/rmia-cli/releases/latest/download/install.sh | sh`, picks the
binary of the machine, checks its sum and places it in `/usr/local/bin`. On Windows the same
script runs in Git Bash, and `install.ps1` serves PowerShell; both place `rmia.exe` in
`%LOCALAPPDATA%\Programs\rmia`, added to the PATH of the user, so that one copy serves every
shell.
