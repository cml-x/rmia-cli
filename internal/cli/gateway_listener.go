package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

// certificateTemplates are the templates of the configurations an HTTPS access point takes.
var certificateTemplates = []string{"tls-certificate", "issued-certificate"}

// listenerPorts are the protocols of an access point, with the port the console proposes.
var listenerPorts = map[string]int{"HTTP": 80, "HTTPS": 443, "TLS": 8443, "TCP": 8080}

var routeTypes = map[string]string{"TLS": "TLSRoute", "TCP": "TCPRoute"}

// openGateway is a gateway found in the environment, with where its capacities are.
type openGateway struct {
	at        located
	component string
	path      string
	public    bool
}

func (k workloadKind) openGateway(ctx context.Context, t target, name string) (openGateway, error) {
	at, err := k.locate(ctx, t, name)
	if err != nil {
		return openGateway{}, err
	}
	component, err := k.componentOf(ctx, t, at)
	if err != nil {
		return openGateway{}, err
	}
	var stored struct {
		Properties json.RawMessage `json:"properties"`
	}
	if err := t.call(ctx, http.MethodGet, t.path("/platform/v1/%s/%s/components/%s", at.collection, at.app, component), nil, &stored); err != nil {
		return openGateway{}, err
	}
	properties, err := componentProperties(stored.Properties)
	if err != nil {
		return openGateway{}, fmt.Errorf("the settings of %s cannot be read: %w", component, err)
	}
	exposure, _ := properties["serviceType"].(string)
	return openGateway{
		at: at, component: component, public: exposure == "" || exposure == "public",
		path: t.path("/platform/v1/%s/%s/envs/%s/components/%s/capacities", at.collection, at.app, t.env, component),
	}, nil
}

// itemsOf reads the list a capacity of the gateway holds, such as its listeners or its domains.
func (g openGateway) itemsOf(ctx context.Context, t target, capacity string) ([]any, error) {
	var entry capacityEntry
	if err := t.call(ctx, http.MethodGet, g.path+"/"+capacity, nil, &entry); err != nil {
		return nil, err
	}
	if !entry.Enabled {
		return nil, nil
	}
	items, _ := entry.Settings[capacity].([]any)
	return items, nil
}

// listeners gives the access points of the gateway: until some are set, the one it is made with.
func (g openGateway) listeners(ctx context.Context, t target) ([]any, error) {
	items, err := g.itemsOf(ctx, t, "listeners")
	if err == nil && len(items) == 0 {
		items = []any{map[string]any{"name": "http", "protocol": "HTTP", "port": 80}}
	}
	return items, err
}

// firstIsHTTP refuses, for an AI gateway, a list of access points that does not start with the one
// it is made with: the platform would then leave the whole list aside.
func firstIsHTTP(listeners any) error {
	if items, _ := listeners.([]any); len(items) > 0 {
		first, _ := items[0].(map[string]any)
		if first["name"] == "http" && first["protocol"] == "HTTP" && fmt.Sprint(first["port"]) == "80" {
			return nil
		}
	}
	return errors.New(`the first access point of an AI gateway stays the one it is made with, {"name":"http","protocol":"HTTP","port":80}: put it first, then the others`)
}

// offeredDomain is a domain an access point can take. From is internal (the host of the gateway
// inside the platform), gateway (registered on it) or platform.
type offeredDomain struct {
	Domain      string `json:"domain"`
	From        string `json:"from"`
	Certificate string `json:"certificate,omitempty"`
}

type offeredCertificate struct {
	Name      string `json:"name"`
	Alias     string `json:"alias,omitempty"`
	Platform  bool   `json:"platform"`
	Available bool   `json:"available"`
}

type listenerOptions struct {
	Gateway      string               `json:"gateway"`
	Domains      []offeredDomain      `json:"domains"`
	Certificates []offeredCertificate `json:"certificates"`
}

func certificatesFor(ctx context.Context, t target, places []clusterPlace) ([]offeredCertificate, error) {
	distributions, err := distributionsOf(ctx, t, "")
	if err != nil {
		return nil, err
	}
	reached := map[string][]clusterPlace{}
	for _, d := range distributions {
		for _, c := range d.Configs {
			for _, target := range d.Targets {
				reached[c.Name] = append(reached[c.Name], clusterPlace{ClusterName: target.ClusterName, Namespace: target.Namespace})
			}
		}
	}
	certificates := []offeredCertificate{}
	for _, template := range certificateTemplates {
		configs, err := listConfigs(ctx, t, template)
		if err != nil {
			return nil, err
		}
		for _, c := range configs {
			everywhere := !slices.ContainsFunc(places, func(p clusterPlace) bool { return !slices.Contains(reached[c.Name], p) })
			certificates = append(certificates, offeredCertificate{Name: c.Name, Alias: c.Alias, Platform: c.Shared, Available: everywhere})
		}
	}
	return certificates, nil
}

