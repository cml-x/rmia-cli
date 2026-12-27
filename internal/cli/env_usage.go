package cli

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

var amountUnits = []struct {
	suffix string
	factor float64
}{
	{"Ki", 1 << 10}, {"Mi", 1 << 20}, {"Gi", 1 << 30}, {"Ti", 1 << 40},
	{"n", 1e-9}, {"u", 1e-6}, {"m", 1e-3}, {"k", 1e3}, {"M", 1e6}, {"G", 1e9}, {"T", 1e12},
}

// amountOf reads an amount of the cluster, such as 125m or 256Mi, in cores or in bytes.
func amountOf(text string) float64 {
	factor := 1.0
	for _, unit := range amountUnits {
		if number, found := strings.CutSuffix(text, unit.suffix); found {
			text, factor = number, unit.factor
			break
		}
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return 0
	}
	return value * factor
}

// capacitySize is an amount of CPU, in vCPU, and of memory, in Mi.
type capacitySize struct {
	CPU    float64 `json:"cpu"`
	Memory float64 `json:"memoryMi"`
}

func (s *capacitySize) add(cpu, memory float64) { s.CPU += cpu; s.Memory += memory }

func (s *capacitySize) addAmounts(a amounts) {
	s.add(amountOf(a.CPU), amountOf(a.Memory)/(1<<20))
}

func (s *capacitySize) round() {
	s.CPU, s.Memory = math.Round(s.CPU*1000)/1000, math.Round(s.Memory*10)/10
}

func (s capacitySize) String() string { return fmt.Sprintf("%g vCPU, %g Mi", s.CPU, s.Memory) }

type sums struct {
	Instances int          `json:"instances"`
	Waiting   int          `json:"waiting"`
	Reserved  capacitySize `json:"reserved"`
	Limit     capacitySize `json:"limit"`
	Used      capacitySize `json:"used"`
}

func (u *sums) addInstance(instance envInstance) {
	u.Instances++
	if instance.phase == "Pending" {
		u.Waiting++
	}
	for _, c := range instance.Containers {
		u.Reserved.addAmounts(c.Resources.Requests)
		u.Limit.addAmounts(c.Resources.Limits)
		u.Used.addAmounts(c.Resources.Usage)
	}
}

func (u *sums) round() { u.Reserved.round(); u.Limit.round(); u.Used.round() }

type objectUsage struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	sums
}

// usageOf adds up the instances, all together and object by object.
func usageOf(instances []envInstance) (total sums, objects []objectUsage) {
	at := map[string]int{}
	objects = []objectUsage{}
	for _, instance := range instances {
		key := instance.kind + "/" + instance.object
		i, known := at[key]
		if !known {
			i = len(objects)
			at[key] = i
			objects = append(objects, objectUsage{Kind: instance.kind, Name: instance.object})
		}
		objects[i].addInstance(instance)
		total.addInstance(instance)
	}
	for i := range objects {
		objects[i].round()
	}
	total.round()
	return total, objects
}

const freeIsNotKnown = "What is still free is not given: the platform does not tell the capacity of the cluster."

func newEnvUsageCommand(d Deps) *cobra.Command {
	var s scope
	var out outputFlag
	var page, size int
	cmd := &cobra.Command{
		Use:   "usage",
		Short: "Show the CPU and the memory reserved and used in the environment, object by object",
		Long: `Adds up the instances of the environment: the CPU and the memory reserved for them, the limit they
cannot go past, and what they use right now, for the whole environment and for each integration,
API gateway, auth gateway, AI gateway, messaging cluster and service. An instance that has not
started is counted in waiting. The builds under way are not counted. A container without a limit
adds nothing to the limit.

` + freeIsNotKnown + `

Needs:    rmia login; rmia set-bu; rmia set-env or --env.
Writes:   nothing.
Prints:   the total, then one line per object; the CPU in vCPU, the memory in Mi.
Next:     rmia env events --warnings, when instances wait; rmia integration scale <name>, to change
          the size of one.`,
		Example: "  rmia env usage\n  rmia env usage --env production -o json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkPage(page, size); err != nil {
				return err
			}
			t, err := s.inEnv(cmd.Context(), d)
			if err != nil {
				return err
			}
			deployed, notes, err := everyObject(cmd.Context(), t)
			if err != nil {
				return err
			}
			instances, more := instancesOf(cmd.Context(), t, deployed)
			total, objects := usageOf(instances)
			answer := struct {
				Environment string        `json:"environment"`
				Usage       sums          `json:"usage"`
				Total       int           `json:"total"`
				Objects     []objectUsage `json:"objects"`
				Notes       []string      `json:"notes"`
			}{t.env, total, len(objects), pageOf(objects, page, size), slices.Concat(notes, more, []string{freeIsNotKnown})}
			w := cmd.OutOrStdout()
			return out.print(w, answer, func() {
				fmt.Fprintf(w, "Environment %s: %d instances, %d waiting\n", t.env, total.Instances, total.Waiting)
				fmt.Fprintf(w, "  reserved  %s\n  limit     %s\n  used      %s\n\n", total.Reserved, total.Limit, total.Used)
				tw := table(w)
				fmt.Fprintln(tw, "KIND\tNAME\tINSTANCES\tWAITING\tRESERVED\tLIMIT\tUSED")
				for _, o := range answer.Objects {
					fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%s\t%s\t%s\n", o.Kind, o.Name, o.Instances, o.Waiting, o.Reserved, o.Limit, o.Used)
				}
				tw.Flush()
				printNotes(w, answer.Notes)
			})
		},
	}
	s.bindEnv(cmd)
	pageFlags(cmd, &page, &size, 50)
	out.bind(cmd)
	return cmd
}
