package code_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
	"cobranch.dev/internal/services/idtokens"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/repos"
)

// signer is code.IDTokenSigner, which records the runs it signed for and their audiences, or fails with fail.
type signer struct {
	runs      []idtokens.Run
	audiences []string
	fail      error
}

func (s *signer) Sign(_ context.Context, run idtokens.Run, audience string) (idtokens.Token, error) {
	if s.fail != nil {
		return idtokens.Token{}, s.fail
	}
	s.runs, s.audiences = append(s.runs, run), append(s.audiences, audience)
	return idtokens.Token{ID: uuid.New(), Signed: "signed for " + audience, ExpiresAt: now.Add(idtokens.TokenLifetime)}, nil
}

// asRun is a request that comes with the token of the run with ID runID, of a job in repository repoID.
func asRun(ctx context.Context, jobID, runID, repoID uuid.UUID) context.Context {
	return auth.WithViewer(ctx, auth.Authentication{User: auth.User{Principal: auth.Principal{ID: jobID, Kind: auth.KindJob}},
		Credential: auth.Credential{ID: runID, Kind: auth.CredentialRunToken, RepoID: repoID}})
}

func TestRunIDToken(t *testing.T) {
	script, down := jobs.Job{Name: "deploy", Script: "make deploy"}, errors.New("down")
	running := code.Run{State: jobs.StateRunning, Definition: script, Ref: "refs/heads/main", SHA: sha(5), Attempt: 1,
		Trigger: jobs.Event{Kind: jobs.EventPush, Ref: "refs/heads/main"}}
	tests := []struct {
		name string
		run  code.Run
		// caller is who asks: the run itself unless it is "another run", "a member" or "nobody".
		caller      string
		noSigner    bool
		fail        error
		issuedSoFar int
		wantErr     error
	}{
		{name: "a running run gets its token", run: running},
		{name: "another run's token finds none", run: running, caller: "another run", wantErr: repos.ErrNotFound},
		{name: "a member who reads the run finds none", run: running, caller: "a member", wantErr: repos.ErrNotFound},
		{name: "a request with no credential finds none", run: running, caller: "nobody", wantErr: repos.ErrNotFound},
		{name: "a run that ended finds none", run: code.Run{State: jobs.StateSucceeded, Definition: script}, wantErr: repos.ErrNotFound},
		{name: "a webhook's run finds none", run: code.Run{State: jobs.StateRunning,
			Definition: jobs.Job{Webhook: &jobs.Webhook{URL: "https://hooks.example.com"}}}, wantErr: repos.ErrNotFound},
		{name: "a service that signs none has no issuers", run: running, noSigner: true, wantErr: idtokens.ErrNoIssuers},
		{name: "what the signer refuses", run: running, fail: idtokens.ErrAudience, wantErr: idtokens.ErrAudience},
		{name: "the signer's failure", run: running, fail: down, wantErr: down},
		{name: "the last token within the limit", run: running, issuedSoFar: code.IDTokenLimit - 1},
		{name: "one past the limit", run: running, issuedSoFar: code.IDTokenLimit, wantErr: code.ErrIDTokenLimit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture()
			f.store.Now = time.Now()
			tt.run.OrgID, tt.run.Job = uuid.New(), code.Principal{ID: uuid.New(), DisplayName: "deploy"}
			r := f.store.AddRun(f.repo, tt.run)
			f.store.IDTokens = map[uuid.UUID][]codetest.IssuedIDToken{}
			for range tt.issuedSoFar {
				f.store.IDTokens[r.ID] = append(f.store.IDTokens[r.ID], codetest.IssuedIDToken{Audience: "earlier", ID: uuid.New(), At: f.store.Now})
			}
			s := &signer{fail: tt.fail}
			if !tt.noSigner {
				f.service.WithIDTokens(s)
			}
			ctx := callerContext(t, f, r, tt.caller)
			token, err := f.service.RunIDToken(ctx, f.repo, r.Number, "sts.example")
			if err != nil || tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("RunIDToken() error = %v, want %v", err, tt.wantErr)
				}
				if got := len(f.store.IDTokens[r.ID]); got != tt.issuedSoFar {
					t.Errorf("a refused request left %d tokens recorded, want %d", got, tt.issuedSoFar)
				}
				return
			}
			checkIssued(t, f, s, r, token, tt.issuedSoFar)
		})
	}
}

// callerContext is a request for run r's ID token from caller: the run itself unless it is "another run", "a member"
// or "nobody".
func callerContext(t *testing.T, f *fixture, r code.Run, caller string) context.Context {
	t.Helper()
	switch caller {
	case "another run":
		return asRun(t.Context(), r.Job.ID, uuid.New(), f.repo)
	case "a member":
		return auth.WithViewer(t.Context(), auth.Authentication{User: f.max})
	case "nobody":
		return t.Context()
	}
	return asRun(t.Context(), r.Job.ID, r.ID, f.repo)
}

