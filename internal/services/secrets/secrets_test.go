package secrets_test

import (
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/secrets"
)

// TestUnnamed checks that a visitor's failures name no secret and no repository a grant may be made on, whatever a
// Label writes into them, and keep the rest.
func TestUnnamed(t *testing.T) {
	npm := secrets.Label{ID: uuid.New(), Name: "npm"}
	deploy := secrets.Label{ID: uuid.New(), Name: "deploy key", Repo: "api.v2"}
	quoted := secrets.Label{ID: uuid.New(), Name: `say "hi" \ bye`, Repo: "website"}
	gone := secrets.Label{ID: uuid.New()}
	tests := []struct {
		name, text, want string
	}{
		{
			name: "an organization's secret",
			text: "job ci may not read " + npm.String() + ", which it takes as TOKEN: grant it Secret reader on " + npm.GrantScope(),
			want: "job ci may not read one of the organization's secrets, which it takes as TOKEN: grant it Secret reader on the secret",
		},
		{
			name: "a repository's secret, and the repository a grant may be made on",
			text: "job ci may not read " + deploy.String() + ", which it takes as KEY: grant it Secret reader on " + deploy.GrantScope(),
			want: "job ci may not read one of a repository's secrets, which it takes as KEY: grant it Secret reader on the secret or on its repository",
		},
		{
			name: "a label that starts a summary",
			text: "The organization's secret \"npm\", which job ci takes as TOKEN, isn't there",
			want: "One of the organization's secrets, which job ci takes as TOKEN, isn't there",
		},
		{
			name: "a repository's label that starts a summary",
			text: "Repository api.v2's secret \"deploy key\", which holds target production's kubeconfig, isn't there",
			want: "One of a repository's secrets, which holds target production's kubeconfig, isn't there",
		},
		{
			name: "a name with quotes and backslashes",
			text: "its agent may not read " + quoted.String() + ", which it takes as HI",
			want: "its agent may not read one of a repository's secrets, which it takes as HI",
		},
		{
			name: "a name a summary cut short",
			text: "Its task failed: its agent may not read the organization's secret \"production-database-passw",
			want: "Its task failed: its agent may not read one of the organization's secrets",
		},
		{
			name: "two labels",
			text: npm.String() + " and " + deploy.String(),
			want: "one of the organization's secrets and one of a repository's secrets",
		},
		{
			name: "a secret named by its ID alone",
			text: gone.String() + ", which job ci takes as TOKEN, isn't there",
			want: gone.String() + ", which job ci takes as TOKEN, isn't there",
		},
		{
			name: "no secret",
			text: "the cluster refused its pod: the organization's quota is full",
			want: "the cluster refused its pod: the organization's quota is full",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := secrets.Unnamed(tt.text); got != tt.want {
				t.Errorf("Unnamed(%q) = %q, want %q", tt.text, got, tt.want)
			}
		})
	}
}
