package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

var integrationKind = workloadKind{
	command: "integration", path: "rmia integration", one: "integration", many: "integrations",
	collection: "integrations", groups: "capsules", componentType: "integration", console: "/runtime", view: "integration",
	settings: "settings of the integration",
	about: `An integration runs Camel routes in an environment, on RMIA Integration Engine. Its routes are
given inline, as files (--routes), or come from a project at a branch or a tag (--project, --ref).
It lives in an application of its own, or in an integration group (--group).`,
	proposed: true, inGroup: "integration group",
	metrics: []string{"camel", "jvm"}, traced: true,
	example: " orders --routes routes.yaml --apply --wait 5m\n  rmia integration create billing --project billing --ref v1.2.0 --apply",
}

var integrationGroupKind = workloadKind{
	command: "group", path: "rmia group", one: "integration group", many: "integration groups",
	collection: "capsules", console: "/runtime", view: "group",
	settings: "settings of the group",
	about: `An integration group gathers integrations deployed together. It is bound to the environments it is
deployed to.`,
	proposed: true, isGroup: true, example: " orders-flows",
}

var apiKinds = []workloadKind{
	{
		command: "gateway", path: "rmia api gateway", one: "API gateway", many: "API gateways",
		collection: "api-gateways", componentType: "gateway", console: "/api-manager", view: "gateway",
		about: `An API gateway receives the calls of the outside on its listeners and routes them to the API
instances. It is created with its security, backend traffic and client traffic policies.`,
		proposed: true, generated: true, example: " --alias edge --file gateway.json",
		metrics: []string{"http", "traffic"}, traced: true,
	},
	{
		command: "upstream", path: "rmia api upstream", one: "upstream", many: "upstreams",
		collection: "upstreams", componentType: "backend", console: "/api-manager", view: "upstream",
		about: `An upstream is a service outside the platform an API calls: public host names (target fqdn),
public addresses (target ip), or a service of the environment (target service). Private, local
and internal names and addresses are refused, as in the console.`,
		proposed: true, example: " erp --set target=fqdn --set 'fqdns=[{\"host\":\"erp.example.com\",\"port\":443}]'",
	},
	{
		command: "instance", path: "rmia api instance", one: "API instance", many: "API instances",
		collection: "api-instances", groups: "gateways", componentType: "api-instance", console: "/api-manager", view: "instance",
		about: `An API instance publishes a service of the environment on a listener of an API gateway. It is
created with its security and backend traffic policies, on its own or in an API group (--group).`,
		proposed: true, inGroup: "API group", example: " --file instance.json",
	},
	{
		command: "auth-gateway", path: "rmia api auth-gateway", one: "auth gateway", many: "auth gateways",
		collection: "auth-gateways", componentType: "auth-gateway", console: "/api-manager", view: "auth-gateway",
		about:    `An auth gateway gives tokens to the applications that call the APIs.`,
		proposed: true, generated: true, example: " --alias partners --file auth-gateway.json",
	},
	{
		command: "group", path: "rmia api group", one: "API group", many: "API groups",
		collection: "gateways", console: "/api-manager", view: "group",
		about:    `An API group gathers API instances deployed together.`,
		proposed: true, isGroup: true, example: " public-apis",
	},
}

var streamKinds = []workloadKind{
	{
		command: "cluster", path: "rmia stream cluster", one: "messaging cluster", many: "messaging clusters",
		collection: "cms-clusters", componentType: "cms-cluster", console: "/event-streams", view: "cluster",
		about: `A messaging cluster of RMIA Event Streams keeps the messages of its topics, on a local disk, in
an S3 bucket or in PostgreSQL (storage), and lets the clients in through its access points.`,
		streams: true, example: " bus --file cluster.json",
		metrics: []string{"clusterTraffic", "clusterMessages", "clusterPerformance"},
	},
	{
		command: "user", path: "rmia stream user", one: "messaging user", many: "messaging users",
		collection: "cms-users", componentType: "cms-user", console: "/event-streams", view: "user",
		about: `A messaging user is an account clients sign in to a messaging cluster with. Its name is drawn by
the platform, as in the console; a cluster that keeps nothing, or that clients enter without
signing in, takes no user.`,
		proposed: true, ofCluster: true, streams: true, example: " --cluster bus",
	},
	{
		command: "topic", path: "rmia stream topic", one: "topic", many: "topics",
		collection: "cms-topics", componentType: "cms-topic", console: "/event-streams", view: "topic",
		about: `A topic is a named stream of messages of a messaging cluster, that applications publish to and
read from. Its name keeps its dots; its component takes hyphens instead.`,
		ofCluster: true, streams: true, example: " orders.events --cluster bus --set partitions=3",
	},
}

