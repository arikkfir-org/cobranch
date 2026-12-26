package postgres

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/orgs"
)

// mentionsFixture is the visitors' fixture, where Globex is public and Acme private, with people and agents to
// mention: Dana, a member of Globex; Eve, a member of Acme alone; Globex's agent Scout and its ledger's agent Lint;
// Acme's agent Bot; and Fay, who belongs nowhere.
type mentionsFixture struct {
	*visitorsFixture
	ids map[string]uuid.UUID // by username
}

func newMentionsFixture(t *testing.T) *mentionsFixture {
	t.Helper()
	f := &mentionsFixture{visitorsFixture: newVisitorsFixture(t), ids: map[string]uuid.UUID{}}
	person := func(username string, orgIDs ...uuid.UUID) {
		f.ids[username] = uuid.New()
		f.exec(t, `INSERT INTO principals (id, kind, display_name, username) VALUES ($1, 'user', $2, $3)`, f.ids[username], strings.ToUpper(username[:1])+username[1:], username)
		for _, orgID := range orgIDs {
			f.exec(t, `INSERT INTO memberships (org_id, user_id) VALUES ($1, $2)`, orgID, f.ids[username])
		}
	}
	agent := func(username string, orgID uuid.UUID, repoID *uuid.UUID) {
		f.ids[username] = uuid.New()
		name := strings.ToUpper(username[:1]) + username[1:]
		f.exec(t, `INSERT INTO principals (id, kind, display_name, username, org_id) VALUES ($1, 'agent', $2, $3, $4)`, f.ids[username], name, username, orgID)
		f.exec(t, `INSERT INTO agents (principal_id, org_id, name, repo_id) VALUES ($1, $2, $3, $4)`, f.ids[username], orgID, name, repoID)
	}
	person("dana", f.globex)
	person("eve", f.acme)
	person("fay")
	agent("scout", f.globex, nil)
	agent("lint", f.globex, &f.ledger)
	agent("bot", f.acme, nil)
	return f
}

