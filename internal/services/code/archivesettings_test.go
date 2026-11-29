package code_test

import (
	"encoding/json"
	"errors"
	"testing"

	"cobranch.dev/internal/services/code"
)

func TestParseArchivePolicy(t *testing.T) {
	seconds := func(s int64) *int64 { return &s }
	tests := []struct {
		name     string
		settings string
		want     code.ArchivePolicy
		wantErr  string
	}{
		{name: "an empty file archives merged branches at once", settings: "", want: code.ArchivePolicy{MergedAfterSeconds: seconds(0)}},
		{name: "no archive key", settings: "branches:\n  main:\n", want: code.ArchivePolicy{MergedAfterSeconds: seconds(0)}},
		{name: "an archive key of nothing", settings: "archive:\n", want: code.ArchivePolicy{MergedAfterSeconds: seconds(0)}},
		{name: "the design's example", settings: "archive:\n  merged: 0d\n  inactive: 90d\n",
			want: code.ArchivePolicy{MergedAfterSeconds: seconds(0), InactiveAfterSeconds: seconds(90 * 86400)}},
		{name: "inactive alone keeps merged's default", settings: "archive:\n  inactive: 30d\n",
			want: code.ArchivePolicy{MergedAfterSeconds: seconds(0), InactiveAfterSeconds: seconds(30 * 86400)}},
		{name: "hours", settings: "archive:\n  merged: 12h\n", want: code.ArchivePolicy{MergedAfterSeconds: seconds(12 * 3600)}},
		{name: "never archive merged branches", settings: "archive:\n  merged: never\n", want: code.ArchivePolicy{}},
		{name: "a key of null keeps its default", settings: "archive:\n  merged: ~\n  inactive: null\n", want: code.ArchivePolicy{MergedAfterSeconds: seconds(0)}},
		{name: "the longest wait", settings: "archive:\n  inactive: 3650d\n",
			want: code.ArchivePolicy{MergedAfterSeconds: seconds(0), InactiveAfterSeconds: seconds(3650 * 86400)}},
		{name: "longer than ten years", settings: "archive:\n  inactive: 3651d\n", wantErr: "/cobranch.yaml: line 2: archive.inactive must be at most 3650d, or never"},
		{name: "longer than a duration holds", settings: "archive:\n  merged: 200000d\n", wantErr: "/cobranch.yaml: line 2: archive.merged must be at most 3650d, or never"},
		{name: "the most digits", settings: "archive:\n  inactive: 999999d\n", wantErr: "/cobranch.yaml: line 2: archive.inactive must be at most 3650d, or never"},
		{name: "the most digits of hours", settings: "archive:\n  inactive: 999999h\n", wantErr: "/cobranch.yaml: line 2: archive.inactive must be at most 3650d, or never"},
		{name: "a number without a unit", settings: "archive:\n  merged: 0\n",
			wantErr: "/cobranch.yaml: line 2: archive.merged must be a whole number of days or hours, such as 0d, 90d or 12h, or never"},
		{name: "weeks", settings: "archive:\n  inactive: 2w\n",
			wantErr: "/cobranch.yaml: line 2: archive.inactive must be a whole number of days or hours, such as 0d, 90d or 12h, or never"},
		{name: "a leading zero", settings: "archive:\n  inactive: 090d\n",
			wantErr: "/cobranch.yaml: line 2: archive.inactive must be a whole number of days or hours, such as 0d, 90d or 12h, or never"},
		{name: "a negative wait", settings: "archive:\n  inactive: -1d\n",
			wantErr: "/cobranch.yaml: line 2: archive.inactive must be a whole number of days or hours, such as 0d, 90d or 12h, or never"},
		{name: "a boolean", settings: "archive:\n  merged: false\n",
			wantErr: "/cobranch.yaml: line 2: archive.merged must be a whole number of days or hours, such as 0d, 90d or 12h, or never"},
		{name: "a misspelt key", settings: "archive:\n  merge: 0d\n", wantErr: `/cobranch.yaml: line 2: archive takes no "merge"`},
		{name: "a list", settings: "archive: [merged]\n", wantErr: "/cobranch.yaml: line 1: archive must be a mapping"},
		{name: "a key twice", settings: "archive:\n  merged: 0d\n  merged: 1d\n", wantErr: `/cobranch.yaml: line 3: archive names "merged" twice`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			settings, err := code.ParseSettings([]byte(tt.settings))
			if tt.wantErr != "" {
				var bad *code.SettingsError
				if !errors.As(err, &bad) || err.Error() != tt.wantErr {
					t.Fatalf("ParseSettings() = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseSettings() = %v", err)
			}
			if got, want := policyJSON(t, settings.Archive), policyJSON(t, tt.want); got != want {
				t.Errorf("Archive = %s, want %s", got, want)
			}
		})
	}
}

// TestArchivePolicyJSON checks the JSON a store keeps of a policy, which its query of the branches to archive reads:
// whole seconds by key, null for never.
func TestArchivePolicyJSON(t *testing.T) {
	settings, err := code.ParseSettings([]byte("archive:\n  merged: never\n  inactive: 1d\n"))
	if err != nil {
		t.Fatalf("ParseSettings() = %v", err)
	}
	encoded, err := json.Marshal(settings)
	if err != nil {
		t.Fatalf("Marshal() = %v", err)
	}
	var kept struct {
		Archive map[string]any `json:"archive"`
	}
	if err := json.Unmarshal(encoded, &kept); err != nil {
		t.Fatalf("Unmarshal() = %v", err)
	}
	want := map[string]any{"mergedAfterSeconds": nil, "inactiveAfterSeconds": float64(86400)}
	if len(kept.Archive) != len(want) || kept.Archive["mergedAfterSeconds"] != nil || kept.Archive["inactiveAfterSeconds"] != want["inactiveAfterSeconds"] {
		t.Errorf("archive = %v, want %v", kept.Archive, want)
	}
}

// policyJSON is p as JSON, which compares its waits by value.
func policyJSON(t *testing.T, p code.ArchivePolicy) string {
	t.Helper()
	encoded, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("Marshal() = %v", err)
	}
	return string(encoded)
}
