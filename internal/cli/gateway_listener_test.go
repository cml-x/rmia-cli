package cli

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const listenersPath = "/platform/v1/api-gateways/g1/envs/nabc/components/gateway-a1/capacities/listeners"

func gatewayAPI(change map[string]string) *fakeAPI {
	answers := map[string]string{
		"GET /platform/v1/api-gateways/g1/envs/nabc/state":                                           `{"components":[{"name":"gateway-a1","type":"gateway"}]}`,
		"GET /cloud/v1/environments":                                                                 envList,
		"GET /cloud/v1/targets":                                                                      `{"targets":[{"name":"ntgt","cluster":{"clusterName":"eu-west-1","namespace":"prod-ns"}}]}`,
		"GET /platform/v1/api-gateways/envs/nabc/states":                                             `{"applications":[{"name":"g1","alias":"edge","components":[{"name":"gateway-a1","type":"gateway"}]}]}`,
		"GET /platform/v1/api-gateways/g1/components/gateway-a1":                                     `{"componentType":"gateway","properties":"{\"serviceType\":\"public\"}"}`,
		"GET " + listenersPath:                                                                       `{"capacity":"listeners","enabled":true,"settings":{"listeners":[{"name":"http","protocol":"HTTP","port":80}]}}`,
		"GET " + strings.Replace(listenersPath, "listeners", "domains", 1):                           `{"capacity":"domains","enabled":true,"settings":{"domains":["api.example.com"]}}`,
		"GET /cloud/v1/environments/nabc/platform-domains?gateway=gateway-a1":                        `{"domains":[{"domain":"gateway-a1.eu-west-1.rmia.app","certificate":"*.eu-west-1.rmia.app"},{"domain":"*.eu-west-1.rmia.app","certificate":"*.eu-west-1.rmia.app"}]}`,
		"GET /secret/v1/project/configs?template=tls-certificate":                                    `{"configs":[{"name":"eu-west-1-rmia-app","alias":"*.eu-west-1.rmia.app","shared":true},{"name":"mine"}]}`,
		"GET /secret/v1/project/distributions":                                                       `{"distributions":[{"name":"d1","configs":[{"name":"eu-west-1-rmia-app"}],"targets":[{"clusterName":"eu-west-1","namespace":"prod-ns"}]}]}`,
		"GET https://eu.platform.rmia.io/api-manager/api/view?kind=gateway&name=gateway-a1&env=nabc": `{"details":{"addresses":[{"type":"Platform"}]}}`,
	}
	for key, value := range change {
		answers[key] = value
	}
	return &fakeAPI{answers: answers}
}

func TestListenerOptionsGiveTheDomainsAndTheirCertificate(t *testing.T) {
	out, err := runWith(t, depsWith(inProd(), gatewayAPI(nil)), "api", "gateway", "listener", "options", "edge", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var options listenerOptions
	if err := json.Unmarshal([]byte(out), &options); err != nil {
		t.Fatal(err)
	}
	want := []offeredDomain{
		{Domain: "gateway-a1.prod-ns", From: "internal"},
		{Domain: "api.example.com", From: "gateway"},
		{Domain: "gateway-a1.eu-west-1.rmia.app", From: "platform", Certificate: "eu-west-1-rmia-app"},
		{Domain: "*.eu-west-1.rmia.app", From: "platform", Certificate: "eu-west-1-rmia-app"},
	}
	if len(options.Domains) != len(want) {
		t.Fatalf("domains = %+v", options.Domains)
	}
	for i := range want {
		if options.Domains[i] != want[i] {
			t.Errorf("domain %d = %+v, want %+v", i, options.Domains[i], want[i])
		}
	}
	if c := options.Certificates; len(c) != 2 || !c[0].Available || !c[0].Platform || c[1].Available || c[1].Platform {
		t.Errorf("certificates = %+v", c)
	}
}

func TestAnInternalGatewayHasItsInternalDomainOnly(t *testing.T) {
	api := gatewayAPI(map[string]string{"GET /platform/v1/api-gateways/g1/components/gateway-a1": `{"properties":{"serviceType":"internal"}}`})
	out, err := runWith(t, depsWith(inProd(), api), "api", "gateway", "listener", "options", "edge")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "platform ") || strings.Contains(out, "example.com") || !strings.Contains(out, "gateway-a1.prod-ns") {
		t.Errorf("out = %s", out)
	}
}

