package gitserver_test

import (
	"strings"
	"testing"
)

// TestTagSettings records, with a push that creates or moves a tag, the /cobranch.yaml at the commit the tag names,
// through an annotated tag too, which that tag's deliveries read; a commit without the file has none.
func TestTagSettings(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	dir := clone(t, s.bypassURL())
	bare := commit(t, dir, "README.md", "# Website\n")
	settled := commit(t, dir, "cobranch.yaml", "delivery:\n  environments:\n    release:\n      tags: [\"v*\"]\n")
	blob := strings.TrimSpace(mustGit(t, dir, "rev-parse", settled+":cobranch.yaml"))
	mustGit(t, dir, "push", "-q", "origin", "HEAD:refs/heads/main")
	tests := []struct {
		name    string
		tag     string
		tagArgs []string
		want    string
	}{
		{name: "an annotated tag of a commit with the file", tag: "v1", tagArgs: []string{"-a", "-m", "The first", "v1", settled},
			want: `{"refs/tags/v1": "` + blob + `"}`},
		{name: "a tag of a commit without it", tag: "v0", tagArgs: []string{"v0", bare}, want: "{}"},
		{name: "a tag moved to a commit with it", tag: "v0", tagArgs: []string{"-f", "v0", settled}, want: `{"refs/tags/v0": "` + blob + `"}`},
	}
	for _, tt := range tests {
		mustGit(t, dir, append([]string{"tag"}, tt.tagArgs...)...)
		mustGit(t, dir, "push", "-q", "-f", "origin", "refs/tags/"+tt.tag)
		got := query[string](t, s.pool, "SELECT tag_settings_blobs::text FROM pushes WHERE repo_id = $1 ORDER BY received_at DESC LIMIT 1", website)
		if got != tt.want {
			t.Errorf("%s: the push's tag settings = %s, want %s", tt.name, got, tt.want)
		}
	}
	if got := query[int](t, s.pool, "SELECT count(*) FROM settings_files WHERE repo_id = $1 AND blob = $2 AND error = ''", website, blob); got != 1 {
		t.Errorf("%d settings files of the tagged commit's /cobranch.yaml, want it recorded", got)
	}
}
