package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

// What runs in an environment, read object by object: the platform has no list of the instances
// of a whole environment.

// atOnce is how many readings of the platform a command makes at the same time.
const atOnce = 8

func each[T any](items []T, do func(i int, item T)) {
	var wait sync.WaitGroup
	free := make(chan struct{}, atOnce)
	for i, item := range items {
		wait.Add(1)
		free <- struct{}{}
		go func() {
			defer func() { <-free; wait.Done() }()
			do(i, item)
		}()
	}
	wait.Wait()
}

// clusterView runs a view of the platform on what is in the cluster, as the console does.
func (t target) clusterView(ctx context.Context, view, params string, out any) error {
	query := view + "{" + params + "}.status"
	return t.call(ctx, http.MethodGet, "/platform/v1/query?velaql="+url.QueryEscape(query), nil, out)
}

// clusterObject reads one object of the cluster into out; found is false when it is not there.
func (t target) clusterObject(ctx context.Context, namespace, cluster, kind, apiVersion, name string, out any) (found bool, err error) {
	var answer struct {
		Resource json.RawMessage `json:"resource"`
	}
	params := fmt.Sprintf("namespace=%q,cluster=%s,name=%s,kind=%s,apiVersion=%s", namespace, orDefault(cluster, "local"), name, kind, apiVersion)
	if err := t.clusterView(ctx, "application-resource-detail-view", params, &answer); err != nil {
		return false, err
	}
	if len(answer.Resource) == 0 || string(answer.Resource) == "null" {
		return false, nil
	}
	return true, json.Unmarshal(answer.Resource, out)
}

type envObject struct {
	kind, name, app string
	integrations    []string // the integrations it holds
}

// runningKinds are the kinds of objects that have instances.
func runningKinds() []workloadKind {
	return []workloadKind{integrationKind, integrationGroupKind, apiKinds[0], apiKinds[3], streamKinds[0], aiKinds[0]}
}

// deployedObjects lists what is deployed in the environment among kinds. What could not be
// listed is told in notes, unless nothing could.
func deployedObjects(ctx context.Context, t target, kinds []workloadKind) (objects []envObject, notes []string, err error) {
	var failures []error
	answers := make([]statesAnswer, len(kinds))
	errs := make([]error, len(kinds))
	each(kinds, func(i int, k workloadKind) { answers[i], errs[i] = k.listStates(ctx, t, "") })
	for i, k := range kinds {
		if errs[i] != nil {
			failures = append(failures, errs[i])
			notes = append(notes, fmt.Sprintf("The %s could not be listed: %v", k.many, errs[i]))
			continue
		}
		for _, app := range answers[i].Applications {
			if !app.Deployed {
				continue
			}
			object := envObject{kind: k.part(), name: orDefault(app.Alias, app.Name), app: app.Name}
			for _, c := range app.Components {
				if c.Type == integrationKind.componentType {
					object.integrations = append(object.integrations, c.Name)
				}
			}
			objects = append(objects, object)
		}
	}
	if len(failures) == len(kinds) {
		return nil, nil, errors.Join(failures...)
	}
	return objects, notes, nil
}

// everyObject lists the objects and the services of the environment.
func everyObject(ctx context.Context, t target) ([]envObject, []string, error) {
	objects, notes, err := deployedObjects(ctx, t, runningKinds())
	if err != nil {
		return nil, nil, err
	}
	var answer servicesAnswer
	if err := t.call(ctx, http.MethodGet, t.path("/cloud/v1/environments/%s/services", t.env), nil, &answer); err != nil {
		notes = append(notes, fmt.Sprintf("The services of the environment could not be listed: %v", err))
	}
	for _, service := range answer.Services {
		if service.Configured && service.Application != "" {
			objects = append(objects, envObject{kind: "service", name: service.Service, app: service.Application})
		}
	}
	return objects, notes, nil
}

type amounts struct {
	CPU    string `json:"cpu"`
	Memory string `json:"memory"`
}

type podContainer struct {
	Name      string `json:"name"`
	Resources struct {
		Requests amounts `json:"requests"`
		Limits   amounts `json:"limits"`
		Usage    amounts `json:"usage"`
	} `json:"resources"`
	Status struct {
		RestartCount int `json:"restartCount"`
	} `json:"status"`
}

type podEvent struct {
	Type           string `json:"type"`
	Reason         string `json:"reason"`
	Message        string `json:"message"`
	Count          int    `json:"count"`
	LastTimestamp  string `json:"lastTimestamp"`
	EventTime      string `json:"eventTime"`
	FirstTimestamp string `json:"firstTimestamp"`
}

type podDetail struct {
	Containers []podContainer `json:"containers"`
	Events     []podEvent     `json:"events"`
}

func (t target) podDetail(ctx context.Context, namespace, name, cluster string) (podDetail, error) {
	params := fmt.Sprintf("namespace=%q,name=%s", namespace, name)
	if cluster != "" {
		params += ",cluster=" + cluster
	}
	var detail podDetail
	err := t.clusterView(ctx, "pod-view", params, &detail)
	return detail, err
}

type envInstance struct {
	kind, object, name string
	namespace, cluster string
	phase              string
	podDetail
}

func (i envInstance) restarts() (n int) {
	for _, c := range i.Containers {
		n += c.Status.RestartCount
	}
	return n
}

type podList struct {
	Pods []struct {
		Cluster   string `json:"cluster"`
		Component string `json:"component"`
		Metadata  struct {
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
		} `json:"metadata"`
		Status struct {
			Phase string `json:"phase"`
		} `json:"status"`
	} `json:"podList"`
}

// instancesOf reads the instances of objects with their containers and their events.
func instancesOf(ctx context.Context, t target, objects []envObject) (instances []envInstance, notes []string) {
	lists := make([]podList, len(objects))
	errs := make([]error, len(objects))
	each(objects, func(i int, o envObject) {
		errs[i] = t.clusterView(ctx, "component-pod-view", fmt.Sprintf("appNs=%q,appName=%s", t.env, o.app), &lists[i])
	})
	seen := map[string]bool{}
	for i, o := range objects {
		if errs[i] != nil {
			notes = append(notes, fmt.Sprintf("The instances of %s %s could not be read: %v", o.kind, o.name, errs[i]))
			continue
		}
		for _, pod := range lists[i].Pods {
			// Services can share an application.
			key := strings.Join([]string{pod.Cluster, pod.Metadata.Namespace, pod.Metadata.Name}, "/")
			if seen[key] {
				continue
			}
			seen[key] = true
			instance := envInstance{
				kind: o.kind, object: o.name, name: pod.Metadata.Name, namespace: pod.Metadata.Namespace,
				cluster: pod.Cluster, phase: pod.Status.Phase,
			}
			if o.kind == integrationGroupKind.part() && pod.Component != "" {
				instance.object += "/" + pod.Component
			}
			instances = append(instances, instance)
		}
	}
	failed := make([]error, len(instances))
	each(instances, func(i int, instance envInstance) {
		instances[i].podDetail, failed[i] = t.podDetail(ctx, instance.namespace, instance.name, instance.cluster)
	})
	for i, err := range failed {
		if err != nil {
			notes = append(notes, fmt.Sprintf("The instance %s could not be read: %v", instances[i].name, err))
		}
	}
	return instances, notes
}

// pageOf gives a page of a list, from 1.
func pageOf[T any](list []T, page, size int) []T {
	from := min((page-1)*size, len(list))
	return list[from:min(from+size, len(list))]
}