var aiKinds = []workloadKind{
	{
		command: "gateway", path: "rmia ai gateway", one: "AI gateway", many: "AI gateways",
		collection: "ai-gateways", componentType: "ai-gateway", console: "/agent-router", view: "gateway",
		about: `An AI gateway of RMIA Agent Router gives applications one address for the models of several
providers, and agents one address for their tools. It says who may call: with tokenSource none,
the default, it answers anyone who reaches it.`,
		proposed: true, generated: true, example: " --alias assistants --set serviceType=internal",
		metrics: []string{"aiRequests", "aiModels", "aiTools"}, traced: true,
	},
	{
		command: "provider", path: "rmia ai provider", one: "provider", many: "providers",
		collection: "ai-providers", componentType: "ai-provider", console: "/agent-router", view: "provider",
		about: `A provider serves AI models: OpenAI, Anthropic, Azure OpenAI, another one that speaks the format
of OpenAI, or a service of the environment that does. Its key stays in a configuration of the
template ai-provider-key, named by credentialSecretName and distributed to the environment.`,
		example: " openai --set provider=openai --set credentialSecretName=<configuration>",
	},
	{
		command: "model", path: "rmia ai model", one: "model", many: "models",
		collection: "ai-models", componentType: "ai-route", console: "/agent-router", view: "model",
		about: `A model is the name applications ask an AI gateway for, and the providers that answer, in order:
the next one is tried when a provider cannot be reached or answers 429 or 5xx.`,
		ofGateway: true, example: " chat --set gateway=ai-gateway-x7k2p9 --set model=chat --set 'providers=[{\"name\":\"openai\",\"model\":\"<name at the provider>\"}]'",
	},
	{
		command: "tool", path: "rmia ai tool", one: "tool server", many: "tool servers",
		collection: "ai-tools", componentType: "ai-tools", console: "/agent-router", view: "tool",
		about: `A tool server is an MCP server agents reach through an AI gateway, at /mcp/<name> unless a path is
given. Agents see its tools as <name>__<tool>, those of the setting tools only when it is given.`,
		ofGateway: true, example: " erp --set gateway=ai-gateway-x7k2p9 --set host=mcp.example.com",
	},
}

func newIntegrationCommand(d Deps) *cobra.Command { return newWorkloadCommand(d, integrationKind) }

func newGroupCommand(d Deps) *cobra.Command { return newWorkloadCommand(d, integrationGroupKind) }

func newAPICommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "api",
		Short: "Create, apply, follow and delete the API gateways, upstreams, API instances and groups",
		Long: `The objects of API Manager in an environment: gateways, upstreams, API instances, auth
gateways and API groups. Each command does what the pages of the console do.`,
		Example: "  rmia api gateway list\n  rmia api instance status orders-api",
	}
	for _, k := range apiKinds {
		cmd.AddCommand(newWorkloadCommand(d, k))
	}
	return cmd
}

func newStreamCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "stream",
		Short: "Create, apply, follow and delete the messaging clusters, users and topics",
		Long: `The objects of RMIA Event Streams in an environment: messaging clusters, their users and their
topics. RMIA Event Streams must be active in the environment (rmia service activate
event-streams), as the console asks.`,
		Example: "  rmia stream cluster list\n  rmia stream topic create orders.events --cluster bus --apply",
	}
	for _, k := range streamKinds {
		cmd.AddCommand(newWorkloadCommand(d, k))
	}
	return cmd
}

func newAICommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ai",
		Short: "Create, apply, follow and delete the AI gateways, providers, models and tool servers",
		Long: `The objects of RMIA Agent Router in an environment: AI gateways, the providers of models, the
models applications call and the tool servers agents use. Create the gateway and the providers
first, then the models and the tool servers, which name them.`,
		Example: "  rmia ai gateway list\n  rmia ai model list --gateway ai-gateway-x7k2p9",
	}
	for _, k := range aiKinds {
		cmd.AddCommand(newWorkloadCommand(d, k))
	}
	return cmd
}

