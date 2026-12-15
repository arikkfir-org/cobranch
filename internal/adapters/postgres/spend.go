package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/orgs"
)

// usd is an amount the database keeps, or 0 for none.
func usd(v *int64) agents.USD {
	if v == nil {
		return 0
	}
	return agents.USD(*v)
}

// nullUSD is an amount as the database keeps it: null for 0, which is none.
func nullUSD(u agents.USD) *int64 {
	if u == 0 {
		return nil
	}
	v := int64(u)
	return &v
}

// orgModelRow is a model of the catalog as an organization's models list it: its row's fields, read by Models and
// Model alike.
type orgModelRow struct {
	Provider, Model                 string
	Prices                          []byte
	MaxInputTokens, MaxOutputTokens *int64
	DeprecationDate                 pgtype.Date
	Listed                          bool
	UpdatedAt                       time.Time
	Version                         int64
	IsDefault                       bool
}

// model is the domain's view of a model of the catalog as the organization's models list it, with the agents on it.
func model(orgID uuid.UUID, m orgModelRow, on []agents.Principal) (agents.Model, error) {
	prices, err := agents.ParsePrices(m.Prices)
	if err != nil {
		return agents.Model{}, fmt.Errorf("reading model %s of %s's prices: %w", m.Model, m.Provider, err)
	}
	out := agents.Model{OrgID: orgID, Provider: m.Provider, Name: m.Model, Prices: prices.List(m.Provider),
		MaxInputTokens: derefInt64(m.MaxInputTokens), MaxOutputTokens: derefInt64(m.MaxOutputTokens), Listed: m.Listed,
		IsDefault: m.IsDefault, Agents: on, UpdatedAt: m.UpdatedAt, Version: m.Version}
	if m.DeprecationDate.Valid {
		out.DeprecationDate = m.DeprecationDate.Time
	}
	if out.Agents == nil {
		out.Agents = []agents.Principal{}
	}
	return out, nil
}

// derefInt64 is the number p points to, or 0 for none.
func derefInt64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// modelKey names one of an organization's models among the others.
type modelKey struct{ provider, model string }

// modelAgents answers the organization's agents that run on its models, by model and then name.
func modelAgents(ctx context.Context, q *queries.Queries, orgID uuid.UUID) (map[modelKey][]agents.Principal, error) {
	rows, err := q.ModelAgents(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("listing the agents on the models: %w", err)
	}
	out := map[modelKey][]agents.Principal{}
	for _, r := range rows {
		k := modelKey{r.Provider, r.Model}
		out[k] = append(out[k], agents.Principal{ID: r.PrincipalID, DisplayName: r.Name, Username: orEmpty(r.Username)})
	}
	return out, nil
}

