package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
)

// scaling is where the size of a kind of object is set: the same capacities the console shows.
type scaling struct {
	size string
	// limits are those the capacity gives when none is set.
	limitCPU, limitMemory string
	// instances holds the number of instances; none when it cannot be changed.
	instances string
	// auto is the capacity that sets the number of instances by itself, when it is enabled.
	auto string
}

var scalings = map[string]scaling{
	"integration":      {size: "c-compute-resource", limitCPU: "1", limitMemory: "512Mi", instances: "c-scale", auto: "c-scale"},
	"api-gateway":      {size: "proxy-resources", limitCPU: "500m", limitMemory: "256Mi", instances: "proxy-resources", auto: "proxy-autoscale"},
	"ai-gateway":       {size: "proxy-resources", limitCPU: "500m", limitMemory: "256Mi", instances: "proxy-resources", auto: "proxy-autoscale"},
	"api-auth-gateway": {size: "auth-gateway-resources", limitCPU: "1", limitMemory: "256Mi"},
	"stream-cluster":   {size: "cms-resources", limitCPU: "1", limitMemory: "1Gi", instances: "cms-autoscaling", auto: "cms-autoscaling"},
}

func (k workloadKind) scaling() (scaling, bool) {
	s, ok := scalings[k.part()]
	return s, ok
}

// The amounts are those the form of the console takes.
var (
	cpuAmount    = regexp.MustCompile(`^([1-9][0-9]{0,3}m|[1-9](\.[0-9]{1,3})?|0\.[0-9]{1,3})$`)
	memoryAmount = regexp.MustCompile(`^([1-9][0-9]{0,4}Mi|[1-9][0-9]?(\.[0-9]{1,2})?Gi|0\.[0-9]{1,2}Gi)$`)
)

const (
	leastCPU    = 0.1
	leastMemory = 128 << 20
)

type scaleFlags struct {
	instances                          int
	cpu, memory, cpuLimit, memoryLimit string
}

func (f scaleFlags) check() error {
	for flag, value := range map[string]string{"cpu": f.cpu, "cpu-limit": f.cpuLimit} {
		if value != "" && (!cpuAmount.MatchString(value) || amountOf(value) < leastCPU) {
			return fmt.Errorf("--%s is from 0.1 vCPU, written 100m or 0.1, not %q", flag, value)
		}
	}
	for flag, value := range map[string]string{"memory": f.memory, "memory-limit": f.memoryLimit} {
		if value != "" && (!memoryAmount.MatchString(value) || amountOf(value) < leastMemory) {
			return fmt.Errorf("--%s is from 128Mi, written 512Mi or 1Gi, not %q", flag, value)
		}
	}
	return nil
}

// resized gives the settings of the size with the changes. The platform would refuse, once
// deployed, a reservation above its limit.
func (f scaleFlags) resized(s scaling, settings map[string]any) (map[string]any, error) {
	for key, value := range map[string]string{"requestCPU": f.cpu, "requestMemory": f.memory, "limitCPU": f.cpuLimit, "limitMemory": f.memoryLimit} {
		if value != "" {
			settings[key] = value
		}
	}
	for _, amount := range []struct{ request, limit, usual, what, flag string }{
		{"requestCPU", "limitCPU", s.limitCPU, "CPU", "--cpu-limit"},
		{"requestMemory", "limitMemory", s.limitMemory, "memory", "--memory-limit"},
	} {
		request, _ := settings[amount.request].(string)
		limit, _ := settings[amount.limit].(string)
		if limit = orDefault(limit, amount.usual); amountOf(request) > amountOf(limit) {
			return nil, fmt.Errorf("the %s reserved, %s, is above its limit, %s: give %s too", amount.what, request, limit, amount.flag)
		}
	}
	return settings, nil
}

