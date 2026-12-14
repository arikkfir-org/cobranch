package rest

import (
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
	"cobranch.dev/internal/services/secrets"
)

// TestPrincipalUsernames shows each kind of principal the API answers, and checks that it carries the username the
// domain gives it, and none for a principal that holds none.
func TestPrincipalUsernames(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	tests := []struct {
		name string
		got  *string
		want string
	}{
		{name: "a commit's or a branch's principal", got: principal(&code.Principal{ID: id, Username: "ada"}).Username, want: "ada"},
		{name: "an actor", got: actor(&code.Actor{ID: id, Username: "ada", Kind: "user"}).Username, want: "ada"},
		{name: "an activity's actor", got: activity(code.Activity{Actor: code.Actor{ID: id, Username: "ada"}}).Actor.Username, want: "ada"},
		{name: "an agent", got: agentPrincipal(&agents.Principal{ID: id, Username: "scout"}).Username, want: "scout"},
		{name: "a reviewer's agent", got: principalOf(agents.Principal{ID: id, Username: "critic"}).Username, want: "critic"},
		{name: "a review task's agent", got: reviewTask(code.ReviewTask{Agent: code.Principal{ID: id, Username: "critic"}}).Agent.Username, want: "critic"},
		{name: "an artifact's principal", got: artifactPrincipal(artifacts.Principal{ID: id, Username: "ada"}).Username, want: "ada"},
		{name: "an artifact's grantee", got: artifactGrant(artifacts.Grant{Principal: artifacts.Principal{ID: id, Username: "ada"}}).Username, want: "ada"},
		{name: "an issue's assignee", got: issueOf(issues.Issue{Assignee: &issues.Principal{ID: id, Username: "ada"}}).Assignee.Username, want: "ada"},
		{name: "a repository's grantee", got: access(repos.Access{Principal: repos.Principal{ID: id, Username: "ada"}}).Username, want: "ada"},
		{name: "a secret's grantee", got: grantee(secrets.Principal{ID: id, Kind: auth.KindUser, Username: "ada"}).Username, want: "ada"},
		{name: "a join request's requester", got: joinRequest(orgs.JoinRequest{UserID: id, UserUsername: "ada"}).UserUsername, want: "ada"},
		{name: "an API key holds none", got: grantee(secrets.Principal{ID: id, Kind: auth.KindAPIKey}).Username},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := orEmpty(tt.got); got != tt.want || (tt.want == "") != (tt.got == nil) {
				t.Errorf("username = %v (%q), want %q, absent when empty", tt.got, got, tt.want)
			}
		})
	}
}
