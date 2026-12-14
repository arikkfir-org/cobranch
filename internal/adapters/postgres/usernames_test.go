package postgres

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
)

// usernameOf is the username principal id holds, empty for none.
func usernameOf(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) string {
	t.Helper()
	var username *string
	if err := pool.QueryRow(context.Background(), "SELECT username FROM principals WHERE id = $1", id).Scan(&username); err != nil {
		t.Fatal(err)
	}
	return derefString(username)
}

// wrongUsername says whether username, which a read answered for principal id, is empty or isn't the one id holds.
func wrongUsername(t *testing.T, pool *pgxpool.Pool, id uuid.UUID, username string) bool {
	t.Helper()
	return username == "" || username != usernameOf(t, pool, id)
}

// TestAuthStoreSignUpUsername signs people up in turn, each taking the first numbering of their username that nobody
// holds and that isn't reserved.
func TestAuthStoreSignUpUsername(t *testing.T) {
	t.Parallel()
	s, pool := authStore(t)
	tests := []struct {
		name     string
		username string
		want     string
	}{
		{name: "a free one", username: "alice", want: "alice"},
		{name: "a taken one is numbered", username: "alice", want: "alice-2"},
		{name: "and numbered on", username: "alice", want: "alice-3"},
		{name: "a reserved one is numbered", username: "admin", want: "admin-2"},
		{name: "none starts at user", want: "user"},
	}
	for i, tt := range tests { // in order: each meets the usernames the ones before it took
		t.Run(tt.name, func(t *testing.T) {
			up := signUp("https://idp.example.com", strconv.Itoa(i), "u"+strconv.Itoa(i)+"@example.com", true)
			up.Principal.Username = tt.username
			if err := s.SignUp(context.Background(), up); err != nil {
				t.Fatal(err)
			}
			if got := usernameOf(t, pool, up.Principal.ID); got != tt.want {
				t.Errorf("username = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAuthStoreSetUsername(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		version  int64
		username string
		wantErr  error
	}{
		{name: "a free one, from the version read", version: 1, username: "alice-a"},
		{name: "a free one, from any version", version: auth.AnyVersion, username: "alice-a"},
		{name: "another's", version: 1, username: "bob", wantErr: auth.ErrUsernameTaken},
		{name: "from a version gone by", version: 7, username: "alice-a", wantErr: auth.ErrChanged},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, pool := authStore(t)
			ctx := context.Background()
			up := alice(t, s)
			bob := signUp("https://idp.example.com", "2", "bob@example.com", true)
			bob.Principal.Username = "bob"
			must(t, s.SignUp(ctx, bob))
			got, err := s.SetUsername(ctx, up.Principal.ID, tt.version, tt.username)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("SetUsername() error = %v, want %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if got.Username != tt.username || got.Version != 2 || len(got.Emails) != 1 || usernameOf(t, pool, up.Principal.ID) != tt.username {
				t.Errorf("SetUsername() = %+v, want %s at version 2 with her email", got, tt.username)
			}
			if !slices.Contains(eventKinds(t, pool), "user.username_changed") {
				t.Error("no user.username_changed event")
			}
			if taken, err := s.UsernameTaken(ctx, "user"); err != nil || taken {
				t.Errorf("UsernameTaken(her old one) = %t, %v; want free at once", taken, err)
			}
		})
	}
}

func TestAuthStoreUsernameTaken(t *testing.T) {
	t.Parallel()
	f := newAgentFixture(t)
	s := NewAuthStore(f.pool)
	person := usernameOf(t, f.pool, f.olivia)
	tests := []struct {
		name     string
		username string
		want     bool
	}{
		{name: "a person's", username: person, want: true},
		{name: "an organization's agent's", username: "scout", want: true},
		{name: "nobody's", username: "ranger"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := s.UsernameTaken(context.Background(), tt.username); err != nil || got != tt.want {
				t.Errorf("UsernameTaken(%q) = %t, %v; want %t", tt.username, got, err, tt.want)
			}
		})
	}
}

// TestAgentStoreCreateUsername creates Acme's agents, each with the username it names or, without one, its name shaped
// to fit, or that after Acme's slug when taken.
func TestAgentStoreCreateUsername(t *testing.T) {
	t.Parallel()
	f := newAgentFixture(t)
	person := usernameOf(t, f.pool, f.olivia)
	f.otherOrganizationsAgent(t, "Lookout")
	tests := []struct {
		name      string
		agentName string
		username  string
		want      string
		wantErr   error
	}{
		{name: "its name", agentName: "Site Checker", want: "site-checker"},
		{name: "the one it names", agentName: "Archivist", username: "keeper", want: "keeper"},
		{name: "after the slug when its name is taken", agentName: "Keeper", want: "acme-keeper"},
		{name: "after the slug when a person holds its name", agentName: person, want: "acme-" + person},
		{name: "numbered when that is taken too", agentName: "keeper!", want: "acme-keeper-2"},
		{name: "one another holds", agentName: "Ranger", username: "scout", wantErr: auth.ErrUsernameTaken},
		{name: "after the slug when another organization's agent holds its name", agentName: "Lookout", want: "acme-lookout"},
		{name: "one another organization's agent holds", agentName: "Watcher", username: "lookout", wantErr: auth.ErrUsernameTaken},
	}
	for _, tt := range tests { // in order: each meets the usernames the ones before it took
		t.Run(tt.name, func(t *testing.T) {
			a := agents.Agent{ID: v7(), OrgID: f.acme.ID, Name: tt.agentName, Username: tt.username, CreatedBy: &agents.Principal{ID: f.olivia}}
			err := f.a.CreateAgent(context.Background(), f.olivia, a)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("CreateAgent() = %v, want %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			got, err := f.a.Agent(context.Background(), f.acme.ID, a.ID)
			if err != nil || got.Username != tt.want || usernameOf(t, f.pool, a.ID) != tt.want {
				t.Errorf("Agent() = %q, %v; want username %q", got.Username, err, tt.want)
			}
		})
	}
}

func TestAgentStoreUpdateUsername(t *testing.T) {
	t.Parallel()
	f := newAgentFixture(t)
	ctx := context.Background()
	archivist := f.created(t, "Archivist")
	ranger, taken := "ranger", "archivist"
	if _, err := f.a.UpdateAgent(ctx, f.olivia, f.acme.ID, f.scout.ID, agents.AnyVersion, agents.Change{Username: &taken}); !errors.Is(err, auth.ErrUsernameTaken) {
		t.Errorf("UpdateAgent(to Archivist's username) = %v, want %v", err, auth.ErrUsernameTaken)
	}
	changed, err := f.a.UpdateAgent(ctx, f.olivia, f.acme.ID, f.scout.ID, agents.AnyVersion, agents.Change{Username: &ranger})
	if err != nil || changed.Username != "ranger" || changed.Name != "Scout" {
		t.Fatalf("UpdateAgent(username ranger) = %+v, %v; want Scout as ranger", changed, err)
	}
	scout := "scout"
	if _, err := f.a.UpdateAgent(ctx, f.olivia, f.acme.ID, archivist.ID, agents.AnyVersion, agents.Change{Username: &scout}); err != nil {
		t.Errorf("UpdateAgent(to Scout's old username) = %v, want it free at once", err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = 'agent.updated' AND subject_id = $1 AND (details->>'username')::boolean", f.scout.ID); n != 1 {
		t.Errorf("agent.updated events of a username changed = %d, want 1", n)
	}
}

// TestGitStoreRepositoryAgentUsernames pushes main's file in turn: an agent's name in it is its username, which a
// push may not give an agent while another principal holds it, which retiring the agent frees, and which an agent the
// migration gave a username shaped from its old name keeps once the file renames it to that username.
func TestGitStoreRepositoryAgentUsernames(t *testing.T) {
	t.Parallel()
	f := newAgentFixture(t)
	ctx := context.Background()
	f.addModels(t)
	writerLine := strings.Count(checkerFile, "\n") + 1
	steps := []struct {
		name    string
		push    git.Push
		before  func(t *testing.T)
		refused string
		want    map[string]string
	}{
		{name: "main declares two agents", push: f.mainTo(t, f.shaD, shaB, agentsFile), want: map[string]string{"checker": "checker", "writer": "writer"}},
		{name: "an agent under an organization agent's username", push: f.mainTo(t, shaB, f.shaD, agentsFile+"  scout:\n"),
			refused: fmt.Sprintf("/cobranch.yaml: line %d: agent scout: the username scout is another's, a person's or an agent's; name the agent otherwise",
				strings.Count(agentsFile, "\n")+1)},
		{name: "an agent under another organization's agent's username", push: f.mainTo(t, shaB, f.shaD, agentsFile+"  lookout:\n"),
			before: func(t *testing.T) { f.otherOrganizationsAgent(t, "Lookout") },
			refused: fmt.Sprintf("/cobranch.yaml: line %d: agent lookout: the username lookout is another's, a person's or an agent's; name the agent otherwise",
				strings.Count(agentsFile, "\n")+1)},
		{name: "main drops writer, freeing its username", push: f.mainTo(t, shaB, f.shaD, checkerFile), want: map[string]string{"checker": "checker", "writer": ""}},
		{name: "writer back once another took its username", push: f.mainTo(t, f.shaD, shaB, agentsFile),
			before: func(t *testing.T) {
				a := agents.Agent{ID: v7(), OrgID: f.acme.ID, Name: "Writer", Username: "writer", CreatedBy: &agents.Principal{ID: f.olivia}}
				must(t, f.a.CreateAgent(ctx, f.olivia, a))
			},
			refused: fmt.Sprintf("/cobranch.yaml: line %d: agent writer: the username writer is another's, a person's or an agent's; name the agent otherwise", writerLine)},
		{name: "a file renaming an agent to the username the migration gave it", push: f.mainTo(t, f.shaD, shaB, strings.Replace(checkerFile, "checker:", "site-checker:", 1)),
			before: func(t *testing.T) {
				exec(ctx, t, f.pool, "UPDATE agents SET name = 'Site_Checker' WHERE name = 'checker' AND repo_id = $1", f.website.ID)
				exec(ctx, t, f.pool, "UPDATE principals p SET username = 'site-checker' FROM agents a WHERE a.principal_id = p.id AND a.name = 'Site_Checker'")
			},
			want: map[string]string{"site-checker": "site-checker", "writer": ""}},
	}
	checker := uuid.Nil
	for _, s := range steps {
		if s.before != nil {
			s.before(t)
		}
		err := f.g.Record(ctx, s.push)
		var refused *git.RefusedError
		switch {
		case s.refused != "":
			if !errors.As(err, &refused) || refused.Message != s.refused {
				t.Fatalf("%s: Record() = %v, want refused: %s", s.name, err, s.refused)
			}
			continue
		case err != nil:
			t.Fatalf("%s: Record() = %v", s.name, err)
		}
		got := f.repoAgentUsernames(t)
		if !maps.Equal(got, s.want) {
			t.Errorf("%s: agents' usernames = %v, want %v", s.name, got, s.want)
		}
		if id := f.repoAgentID(t, "checker", "site-checker"); checker == uuid.Nil {
			checker = id
		} else if id != checker {
			t.Errorf("%s: checker is %s, want the same principal, %s", s.name, id, checker)
		}
	}
}

// otherOrganizationsAgent records an agent called name in organization globex, which Olivia creates for it: one the
// transactions pinned to Acme don't read, whose username Acme's agents may not take all the same.
func (f *agentFixture) otherOrganizationsAgent(t *testing.T, name string) {
	t.Helper()
	ctx := context.Background()
	globex := newOrganization("globex")
	must(t, NewOrgStore(f.pool).Create(ctx, f.olivia, globex, 0))
	must(t, f.a.CreateAgent(ctx, f.olivia, agents.Agent{ID: v7(), OrgID: globex.ID, Name: name, CreatedBy: &agents.Principal{ID: f.olivia}}))
}

// repoAgentUsernames maps website's agents' names to their usernames, empty for none.
func (f *agentFixture) repoAgentUsernames(t *testing.T) map[string]string {
	t.Helper()
	list, err := f.a.Agents(context.Background(), f.acme.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, a := range list {
		if a.Declared() {
			out[a.Name] = a.Username
		}
	}
	return out
}

// repoAgentID is the ID of website's agent of any of names.
func (f *agentFixture) repoAgentID(t *testing.T, names ...string) uuid.UUID {
	t.Helper()
	list, err := f.a.Agents(context.Background(), f.acme.ID)
	if err != nil {
		t.Fatal(err)
	}
	at := slices.IndexFunc(list, func(a agents.Agent) bool { return a.Declared() && slices.Contains(names, a.Name) })
	if at < 0 {
		t.Fatalf("no agent of %v", names)
	}
	return list[at].ID
}
