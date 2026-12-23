package postgres

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/limits"
)

func TestObjectRows(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	ctx, repo := context.Background(), f.website.ID
	push := pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Olivia", "olivia@example.com")))
	f.push(t, push, tip(t, "main", "blob-1", jobsFile))
	run := f.claim(t)
	if err := f.c.RegisterRunArtifact(ctx, uuid.Nil, run.ID, code.RunArtifact{Name: "image", Size: 3}, limits.Limits{}); err != nil {
		t.Fatal(err)
	}
	rows := NewObjectRows(f.pool)
	tests := []struct {
		name   string
		listed func() (bool, error)
		want   bool
	}{
		{name: "a pack's upload", listed: func() (bool, error) { return rows.PackUploadListed(ctx, repo, push.Pack.UploadID) }, want: true},
		{name: "an upload no pack names", listed: func() (bool, error) { return rows.PackUploadListed(ctx, repo, uuid.New()) }},
		{name: "the upload in another repository", listed: func() (bool, error) { return rows.PackUploadListed(ctx, uuid.New(), push.Pack.UploadID) }},
		{name: "a run", listed: func() (bool, error) { return rows.RunListed(ctx, run.ID, repo) }, want: true},
		{name: "a run that isn't there", listed: func() (bool, error) { return rows.RunListed(ctx, uuid.New(), repo) }},
		{name: "the run in another repository", listed: func() (bool, error) { return rows.RunListed(ctx, run.ID, uuid.New()) }},
		{name: "a run's artifact", listed: func() (bool, error) { return rows.RunArtifactListed(ctx, run.ID, "image") }, want: true},
		{name: "an artifact the run has no row of", listed: func() (bool, error) { return rows.RunArtifactListed(ctx, run.ID, "report") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := tt.listed(); got != tt.want || err != nil {
				t.Errorf("listed = %t, %v; want %t", got, err, tt.want)
			}
		})
	}
}