// checkIssued checks that token is what s signed for run r, said as its row has it, and that the store recorded it
// after the issuedSoFar before it.
func checkIssued(t *testing.T, f *fixture, s *signer, r code.Run, token idtokens.Token, issuedSoFar int) {
	t.Helper()
	want := idtokens.Run{ID: r.ID, OrgID: r.OrgID, RepoID: f.repo, JobID: r.Job.ID, OrgSlug: "acme", RepoSlug: "website", JobName: "deploy",
		Ref: "refs/heads/main", SHA: sha(5), DefinitionRef: "refs/heads/main", Event: "push", Number: r.Number, Attempt: 1}
	if token.Signed != "signed for sts.example" || len(s.runs) != 1 || s.runs[0] != want {
		t.Errorf("RunIDToken() = %q, signed for %+v, want run %+v", token.Signed, s.runs, want)
	}
	issued := f.store.IDTokens[r.ID]
	if len(issued) != issuedSoFar+1 || issued[len(issued)-1].ID != token.ID || issued[len(issued)-1].Audience != "sts.example" {
		t.Errorf("recorded %+v, want the token for sts.example after %d", issued, issuedSoFar)
	}
}

func TestRunIDTokenLimitWindow(t *testing.T) {
	f := newFixture()
	f.store.Now = time.Now()
	r := f.store.AddRun(f.repo, code.Run{State: jobs.StateRunning, Definition: jobs.Job{Script: "make"}, OrgID: uuid.New(),
		Job: code.Principal{ID: uuid.New(), DisplayName: "deploy"}})
	f.store.IDTokens = map[uuid.UUID][]codetest.IssuedIDToken{}
	for range code.IDTokenLimit {
		f.store.IDTokens[r.ID] = append(f.store.IDTokens[r.ID], codetest.IssuedIDToken{ID: uuid.New(), At: f.store.Now.Add(-code.IDTokenLimitWindow - time.Minute)})
	}
	f.service.WithIDTokens(&signer{})
	if _, err := f.service.RunIDToken(asRun(t.Context(), r.Job.ID, r.ID, f.repo), f.repo, r.Number, "sts.example"); err != nil {
		t.Errorf("RunIDToken() after the window passed = %v, want a token", err)
	}
}

// TestRunCountsIDTokens checks that a run says how many ID tokens it was issued and for whom, to whoever reads more
// than a visitor does.
func TestRunCountsIDTokens(t *testing.T) {
	f := newFixture()
	r := f.store.AddRun(f.repo, code.Run{State: jobs.StateRunning, Definition: jobs.Job{Script: "make"}, OrgID: uuid.New(),
		Job: code.Principal{ID: uuid.New(), DisplayName: "deploy"}})
	f.service.WithIDTokens(&signer{})
	for _, audience := range []string{"sts.example", "iam.example", "sts.example"} {
		if _, err := f.service.RunIDToken(asRun(t.Context(), r.Job.ID, r.ID, f.repo), f.repo, r.Number, audience); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.service.Run(t.Context(), f.max, f.repo, r.Number)
	if err != nil || got.IDTokensIssued != 3 || !slices.Equal(got.IDTokenAudiences, []string{"iam.example", "sts.example"}) {
		t.Errorf("Run() = %d tokens for %q, %v, want 3 for iam.example and sts.example", got.IDTokensIssued, got.IDTokenAudiences, err)
	}
}

func TestDefinitionRef(t *testing.T) {
	tests := []struct {
		event jobs.Event
		want  string
	}{
		{event: jobs.Event{Kind: jobs.EventPush, Ref: "refs/heads/pr-7"}, want: "refs/heads/pr-7"},
		{event: jobs.Event{Kind: jobs.EventAnnotation, Ref: "refs/heads/pr-7"}, want: "refs/heads/pr-7"},
		{event: jobs.Event{Kind: jobs.EventManual, Ref: "refs/heads/pr-7"}, want: "refs/heads/pr-7"},
		{event: jobs.Event{Kind: jobs.EventTag, Ref: "refs/tags/v1"}, want: "refs/heads/main"},
		{event: jobs.Event{Kind: jobs.EventPosted, Ref: "refs/heads/pr-7"}, want: "refs/heads/main"},
		{event: jobs.Event{Kind: jobs.EventSchedule, Ref: "refs/heads/main"}, want: "refs/heads/main"},
	}
	for _, tt := range tests {
		if got := code.DefinitionRef(tt.event); got != tt.want {
			t.Errorf("DefinitionRef(%s on %s) = %s, want %s", tt.event.Kind, tt.event.Ref, got, tt.want)
		}
	}
}

// TestVisitorsReadNoIDTokenAudiences checks that a visitor reads how many ID tokens a run was issued and not for
// whom: an audience names a system outside Cobranch.
func TestVisitorsReadNoIDTokenAudiences(t *testing.T) {
	f := publicFixture()
	r := f.store.AddRun(f.repo, code.Run{SHA: sha(3), Ref: "refs/heads/main", QueuedAt: now, IDTokensIssued: 1})
	f.store.IDTokens = map[uuid.UUID][]codetest.IssuedIDToken{r.ID: {{Audience: "sts.example"}}}
	got, err := f.service.Run(t.Context(), anonymous, f.repo, r.Number)
	if err != nil || got.IDTokensIssued != 1 || got.IDTokenAudiences != nil {
		t.Errorf("a visitor reads %d tokens for %q, %v, want 1 and no audiences", got.IDTokensIssued, got.IDTokenAudiences, err)
	}
}
