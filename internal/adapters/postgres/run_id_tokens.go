package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/idtokens"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/repos"
)

// IssueIDToken issues a run an ID token for audience, in one transaction that holds the run, so that its tokens are
// counted one at a time: sign signs the token of the run it finds, which is then counted on the run and appended as
// event run.id_token_issued, by the run's job (code.Store). Cobranch counts it, so the transaction names nobody.
func (s *CodeStore) IssueIDToken(ctx context.Context, repoID uuid.UUID, number int64, audience string, limit int, since time.Time,
	sign func(run code.IDTokenRun) (uuid.UUID, error)) error {
	return s.db.Of(Repositories, repoID).Transact(ctx, "issuing the run an ID token", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		row, err := q.RunIdentity(ctx, repoID, number)
		if errors.Is(err, pgx.ErrNoRows) {
			return repos.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("finding run #%d: %w", number, err)
		}
		run, err := idTokenRunOf(ctx, q, row)
		if err != nil {
			return err
		}
		issuedCount, err := q.RunIDTokensSince(ctx, row.ID, since)
		if err != nil {
			return fmt.Errorf("counting run #%d's ID tokens: %w", number, err)
		}
		if issuedCount >= int64(limit) {
			return code.ErrIDTokenLimit
		}
		tokenID, err := sign(run)
		if err != nil {
			return err
		}
		if err := q.CountRunIDToken(ctx, row.ID); err != nil {
			return fmt.Errorf("counting run #%d's ID token: %w", number, err)
		}
		return orgEvent(ctx, q, &row.OrgID, row.JobID, "run.id_token_issued", row.ID,
			map[string]any{"repo": repoID, "number": number, "audience": audience, "token": tokenID})
	})
}

// idTokenRunOf is what an ID token says of the run of row, with its definition and where it stands: its trigger's
// kind, the ref that defined its job, and whether its ref's tip was pushed from outside its organization.
func idTokenRunOf(ctx context.Context, q *queries.Queries, row queries.RunIdentityRow) (code.IDTokenRun, error) {
	var trigger jobs.Event
	if err := json.Unmarshal(row.Trigger, &trigger); err != nil {
		return code.IDTokenRun{}, fmt.Errorf("decoding run #%d's trigger: %w", row.Number, err)
	}
	var definition jobs.Job
	if err := json.Unmarshal(row.Definition, &definition); err != nil {
		return code.IDTokenRun{}, fmt.Errorf("decoding run #%d's definition: %w", row.Number, err)
	}
	outsidePush, err := headPushedFromOutside(ctx, q, row.RepoID, row.Ref, row.Sha)
	if err != nil {
		return code.IDTokenRun{}, err
	}
	return code.IDTokenRun{Run: idtokens.Run{ID: row.ID, OrgID: row.OrgID, RepoID: row.RepoID, JobID: row.JobID, OrgSlug: row.OrgSlug,
		RepoSlug: row.RepoSlug, JobName: row.JobName, Ref: row.Ref, SHA: row.Sha, DefinitionRef: code.DefinitionRef(trigger),
		Event: string(trigger.Kind), Number: row.Number, Attempt: row.Attempt, OutsidePush: outsidePush},
		Definition: definition, State: jobs.State(row.State)}, nil
}

// RunIDTokenAudiences lists the audiences a run was issued ID tokens for, in order (code.Store).
func (s *CodeStore) RunIDTokenAudiences(ctx context.Context, repoID, runID uuid.UUID) ([]string, error) {
	audiences, err := s.db.Of(Repositories, repoID).RunIDTokenAudiences(ctx, runID)
	if err != nil {
		return nil, fmt.Errorf("listing run %s's ID token audiences: %w", runID, err)
	}
	return audiences, nil
}

// IssueDeliveryIDToken issues a delivery an ID token for audience, in one transaction that holds the delivery, so
// that its tokens are counted one at a time: sign signs the token of the delivery it finds, which is then appended
// as event delivery.id_token_issued, by the delivery's target (code.Store). A delivery that ended, or runs neither a
// Terraform root nor an image root, is repos.ErrNotFound. Cobranch counts it, so the transaction names nobody.
func (s *CodeStore) IssueDeliveryIDToken(ctx context.Context, repoID uuid.UUID, number int64, audience string, limit int, since time.Time,
	sign func(d idtokens.Delivery) (uuid.UUID, error)) error {
	return s.db.Of(Repositories, repoID).Transact(ctx, "issuing the delivery an ID token", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		row, err := q.DeliveryIdentity(ctx, repoID, number)
		if errors.Is(err, pgx.ErrNoRows) {
			return repos.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("finding delivery #%d: %w", number, err)
		}
		commit, workspace, err := tokenRoots(row.Terraform, row.Images, row.Buckets)
		if err != nil {
			return fmt.Errorf("reading delivery #%d's roots: %w", number, err)
		}
		if commit == "" {
			return repos.ErrNotFound
		}
		issuedCount, err := q.DeliveryIDTokensSince(ctx, row.ID, since)
		if err != nil {
			return fmt.Errorf("counting delivery #%d's ID tokens: %w", number, err)
		}
		if issuedCount >= int64(limit) {
			return code.ErrIDTokenLimit
		}
		tokenID, err := sign(idtokens.Delivery{ID: row.ID, OrgID: row.OrgID, RepoID: row.RepoID, EnvironmentID: row.EnvironmentID,
			OrgSlug: row.OrgSlug, RepoSlug: row.RepoSlug, Environment: row.TargetName, Ref: code.DeliveryRef(derefString(row.Branch), derefString(row.Tag)), SHA: commit,
			Workspace: workspace, Action: code.IDTokenAction(code.DeliveryKind(row.Kind), row.DryRun), Number: row.Number})
		if err != nil {
			return err
		}
		return orgEvent(ctx, q, &row.OrgID, row.TargetID, "delivery.id_token_issued", row.ID,
			map[string]any{"repo": repoID, "number": number, "audience": audience, "token": tokenID})
	})
}

// tokenRoots is what a delivery's ID token says of the roots that may ask for one, from the Terraform roots, the
// image roots and the bucket roots it keeps: the commit whose roots they are, and the Terraform workspace, empty for
// a delivery that runs no Terraform root. No commit for a delivery that keeps none of them.
func tokenRoots(encodedTerraform, encodedImages, encodedBuckets []byte) (commit, workspace string, err error) {
	terraform, err := terraformOf(encodedTerraform)
	if err != nil {
		return "", "", err
	}
	if terraform != nil {
		return terraform.Commit, terraform.Workspace, nil
	}
	images, err := imagesOf(encodedImages)
	if err != nil {
		return "", "", err
	}
	if images != nil {
		return images.Commit, "", nil
	}
	buckets, err := bucketsOf(encodedBuckets)
	if err != nil || buckets == nil {
		return "", "", err
	}
	return buckets.Commit, "", nil
}
