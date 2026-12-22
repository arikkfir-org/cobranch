package deliverer

import "testing"

// TestDoing says what a rendering delivery's roots are doing: what the running ones do, each said once, what the
// waiting ones will while none runs, and nothing where that is rendering alone.
func TestDoing(t *testing.T) {
	tests := []struct {
		name  string
		roots []Root
		dry   bool
		want  string
	}{
		{name: "no roots"},
		{name: "a Kubernetes root renders, as the state says", roots: []Root{{State: RootRunning}}},
		{name: "a bucket root", roots: []Root{{Bucket: true, State: RootRunning}}, want: "publishing files"},
		{name: "two bucket roots say it once", roots: []Root{{Bucket: true, State: RootRunning}, {Bucket: true, State: RootRunning}}, want: "publishing files"},
		{name: "an image root", roots: []Root{{Image: true, State: RootRunning}}, want: "copying images"},
		{name: "a Terraform root", roots: []Root{{Terraform: true, State: RootRunning}}, want: "running Terraform"},
		{name: "a Helm root", roots: []Root{{Helm: true, State: RootRunning}}, want: "running Helm"},
		{name: "a root whose render is applied", roots: []Root{{State: RootApplying}}, want: "applying"},
		{name: "roots of several kinds, in their order", roots: []Root{{State: RootRunning}, {Image: true, State: RootRunning}, {Bucket: true, State: RootRunning}},
			want: "rendering, copying images, publishing files"},
		{name: "only the running roots", roots: []Root{{Image: true, State: RootSucceeded}, {Bucket: true, State: RootRunning}, {Helm: true, State: RootWaiting}},
			want: "publishing files"},
		{name: "the waiting roots while none runs", roots: []Root{{Image: true, State: RootSucceeded}, {Bucket: true, State: RootWaiting}}, want: "publishing files"},
		{name: "nothing once every root ended", roots: []Root{{Image: true, State: RootSucceeded}, {Bucket: true, State: RootFailed}}},
		{name: "a dry bucket root", roots: []Root{{Bucket: true, State: RootRunning}}, dry: true, want: "comparing files"},
		{name: "a dry image root", roots: []Root{{Image: true, State: RootRunning}}, dry: true, want: "comparing images"},
		{name: "a dry Terraform root", roots: []Root{{Terraform: true, State: RootRunning}}, dry: true, want: "planning with Terraform"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := doing(tt.roots, tt.dry); got != tt.want {
				t.Errorf("doing = %q, want %q", got, tt.want)
			}
		})
	}
}
