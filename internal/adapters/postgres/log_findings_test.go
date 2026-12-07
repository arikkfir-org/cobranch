package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/publication"
	"cobranch.dev/internal/services/secrets"
)

// logFindingFixture is jobsFixture with website's runs 1 and 2 of ci/build, a PublicationStore, and token, a secret of
// Acme's that findings name.
type logFindingFixture struct {
	*jobsFixture
	checks     *PublicationStore
	secrets    *SecretStore
	run1, run2 uuid.UUID
	token      secrets.Secret
}

func newLogFindingFixture(t *testing.T) *logFindingFixture {
	t.Helper()
	ctx := context.Background()
	f := &logFindingFixture{jobsFixture: newJobsFixture(t)}
	f.checks, f.secrets = NewPublicationStore(f.pool), NewSecretStore(f.pool)
	repo := f.website.ID
	f.push(t, pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, person("Olivia", "olivia@example.com"))),
		tip(t, "main", "blob-1", jobsFile))
	f.push(t, pushOf(repo, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/next", Old: git.ZeroSHA, New: shaB}}, commit(shaB, person("Olivia", "olivia@example.com"), shaA)),
		tip(t, "next", "blob-1", jobsFile))
	for number, run := range map[int]*uuid.UUID{1: &f.run1, 2: &f.run2} {
		if err := f.pool.QueryRow(ctx, "SELECT id FROM job_runs WHERE repo_id = $1 AND number = $2", repo, number).Scan(run); err != nil {
			t.Fatalf("finding run %d: %v", number, err)
		}
	}
	var err error
	if f.token, err = f.secrets.Create(ctx, f.olivia, secrets.Secret{ID: uuid.New(), OrgID: f.acme.ID, Name: "token"}, []byte("sealed-token")); err != nil {
		t.Fatal(err)
	}
	return f
}

// keep keeps findings of website's run, and fails t unless it could.
func (f *logFindingFixture) keep(t *testing.T, runID uuid.UUID, findings ...publication.LogFinding) {
	t.Helper()
	if err := f.checks.KeepLogFindings(context.Background(), f.acme.ID, f.website.ID, runID, findings); err != nil {
		t.Fatalf("KeepLogFindings() = %v", err)
	}
}

// list names the log findings website's LogFindings lists from before as "#run container rule-or-secret:line".
func (f *logFindingFixture) list(t *testing.T, runNumber int64, before publication.Cursor, limit int) ([]string, []publication.LogFinding) {
	t.Helper()
	found, err := f.checks.LogFindings(context.Background(), f.acme.ID, f.website.ID, runNumber, before, limit)
	if err != nil {
		t.Fatalf("LogFindings() = %v", err)
	}
	var names []string
	for _, x := range found {
		names = append(names, fmt.Sprintf("#%d %s %s%s:%d", x.RunNumber, x.Container, x.Rule, x.SecretName, x.Line))
	}
	return names, found
}

func TestPublicationStoreKeepsLogFindings(t *testing.T) {
	t.Parallel()
	f := newLogFindingFixture(t)
	first := []publication.LogFinding{
		{Container: "build", Kind: publication.KindPattern, Rule: "github-token", Line: 2},
		{Container: "deploy", Kind: publication.KindSecret, SecretID: f.token.ID, SecretName: "token", Line: 1},
	}
	f.keep(t, f.run1, first...)
	f.keep(t, f.run1, first...) // a log kept again finds the same again
	f.keep(t, f.run2, publication.LogFinding{Container: "build", Kind: publication.KindPattern, Rule: "github-token", Line: 5})
	all, found := f.list(t, 0, publication.Cursor{}, 10)
	if want := []string{"#2 build github-token:5", "#1 deploy token:1", "#1 build github-token:2"}; !slices.Equal(all, want) {
		t.Errorf("LogFindings() = %q, want %q", all, want)
	}
	if got, _ := f.list(t, 1, publication.Cursor{}, 10); len(got) != 2 {
		t.Errorf("run 1's log findings = %q, want its two", got)
	}
	page, _ := f.list(t, 0, publication.Cursor{CreatedAt: found[0].CreatedAt, ID: found[0].ID}, 1)
	if want := []string{"#1 deploy token:1"}; !slices.Equal(page, want) {
		t.Errorf("the page after the newest = %q, want %q", page, want)
	}
	got := found[1]
	if got.OrgID != f.acme.ID || got.RepoID != f.website.ID || got.RunID != f.run1 || got.SecretID != f.token.ID || got.Version != 1 ||
		got.CreatedAt.IsZero() || got.Decision != publication.DecisionOpen {
		t.Errorf("the stored secret's finding = %+v", got)
	}
	if other, err := f.checks.LogFindings(context.Background(), f.acme.ID, f.secret.ID, 0, publication.Cursor{}, 10); err != nil || len(other) != 0 {
		t.Errorf("another repository's LogFindings() = %v, %v; want none", other, err)
	}
	// A finding outlives its secret, under the name it was found by.
	if err := f.secrets.Delete(context.Background(), f.olivia, f.token.ID, secrets.AnyVersion); err != nil {
		t.Fatal(err)
	}
	if kept, err := f.checks.LogFinding(context.Background(), got.ID); err != nil || kept.SecretID != uuid.Nil || kept.SecretName != "token" {
		t.Errorf("after its secret's deletion, the finding is %+v, %v", kept, err)
	}
}

