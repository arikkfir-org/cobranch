package code_test

import (
	"cmp"
	"errors"
	"strings"
	"testing"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/repos"
)

func TestRequestReview(t *testing.T) {
	dev := func(f *annotators) code.Viewer { return f.dev }
	tests := []struct {
		name     string
		before   func(*annotators)
		viewer   func(*annotators) code.Viewer
		branch   string
		agent    string
		wantErr  error
		wantTask int64
	}{
		{name: "a Developer asks an agent for another review", viewer: dev, wantTask: 1},
		{name: "a Maintainer asks after an earlier request", viewer: func(f *annotators) code.Viewer { return f.mia },
			before: func(f *annotators) { f.store.Tasks = 4 }, wantTask: 5},
		{name: "the agent's name, in another case and spaced", viewer: dev, agent: "  CRITIC ", wantTask: 1},
		{name: "Automation can't push, so may not", viewer: func(f *annotators) code.Viewer { return f.ci }, wantErr: auth.ErrForbidden},
		{name: "a Reader may not", viewer: func(f *annotators) code.Viewer { return f.rae }, wantErr: auth.ErrForbidden},
		{name: "a viewer who doesn't read the repository finds nothing", viewer: func(f *annotators) code.Viewer { return f.nia },
			wantErr: repos.ErrNotFound},
		{name: "no agent named asks the only one reviewing the head", viewer: dev, agent: " ", wantTask: 1},
		{name: "no agent named while several review the head", viewer: dev, agent: " ",
			before: func(f *annotators) { f.store.ReviewAgents["scout"] = true }, wantErr: code.ErrSeveralReviewAgents},
		{name: "an agent that isn't", viewer: dev, agent: "nobody", wantErr: code.ErrNoReviewAgent},
		{name: "an agent no reviewer of the branch names", viewer: dev, agent: "scout", wantErr: code.ErrReviewOff},
		{name: "main's pushes are never reviewed", viewer: dev, branch: "main", wantErr: code.ErrReviewOff},
		{name: "a branch the repository doesn't have", viewer: dev, branch: "gone", wantErr: repos.ErrNotFound},
		{name: "the store's failure", viewer: dev, before: func(f *annotators) { f.store.Fail = errors.New("down") }, wantErr: errors.New("down")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newAnnotators()
			f.store.SetBranch(f.repo, "main", sha(2))
			f.store.SetBranch(f.repo, "feature", sha(3))
			f.store.ReviewAgents = map[string]bool{"critic": true, "scout": false}
			if tt.before != nil {
				tt.before(f)
			}
			branch, agent := cmp.Or(tt.branch, "feature"), cmp.Or(tt.agent, "Critic")
			got, err := f.service.RequestReview(t.Context(), tt.viewer(f), f.repo, branch, agent)
			if !sameError(err, tt.wantErr) {
				t.Fatalf("RequestReview() error = %v, want %v", err, tt.wantErr)
			}
			if err == nil && (got.TaskNumber != tt.wantTask || got.State != code.ReviewQueued || !strings.EqualFold(got.Agent.DisplayName, "critic")) {
				t.Errorf("RequestReview() = %+v, want Critic's task %d, queued", got, tt.wantTask)
			}
		})
	}
}

func TestReviewTitle(t *testing.T) {
	long, hebrew := strings.Repeat("b", 250), strings.Repeat("ענף", 80)
	tests := []struct {
		name, branch, want string
	}{
		{name: "a branch and its head", branch: "feature/login", want: "Review feature/login at 0123456789ab"},
		{name: "a name too long for a title", branch: long, want: ("Review " + long)[:197] + "..."},
		{name: "a long name cut between its characters", branch: hebrew, want: string([]rune("Review " + hebrew)[:197]) + "..."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := code.ReviewTitle(tt.branch, "0123456789abcdef0123456789abcdef01234567"); got != tt.want {
				t.Errorf("ReviewTitle() = %q, want %q", got, tt.want)
			}
		})
	}
}