// Models lists the catalog's models of the providers the organization connected, by provider and name, each with the
// agents on it: those the catalog lists, and those it no longer does that the organization's agents run on
// (agents.Store).
func (s *AgentStore) Models(ctx context.Context, orgID uuid.UUID) ([]agents.Model, error) {
	q := s.db.In(orgID).Queries
	rows, err := q.Models(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("listing the models: %w", err)
	}
	on, err := modelAgents(ctx, q, orgID)
	if err != nil {
		return nil, err
	}
	out := make([]agents.Model, 0, len(rows))
	for _, r := range rows {
		m, err := model(orgID, orgModelRow(r), on[modelKey{r.Provider, r.Model}])
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

// Model finds one of the models Models lists, with the agents on it (agents.Store).
func (s *AgentStore) Model(ctx context.Context, orgID uuid.UUID, provider, name string) (agents.Model, error) {
	return findModel(ctx, s.db.In(orgID).Queries, orgID, provider, name)
}

// findModel finds one of the models Models lists, with the agents on it.
func findModel(ctx context.Context, q *queries.Queries, orgID uuid.UUID, provider, name string) (agents.Model, error) {
	r, err := q.Model(ctx, orgID, provider, name)
	if err != nil {
		return agents.Model{}, fmt.Errorf("finding model %s of %s: %w", name, provider, notFound(err))
	}
	on, err := modelAgents(ctx, q, orgID)
	if err != nil {
		return agents.Model{}, err
	}
	return model(orgID, orgModelRow(r), on[modelKey{provider, name}])
}

// SetDefaultModel makes one of the models Models lists the organization's default for actor, or leaves it with none
// if the model is its default and isDefault is false, if match finds it the model the caller read, holding its
// provider against removal and the catalog against a sync meanwhile, after the organization, as every change of its
// default does; agents.ErrChanged, and a validation error for a model the catalog no longer lists made the default
// (agents.Store).
func (s *AgentStore) SetDefaultModel(ctx context.Context, actor, orgID uuid.UUID, provider, name string, isDefault bool, match agents.ModelMatch) (agents.Model, error) {
	var out agents.Model
	err := s.db.In(orgID).Transact(ctx, "setting the default model", actor, func(ctx context.Context, q *queries.Queries) error {
		if _, err := q.LockOrganization(ctx, orgID); err != nil {
			return fmt.Errorf("locking the organization: %w", notFound(err))
		}
		if _, err := q.ShareModelProvider(ctx, orgID, provider); err != nil {
			return fmt.Errorf("holding model provider %s: %w", provider, notFound(err))
		}
		if err := q.ShareModelCatalog(ctx); err != nil {
			return fmt.Errorf("holding the model catalog: %w", err)
		}
		m, err := findModel(ctx, q, orgID, provider, name)
		if err != nil {
			return err
		}
		if err := match.Check(m); err != nil {
			return fmt.Errorf("checking model %s of %s against the one read: %w", name, provider, err)
		}
		switch {
		case isDefault && !m.Listed:
			return &orgs.ValidationError{Field: "default", Code: "model.unlisted",
				Message: "the catalog no longer lists this model, so no new agent may start on it"}
		case isDefault:
			err = q.SetDefaultModel(ctx, &provider, &name, orgID)
		default:
			err = q.UnsetDefaultModel(ctx, orgID, &provider, &name)
		}
		if err != nil {
			return fmt.Errorf("setting the default model to %s of %s: %w", name, provider, err)
		}
		details := map[string]any{"provider": provider, "model": name, "default": isDefault}
		if err := orgEvent(ctx, q, &orgID, actor, "model.default_set", orgID, details); err != nil {
			return err
		}
		out, err = findModel(ctx, q, orgID, provider, name)
		return err
	})
	return out, err
}

// RecordSpend records a call of a task's model under the task's lock, priced at the catalog's prices for the reported
// model of its agent's provider, or for its agent's model when it has none for that one, each kind of token at its own
// price, now, and answers what the task spent. A task that reaches its agent's cap ends Failed, saying so, and a
// report that repeats an ID records nothing; agents.ErrEnded for a task that has ended (agents.Store).
func (s *AgentStore) RecordSpend(ctx context.Context, taskID uuid.UUID, u agents.Usage) (agents.Spend, error) {
	var out agents.Spend
	err := s.db.Of(AgentTasks, taskID).Transact(ctx, "recording the task's spend", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		t, err := q.LockSpendingTask(ctx, taskID)
		if err != nil {
			return fmt.Errorf("locking task %s: %w", taskID, notFound(err))
		}
		if !agents.TaskState(t.State).Active() {
			return agents.ErrEnded
		}
		provider := ""
		if t.Provider != nil {
			provider = *t.Provider
		}
		priced, err := spendPrices(ctx, q, t, provider, u.Model)
		if err != nil {
			return err
		}
		_, err = q.InsertSpend(ctx, queries.InsertSpendParams{TaskID: taskID, ID: u.ID, OrgID: t.OrgID, AgentID: t.AgentID,
			Provider: provider, Model: u.Model, InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, CacheReadTokens: u.CacheReadTokens,
			CacheWriteTokens: u.CacheWriteTokens, Cost: int64(priced.Cost(provider, u, time.Now()))})
		if err != nil {
			return fmt.Errorf("recording call %s: %w", u.ID, err)
		}
		sum, err := q.TaskSpent(ctx, taskID)
		if err != nil {
			return fmt.Errorf("summing task %s's spend: %w", taskID, err)
		}
		out = agents.Spend{Spent: agents.USD(sum.Spent), InputTokens: sum.InputTokens, OutputTokens: sum.OutputTokens,
			CacheReadTokens: sum.CacheReadTokens, CacheWriteTokens: sum.CacheWriteTokens, Cap: usd(t.Cap)}
		if out.Cap == 0 || out.Spent < out.Cap {
			return nil
		}
		out.Ended = true
		failed, err := failTask(ctx, q, taskID, agents.CapReason(out.Spent, out.Cap))
		if err != nil || !failed {
			return err
		}
		if err := q.MarkCapReached(ctx, taskID); err != nil {
			return fmt.Errorf("marking task %s as failed on its cap: %w", taskID, err)
		}
		return nil
	})
	return out, err
}

// spendPrices answers the catalog's prices of the model the task's call asked, of its agent's provider, or its agent's
// model's when the catalog has none for that one; none when it has neither.
func spendPrices(ctx context.Context, q *queries.Queries, t queries.LockSpendingTaskRow, provider, askedModel string) (agents.Prices, error) {
	raw, err := q.CatalogPrices(ctx, provider, askedModel)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		raw = t.ModelPrices
	case err != nil:
		return agents.Prices{}, fmt.Errorf("pricing model %s of %s: %w", askedModel, provider, err)
	}
	if raw == nil {
		return agents.Prices{}, nil
	}
	prices, err := agents.ParsePrices(raw)
	if err != nil {
		return agents.Prices{}, fmt.Errorf("reading the prices of the model of task %d: %w", t.Number, err)
	}
	return prices, nil
}

// failTask ends a task that hasn't ended Failed, for reason, appends the change to its transcript, which no harness
// writes to any more, records its event in its agent's name and works out again the status of the branches at a
// review task's head; it answers whether the task had not ended.
func failTask(ctx context.Context, q *queries.Queries, taskID uuid.UUID, reason string) (bool, error) {
	r, err := q.FailTask(ctx, reason, taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failing the task: %w", err)
	}
	last, err := q.LastEntry(ctx, taskID)
	if err != nil {
		return false, fmt.Errorf("reading the transcript's last entry: %w", err)
	}
	body, err := json.Marshal(agents.StateChange{State: agents.TaskFailed, Reason: reason})
	if err != nil {
		return false, fmt.Errorf("encoding the state entry: %w", err)
	}
	if _, err := q.InsertEntry(ctx, queries.InsertEntryParams{TaskID: taskID, Seq: last + 1, Kind: string(agents.EntryState), Body: body}); err != nil {
		return false, fmt.Errorf("appending the state entry: %w", err)
	}
	if err := orgEvent(ctx, q, &r.OrgID, r.AgentID, "task.failed", taskID, map[string]any{"number": r.Number}); err != nil {
		return false, err
	}
	return true, restatusReviewed(ctx, q, r.Kind, r.RepoID, r.Sha)
}
