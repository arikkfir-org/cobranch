package restclient

import (
	"context"
	"fmt"
	"net/http"

	"cobranch.dev/internal/services/agents"
)

// RecordSpend reports a call of the task's model, as its pod's model proxy makes it, and answers what the task spent
// so far (models.Meter): agents.ErrEnded once the task has ended, and harness.ErrRefused once its token acts no more,
// as it does from then on. A repeat of the report counts once, so a retry after an answer that got lost is safe.
func (c *API) RecordSpend(ctx context.Context, u agents.Usage) (agents.Spend, error) {
	resp, err := c.api.RecordMyTaskSpendWithResponse(ctx, taskUsage(u))
	if err != nil {
		return agents.Spend{}, fmt.Errorf("reporting call %s: %w", u.ID, err)
	}
	if resp.StatusCode() == http.StatusConflict {
		return agents.Spend{}, fmt.Errorf("reporting call %s: %w", u.ID, agents.ErrEnded)
	}
	if resp.JSON200 == nil {
		return agents.Spend{}, refused(fmt.Sprintf("reporting call %s", u.ID), resp.StatusCode(), resp.Body)
	}
	s := resp.JSON200
	out := agents.Spend{InputTokens: s.InputTokens, CacheReadTokens: s.CacheReadTokens, CacheWriteTokens: s.CacheWriteTokens,
		OutputTokens: s.OutputTokens, Ended: s.Ended}
	if out.Spent, err = agents.ParseUSD(s.SpentUSD); err != nil {
		return agents.Spend{}, fmt.Errorf("reading what the task spent, %q: %w", s.SpentUSD, err)
	}
	if s.Cap != nil {
		if out.Cap, err = agents.ParseUSD(*s.Cap); err != nil {
			return agents.Spend{}, fmt.Errorf("reading the task's cap, %q: %w", *s.Cap, err)
		}
	}
	return out, nil
}

// taskUsage is the report of call u, leaving out the counts that are 0, and its cost unless its provider said it.
func taskUsage(u agents.Usage) TaskUsage {
	out := TaskUsage{Id: u.ID, Model: u.Model, InputTokens: u.InputTokens, CacheReadTokens: nonZero(u.CacheReadTokens),
		CacheWriteTokens: nonZero(u.CacheWriteTokens), CacheWrite1hTokens: nonZero(u.CacheWrite1hTokens), OutputTokens: u.OutputTokens,
		ReasoningTokens: nonZero(u.ReasoningTokens)}
	if u.ProviderCost != nil {
		out.CostUSD = new(u.ProviderCost.String())
	}
	return out
}

// nonZero is &n, or nil for 0, which a report leaves out.
func nonZero(n int64) *int64 {
	if n == 0 {
		return nil
	}
	return &n
}
