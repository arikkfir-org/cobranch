package code_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/repos"
)

// publicFixture is the fixture with its repository public, so Nia, who holds nothing in it, reads it as a visitor,
// and with commit 7 on 5, which a push recorded and a deleted branch held: the Git server reaches main's commits, 1
// to 6, and not 7, which no live ref reaches.
func publicFixture() *fixture {
	f := newFixture()
	f.orgs.AllowPublicAccess(true)
	f.orgs.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.orgs.Repos[f.repo])
	f.orgs.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.repo)
	f.store.Add(f.repo, f.push, code.Commit{SHA: sha(7), Parents: []string{sha(5)}, Message: "Commit 7\n"})
	for n := 1; n <= 6; n++ {
		f.objects.History(sha(n), nil)
	}
	return f
}

var anonymous = code.Viewer{Principal: auth.Anonymous}

// commitReads are the reads of one of the repository's commits by its name, and of a review of it by the review's ID.
var commitReads = map[string]func(ctx context.Context, f *fixture, v code.Viewer, sha string) error{
	"Commit": func(ctx context.Context, f *fixture, v code.Viewer, sha string) error {
		if _, _, err := f.service.Commit(ctx, v, f.repo, sha); err != nil {
			return fmt.Errorf("reading the commit: %w", err)
		}
		return nil
	},
	"Annotations": func(ctx context.Context, f *fixture, v code.Viewer, sha string) error {
		if _, err := f.service.Annotations(ctx, v, f.repo, sha); err != nil {
			return fmt.Errorf("reading the annotations: %w", err)
		}
		return nil
	},
	"Reviews": func(ctx context.Context, f *fixture, v code.Viewer, sha string) error {
		if _, err := f.service.Reviews(ctx, v, f.repo, sha, code.ReviewQuery{}); err != nil {
			return fmt.Errorf("reading the reviews: %w", err)
		}
		return nil
	},
	"Review": func(ctx context.Context, f *fixture, v code.Viewer, sha string) error {
		r, err := f.store.SubmitReview(ctx, f.max.ID, f.repo, sha, code.ReviewInput{State: code.ReviewApproved})
		if err != nil {
			return fmt.Errorf("submitting a review: %w", err)
		}
		if _, err := f.service.Review(ctx, v, f.repo, r.ID); err != nil {
			return fmt.Errorf("reading the review by its ID: %w", err)
		}
		return nil
	},
}

func TestVisitorsReadReachedCommits(t *testing.T) {
	tests := []struct {
		name    string
		viewer  func(*fixture) code.Viewer
		sha     string
		down    bool // the Git server fails every read
		wantErr error
	}{
		{name: "a reader reads a commit no live ref reaches, without asking the Git server", viewer: func(f *fixture) code.Viewer { return f.max },
			sha: sha(7), down: true},
		{name: "a visitor reads a commit a live ref reaches", viewer: func(f *fixture) code.Viewer { return f.nia }, sha: sha(3)},
		{name: "a visitor finds none that no live ref reaches", viewer: func(f *fixture) code.Viewer { return f.nia }, sha: sha(7), wantErr: repos.ErrNotFound},
		{name: "Anonymous reads a commit a live ref reaches", viewer: func(*fixture) code.Viewer { return anonymous }, sha: sha(6)},
		{name: "Anonymous finds none that no live ref reaches", viewer: func(*fixture) code.Viewer { return anonymous }, sha: sha(7), wantErr: repos.ErrNotFound},
		{name: "a visitor while the Git server is down", viewer: func(f *fixture) code.Viewer { return f.nia }, sha: sha(3), down: true, wantErr: errors.New("down")},
	}
	for _, tt := range tests {
		for read, call := range commitReads {
			t.Run(read+"/"+tt.name, func(t *testing.T) {
				f := publicFixture()
				if tt.down {
					f.objects.Fail = errors.New("down")
				}
				if err := call(t.Context(), f, tt.viewer(f), tt.sha); !sameError(err, tt.wantErr) {
					t.Errorf("got error %v, want %v", err, tt.wantErr)
				}
			})
		}
	}
}