// integrationSource is where the routes of an integration come from, as the two modes of its
// panel in the console: files given inline, or a project at a branch or a tag.
type integrationSource struct {
	routes  []string
	project string
	ref     string
}

func (s *integrationSource) bind(cmd *cobra.Command) {
	cmd.Flags().StringArrayVar(&s.routes, "routes", nil, "route file sent inline (.yaml, .java, .xml, .kts, .js, .groovy); repeat it for several")
	cmd.Flags().StringVar(&s.project, "project", "", "project of the business unit the routes come from, instead of --routes")
	cmd.Flags().StringVar(&s.ref, "ref", "", "branch or tag of --project (default: its default branch)")
}

// languages are those the console reads from the extension of a file; any other is yaml.
var languages = map[string]string{
	".yaml": "yaml", ".yml": "yaml", ".java": "java", ".xml": "xml",
	".kts": "kotlin", ".kt": "kotlin", ".js": "javascript", ".groovy": "groovy",
}

func (s *integrationSource) properties(ctx context.Context, t target, properties map[string]any) (map[string]any, error) {
	if len(s.routes) > 0 && s.project != "" {
		return nil, errors.New("give the routes inline (--routes) or from a project (--project), not both")
	}
	if s.ref != "" && s.project == "" {
		return nil, errors.New("--ref goes with --project")
	}
	if properties == nil {
		properties = map[string]any{}
	}
	switch {
	case len(s.routes) > 0:
		sources := make([]map[string]any, 0, len(s.routes))
		seen := map[string]int{}
		for _, file := range s.routes {
			content, err := os.ReadFile(file)
			if err != nil {
				return nil, err
			}
			name := filepath.Base(file)
			language, known := languages[strings.ToLower(filepath.Ext(name))]
			if !known {
				language = "yaml"
			}
			source := map[string]any{"name": name, "language": language, "content": string(content)}
			if at, again := seen[name]; again {
				sources[at] = source
				continue
			}
			seen[name] = len(sources)
			sources = append(sources, source)
		}
		properties["mode"] = "inline"
		properties["sources"] = sources
	case s.project != "":
		git, err := projectSource(ctx, t, s.project, s.ref)
		if err != nil {
			return nil, err
		}
		properties["mode"] = "project"
		properties["git"] = git
	}
	return properties, nil
}

// projectSource is the git setting of an integration built from a project, as the console's
// picker writes it: the clone address of the project, and its branch or its tag.
func projectSource(ctx context.Context, t target, project, ref string) (map[string]any, error) {
	var repo struct {
		Data struct {
			Name          string `json:"name"`
			CloneURL      string `json:"clone_url"`
			DefaultBranch string `json:"default_branch"`
			Owner         struct {
				Login string `json:"login"`
			} `json:"owner"`
		} `json:"data"`
	}
	if err := t.call(ctx, http.MethodGet, t.path("/assets/v1/repositories/%s/%s", t.businessUnit, project), nil, &repo); err != nil {
		return nil, fmt.Errorf("project %s: %w", project, err)
	}
	git := map[string]any{"url": repo.Data.CloneURL, "repo": repo.Data.Name}
	if ref == "" {
		git["branch"] = repo.Data.DefaultBranch
		return git, nil
	}
	owner := repo.Data.Owner.Login
	if owner == "" {
		owner = t.businessUnit
	}
	var releases struct {
		Data []struct {
			TagName string `json:"tag_name"`
		} `json:"data"`
	}
	if err := t.call(ctx, http.MethodGet, t.path("/assets/v1/%s/repositories/%s/releases", owner, project), nil, &releases); err == nil {
		for _, release := range releases.Data {
			if release.TagName == ref {
				git["tag"] = ref
				return git, nil
			}
		}
	}
	var branches struct {
		Data []struct {
			Name string `json:"name"`
		} `json:"data"`
	}
	if err := t.call(ctx, http.MethodGet, t.path("/assets/v1/%s/repositories/%s/branches", owner, project), nil, &branches); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(branches.Data))
	for _, branch := range branches.Data {
		if branch.Name == ref {
			git["branch"] = ref
			return git, nil
		}
		names = append(names, branch.Name)
	}
	return nil, fmt.Errorf("%s has no release tag or branch %q; its branches are %s", project, ref, strings.Join(names, ", "))
}
