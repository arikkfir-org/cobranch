package postgres

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/reviewers"
)

// TestAuthStoreReviewTokens answers a review's token as one, at its commit, whose assigner is its agent.
func TestAuthStoreReviewTokens(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	critic := reviewAgent(t, f, "Critic")
	orgReviewer(t, f, "critic", reviewers.Rules{})
	olivia := person("Olivia", "olivia@example.com")
	f.push(t, refs(f.website.ID, f.olivia, []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, olivia)))
	f.push(t, refs(f.website.ID, f.olivia, []git.RefUpdate{{Name: "refs/heads/feature", Old: git.ZeroSHA, New: shaB}}, commit(shaB, olivia, shaA)))
	var taskID uuid.UUID
	if err := f.pool.QueryRow(ctx, "SELECT id FROM agent_tasks WHERE agent_id = $1 AND kind = 'review'", critic.ID).Scan(&taskID); err != nil {
		t.Fatal(err)
	}
	s, hash := NewAuthStore(f.pool), auth.Hash(auth.NewSecret(auth.PrefixTaskToken))
	if err := s.CreateTaskToken(ctx, taskID, hash, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	want := auth.TaskGrant{ID: taskID, OrgID: f.acme.ID, AssignerID: critic.ID, IsReview: true, AtCommit: true}
	if c, _, err := s.TaskToken(ctx, hash); err != nil || !reflect.DeepEqual(c.Task, want) {
		t.Errorf("TaskToken() = %+v, %v, want %+v", c.Task, err, want)
	}
}

func TestAuthStoreTaskTokens(t *testing.T) {
	t.Parallel()
	f := newAgentFixture(t)
	ctx := context.Background()
	s := NewAuthStore(f.pool)
	task := f.assigned(t, "Look around", false, uuid.Nil)
	live, stale := auth.Hash(auth.NewSecret(auth.PrefixTaskToken)), auth.Hash(auth.NewSecret(auth.PrefixTaskToken))
	expires := time.Now().Add(time.Hour).UTC().Truncate(time.Microsecond)
	if err := s.CreateTaskToken(ctx, task.ID, live, expires); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateTaskToken(ctx, task.ID, stale, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateTaskToken(ctx, uuid.New(), auth.Hash(auth.NewSecret(auth.PrefixTaskToken)), expires); !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("CreateTaskToken(no task) = %v, want %v", err, auth.ErrNotFound)
	}
	want := auth.TaskGrant{ID: task.ID, OrgID: f.acme.ID, AssignerID: f.max}
	c, agent, err := s.TaskToken(ctx, live)
	if err != nil || c.Kind != auth.CredentialTaskToken || !reflect.DeepEqual(c.Task, want) || c.PrincipalID != f.scout.ID || !c.ExpiresAt.Equal(expires) ||
		agent.ID != f.scout.ID || agent.Kind != auth.KindAgent {
		t.Fatalf("TaskToken() = %+v, %+v, %v", c, agent, err)
	}
	if _, err := f.pool.Exec(ctx, "UPDATE principals SET suspended = true WHERE id = $1", f.max); err != nil {
		t.Fatal(err)
	}
	if c, _, err := s.TaskToken(ctx, live); err != nil || c.Task.AssignerID != uuid.Nil {
		t.Errorf("TaskToken(assigner suspended) = %+v, %v, want no assigner", c.Task, err)
	}
	if n, err := s.DeleteExpiredTaskTokens(ctx, time.Now()); err != nil || n != 1 {
		t.Errorf("DeleteExpiredTaskTokens() = %d, %v, want the stale one", n, err)
	}
	if _, err := f.a.Cancel(ctx, f.olivia, f.acme.ID, task.Number, agents.AnyVersion); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.TaskToken(ctx, live); !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("TaskToken(task ended) = %v, want %v", err, auth.ErrNotFound)
	}
	if err := s.CreateTaskToken(ctx, task.ID, auth.Hash(auth.NewSecret(auth.PrefixTaskToken)), expires); !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("CreateTaskToken(task ended) = %v, want %v", err, auth.ErrNotFound)
	}
	if n, err := s.DeleteExpiredTaskTokens(ctx, time.Now()); err != nil || n != 1 {
		t.Errorf("DeleteExpiredTaskTokens(task ended) = %d, %v, want the live one", n, err)
	}
}
