package delivery_test

import (
	"reflect"
	"testing"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/jobs"
)

// TestPlanForRootEnvironments leaves out of an environment's plan the roots that name other environments, and what
// the roots it keeps depend on among them; an environment left with no root plans none, and one a bucket root names
// still needs a bucket.
func TestPlanForRootEnvironments(t *testing.T) {
	buckets := map[string]code.BucketOptions{"web": {URL: "gs://example-bucket", Credentials: &code.BucketCredentials{KeySecretID: &token}}}
	site := code.Root{Name: "site", Targets: []string{"production"}, DependsOn: []string{"app"},
		Bucket: &code.BucketRoot{Artifact: &jobs.TakenArtifact{Name: "dist", Job: "ci/site", Required: true}, Bucket: "web", Prefix: "site/"}}
	app := code.Root{Name: "app", Path: "deploy", DependsOn: []string{"site"}}
	tests := []struct {
		name      string
		target    code.Target
		roots     []code.Root
		wantRoots map[string][]string
		wantErr   string
	}{
		{name: "the environment a root names", target: code.Target{Name: "production", Namespace: "shop", Buckets: buckets}, roots: []code.Root{site, app},
			wantRoots: map[string][]string{"site": {"app"}, "app": {"site"}}},
		{name: "another environment, which waits for no root it leaves out", target: code.Target{Name: "dev", Namespace: "shop"}, roots: []code.Root{site, app},
			wantRoots: map[string][]string{"app": {}}},
		{name: "an environment left with no root", target: code.Target{Name: "dev"}, roots: []code.Root{site}, wantRoots: map[string][]string{}},
		{name: "a named environment with no buckets", target: code.Target{Name: "production"}, roots: []code.Root{site},
			wantErr: `root site: it is a bucket root, and environment production names no bucket "web" under buckets: name it there, or the root's environments`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.target.EveryRoot = true
			plan, err := delivery.PlanFor(tt.roots, tt.target, delivery.Context{Branch: "main", Commit: "3b7d0c4e9f", Repository: "site"})
			if tt.wantErr != "" {
				if err == nil || err.Error() != "invalid delivery: "+tt.wantErr {
					t.Fatalf("PlanFor() = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := dependencies(plan)
			if !reflect.DeepEqual(got, tt.wantRoots) {
				t.Errorf("planned roots = %v, want %v", got, tt.wantRoots)
			}
		})
	}
}

// dependencies is what each root of plan waits for, by the root's name.
func dependencies(plan delivery.Plan) map[string][]string {
	out := map[string][]string{}
	for _, r := range plan.Roots {
		out[r.Name] = r.DependsOn
	}
	for _, r := range plan.Buckets {
		out[r.Name] = r.DependsOn
	}
	return out
}
