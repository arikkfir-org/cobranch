package postgres

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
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

func TestMentionStoreMentionable(t *testing.T) {
	t.Parallel()
	f := newMentionsFixture(t)
	s := NewMentionStore(f.pool)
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