func TestReferenceStoreMentionable(t *testing.T) {
	t.Parallel()
	f := newMentionsFixture(t)
	s := NewReferenceStore(f.pool)
	everyone := []string{"dana", "eve", "fay", "scout", "lint", "bot", "nobody"}
	tests := []struct {
		name string
		ctx  context.Context
		org  uuid.UUID
		want []string
	}{
		{name: "a member of a public organization", ctx: context.Background(), org: f.globex, want: []string{"dana", "lint", "scout"}},
		{name: "a visitor of a public organization", ctx: auth.AsVisitor(context.Background()), org: f.globex, want: []string{"dana", "lint", "scout"}},
		{name: "a member of a private organization", ctx: context.Background(), org: f.acme, want: []string{"bot", "eve"}},
		{name: "a visitor of a private organization reads nobody", ctx: auth.AsVisitor(context.Background()), org: f.acme},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			found, err := s.Mentionable(tt.ctx, tt.org, everyone)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, m := range found {
				if m.ID != f.ids[m.Username] || m.DisplayName == "" || (m.Kind == auth.KindAgent) != slices.Contains([]string{"scout", "lint", "bot"}, m.Username) {
					t.Errorf("Mentionable() answered %+v, which isn't who holds %s", m, m.Username)
				}
				got = append(got, m.Username)
			}
			slices.Sort(got)
			if !slices.Equal(got, tt.want) {
				t.Errorf("Mentionable() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestReferenceStoreCitedBranches checks that a text's numbers find the branches of its own repository, live and
// archived, never those of a repository being deleted, and that a visitor finds those of a public repository alone.
func TestReferenceStoreCitedBranches(t *testing.T) {
	t.Parallel()
	f := newVisitorsFixture(t)
	s := NewReferenceStore(f.pool)
	numbers := map[string]int32{}
	for name, repo := range map[string]uuid.UUID{"ledger": f.ledger, "vault": f.vault} {
		f.exec(t, `INSERT INTO branches (id, org_id, repo_id, name, head, created_at, updated_at, archived_at, archive_cause)
			VALUES (gen_random_uuid(), $1, $2, 'cited', repeat('a', 40), now(), now(), NULL, NULL),
				(gen_random_uuid(), $1, $2, 'cited-archived', repeat('a', 40), now(), now(), now(), 'request')`, f.globex, repo)
		for _, branch := range []string{"cited", "cited-archived"} {
			var n int32
			if err := f.pool.QueryRow(context.Background(), `SELECT number FROM branches WHERE repo_id = $1 AND name = $2`, repo, branch).Scan(&n); err != nil {
				t.Fatal(err)
			}
			numbers[name+"/"+branch] = n
		}
	}
	// A repository being deleted keeps its branches, while another may hold its slug.
	deleting := uuid.Must(uuid.NewV7())
	f.exec(t, `INSERT INTO repositories (id, org_id, slug, name, deleting_at) VALUES ($1, $2, 'vault', 'Vault', now())`, deleting, f.globex)
	f.exec(t, `INSERT INTO branches (id, org_id, repo_id, name, head, created_at, updated_at)
		SELECT gen_random_uuid(), $1, $2, 'deleting-' || n, repeat('a', 40), now(), now() FROM generate_series(1, 20) n`, f.globex, deleting)
	member, visitor := context.Background(), auth.AsVisitor(context.Background())
	tests := []struct {
		name string
		ctx  context.Context
		org  uuid.UUID
		repo string
		want []string
	}{
		{name: "a member", ctx: member, org: f.globex, repo: "vault", want: []string{"cited", "cited-archived"}},
		{name: "a visitor of a public repository", ctx: visitor, org: f.globex, repo: "ledger", want: []string{"cited", "cited-archived"}},
		{name: "a visitor of a private repository", ctx: visitor, org: f.globex, repo: "vault"},
		{name: "another organization", ctx: member, org: f.acme, repo: "vault"},
		{name: "no repository", ctx: member, org: f.globex, repo: "gone"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			byNumber := map[int32]string{numbers[tt.repo+"/cited"]: "cited", numbers[tt.repo+"/cited-archived"]: "cited-archived"}
			found, err := s.CitedBranches(tt.ctx, tt.org, tt.repo, append(slices.Collect(maps.Keys(byNumber)), 9999))
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, b := range found {
				if byNumber[b.Number] != b.Name {
					t.Errorf("CitedBranches() says #%d is %s, want %s", b.Number, b.Name, byNumber[b.Number])
				}
				got = append(got, b.Name)
			}
			slices.Sort(got)
			if !slices.Equal(got, tt.want) {
				t.Errorf("CitedBranches() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestReferenceStoreCitedIssues checks that a text's keys find the issues of its own organization, by the key it has now,
// and that a visitor finds those about a public repository alone.
func TestReferenceStoreCitedIssues(t *testing.T) {
	t.Parallel()
	f := newVisitorsFixture(t)
	s := NewReferenceStore(f.pool)
	f.exec(t, `UPDATE organizations SET issue_key = 'GLX' WHERE id = $1`, f.globex)
	for number, repoID := range map[int]*uuid.UUID{901: &f.ledger, 902: &f.vault, 903: nil} {
		f.exec(t, `INSERT INTO issues (id, org_id, number, title, status, repo_id) VALUES (gen_random_uuid(), $1, $2, 'Cited', 'todo', $3)`, f.globex, number, repoID)
	}
	cited := []code.CitedIssue{{Key: "GLX", Number: 901}, {Key: "GLX", Number: 902}, {Key: "GLX", Number: 903}, {Key: "GLX", Number: 999}, {Key: "GLOBE", Number: 901}}
	member, visitor := context.Background(), auth.AsVisitor(context.Background())
	tests := []struct {
		name string
		ctx  context.Context
		org  uuid.UUID
		want []code.CitedIssue
	}{
		{name: "a member", ctx: member, org: f.globex, want: cited[:3]},
		{name: "a visitor", ctx: visitor, org: f.globex, want: cited[:1]},
		{name: "another organization", ctx: member, org: f.acme},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := s.CitedIssues(tt.ctx, tt.org, cited)
			if err != nil {
				t.Fatal(err)
			}
			slices.SortFunc(got, func(a, b code.CitedIssue) int { return int(a.Number - b.Number) })
			if !slices.Equal(got, tt.want) {
				t.Errorf("CitedIssues() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestOrgStorePrincipalNamed(t *testing.T) {
	t.Parallel()
	f := newMentionsFixture(t)
	s := NewOrgStore(f.pool)
	tests := []struct {
		name     string
		username string
		wantKind auth.Kind
		wantErr  error
	}{
		{name: "a person", username: "dana", wantKind: auth.KindUser},
		{name: "a person of no organization", username: "fay", wantKind: auth.KindUser},
		{name: "an organization's agent", username: "scout", wantKind: auth.KindAgent},
		{name: "a repository's agent", username: "lint", wantKind: auth.KindAgent},
		{name: "nobody", username: "nobody", wantErr: orgs.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := s.PrincipalNamed(context.Background(), tt.username)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("PrincipalNamed() = %+v, %v, want %v", got, err, tt.wantErr)
			}
			if tt.wantErr == nil && (got.ID != f.ids[tt.username] || got.Kind != tt.wantKind || got.Username != tt.username || got.DisplayName == "") {
				t.Errorf("PrincipalNamed() = %+v, want %s, a %s", got, tt.username, tt.wantKind)
			}
		})
	}
}
