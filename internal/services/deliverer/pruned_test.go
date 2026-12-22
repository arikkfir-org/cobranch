package deliverer

import (
	"slices"
	"testing"

	"cobranch.dev/internal/services/code"
)

// TestPrunedOf records each object a prune deleted under the root the environment held it under, as pruned.
func TestPrunedOf(t *testing.T) {
	t.Parallel()
	object := func(name, root string, action code.ObjectAction) Object {
		return Object{Version: "v1", Kind: "ConfigMap", Namespace: "shop", Name: name, Root: root, Action: action}
	}
	previous := []Object{object("a", "app", ""), object("b", "", ""), object("c", "web", "")}
	cases := []struct {
		name   string
		pruned []Object
		want   []Object
	}{
		{"nothing pruned", nil, nil},
		{"an object of a root", []Object{object("a", "", "")}, []Object{object("a", "app", code.ActionPruned)}},
		{"one applied before roots applied apart", []Object{object("b", "", "")}, []Object{object("b", "", code.ActionPruned)}},
		{"several, in order", []Object{object("a", "", ""), object("c", "", "")},
			[]Object{object("a", "app", code.ActionPruned), object("c", "web", code.ActionPruned)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := prunedOf(previous, slices.Clone(c.pruned)); !slices.Equal(got, c.want) {
				t.Errorf("prunedOf() = %+v, want %+v", got, c.want)
			}
		})
	}
}
