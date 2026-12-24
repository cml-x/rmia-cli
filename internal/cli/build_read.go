package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/cml-x/rmia-cli/internal/platform"
)

// The integrations and their builds as they are in the cluster, read as the overview of an
// integration does in the console.

const camelAPI = "camel.apache.org/v1"

type condition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

func conditionOf(conditions []condition, kind string) *condition {
	for i := range conditions {
		if conditions[i].Type == kind {
			return &conditions[i]
		}
	}
	return nil
}

type gitOrigin struct {
	URL    string `json:"url"`
	Branch string `json:"branch"`
	Tag    string `json:"tag"`
	Commit string `json:"commit"`
}

type routeSource struct {
	Name     string `json:"name"`
	Language string `json:"language,omitempty"`
	Content  string `json:"content"`
}

type integrationObject struct {
	Metadata struct {
		Generation  int64             `json:"generation"`
		Annotations map[string]string `json:"annotations"`
	} `json:"metadata"`
	Spec struct {
		Git     *gitOrigin    `json:"git"`
		Sources []routeSource `json:"sources"`
	} `json:"spec"`
	Status struct {
		Phase              string `json:"phase"`
		ObservedGeneration int64  `json:"observedGeneration"`
		Image              string `json:"image"`
		IntegrationKit     *struct {
			Name string `json:"name"`
		} `json:"integrationKit"`
	} `json:"status"`
}

// deployedIntegration is an integration as it is in the cluster.
type deployedIntegration struct {
	Namespace string            `json:"namespace"`
	Cluster   string            `json:"cluster"`
	Present   bool              `json:"present"`
	Object    integrationObject `json:"object"`
}

// readDeployed reads an integration in the cluster; Present is false when it is not deployed.
func readDeployed(ctx context.Context, t target, app, component string) (deployedIntegration, error) {
	var found deployedIntegration
	err := t.call(ctx, http.MethodGet, t.path("/cloud/v1/environments/%s/apps/app/%s/resources/Integration/%s", t.env, app, component), nil, &found)
	var refused *platform.APIError
	if errors.As(err, &refused) && refused.Status == http.StatusNotFound {
		return deployedIntegration{}, nil
	}
	return found, err
}

// findDeployed finds an integration by its name, and reads it in the cluster.
func findDeployed(ctx context.Context, t target, name string) (located, string, deployedIntegration, error) {
	at, err := integrationKind.locate(ctx, t, name)
	if err != nil {
		return at, "", deployedIntegration{}, err
	}
	component, err := integrationKind.componentOf(ctx, t, at)
	if err != nil {
		return at, "", deployedIntegration{}, err
	}
	deployed, err := readDeployed(ctx, t, at.app, component)
	return at, component, deployed, err
}

// buildName is the build of the integration: its own name when it is built from Git, that of its
// kit otherwise. There is none before the engine gave it a kit.
func (i deployedIntegration) buildName(component string) string {
	if i.Object.Spec.Git != nil {
		return component
	}
	if i.Object.Status.IntegrationKit != nil {
		return i.Object.Status.IntegrationKit.Name
	}
	return ""
}

// building says whether the engine still has to build the integration, or is building it.
func (i deployedIntegration) building() bool {
	if i.Object.Status.ObservedGeneration > 0 && i.Object.Metadata.Generation > i.Object.Status.ObservedGeneration {
		return true
	}
	switch i.Object.Status.Phase {
	case "", "Waiting For Platform", "Initialization", "Building Kit", "Build Submitted", "Build Running":
		return true
	}
	return false
}

type buildObject struct {
	Metadata struct {
		Name              string `json:"name"`
		CreationTimestamp string `json:"creationTimestamp"`
	} `json:"metadata"`
	Spec struct {
		Tasks []map[string]json.RawMessage `json:"tasks"`
	} `json:"spec"`
	Status struct {
		Phase      string      `json:"phase"`
		StartedAt  string      `json:"startedAt"`
		Duration   string      `json:"duration"`
		Error      string      `json:"error"`
		Conditions []condition `json:"conditions"`
	} `json:"status"`
}

func (b buildObject) ended() bool {
	return slices.Contains([]string{"Succeeded", "Failed", "Error", "Interrupted"}, b.Status.Phase)
}

// steps are the names of the steps, in their order: a task is an object with one key, its kind.
func (b buildObject) steps() []string {
	names := []string{}
	for _, task := range b.Spec.Tasks {
		for kind, raw := range task {
			var named struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(raw, &named)
			names = append(names, orDefault(named.Name, kind))
		}
	}
	return names
}

// readBuild reads a build beside its integration; nil when there is none.
func (i deployedIntegration) readBuild(ctx context.Context, t target, name string) (*buildObject, error) {
	if name == "" {
		return nil, nil
	}
	var build buildObject
	found, err := t.clusterObject(ctx, i.Namespace, i.Cluster, "Build", camelAPI, name, &build)
	if err != nil || !found {
		return nil, err
	}
	return &build, nil
}

type containerState struct {
	Running    *struct{} `json:"running"`
	Terminated *struct {
		ExitCode   int    `json:"exitCode"`
		Reason     string `json:"reason"`
		FinishedAt string `json:"finishedAt"`
	} `json:"terminated"`
}

