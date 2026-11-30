package code_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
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
