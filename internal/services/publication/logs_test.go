package publication_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs/orgstest"
	"cobranch.dev/internal/services/publication"
	"cobranch.dev/internal/services/publication/publicationtest"
	"cobranch.dev/internal/services/repos"
	"cobranch.dev/internal/services/secrets"
)

// printedToken is a GitHub token as a run might print it.
var printedToken = "ghp_" + strings.Repeat("Zx9", 12)

// addLogFindings gives website three log findings, oldest first: a token in run 1's build log, a stored secret in run
// 2's, and a token in run 2's deploy log, each a minute after the last; and docs one of its own.
func addLogFindings(f *fixture) []publication.LogFinding {
	base := f.store.Now.Add(-time.Hour)
	found := []publication.LogFinding{
		{OrgID: f.acme, RepoID: f.website, RunID: uuid.New(), RunNumber: 1, Container: "build", Kind: publication.KindPattern, Rule: "github-token", Line: 4},
		{OrgID: f.acme, RepoID: f.website, RunID: uuid.New(), RunNumber: 2, Container: "build", Kind: publication.KindSecret, SecretID: uuid.New(),
			SecretName: "DEPLOY_KEY", Line: 9},
		{OrgID: f.acme, RepoID: f.website, RunID: uuid.New(), RunNumber: 2, Container: "deploy", Kind: publication.KindPattern, Rule: "github-token", Line: 1},
	}
	for i := range found {
		found[i].CreatedAt = base.Add(time.Duration(i) * time.Minute)
		found[i] = f.store.AddLogFinding(found[i])
	}
	f.store.AddLogFinding(publication.LogFinding{OrgID: f.acme, RepoID: f.docs, RunID: uuid.New(), RunNumber: 1, Container: "build",
		Kind: publication.KindPattern, Rule: "github-token", Line: 2})
	return found
}

func TestLogFindings(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	found := addLogFindings(f)
	ids := func(fs ...publication.LogFinding) []uuid.UUID {
		var out []uuid.UUID
		for _, x := range fs {
			out = append(out, x.ID)
		}
		return out
	}
	for _, tc := range []struct {
		name      string
		viewer    publication.Viewer
		repo      uuid.UUID
		runNumber int64
		limit     int
		want      []uuid.UUID
		wantNext  bool
		wantErr   error
		wantCode  string
	}{
		{name: "the Owner reads them newest first", viewer: f.olivia, repo: f.website, want: ids(found[2], found[1], found[0])},
		{name: "a Maintainer reads them", viewer: f.max, repo: f.website, want: ids(found[2], found[1], found[0])},
		{name: "a run's alone", viewer: f.max, repo: f.website, runNumber: 2, want: ids(found[2], found[1])},
		{name: "a page and where the next starts", viewer: f.max, repo: f.website, limit: 2, want: ids(found[2], found[1]), wantNext: true},
		{name: "a reader may not", viewer: f.gwen, repo: f.website, wantErr: auth.ErrForbidden},
		{name: "an outsider finds no repository", viewer: f.nia, repo: f.website, wantErr: publication.ErrNotFound},
		{name: "the organization has none of its own", viewer: f.olivia, repo: uuid.Nil, wantErr: publication.ErrNotFound},
		{name: "a page too large", viewer: f.max, repo: f.website, limit: publication.MaxPage + 1, wantCode: "limit.invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			page, err := f.service.LogFindings(context.Background(), tc.viewer, f.acme, tc.repo, tc.runNumber, publication.Cursor{}, tc.limit)
			if !failedAs(t, "LogFindings", err, tc.wantErr, tc.wantCode) {
				return
			}
			if got := ids(page.Findings...); !slices.Equal(got, tc.want) {
				t.Errorf("LogFindings = %v, want %v", got, tc.want)
			}
			if next := page.Next != (publication.Cursor{}); next != tc.wantNext {
				t.Errorf("LogFindings' next = %+v, want one: %t", page.Next, tc.wantNext)
			}
		})
	}
}

func TestLogFindingsPages(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	found := addLogFindings(f)
	first, err := f.service.LogFindings(context.Background(), f.max, f.acme, f.website, 0, publication.Cursor{}, 2)
	if err != nil {
		t.Fatalf("LogFindings = %v", err)
	}
	second, err := f.service.LogFindings(context.Background(), f.max, f.acme, f.website, 0, first.Next, 2)
	if err != nil {
		t.Fatalf("LogFindings from %+v = %v", first.Next, err)
	}
	if len(second.Findings) != 1 || second.Findings[0].ID != found[0].ID || second.Next != (publication.Cursor{}) {
		t.Errorf("the second page = %+v, want the oldest finding alone, and no next", second)
	}
}

type decideLogCase struct {
	name     string
	viewer   func(f *fixture) publication.Viewer
	repo     func(f *fixture) uuid.UUID
	version  int64
	decision publication.Decision
	reason   string
	wantErr  error
	wantCode string
}