// optionsOf gives what the form of an access point offers in the console.
func (g openGateway) optionsOf(ctx context.Context, t target) (listenerOptions, error) {
	options := listenerOptions{Gateway: g.component, Domains: []offeredDomain{}}
	places, err := placesOf(ctx, t)
	if err != nil {
		return options, err
	}
	if options.Certificates, err = certificatesFor(ctx, t, places); err != nil {
		return options, err
	}
	options.Domains = append(options.Domains, offeredDomain{Domain: g.component + "." + places[0].Namespace, From: "internal"})
	if !g.public {
		return options, nil
	}
	registered, err := g.itemsOf(ctx, t, "domains")
	if err != nil {
		return options, err
	}
	for _, item := range registered {
		if domain, ok := item.(string); ok {
			options.Domains = append(options.Domains, offeredDomain{Domain: domain, From: "gateway"})
		}
	}
	// The platform computes these for the console too: only a shared cluster has some.
	var given struct {
		Domains []struct {
			Domain      string `json:"domain"`
			Certificate string `json:"certificate"`
		} `json:"domains"`
	}
	path := t.path("/cloud/v1/environments/%s/platform-domains", t.env) + "?gateway=" + url.QueryEscape(g.component)
	if err := t.call(ctx, http.MethodGet, path, nil, &given); err != nil {
		return options, err
	}
	for _, entry := range given.Domains {
		offered := offeredDomain{Domain: entry.Domain, From: "platform"}
		for _, c := range options.Certificates {
			if c.Platform && c.Alias == entry.Certificate {
				offered.Certificate = c.Name
			}
		}
		options.Domains = slices.DeleteFunc(options.Domains, func(d offeredDomain) bool { return d.Domain == entry.Domain })
		options.Domains = append(options.Domains, offered)
	}
	return options, nil
}

// newListener is the access point asked for, checked as the form of the console does.
type newListener struct {
	gateway                             string // the command of the gateway, for the messages
	name, protocol, domain, certificate string
	port                                int
}

func (l newListener) settings(options listenerOptions, existing []any) (map[string]any, error) {
	protocol := strings.ToUpper(l.protocol)
	port, known := listenerPorts[protocol]
	if !known {
		return nil, fmt.Errorf("--protocol is HTTP, HTTPS, TLS or TCP, not %q", l.protocol)
	}
	if l.port != 0 {
		port = l.port
	}
	if port < 1 || port > 65535 {
		return nil, errors.New("--port is between 1 and 65535")
	}
	name := l.name
	if name == "" {
		name = strings.ToLower(protocol)
	}
	for _, item := range existing {
		if former, ok := item.(map[string]any); ok && former["name"] == name {
			return nil, fmt.Errorf("the gateway already has an access point named %s: give another --name", name)
		}
	}
	listener := map[string]any{"name": name, "protocol": protocol, "port": port}
	if l.domain != "" {
		if protocol == "TCP" {
			return nil, errors.New("a TCP access point takes no --domain")
		}
		offered := make([]string, len(options.Domains))
		for i, d := range options.Domains {
			offered[i] = d.Domain
		}
		if !slices.Contains(offered, l.domain) {
			return nil, fmt.Errorf("the domain %s is not one the gateway can use; there are: %s. One of your own is registered first, with the capacity domains of the gateway", l.domain, strings.Join(offered, ", "))
		}
		listener["hostname"] = l.domain
	}
	if protocol != "HTTPS" {
		if l.certificate != "" {
			return nil, errors.New("only an HTTPS access point takes a --certificate: on TLS, the service behind it holds its own")
		}
		return listener, nil
	}
	if l.certificate == "" {
		return nil, fmt.Errorf("an HTTPS access point needs a --certificate: %s listener options lists them", l.gateway)
	}
	at := slices.IndexFunc(options.Certificates, func(c offeredCertificate) bool { return c.Name == l.certificate })
	if at < 0 {
		return nil, fmt.Errorf("no certificate %q in the business unit: %s listener options lists them", l.certificate, l.gateway)
	}
	if !options.Certificates[at].Available {
		return nil, fmt.Errorf("the certificate %s is not available in the environment: make it available with rmia secret distribute %s, then add the access point", l.certificate, l.certificate)
	}
	listener["tls"] = map[string]any{"secretName": l.certificate}
	return listener, nil
}

// listedListener is an access point with the settings an API instance reaches it by.
type listedListener struct {
	Settings map[string]any `json:"settings"`
	Gateway  map[string]any `json:"gateway,omitempty"`
}

