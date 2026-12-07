package postgres

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/idtokens"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/repos"
)

// TestCodeStoreIssuesIDTokens checks that the store hands the signer what a run is from its own row, counts each token
// on the run and as an event with its audience, holds the run to its limit, and records nothing a signer refused.
func TestCodeStoreIssuesIDTokens(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	ctx, repo := context.Background(), f.website.ID
	f.mainAt(t, manualFile)
	run := f.runOf(ctx, t, 1)
	hourAgo := time.Now().Add(-time.Hour)
	var signedFor []code.IDTokenRun
	issue := func(audience string, limit int) error {
		return f.c.IssueIDToken(ctx, repo, 1, audience, limit, hourAgo, func(r code.IDTokenRun) (uuid.UUID, error) {
			signedFor = append(signedFor, r)
			return uuid.New(), nil
		})
	}
	for _, audience := range []string{"sts.example", "iam.example", "sts.example"} {
		if err := issue(audience, 3); err != nil {
			t.Fatalf("IssueIDToken(%s) = %v", audience, err)
		}
	}
	want := idtokens.Run{ID: run.ID, OrgID: run.OrgID, RepoID: repo, JobID: run.Job.ID, OrgSlug: "acme", RepoSlug: "website",
		JobName: "build", Ref: "refs/heads/main", SHA: shaA, DefinitionRef: "refs/heads/main", Event: "push", Number: 1, Attempt: 1}
	if len(signedFor) != 3 || signedFor[0].Run != want || signedFor[0].State != jobs.StateQueued || signedFor[0].Definition.Script != "make" {
		t.Errorf("signed for %+v, want three times run %+v, queued, as declared", signedFor, want)
	}
	if err := issue("sts.example", 3); !errors.Is(err, code.ErrIDTokenLimit) {
		t.Errorf("a fourth token within the hour = %v, want ErrIDTokenLimit", err)
	}
	refused := errors.New("refused")
	err := f.c.IssueIDToken(ctx, repo, 1, "other.example", 9, hourAgo, func(code.IDTokenRun) (uuid.UUID, error) { return uuid.Nil, refused })
	if !errors.Is(err, refused) {
		t.Errorf("IssueIDToken(refused) = %v, want what the signer refused", err)
	}
	if err := f.c.IssueIDToken(ctx, repo, 9, "sts.example", 9, hourAgo, nil); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("IssueIDToken(#9) = %v, want ErrNotFound", err)
	}
	got := f.runOf(ctx, t, 1)
	audiences, err := f.c.RunIDTokenAudiences(ctx, repo, run.ID)
	if err != nil || got.IDTokensIssued != 3 || !slices.Equal(audiences, []string{"iam.example", "sts.example"}) {
		t.Errorf("run #1 counts %d tokens for %q, %v, want 3 for iam.example and sts.example", got.IDTokensIssued, audiences, err)
	}
	if err := f.c.IssueIDToken(ctx, repo, 1, "sts.example", 3, time.Now().Add(time.Minute), func(code.IDTokenRun) (uuid.UUID, error) {
		return uuid.New(), nil
	}); err != nil {
		t.Errorf("IssueIDToken once the earlier tokens left the window = %v, want a token", err)
	}
}

// TestCodeStoreIDTokenSaysOutsidePush checks that a token says its run's ref was pushed from outside the
// organization, and which ref defined its job.
func TestCodeStoreIDTokenSaysOutsidePush(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	ctx, repo := context.Background(), f.website.ID
	f.mainAt(t, manualFile)
	f.push(t, pushOf(repo, f.nia, "pack-2", []git.RefUpdate{{Name: "refs/heads/fix", Old: git.ZeroSHA, New: shaB}}, commit(shaB, person("Nia", "nia@example.com"), shaA)),
		tip(t, "fix", "blob-1", manualFile))
	var got idtokens.Run
	if err := f.c.IssueIDToken(ctx, repo, 2, "sts.example", 9, time.Now().Add(-time.Hour), func(r code.IDTokenRun) (uuid.UUID, error) {
		got = r.Run
		return uuid.New(), nil
	}); err != nil {
		t.Fatal(err)
	}
	if !got.OutsidePush || got.Ref != "refs/heads/fix" || got.DefinitionRef != "refs/heads/fix" || got.SHA != shaB {
		t.Errorf("run #2's token says %+v, want an outside push of refs/heads/fix at %s, defined there", got, shaB)
	}
}

// TestCodeStoreIDTokenSaysOutsideTagPush checks that a token of a run on an annotated tag says who pushed the tag,
// whose push names the tag's own object and not the commit the run is at, and that main defined its job.
func TestCodeStoreIDTokenSaysOutsideTagPush(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	ctx, repo := context.Background(), f.website.ID
	f.push(t, pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, person("Olivia", "olivia@example.com"))),
		tip(t, "main", "blob-1", jobsFile))
	tagObject := strings.Repeat("1", 40)
	if err := f.g.Record(ctx, withPeeled(pushOf(repo, f.nia, "", []git.RefUpdate{{Name: "refs/tags/v2", Old: git.ZeroSHA, New: tagObject}}), "refs/tags/v2", shaA)); err != nil {
		t.Fatal(err)
	}
	f.process(t)
	var got idtokens.Run
	if err := f.c.IssueIDToken(ctx, repo, 2, "sts.example", 9, time.Now().Add(-time.Hour), func(r code.IDTokenRun) (uuid.UUID, error) {
		got = r.Run
		return uuid.New(), nil
	}); err != nil {
		t.Fatal(err)
	}
	if !got.OutsidePush || got.Ref != "refs/tags/v2" || got.DefinitionRef != "refs/heads/main" || got.SHA != shaA || got.JobName != "release" {
		t.Errorf("run #2's token says %+v, want release on an outside push of refs/tags/v2 at %s, defined on main", got, shaA)
	}
}