func TestListenerAddKeepsThoseTheGatewayHas(t *testing.T) {
	api := gatewayAPI(nil)
	result, err := agentOf(t, depsWith(inProd(), api)).CallTool(context.Background(), &mcp.CallToolParams{Name: "gateway_listener_add", Arguments: map[string]any{
		"gateway": "gateway-a1", "protocol": "https", "domain": "gateway-a1.eu-west-1.rmia.app", "certificate": "eu-west-1-rmia-app",
	}})
	if err != nil || result.IsError {
		t.Fatalf("%v, %s", err, textOf(t, result))
	}
	put := api.last("PUT")
	listeners := put.body["properties"].(map[string]any)["listeners"].([]any)
	if put.path != listenersPath || len(listeners) != 2 || listeners[0].(map[string]any)["name"] != "http" {
		t.Fatalf("put = %+v", put)
	}
	added := listeners[1].(map[string]any)
	if added["name"] != "https" || added["protocol"] != "HTTPS" || added["port"] != float64(443) || added["hostname"] != "gateway-a1.eu-west-1.rmia.app" || added["tls"].(map[string]any)["secretName"] != "eu-west-1-rmia-app" {
		t.Errorf("added = %+v", added)
	}
}

func TestListenerAddRefusesWhatTheConsoleDoes(t *testing.T) {
	for name, c := range map[string]struct {
		args []string
		says string
	}{
		"a certificate not distributed": {[]string{"--protocol", "HTTPS", "--certificate", "mine"}, "rmia secret distribute mine"},
		"HTTPS without a certificate":   {[]string{"--protocol", "HTTPS"}, "needs a --certificate"},
		"a domain it was not offered":   {[]string{"--protocol", "TLS", "--domain", "other.example.com"}, "is not one the gateway can use"},
		"a name already taken":          {[]string{"--protocol", "HTTP"}, "already has an access point named http"},
		"a TCP access point by a name":  {[]string{"--protocol", "TCP", "--domain", "api.example.com"}, "takes no --domain"},
		"an unknown protocol":           {[]string{"--protocol", "UDP"}, "HTTP, HTTPS, TLS or TCP"},
	} {
		api := gatewayAPI(nil)
		_, err := runWith(t, depsWith(inProd(), api), append([]string{"api", "gateway", "listener", "add", "edge"}, c.args...)...)
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
		if put := api.last("PUT"); put.path != "" {
			t.Errorf("%s: wrote %+v", name, put)
		}
	}
}

func TestListenerAddWritesNothingWhenThoseItHasCannotBeRead(t *testing.T) {
	api := gatewayAPI(map[string]string{"GET " + listenersPath: "!503 unavailable"})
	if _, err := runWith(t, depsWith(inProd(), api), "api", "gateway", "listener", "add", "edge", "--protocol", "TCP"); err == nil || api.last("PUT").path != "" {
		t.Errorf("err = %v, put = %+v", err, api.last("PUT"))
	}
}

func TestListenerAddKeepsTheOneANewGatewayIsMadeWith(t *testing.T) {
	api := gatewayAPI(map[string]string{"GET " + listenersPath: `{"capacity":"listeners","enabled":false,"settings":{}}`})
	if _, err := runWith(t, depsWith(inProd(), api), "api", "gateway", "listener", "add", "edge", "--protocol", "HTTPS", "--certificate", "eu-west-1-rmia-app"); err != nil {
		t.Fatal(err)
	}
	listeners := api.last("PUT").body["properties"].(map[string]any)["listeners"].([]any)
	if len(listeners) != 2 || listeners[0].(map[string]any)["name"] != "http" || listeners[0].(map[string]any)["port"] != float64(80) {
		t.Errorf("listeners = %+v", listeners)
	}
}

func TestListenerListGivesHowAnAPIInstanceReachesIt(t *testing.T) {
	out, err := runWith(t, depsWith(inProd(), gatewayAPI(nil)), "api", "gateway", "listener", "list", "edge", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var answer struct{ Listeners []listedListener }
	if err := json.Unmarshal([]byte(out), &answer); err != nil || len(answer.Listeners) != 1 {
		t.Fatalf("%v, out = %s", err, out)
	}
	reach := answer.Listeners[0].Gateway
	parent := reach["parentRefs"].([]any)[0].(map[string]any)
	if parent["name"] != "gateway-a1" || parent["sectionName"] != "http" || reach["publishedBy"] != "traefik" || reach["routeType"] != "HTTPRoute" || reach["listenerPort"] != float64(80) {
		t.Errorf("reach = %+v", reach)
	}
}

func TestTheNameOfAGatewayIsGenerated(t *testing.T) {
	for _, kind := range [][]string{{"api", "gateway"}, {"api", "auth-gateway"}, {"ai", "gateway"}} {
		api := &fakeAPI{answers: map[string]string{"GET /cloud/v1/environments": envList}}
		if _, err := runWith(t, depsWith(inProd(), api), append(slices.Clone(kind), "create", "edge")...); err == nil || !strings.Contains(err.Error(), "generated") || api.last("POST").path != "" {
			t.Errorf("%s: %v", kind, err)
		}
		if _, err := runWith(t, depsWith(inProd(), api), append(slices.Clone(kind), "create", "--alias", "edge")...); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
		if body := api.last("POST").body; body["name"] != nil || body["alias"] != "edge" {
			t.Errorf("%s: sent %+v", kind, body)
		}
	}
}
