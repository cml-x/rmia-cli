package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cml-x/rmia-cli/internal/config"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const ordersState = `{"name":"a1","alias":"orders","label":"Running","signal":"green","components":[{"name":"orders","type":"integration"}]}`

func platformWithOrders() *fakeAPI {
	return &fakeAPI{answers: map[string]string{
		"GET /platform/v1/integrations/envs/nabc/states":   `{"items":[` + ordersState + `],"applications":[` + ordersState + `]}`,
		"GET /platform/v1/integrations/a1/envs/nabc/state": ordersState,
		"GET /platform/v1/integrations/a1/envs/nabc/components/orders/capacities": `{"application":"a1","component":"orders",
			"capacities":[{"capacity":"c-build","label":"Build","enabled":false,"settings":{}}]}`,
		"GET /platform/v1/integrations/a1/envs/nabc/components/orders/capacities/c-build": `{"capacity":"c-build","label":"Build","enabled":false,"settings":{},
			"fields":[{"key":"limits","label":"Limits","type":"Group","fields":[{"key":"orderStrategy","label":"Order","type":"Select","options":[{"value":"dependencies","label":"By dependencies"},{"value":"fifo","label":"First come"}]}]}]}`,
		"GET /platform/v1/definitions/integration/fields?type=component": `{"fields":[{"key":"routes","label":"Routes","required":true}]}`,
	}}
}

func TestCapacitiesOfAnIntegrationAreReadLikeThoseOfAService(t *testing.T) {
	d := depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), platformWithOrders())
	out, err := runWith(t, d, "capacity", "list", "integration/orders")
	if err != nil || !strings.Contains(out, "c-build") {
		t.Fatalf("%v\n%s", err, out)
	}
	out, err = runWith(t, d, "capacity", "show", "integration/orders", "c-build")
	if err != nil || !strings.Contains(out, "limits.orderStrategy") || !strings.Contains(out, "one of dependencies, fifo") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestFieldsOfAKindNameItsSettings(t *testing.T) {
	d := depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), platformWithOrders())
	out, err := runWith(t, d, "integration", "fields")
	if err != nil || !strings.Contains(out, "routes") || !strings.Contains(out, "required") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestEveryKindButTheGroupsHasItsForm(t *testing.T) {
	for _, k := range partKinds() {
		if k.componentType == "" {
			t.Errorf("%s has no type of component", k.path)
		}
	}
}

// statesAPI gives the states of a deployment one after the other.
type statesAPI struct {
	*fakeAPI
	states []string
}

func (s *statesAPI) Call(ctx context.Context, method, path, unit string, in, out any) error {
	if method == "GET" && strings.HasSuffix(path, "/services/logging") {
		s.fakeAPI.answers["GET "+path] = s.states[0]
		if len(s.states) > 1 {
			s.states = s.states[1:]
		}
	}
	return s.fakeAPI.Call(ctx, method, path, unit, in, out)
}

func TestApplyDoesNotTakeTheFormerStateForTheNewOne(t *testing.T) {
	pollInterval = 0
	const ready = `{"service":"logging","name":"Log Exporter","configured":true,"state":"ready","label":"`
	api := &statesAPI{fakeAPI: &fakeAPI{answers: map[string]string{}}, states: []string{
		ready + `Former","signal":"green","deploymentStarted":"10:00"}`,
		ready + `Former","signal":"green","deploymentStarted":"10:00"}`,
		ready + `New","signal":"green","deploymentStarted":"11:00"}`,
	}}
	d := depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), api.fakeAPI)
	d.API = func() (PlatformAPI, error) { return api, nil }
	out, err := runWith(t, d, "service", "apply", "logging", "--wait", "1m")
	if err != nil || strings.Contains(out, "Former") || !strings.Contains(out, "New (green)") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestAWaitStopsAtItsLimit(t *testing.T) {
	pollInterval = time.Millisecond
	defer func() { pollInterval = 0 }()
	wait := waitFlag{timeout: time.Hour, most: 20 * time.Millisecond}
	err := wait.until(context.Background(), func(context.Context) (bool, error) { return false, nil })
	if err == nil || !strings.Contains(err.Error(), "after 20ms") {
		t.Fatalf("err = %v", err)
	}
}

func TestMCPSaysHowLongACallWaits(t *testing.T) {
	listed, err := agentOf(t, Deps{}).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listed.Tools {
		wait, ok := tool.InputSchema.(map[string]any)["properties"].(map[string]any)["wait"].(map[string]any)
		if ok && !strings.HasPrefix(tool.Name, "remote_") && !strings.Contains(wait["description"].(string), "never more than 3m0s") {
			t.Errorf("%s: %v", tool.Name, wait)
		}
	}
}

// heldAPI holds the reading of one service until it is let go.
type heldAPI struct {
	*fakeAPI
	held, reached chan struct{}
}

func (h *heldAPI) Call(ctx context.Context, method, path, unit string, in, out any) error {
	if strings.HasSuffix(path, "/services/logging") {
		close(h.reached)
		<-h.held
		return nil
	}
	return (&fakeAPI{answers: h.answers}).Call(ctx, method, path, unit, in, out)
}

func TestAnMCPCallDoesNotHoldAnother(t *testing.T) {
	api := &heldAPI{fakeAPI: &fakeAPI{}, held: make(chan struct{}), reached: make(chan struct{})}
	d := depsWith(inBusinessUnit(&config.Named{ID: "nabc"}), api.fakeAPI)
	d.API = func() (PlatformAPI, error) { return api, nil }
	agent := agentOf(t, d)
	first := make(chan error, 1)
	go func() {
		_, err := agent.CallTool(context.Background(), &mcp.CallToolParams{Name: "service_status", Arguments: map[string]any{"service": "logging"}})
		first <- err
	}()
	<-api.reached
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := agent.CallTool(ctx, &mcp.CallToolParams{Name: "service_status", Arguments: map[string]any{"service": "event-streams"}})
	close(api.held)
	if err != nil {
		t.Fatalf("the second call waited for the first: %v", err)
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
}
