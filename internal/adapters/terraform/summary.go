package terraform

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"cobranch.dev/internal/services/code"
)

// plan is what the driver reads of a plan as `show -json` prints it: each resource it touches, what it does to it,
// and the resource's attributes before and after, with those Terraform knows only once it applies.
type plan struct {
	ResourceChanges []struct {
		Address string `json:"address"`
		Change  struct {
			Actions      []string       `json:"actions"`
			Before       map[string]any `json:"before"`
			After        map[string]any `json:"after"`
			AfterUnknown map[string]any `json:"after_unknown"`
		} `json:"change"`
	} `json:"resource_changes"`
}

// Summarize reads a plan as `show -json` prints it and answers how many resources it creates, changes and destroys,
// as Terraform counts them, a replacement being one of each of the first and the last, and which, at most
// code.MaxTerraformResources: each by its address, what the plan does to it, and the names of its top-level attributes
// that change, at most code.MaxTerraformAttributes. A plan's values never leave the pod: Terraform marks only some of
// the secrets among them.
func Summarize(shown []byte) (code.TerraformRootReport, error) {
	var p plan
	if err := json.Unmarshal(shown, &p); err != nil {
		return code.TerraformRootReport{}, fmt.Errorf("decoding the plan: %w", err)
	}
	var report code.TerraformRootReport
	for _, rc := range p.ResourceChanges {
		actions := slices.DeleteFunc(slices.Clone(rc.Change.Actions), func(a string) bool { return a == "no-op" || a == "read" })
		if len(actions) == 0 {
			continue
		}
		for _, action := range actions {
			switch action {
			case "create":
				report.AddCount++
			case "update":
				report.ChangeCount++
			case "delete":
				report.DestroyCount++
			}
		}
		if len(report.Resources) == code.MaxTerraformResources {
			continue
		}
		attributes := changed(rc.Change.Before, rc.Change.After, rc.Change.AfterUnknown)
		report.Resources = append(report.Resources, code.TerraformResource{Address: rc.Address, Actions: actions,
			Attributes: attributes[:min(len(attributes), code.MaxTerraformAttributes)]})
	}
	return report, nil
}

// changed names the top-level attributes that differ between before and after, or that after leaves unknown, in
// order.
func changed(before, after, unknown map[string]any) []string {
	names := []string{}
	for _, name := range slices.Sorted(maps.Keys(merge(before, after, unknown))) {
		if holdsUnknown(unknown[name]) || !reflect.DeepEqual(before[name], after[name]) {
			names = append(names, name)
		}
	}
	return names
}

// merge is every key of maps.
func merge(all ...map[string]any) map[string]struct{} {
	keys := map[string]struct{}{}
	for _, m := range all {
		for k := range m {
			keys[k] = struct{}{}
		}
	}
	return keys
}

// holdsUnknown reports whether a value of a plan's after_unknown marks anything unknown: true itself, or a list or an
// object that holds one that does.
func holdsUnknown(value any) bool {
	switch v := value.(type) {
	case bool:
		return v
	case []any:
		return slices.ContainsFunc(v, holdsUnknown)
	case map[string]any:
		for _, each := range v {
			if holdsUnknown(each) {
				return true
			}
		}
	}
	return false
}