func decideLogCases() []decideLogCase {
	maintainer := func(f *fixture) publication.Viewer { return f.max }
	return []decideLogCase{
		{name: "a Maintainer dismisses one with a reason", viewer: maintainer, decision: publication.DecisionDismissed, reason: " a test fixture "},
		{name: "the Owner marks one fixed", viewer: func(f *fixture) publication.Viewer { return f.olivia }, decision: publication.DecisionFixed,
			reason: "rotated"},
		{name: "at the version read", viewer: maintainer, version: 1, decision: publication.DecisionFixed, reason: "rotated"},
		{name: "at a version it no longer is", viewer: maintainer, version: 7, decision: publication.DecisionFixed, reason: "rotated",
			wantErr: publication.ErrChanged},
		{name: "a decision without a reason", viewer: maintainer, decision: publication.DecisionDismissed, reason: "  ", wantCode: "finding.reason_required"},
		{name: "open again with a reason", viewer: maintainer, decision: publication.DecisionOpen, reason: "why", wantCode: "finding.reason_invalid"},
		{name: "a reason too long", viewer: maintainer, decision: publication.DecisionFixed, reason: strings.Repeat("é", publication.MaxReasonLength+1),
			wantCode: "finding.reason_invalid"},
		{name: "an unknown decision", viewer: maintainer, decision: "ignored", reason: "why", wantCode: "finding.decision_invalid"},
		{name: "a reader may not", viewer: func(f *fixture) publication.Viewer { return f.gwen }, decision: publication.DecisionFixed, reason: "rotated",
			wantErr: auth.ErrForbidden},
		{name: "through another repository", viewer: func(f *fixture) publication.Viewer { return f.olivia },
			repo: func(f *fixture) uuid.UUID { return f.docs }, decision: publication.DecisionFixed, reason: "rotated", wantErr: publication.ErrNotFound},
	}
}

func TestDecideLogFinding(t *testing.T) {
	t.Parallel()
	for _, tc := range decideLogCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			target := addLogFindings(f)[0]
			repo, version := f.website, tc.version
			if tc.repo != nil {
				repo = tc.repo(f)
			}
			if version == 0 {
				version = publication.AnyVersion
			}
			v := tc.viewer(f)
			got, err := f.service.DecideLogFinding(context.Background(), v, f.acme, repo, target.ID, version, tc.decision, tc.reason)
			if !failedAs(t, "DecideLogFinding", err, tc.wantErr, tc.wantCode) {
				if kept, _ := f.store.LogFinding(context.Background(), target.ID); kept.Decision != publication.DecisionOpen {
					t.Errorf("a refused decision left %q", kept.Decision)
				}
				return
			}
			if got.Decision != tc.decision || got.Reason != strings.TrimSpace(tc.reason) || got.DecidedBy != v.ID || got.Version != target.Version+1 {
				t.Errorf("DecideLogFinding = %+v, want %s by %s for %q", got, tc.decision, v.DisplayName, strings.TrimSpace(tc.reason))
			}
		})
	}
}

func TestDecideLogFindingOpenAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	target := addLogFindings(f)[0]
	ctx := context.Background()
	if _, err := f.service.DecideLogFinding(ctx, f.max, f.acme, f.website, target.ID, publication.AnyVersion, publication.DecisionDismissed, "fixture"); err != nil {
		t.Fatalf("DecideLogFinding = %v", err)
	}
	got, err := f.service.DecideLogFinding(ctx, f.max, f.acme, f.website, target.ID, publication.AnyVersion, publication.DecisionOpen, "")
	if err != nil {
		t.Fatalf("DecideLogFinding open again = %v", err)
	}
	if got.Decision != publication.DecisionOpen || got.Reason != "" || got.DecidedBy != uuid.Nil || !got.DecidedAt.IsZero() {
		t.Errorf("open again = %+v, want no decision, reason or decider", got)
	}
	if want := []string{"log_finding.decided", "log_finding.decided"}; !slices.Equal(f.store.Events, want) {
		t.Errorf("events = %v, want %v", f.store.Events, want)
	}
}

// repositories answers each repository of byID, and ErrNotFound for any other.
type repositories map[uuid.UUID]repos.Repository

func (r repositories) ByID(_ context.Context, id uuid.UUID) (repos.Repository, error) {
	repo, ok := r[id]
	if !ok {
		return repos.Repository{}, repos.ErrNotFound
	}
	return repo, nil
}

// countedValues counts the times its organization's stored secrets are opened.
type countedValues struct {
	values
	opened *int
}

func (v countedValues) Values(ctx context.Context, orgID uuid.UUID, maxCount int, maxSize int64) ([]secrets.Received, error) {
	*v.opened++
	return v.values.Values(ctx, orgID, maxCount, maxSize)
}

type logScanCase struct {
	name       string
	visibility repos.Visibility
	logs       map[string][]byte
	values     values
	keepErr    error
	want       []string
	wantOpened int
	wantErr    bool
}