type podObject struct {
	Status struct {
		Conditions []condition       `json:"conditions"`
		Containers []containerStatus `json:"containerStatuses"`
		Init       []containerStatus `json:"initContainerStatuses"`
	} `json:"status"`
}

type containerStatus struct {
	Name         string         `json:"name"`
	RestartCount int            `json:"restartCount"`
	State        containerState `json:"state"`
	LastState    containerState `json:"lastState"`
}

func (p podObject) containers() []containerStatus {
	return slices.Concat(p.Status.Init, p.Status.Containers)
}

// noCapacity says what is missing for an instance to start. The message of the cluster is not
// given: it describes its servers, which can be shared with others.
func noCapacity(message string) string {
	said := strings.ToLower(message)
	cpu, memory := strings.Contains(said, "insufficient cpu"), strings.Contains(said, "insufficient memory")
	switch {
	case cpu && memory:
		return "Waiting for capacity: not enough CPU and memory is free."
	case cpu:
		return "Waiting for capacity: not enough CPU is free."
	case memory:
		return "Waiting for capacity: not enough memory is free."
	}
	return "Waiting for capacity: no server can take it right now."
}

const (
	buildWaiting = "Waiting"
	buildRunning = "Building"
)

type queuedBuild struct {
	Integration string `json:"integration"`
	Group       string `json:"group,omitempty"`
	State       string `json:"state"`
	Signal      string `json:"signal"`
	// Position is its rank among those waiting in the environment, the first asked first.
	Position int    `json:"position,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Step     string `json:"step,omitempty"`
	Asked    string `json:"asked,omitempty"`
	Started  string `json:"started,omitempty"`

	pod, namespace, cluster string
}

// queued reads where the build of an integration stands; nil when none is under way.
func queued(ctx context.Context, t target, o envObject, component string) (*queuedBuild, error) {
	deployed, err := readDeployed(ctx, t, o.app, component)
	if err != nil || !deployed.Present || !deployed.building() {
		return nil, err
	}
	q := &queuedBuild{Integration: component, State: buildWaiting, Signal: "orange", namespace: deployed.Namespace, cluster: deployed.Cluster}
	if o.kind == integrationGroupKind.part() {
		q.Group = o.name
	}
	if deployed.Object.Status.Phase == "Waiting For Platform" {
		q.Reason = "RMIA Integration Engine is not ready in the environment."
		return q, nil
	}
	name := deployed.buildName(component)
	build, err := deployed.readBuild(ctx, t, name)
	if err != nil {
		return nil, err
	}
	if build == nil || build.ended() {
		q.Reason = "RMIA Integration Engine has not taken it yet."
		return q, nil
	}
	q.Asked, q.Started = build.Metadata.CreationTimestamp, build.Status.StartedAt
	if build.Status.Phase != "Pending" && build.Status.Phase != "Running" {
		q.Reason = "Waiting for its turn."
		if c := conditionOf(build.Status.Conditions, "Scheduled"); c != nil && c.Status == "False" {
			q.Reason, _, _ = strings.Cut(c.Message, " - the build (")
		}
		return q, nil
	}
	q.State, q.Signal, q.pod = buildRunning, "blue", "camel-k-"+name+"-builder"
	var pod podObject
	if found, err := t.clusterObject(ctx, deployed.Namespace, deployed.Cluster, "Pod", "v1", q.pod, &pod); err != nil || !found {
		// The build is known to run: only its step is missing.
		return q, nil
	}
	if c := conditionOf(pod.Status.Conditions, "PodScheduled"); c != nil && c.Status == "False" {
		q.State, q.Signal, q.Reason = buildWaiting, "orange", noCapacity(c.Message)
	}
	for _, c := range pod.containers() {
		if c.State.Running != nil {
			q.Step = c.Name
		}
	}
	return q, nil
}

// buildsUnderWay reads the builds running and waiting in an environment, the running ones first.
func buildsUnderWay(ctx context.Context, t target, objects []envObject) (builds []queuedBuild, notes []string) {
	type candidate struct {
		envObject
		component string
	}
	var candidates []candidate
	for _, o := range objects {
		for _, component := range o.integrations {
			candidates = append(candidates, candidate{o, component})
		}
	}
	read := make([]*queuedBuild, len(candidates))
	errs := make([]error, len(candidates))
	each(candidates, func(i int, c candidate) { read[i], errs[i] = queued(ctx, t, c.envObject, c.component) })
	for i, c := range candidates {
		if errs[i] != nil {
			notes = append(notes, fmt.Sprintf("The build of %s could not be read: %v", c.component, errs[i]))
		} else if read[i] != nil {
			builds = append(builds, *read[i])
		}
	}
	sort.SliceStable(builds, func(i, j int) bool {
		a, b := builds[i], builds[j]
		if a.State != b.State {
			return a.State == buildRunning
		}
		// Those the engine has not taken yet have no time: they come last.
		if (a.Asked == "") != (b.Asked == "") {
			return a.Asked != ""
		}
		return a.Asked < b.Asked
	})
	position := 0
	for i := range builds {
		if builds[i].State == buildWaiting {
			position++
			builds[i].Position = position
		}
	}
	return builds, notes
}