func listed(component string, listener map[string]any, publishedBy string) listedListener {
	protocol, _ := listener["protocol"].(string)
	route := routeTypes[protocol]
	if route == "" {
		route = "HTTPRoute"
	}
	reach := map[string]any{
		"parentRefs":       []any{map[string]any{"name": component, "sectionName": listener["name"]}},
		"listenerPort":     listener["port"],
		"listenerProtocol": protocol,
		"routeType":        route,
	}
	if hostname, _ := listener["hostname"].(string); hostname != "" {
		reach["listenerHostname"] = hostname
	}
	if publishedBy != "" {
		reach["publishedBy"] = publishedBy
	}
	return listedListener{Settings: listener, Gateway: reach}
}

// publishedBy says who publishes a deployed gateway: its address is then the one of the platform.
func publishedBy(raw json.RawMessage) string {
	var v struct {
		Details struct {
			Addresses []struct {
				Type string `json:"type"`
			} `json:"addresses"`
		} `json:"details"`
	}
	if json.Unmarshal(raw, &v) == nil && len(v.Details.Addresses) > 0 && v.Details.Addresses[0].Type == "Platform" {
		return "traefik"
	}
	return ""
}

func newGatewayListenerCommand(d Deps, k workloadKind) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "listener",
		Short: "List the access points of a gateway, what one can use, and add one",
		Long: `An access point (listener) is where a gateway receives calls: a protocol, a port, the domain it
answers for and, for HTTPS, a certificate. These commands do what the Access points page of the
gateway does. An access point is set for one environment and opens at the next apply.`,
		Example: "  " + k.path + " listener options <gateway>\n  " + k.path + " listener add <gateway> --protocol HTTPS --domain <domain> --certificate <certificate>",
	}
	cmd.AddCommand(newListenerListCommand(d, k), newListenerOptionsCommand(d, k), newListenerAddCommand(d, k))
	return cmd
}

// exampleGateway is a name in the examples: the one of an API gateway is generated.
func (k workloadKind) exampleGateway() string {
	if k.ofAIGateway() {
		return "assistants"
	}
	return "gateway-x7k2p9"
}

func newListenerListCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	var out outputFlag
	short := "List the access points of a gateway, and how an API instance reaches each"
	text := "Lists the access points of a gateway in the environment. Its JSON gives with each, as\n" +
		"gateway, the value of the setting of that name of an API instance published on it. Read it once the\n" +
		"gateway is deployed, for that value depends on how the cluster publishes the gateway."
	next := "rmia api instance create, with gateway and backend as settings."
	if k.ofAIGateway() {
		short = "List the access points of an AI gateway"
		text = "Lists the access points of an AI gateway in the environment. Its models and its tool servers\n" +
			"answer on each of them."
		next = k.path + " listener options <gateway>, before adding one."
	}
	cmd := &cobra.Command{
		Use:     "list <gateway>",
		Short:   short,
		Long:    k.longOf(text, k.needs(), "nothing.", "one line per access point.", "", next),
		Example: "  " + k.path + " listener list " + k.exampleGateway() + " -o json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			t, err := s.inEnv(ctx, d)
			if err != nil {
				return err
			}
			g, err := k.openGateway(ctx, t, args[0])
			if err != nil {
				return err
			}
			items, err := g.listeners(ctx, t)
			if err != nil {
				return err
			}
			publisher := ""
			if !k.ofAIGateway() {
				raw, _, err := k.readView(ctx, d, t, g.component)
				if err != nil {
					return err
				}
				publisher = publishedBy(raw)
			}
			listeners := []listedListener{}
			for _, item := range items {
				listener, ok := item.(map[string]any)
				switch {
				case !ok:
				case k.ofAIGateway():
					listeners = append(listeners, listedListener{Settings: listener})
				default:
					listeners = append(listeners, listed(g.component, listener, publisher))
				}
			}
			w := cmd.OutOrStdout()
			return out.print(w, map[string]any{"name": g.component, "listeners": listeners}, func() {
				tw := table(w)
				fmt.Fprintln(tw, "NAME\tPROTOCOL\tPORT\tDOMAIN\tCERTIFICATE")
				for _, l := range listeners {
					tls, _ := l.Settings["tls"].(map[string]any)
					fmt.Fprintf(tw, "%v\t%v\t%v\t%s\t%s\n", l.Settings["name"], l.Settings["protocol"], l.Settings["port"], shownValue(l.Settings["hostname"]), shownValue(tls["secretName"]))
				}
				tw.Flush()
			})
		},
	}
	s.bindEnv(cmd)
	out.bind(cmd)
	return cmd
}

func newListenerOptionsCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "options <gateway>",
		Short: "List the domains and the certificates an access point of a gateway can use",
		Long: k.longOf("Lists what the form of an access point offers in the console. A domain is internal (reached\n"+
			"from inside the platform only), gateway (registered on this gateway) or platform. The platform\n"+
			"gives domains on a shared cluster only, already in its DNS: prefer the one that starts with the\n"+
			"name of the gateway, since a wildcard answers for a single gateway of the cluster. A platform\n"+
			"domain comes with its certificate; without one, HTTPS cannot be served under it.\n\n"+
			"A certificate that is not available has to be distributed to the environment before use.",
			k.needs(), "nothing.", "the domains, then the certificates.", "",
			"rmia secret distribute <certificate> when it is not available, then\n          "+k.path+" listener add <gateway>."),
		Example: "  " + k.path + " listener options " + k.exampleGateway(),
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			g, err := k.openGateway(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			options, err := g.optionsOf(cmd.Context(), t)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, options, func() {
				tw := table(w)
				fmt.Fprintln(tw, "DOMAIN\tFROM\tCERTIFICATE")
				for _, d := range options.Domains {
					fmt.Fprintf(tw, "%s\t%s\t%s\n", d.Domain, d.From, orDash(d.Certificate))
				}
				tw.Flush()
				if len(options.Certificates) == 0 {
					fmt.Fprintln(w, "\nNo certificate in the business unit")
					return
				}
				fmt.Fprintln(w)
				tw = table(w)
				fmt.Fprintln(tw, "CERTIFICATE\tALIAS\tPLATFORM\tAVAILABLE")
				for _, c := range options.Certificates {
					fmt.Fprintf(tw, "%s\t%s\t%v\t%v\n", c.Name, orDash(c.Alias), c.Platform, c.Available)
				}
				tw.Flush()
			})
		},
	}
	s.bindEnv(cmd)
	out.bind(cmd)
	return cmd
}

func newListenerAddCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	asked := newListener{gateway: k.path}
	uses := "Only the APIs of the environment can use it: another choice is made with the\n" +
		"capacity listeners of the gateway."
	if k.ofAIGateway() {
		uses = "The one it is made with stays the first."
	}
	cmd := &cobra.Command{
		Use:   "add <gateway>",
		Short: "Add an access point to a gateway, beside those it has",
		Long: k.longOf("Adds an access point to a gateway in the environment; those it has stay. The domain and the\n"+
			"certificate are among those "+k.path+" listener options lists. Without a domain, it\n"+
			"answers for every name. A new gateway has one, http on port 80. On TLS the traffic goes on\n"+
			"encrypted to the service, which holds the certificate.\n"+uses,
			k.needs(), "the access point, for this environment.", "a confirmation.",
			"refused when the name is taken.", k.path+" apply <gateway>, then "+k.path+" listener list <gateway>."),
		Example: "  " + k.path + " listener add " + k.exampleGateway() + " --protocol HTTPS --domain <domain> --certificate <certificate>\n  " + k.path + " listener add " + k.exampleGateway() + " --protocol HTTP --name second --port 8080",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			t, err := s.inEnv(ctx, d)
			if err != nil {
				return err
			}
			g, err := k.openGateway(ctx, t, args[0])
			if err != nil {
				return err
			}
			existing, err := g.listeners(ctx, t)
			if err != nil {
				return err
			}
			if k.ofAIGateway() {
				if err := firstIsHTTP(existing); err != nil {
					return err
				}
			}
			options, err := g.optionsOf(ctx, t)
			if err != nil {
				return err
			}
			listener, err := asked.settings(options, existing)
			if err != nil {
				return err
			}
			body := map[string]any{"properties": map[string]any{"listeners": append(existing, listener)}}
			if err := t.call(ctx, http.MethodPut, g.path+"/listeners", body, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Access point %s added to %s in %s. Open it with: %s apply %s\n", listener["name"], g.component, t.env, k.path, args[0])
			return nil
		},
	}
	s.bindEnv(cmd)
	cmd.Flags().StringVar(&asked.protocol, "protocol", "", "HTTP, HTTPS, TLS or TCP")
	cmd.Flags().StringVar(&asked.domain, "domain", "", "domain it answers for, among those of "+k.path+" listener options (default: every name)")
	cmd.Flags().StringVar(&asked.certificate, "certificate", "", "certificate of an HTTPS access point, by the name of its configuration")
	cmd.Flags().IntVar(&asked.port, "port", 0, "port (default: 80 for HTTP, 443 for HTTPS, 8443 for TLS, 8080 for TCP)")
	cmd.Flags().StringVar(&asked.name, "name", "", "name of the access point (default: its protocol, in lowercase)")
	requireFlags(cmd, "protocol")
	return cmd
}
