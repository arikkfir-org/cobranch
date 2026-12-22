package helmrelease

import (
	"regexp"
	"slices"
	"testing"
)

// TestDeletedManifests deletes every object of a release's manifest but those a resource policy keeps, as Helm reads
// the policy.
func TestDeletedManifests(t *testing.T) {
	t.Parallel()
	object := func(name, policy string) string {
		m := "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: " + name + "\n"
		if policy != "" {
			m += "  annotations:\n    helm.sh/resource-policy: " + policy + "\n"
		}
		return m
	}
	cases := []struct {
		name, manifest string
		want           []string
	}{
		{"nothing", "", nil},
		{"an object", object("a", ""), []string{"a"}},
		{"one a resource policy keeps", object("a", "keep"), nil},
		{"keep, in capitals and spaced", object("a", `" Keep "`), nil},
		{"another policy", object("a", "delete"), []string{"a"}},
		{"several, one kept", object("a", "") + object("b", "keep") + object("c", ""), []string{"a", "c"}},
	}
	named := regexp.MustCompile(`name: (\w+)`)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deleted, err := deletedManifests(c.manifest)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, m := range deleted {
				got = append(got, named.FindStringSubmatch(m)[1])
			}
			slices.Sort(got)
			if !slices.Equal(got, c.want) {
				t.Errorf("deletedManifests() deletes %q, want %q", got, c.want)
			}
		})
	}
}
