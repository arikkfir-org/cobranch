package code

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/idtokens"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/repos"
)

const (
	// IDTokenLimit is how many ID tokens a run may be issued within IDTokenLimitWindow: enough for every cloud SDK's
	// refreshes, too few to hammer the signing key.
	IDTokenLimit = 60
	// IDTokenLimitWindow is how far back IDTokenLimit counts.
	IDTokenLimitWindow = time.Hour
)

// ErrIDTokenLimit is a run asked for an ID token after IDTokenLimit of them within IDTokenLimitWindow.
var ErrIDTokenLimit = errors.New("the run was issued too many ID tokens: try again later")

// IDTokenSigner signs the runs' ID tokens: idtokens.Service.
type IDTokenSigner interface {
	Sign(ctx context.Context, run idtokens.Run, audience string) (idtokens.Token, error)
}

// IDTokenRun is a run as IssueIDToken finds it: what its token says of it, the job it runs as it was declared, and
// where it stands.
type IDTokenRun struct {
	idtokens.Run
	Definition jobs.Job
	State      jobs.State
}

// WithIDTokens has the Service issue runs their ID tokens signed by signer, and answers it. Without one, a run that
// asks for a token is told idtokens.ErrNoIssuers.
func (s *Service) WithIDTokens(signer IDTokenSigner) *Service {
	s.idTokens = signer
	return s
}

// RunIDToken issues one of the repository's runs an ID token for audience, which says what the run is to whoever
// trusts its organization's issuer. It takes that run's own token: any other caller, a member who reads the run
// included, is told repos.ErrNotFound, as for a run that isn't there, one that isn't running, or one of a webhook's or
// an agent's job. More than IDTokenLimit within IDTokenLimitWindow is ErrIDTokenLimit; the rest are
// idtokens.Service.Sign's.
func (s *Service) RunIDToken(ctx context.Context, repoID uuid.UUID, number int64, audience string) (idtokens.Token, error) {
	ctx, span := tracer.Start(ctx, "code.Service.RunIDToken")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.run.number", number))
	viewer, ok := auth.Viewer(ctx)
	if !ok || viewer.Credential.Kind != auth.CredentialRunToken || viewer.Credential.RepoID != repoID {
		return idtokens.Token{}, repos.ErrNotFound
	}
	if s.idTokens == nil {
		return idtokens.Token{}, idtokens.ErrNoIssuers
	}
	var token idtokens.Token
	err := s.store.IssueIDToken(ctx, repoID, number, audience, IDTokenLimit, time.Now().Add(-IDTokenLimitWindow),
		func(run IDTokenRun) (uuid.UUID, error) {
			if run.ID != viewer.Credential.ID || run.State != jobs.StateRunning || !issuedIDTokens(run.Definition.Kind()) {
				return uuid.Nil, repos.ErrNotFound
			}
			var err error
			if token, err = s.idTokens.Sign(ctx, run.Run, audience); err != nil {
				return uuid.Nil, fmt.Errorf("signing run #%d's token: %w", number, err)
			}
			return token.ID, nil
		})
	if err != nil {
		return idtokens.Token{}, recordIDTokenFailure(span, err)
	}
	return token, nil
}

// issuedIDTokens reports whether runs of a job of kind are issued ID tokens: those of pods and scripts.
func issuedIDTokens(kind jobs.Kind) bool {
	return kind == jobs.KindPod || kind == jobs.KindScript
}

// idTokenAnswers are the answers a run's request for an ID token earns, rather than failures.
var idTokenAnswers = []error{repos.ErrNotFound, ErrIDTokenLimit, idtokens.ErrAudience, idtokens.ErrNoIssuers, idtokens.ErrNoSecretsKey,
	idtokens.ErrNoSigningKey}

// recordIDTokenFailure records on span that issuing a run its ID token failed, unless the request earned err.
func recordIDTokenFailure(span trace.Span, err error) error {
	if slices.ContainsFunc(idTokenAnswers, func(answer error) bool { return errors.Is(err, answer) }) {
		return err
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, "issuing the run an ID token")
	return fmt.Errorf("issuing the run an ID token: %w", err)
}

// DefinitionRef is the ref whose /cobranch.yaml defined the jobs that answer e: the default branch's for a tag, a
// posted event or a schedule, and the event's own branch otherwise.
func DefinitionRef(e jobs.Event) string {
	switch e.Kind {
	case jobs.EventTag, jobs.EventPosted, jobs.EventSchedule:
		return "refs/heads/" + git.DefaultBranch
	}
	return e.Ref
}