func newWorkloadScaleCommand(d Deps, k workloadKind) *cobra.Command {
	var s scope
	var f scaleFlags
	how, _ := k.scaling()
	what := "the CPU and the memory of each"
	if how.instances != "" {
		what = "how many instances run, and the CPU and the memory of each"
	}
	example := "  " + k.path + " scale <name> --cpu 250m --memory 512Mi --memory-limit 1Gi"
	if how.instances != "" {
		example = "  " + k.path + " scale <name> --instances 2\n" + example
	}
	beside := ""
	if k.ofAIGateway() {
		beside = "\n\nEach instance also runs a part that reads the AI calls, with limits of its own: 500m and 256Mi.\n" +
			"They are added to these and cannot be changed."
	}
	cmd := &cobra.Command{
		Use:   "scale <name>",
		Short: "Change the size of " + k.a() + " in the environment",
		Long: k.longOf("Changes, for one environment, "+what+": what is reserved for it, and\n"+
			"the limit it cannot go past. What is not given stays as it is. Nothing is deployed until it is\n"+
			"applied."+beside,
			k.needs(), "the capacity that holds the size, for this environment.", "the size written.", "safe.", k.path+" apply <name>; rmia env usage, for what is reserved and used."),
		Example: example,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			resize := f.cpu+f.memory+f.cpuLimit+f.memoryLimit != ""
			count := cmd.Flags().Changed("instances")
			switch {
			case !resize && !count && how.instances != "":
				return errors.New("nothing to change: give --instances, --cpu, --memory, --cpu-limit or --memory-limit")
			case !resize && !count:
				return errors.New("nothing to change: give --cpu, --memory, --cpu-limit or --memory-limit")
			case count && f.instances < 1:
				return fmt.Errorf("--instances is from 1: %s recycle %s stops it", k.path, args[0])
			}
			if err := f.check(); err != nil {
				return err
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			at, err := k.locate(cmd.Context(), t, args[0])
			if err != nil {
				return err
			}
			component, err := k.componentOf(cmd.Context(), t, at)
			if err != nil {
				return err
			}
			base := t.path("/platform/v1/%s/%s/envs/%s/components/%s/capacities", at.collection, at.app, t.env, component)
			var current struct {
				Capacities []capacityEntry `json:"capacities"`
			}
			if err := t.call(cmd.Context(), http.MethodGet, base, nil, &current); err != nil {
				return err
			}
			if count {
				if by := how.setByItself(current.Capacities); by != "" {
					return fmt.Errorf("the number of instances of %s is set by its autoscaling: change it with %s capacity set %s %s", component, k.path, args[0], by)
				}
			}
			written := map[string]map[string]any{}
			settingsOf := func(capacity string) map[string]any {
				if written[capacity] == nil {
					written[capacity] = map[string]any{}
					for _, entry := range current.Capacities {
						if entry.Capacity == capacity {
							for key, value := range entry.Settings {
								// The size of an integration used to hold the number too: it is no longer read there.
								if key != "replicas" || capacity == how.instances {
									written[capacity][key] = value
								}
							}
						}
					}
				}
				return written[capacity]
			}
			if resize {
				if _, err := f.resized(how, settingsOf(how.size)); err != nil {
					return err
				}
			}
			if count {
				settingsOf(how.instances)["replicas"] = f.instances
			}
			return writeSize(cmd.Context(), cmd, t, k, base, component, args[0], how, written)
		},
	}
	s.bindEnv(cmd)
	flags := cmd.Flags()
	if how.instances != "" {
		flags.IntVar(&f.instances, "instances", 0, "how many instances run, from 1")
	}
	flags.StringVar(&f.cpu, "cpu", "", "CPU reserved for each instance, from 100m (0.1 vCPU)")
	flags.StringVar(&f.memory, "memory", "", "memory reserved for each instance, from 128Mi")
	flags.StringVar(&f.cpuLimit, "cpu-limit", "", "CPU an instance cannot go past, such as 1 or 500m")
	flags.StringVar(&f.memoryLimit, "memory-limit", "", "memory an instance cannot go past, such as 1Gi: past it, it is stopped")
	return cmd
}

// setByItself names the capacity that sets the number of instances, when it is on.
func (s scaling) setByItself(capacities []capacityEntry) string {
	for _, entry := range capacities {
		if entry.Capacity != s.auto || !entry.Enabled {
			continue
		}
		// The same capacity can also hold a fixed number.
		if on, told := entry.Settings["autoscaling"].(bool); s.auto == s.instances && (!told || !on) {
			return ""
		}
		return s.auto
	}
	return ""
}

func writeSize(ctx context.Context, cmd *cobra.Command, t target, k workloadKind, base, component, name string, how scaling, written map[string]map[string]any) error {
	var said []string
	for _, capacity := range []string{how.size, how.instances} {
		settings := written[capacity]
		if settings == nil {
			continue
		}
		delete(written, capacity)
		if err := t.call(ctx, http.MethodPut, base+"/"+capacity, map[string]any{"properties": settings}, nil); err != nil {
			return err
		}
		for _, part := range []struct{ key, label string }{
			{"replicas", "instances"}, {"requestCPU", "CPU"}, {"limitCPU", "CPU limit"}, {"requestMemory", "memory"}, {"limitMemory", "memory limit"},
		} {
			if value, ok := settings[part.key]; ok {
				said = append(said, fmt.Sprintf("%s %v", part.label, value))
			}
		}
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Size of %s in %s: %s. Deploy it with: %s apply %s\n", component, t.env, strings.Join(said, ", "), k.path, name)
	return nil
}