func logScanCases(deployKey secrets.Received) []logScanCase {
	printed := map[string][]byte{
		"build":  []byte("2026-12-06T22:00:00Z cloning\n2026-12-06T22:00:01Z token " + printedToken + "\n"),
		"deploy": []byte("2026-12-06T22:00:02Z using " + string(deployKey.Value) + "\n2026-12-06T22:00:03Z and " + printedToken + "\n"),
	}
	stored := values{stored: []secrets.Received{deployKey}}
	return []logScanCase{
		{name: "a public repository's logs", visibility: repos.VisibilityPublic, logs: printed, values: stored, wantOpened: 1,
			want: []string{"build:github-token:2", "deploy:github-token:2", "deploy:DEPLOY_KEY:1"}},
		{name: "clean logs keep nothing", visibility: repos.VisibilityPublic, logs: map[string][]byte{"build": []byte("ok\n")}, values: stored,
			wantOpened: 1},
		{name: "no logs open no secrets", visibility: repos.VisibilityPublic, values: stored},
		{name: "a private repository's logs are not read", visibility: repos.VisibilityPrivate, logs: printed, values: stored},
		{name: "an internal repository's neither", visibility: repos.VisibilityInternal, logs: printed, values: stored},
		{name: "secrets that can't be opened", visibility: repos.VisibilityPublic, logs: printed, values: values{err: secrets.ErrNoSecretsKey},
			wantOpened: 1, wantErr: true},
		{name: "findings that can't be kept", visibility: repos.VisibilityPublic, logs: printed, values: stored, keepErr: errors.New("down"),
			wantOpened: 1, wantErr: true},
	}
}

func TestLogScannerScan(t *testing.T) {
	t.Parallel()
	deployKey := secrets.Received{Label: secrets.Label{ID: uuid.New(), Name: "DEPLOY_KEY"}, Value: []byte("correct-horse-battery")}
	for _, tc := range logScanCases(deployKey) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			orgID, repoID, runID := uuid.New(), uuid.New(), uuid.New()
			store := publicationtest.NewStore(orgstest.NewStore())
			store.Fail = tc.keepErr
			opened := 0
			scanner := publication.NewLogScanner(repositories{repoID: {ID: repoID, OrgID: orgID, Visibility: tc.visibility}},
				countedValues{values: tc.values, opened: &opened}, store)
			err := scanner.Scan(context.Background(), orgID, repoID, runID, tc.logs)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Scan = %v, want an error: %t", err, tc.wantErr)
			}
			if opened != tc.wantOpened {
				t.Errorf("Scan opened the stored secrets %d times, want %d", opened, tc.wantOpened)
			}
			if got := keptLogFindings(store, orgID, repoID, runID); !slices.Equal(got, tc.want) {
				t.Errorf("Scan kept %v, want %v", got, tc.want)
			}
		})
	}
}

// keptLogFindings names what store keeps of the run as container:rule-or-secret:line, in the order kept.
func keptLogFindings(store *publicationtest.Store, orgID, repoID, runID uuid.UUID) []string {
	var out []string
	for _, f := range store.LogFound {
		if f.OrgID != orgID || f.RepoID != repoID || f.RunID != runID {
			continue
		}
		out = append(out, fmt.Sprintf("%s:%s%s:%d", f.Container, f.Rule, f.SecretName, f.Line))
	}
	return out
}

func TestLogScannerScansOnce(t *testing.T) {
	t.Parallel()
	orgID, repoID, runID := uuid.New(), uuid.New(), uuid.New()
	store := publicationtest.NewStore(orgstest.NewStore())
	scanner := publication.NewLogScanner(repositories{repoID: {ID: repoID, OrgID: orgID, Visibility: repos.VisibilityPublic}}, values{}, store)
	logs := map[string][]byte{"build": []byte(printedToken + "\n")}
	for range 2 {
		if err := scanner.Scan(context.Background(), orgID, repoID, runID, logs); err != nil {
			t.Fatalf("Scan = %v", err)
		}
	}
	if got := keptLogFindings(store, orgID, repoID, runID); len(got) != 1 {
		t.Errorf("a log kept twice keeps %v, want one finding", got)
	}
}

func TestLogScannerKeepsEveryFinding(t *testing.T) {
	t.Parallel()
	orgID, repoID, runID := uuid.New(), uuid.New(), uuid.New()
	store := publicationtest.NewStore(orgstest.NewStore())
	scanner := publication.NewLogScanner(repositories{repoID: {ID: repoID, OrgID: orgID, Visibility: repos.VisibilityPublic}}, values{}, store)
	logs := map[string][]byte{}
	for i := range publication.MaxFindings + 5 {
		logs[fmt.Sprintf("step-%04d", i)] = []byte(printedToken + "\n")
	}
	if err := scanner.Scan(context.Background(), orgID, repoID, runID, logs); err != nil {
		t.Fatalf("Scan = %v", err)
	}
	if got, want := len(store.LogFound), publication.MaxFindings+5; got != want {
		t.Errorf("Scan kept %d findings, want every one, %d", got, want)
	}
}
