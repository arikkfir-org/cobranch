package code_test

import (
	"errors"
	"reflect"
	"testing"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
)

// TestParseSettingsImageArtifact reads an image root whose source is an artifact a job of the file keeps, with that
// job, and refuses one no job keeps or that says more than the artifact's name.
func TestParseSettingsImageArtifact(t *testing.T) {
	const job = "jobs:\n  ci/image:\n    on:\n      push: {}\n    script: make image\n    artifacts: [{source: /image}]\n"
	root := func(source string) string {
		return job + imageFile(imageOptions, "    image:\n      api:\n        source: "+source+"\n        repository: api\n        tags: [latest]\n", imageEnvironments)
	}
	tests := []struct {
		name, settings, wantErr string
		want                    *code.ImageRoot
	}{
		{name: "an artifact a job keeps", settings: root("{artifact: image}"), want: &code.ImageRoot{Repository: "api", Tags: []string{"latest"},
			Artifact: &jobs.TakenArtifact{Name: "image", Job: "ci/image", Required: true}}},
		{name: "a reference still", settings: root("ci.example.com/acme/api:1"),
			want: &code.ImageRoot{Source: "ci.example.com/acme/api:1", Repository: "api", Tags: []string{"latest"}}},
		{name: "an artifact no job keeps", settings: root("{artifact: dist}"), wantErr: "/cobranch.yaml: line 14: no job keeps artifact dist"},
		{name: "an unknown key", settings: root("{artifact: image, job: ci/image}"), wantErr: `/cobranch.yaml: line 14: source takes no "job"`},
		{name: "a mapping without an artifact", settings: root("{}"),
			wantErr: "/cobranch.yaml: line 14: source must be an image's reference, or artifact: the name of an artifact a job keeps"},
		{name: "an artifact that is a path", settings: root("{artifact: a/b}"),
			wantErr: "/cobranch.yaml: line 14: source must be an image's reference, or artifact: the name of an artifact a job keeps"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			settings, err := code.ParseSettings([]byte(tt.settings))
			if tt.wantErr != "" {
				var bad *code.SettingsError
				if !errors.As(err, &bad) || err.Error() != tt.wantErr {
					t.Fatalf("ParseSettings() = %v, want *SettingsError %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := settings.Delivery.Roots[0].Image; !reflect.DeepEqual(got, tt.want) {
				t.Errorf("root api = %+v, want %+v", got, tt.want)
			}
		})
	}
}