func TestVisitorsWalkFromReachedCommits(t *testing.T) {
	tests := []struct {
		name    string
		reader  bool
		q       code.HistoryQuery
		down    bool // the Git server fails every read
		want    []string
		wantErr error
	}{
		{name: "from a live branch's head, without asking the Git server", q: code.HistoryQuery{Branch: "main", Limit: 2}, down: true,
			want: []string{"5", "4"}},
		{name: "from a commit a live ref reaches", q: code.HistoryQuery{Ref: sha(3)}, want: []string{"3", "2", "1"}},
		{name: "from a cursor a live ref reaches", q: code.HistoryQuery{Branch: "main", Cursor: sha(2)}, want: []string{"2", "1"}},
		{name: "from a commit no live ref reaches", q: code.HistoryQuery{Ref: sha(7)}, wantErr: code.ErrRefNotFound},
		{name: "from a cursor no live ref reaches", q: code.HistoryQuery{Branch: "main", Cursor: sha(7)}, wantErr: code.ErrRefNotFound},
		{name: "a reader's, from a commit no live ref reaches", reader: true, q: code.HistoryQuery{Ref: sha(7)}, down: true,
			want: []string{"7", "5", "4", "3", "2", "1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := publicFixture()
			v := f.nia
			if tt.reader {
				v = f.max
			}
			if tt.down {
				f.objects.Fail = errors.New("down")
			}
			got, err := f.service.History(t.Context(), v, f.repo, tt.q)
			if !sameError(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			if !slices.Equal(shas(got.Commits), tt.want) {
				t.Errorf("got %v, want %v", shas(got.Commits), tt.want)
			}
		})
	}
}

// deliveryFixture is publicFixture with an environment of main, on a cluster of its own, that delivered commit 3, a
// live ref's, then commit 7, which no live ref reaches, and with runs at both: a visitor reads neither the cluster nor
// commit 7's subject, nor finds runs at commit 7.
func deliveryFixture() (*fixture, code.Environment) {
	f := publicFixture()
	cluster := uuid.New()
	f.store.Targets[f.repo] = []code.Target{{Name: "production", Branches: []string{"main"}, ClusterSecretID: &cluster, Namespace: "shop"}}
	f.store.Clusters = []code.ClusterSecret{{ID: cluster, OrgID: f.orgs.Repos[f.repo], RepoID: &f.repo, Name: "kubeconfig"}}
	e := f.store.AddEnvironment(f.repo, code.Environment{Target: code.Principal{ID: uuid.New(), DisplayName: "production"}, Branch: "main",
		ClusterSecretID: &cluster, Namespace: "shop"})
	for _, n := range []int{3, 7} {
		f.store.AddDelivery(f.repo, code.Delivery{EnvironmentID: e.ID, Kind: code.DeliverCommit, SHA: sha(n), Subject: fmt.Sprintf("Commit %d", n),
			State: code.DeliverySucceeded, QueuedAt: now})
		f.store.AddRun(f.repo, code.Run{SHA: sha(n), Ref: "refs/heads/main", QueuedAt: now})
	}
	return f, e
}

func TestVisitorsReadDelivery(t *testing.T) {
	tests := []struct {
		name string
		// viewer is who reads, by name: max, who reads the repository, nia, who holds nothing in it, or anyone.
		viewer string
		down   bool // the Git server fails every read
		// wantCluster is whether the viewer reads the environment's and the target's cluster, and wantSubjects the
		// subjects the viewer reads of commits 3 and 7, newest first.
		wantCluster  bool
		wantSubjects []string
		wantErr      error
	}{
		{name: "a reader reads both, without asking the Git server", viewer: "max", down: true, wantCluster: true,
			wantSubjects: []string{"Commit 7", "Commit 3"}},
		{name: "a visitor reads no cluster, nor the subject no live ref reaches", viewer: "nia", wantSubjects: []string{"", "Commit 3"}},
		{name: "nor does anyone", viewer: "anyone", wantSubjects: []string{"", "Commit 3"}},
		{name: "a visitor while the Git server is down", viewer: "nia", down: true, wantErr: errors.New("down")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, e := deliveryFixture()
			v := map[string]code.Viewer{"max": f.max, "nia": f.nia, "anyone": anonymous}[tt.viewer]
			if tt.down {
				f.objects.Fail = errors.New("down")
			}
			clusters, subjects, err := readDelivery(t.Context(), f, v, e.ID)
			if !sameError(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if !slices.Equal(clusters, []bool{tt.wantCluster, tt.wantCluster, tt.wantCluster}) {
				t.Errorf("clusters read (listed, by ID, the target's) = %v, want %t", clusters, tt.wantCluster)
			}
			newest := tt.wantSubjects[0]
			if want := append(slices.Clone(tt.wantSubjects), newest, newest, newest); !slices.Equal(subjects, want) {
				t.Errorf("subjects (listed, then the newest listed, by ID and by number) = %q, want %q", subjects, want)
			}
		})
	}
}

// TestVisitorsReadNoStartProblem holds a delivery's failed start, which says a step of the installation's failed, to
// those who read its repository as members: a visitor reads none, as they read no reason, listed, as the environment's
// newest or by number.
func TestVisitorsReadNoStartProblem(t *testing.T) {
	for _, tt := range []struct {
		viewer string
		want   bool
	}{{"max", true}, {"nia", false}, {"anyone", false}} {
		t.Run(tt.viewer, func(t *testing.T) {
			f, e := deliveryFixture()
			v := map[string]code.Viewer{"max": f.max, "nia": f.nia, "anyone": anonymous}[tt.viewer]
			newest := &f.store.DeliveryList[f.repo][1]
			newest.State, newest.Reason = code.DeliveryQueued, jobs.CouldNotPrepareNamespace
			newest.StartProblem = &jobs.StartProblem{Reason: jobs.CouldNotPrepareNamespace, Since: now, AttemptCount: 7, RetryAt: now, Stalled: true}
			page, err := f.service.Deliveries(t.Context(), v, f.repo, e.ID, nil, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			one, err := f.service.Environment(t.Context(), v, f.repo, e.ID)
			if err != nil {
				t.Fatal(err)
			}
			byNumber, err := f.service.Delivery(t.Context(), v, f.repo, newest.Number)
			if err != nil {
				t.Fatal(err)
			}
			for at, d := range map[string]*code.Delivery{"listed": &page.Deliveries[0], "the environment's newest": one.Latest, "by number": &byNumber} {
				if (d.StartProblem != nil) != tt.want || (d.Reason != "") != tt.want {
					t.Errorf("%s: reason %q with %+v, want them read: %t", at, d.Reason, d.StartProblem, tt.want)
				}
			}
		})
	}
}

// readDelivery reads the environment of ID id and its deliveries as v, and answers whether v reads its cluster, listed
// and by ID, and its target's, and the subjects v reads: its deliveries', newest first, then its newest's, listed, by
// its ID and by the newest's number.
func readDelivery(ctx context.Context, f *fixture, v code.Viewer, id uuid.UUID) ([]bool, []string, error) {
	envs, err := f.service.Environments(ctx, v, f.repo, "")
	if err != nil {
		return nil, nil, fmt.Errorf("listing the environments: %w", err)
	}
	one, err := f.service.Environment(ctx, v, f.repo, id)
	if err != nil {
		return nil, nil, fmt.Errorf("reading the environment: %w", err)
	}
	targets, err := f.service.DeliveryTargets(ctx, v, f.repo)
	if err != nil {
		return nil, nil, fmt.Errorf("listing the targets: %w", err)
	}
	page, err := f.service.Deliveries(ctx, v, f.repo, id, nil, 0, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("listing the deliveries: %w", err)
	}
	newest, err := f.service.Delivery(ctx, v, f.repo, page.Deliveries[0].Number)
	if err != nil {
		return nil, nil, fmt.Errorf("reading the newest delivery: %w", err)
	}
	var subjects []string
	for _, d := range page.Deliveries {
		subjects = append(subjects, d.Subject)
	}
	clusters := []bool{envs[0].ClusterSecretID != nil, one.ClusterSecretID != nil, targets[0].ClusterSecretID != nil}
	return clusters, append(subjects, envs[0].Latest.Subject, one.Latest.Subject, newest.Subject), nil
}

func TestVisitorsFindRunsAtReachedCommits(t *testing.T) {
	tests := []struct {
		name      string
		viewer    string
		sha       string
		before    int64
		down      bool // the Git server fails every read
		wantRuns  []int64
		wantTotal *int
		wantErr   error
	}{
		{name: "a reader finds those at a commit no live ref reaches, without asking the Git server", viewer: "max", sha: sha(7), down: true,
			wantRuns: []int64{2}, wantTotal: new(1)},
		{name: "a visitor finds those at a commit a live ref reaches", viewer: "nia", sha: sha(3), wantRuns: []int64{1}, wantTotal: new(1)},
		{name: "and none at one no live ref reaches", viewer: "nia", sha: sha(7), wantTotal: new(0)},
		{name: "nor does anyone", viewer: "anyone", sha: sha(7), wantTotal: new(0)},
		{name: "nor on a later page, which counts none", viewer: "anyone", sha: sha(7), before: 2},
		{name: "a visitor finds every run at any commit", viewer: "anyone", wantRuns: []int64{2, 1}, wantTotal: new(2)},
		{name: "a visitor while the Git server is down", viewer: "nia", sha: sha(3), down: true, wantErr: errors.New("down")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, _ := deliveryFixture()
			if tt.down {
				f.objects.Fail = errors.New("down")
			}
			v := map[string]code.Viewer{"max": f.max, "nia": f.nia, "anyone": anonymous}[tt.viewer]
			page, err := f.service.Runs(t.Context(), v, f.repo, code.RunsQuery{SHA: tt.sha, Before: tt.before})
			if !sameError(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			var numbers []int64
			for _, r := range page.Runs {
				numbers = append(numbers, r.Number)
			}
			if !slices.Equal(numbers, tt.wantRuns) || (page.Total == nil) != (tt.wantTotal == nil) || (page.Total != nil && *page.Total != *tt.wantTotal) {
				t.Errorf("runs = %v, total %v; want %v, total %v", numbers, page.Total, tt.wantRuns, tt.wantTotal)
			}
		})
	}
}