func TestPublicationStoreKeepsLogFindingsOfDeletedSecrets(t *testing.T) {
	t.Parallel()
	f := newLogFindingFixture(t)
	ctx := context.Background()
	key, err := f.secrets.Create(ctx, f.olivia, secrets.Secret{ID: uuid.New(), OrgID: f.acme.ID, Name: "key"}, []byte("sealed-key"))
	if err != nil {
		t.Fatal(err)
	}
	// One log that printed two stored secrets, both of which are then deleted: each finding keeps its name.
	f.keep(t, f.run1,
		publication.LogFinding{Container: "deploy", Kind: publication.KindSecret, SecretID: f.token.ID, SecretName: "token", Line: 1},
		publication.LogFinding{Container: "deploy", Kind: publication.KindSecret, SecretID: key.ID, SecretName: "key", Line: 2})
	for _, id := range []uuid.UUID{f.token.ID, key.ID} {
		if err := f.secrets.Delete(ctx, f.olivia, id, secrets.AnyVersion); err != nil {
			t.Fatalf("deleting secret %s: %v", id, err)
		}
	}
	all, _ := f.list(t, 0, publication.Cursor{}, 10)
	slices.Sort(all)
	if want := []string{"#1 deploy key:2", "#1 deploy token:1"}; !slices.Equal(all, want) {
		t.Errorf("LogFindings() after their secrets' deletion = %q, want %q", all, want)
	}
}

func TestPublicationStoreDecidesLogFindings(t *testing.T) {
	t.Parallel()
	f := newLogFindingFixture(t)
	ctx := context.Background()
	f.keep(t, f.run1, publication.LogFinding{Container: "build", Kind: publication.KindPattern, Rule: "github-token", Line: 2})
	_, found := f.list(t, 0, publication.Cursor{}, 10)
	id := found[0].ID
	if _, err := f.checks.DecideLogFinding(ctx, f.max, id, 7, publication.DecisionFixed, "rotated"); !errors.Is(err, publication.ErrChanged) {
		t.Errorf("DecideLogFinding() of another version = %v, want %v", err, publication.ErrChanged)
	}
	dismissed, err := f.checks.DecideLogFinding(ctx, f.max, id, 1, publication.DecisionDismissed, "a test fixture")
	if err != nil || dismissed.Decision != publication.DecisionDismissed || dismissed.Reason != "a test fixture" || dismissed.DecidedBy != f.max ||
		dismissed.DecidedAt.IsZero() || dismissed.Version != 2 || dismissed.RunNumber != 1 {
		t.Fatalf("DecideLogFinding() = %+v, %v; want it dismissed by Max", dismissed, err)
	}
	reopened, err := f.checks.DecideLogFinding(ctx, f.olivia, id, publication.AnyVersion, publication.DecisionOpen, "")
	if err != nil || reopened.Decision != publication.DecisionOpen || reopened.Reason != "" || reopened.DecidedBy != uuid.Nil || !reopened.DecidedAt.IsZero() {
		t.Errorf("DecideLogFinding() back to open = %+v, %v", reopened, err)
	}
	if _, err := f.checks.DecideLogFinding(ctx, f.olivia, uuid.New(), publication.AnyVersion, publication.DecisionFixed, "rotated"); !errors.Is(err, publication.ErrNotFound) {
		t.Errorf("DecideLogFinding() of a finding that isn't there = %v, want %v", err, publication.ErrNotFound)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = 'log_finding.decided'"); n != 2 {
		t.Errorf("%d events of decisions, want 2", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name = 'log_findings' AND principal_id IS NOT NULL"); n != 2 {
		t.Errorf("%d audit rows of decisions, want 2", n)
	}
}
