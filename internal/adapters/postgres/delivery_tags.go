package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/jobs"
)

// queueTagDeliveries queues, in the transaction of the push that created or moved e's tag, a delivery of the commit
// the tag names to the one environment of each target of the default branch's /cobranch.yaml whose tags match it
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx, "Tags"). Its roots come from
// the file at that commit, settingsBlob, empty without one. Each delivery sets its target's annotation on the commit,
// as a branch's does. Its caller holds the repository's delivery queue.
func queueTagDeliveries(ctx context.Context, q *queries.Queries, e jobs.Event, settingsBlob string) error {
	tag, ok := strings.CutPrefix(e.Ref, "refs/tags/")
	if !ok || e.Kind != jobs.EventTag {
		return nil
	}
	main, err := mainSettings(ctx, q, e.RepoID)
	if err != nil {
		return err
	}
	targets := delivery.TargetsOfTag(main.Delivery, tag)
	if len(targets) == 0 {
		return nil
	}
	d := pushDelivery{event: e, tag: tag}
	tip := branchTip{head: e.SHA}
	if settingsBlob != "" {
		d.tagSettingsBlob = &settingsBlob
		file, err := q.SettingsFile(ctx, e.RepoID, settingsBlob)
		if err != nil {
			return fmt.Errorf("reading the settings at tag %s: %w", tag, err)
		}
		if tip, err = tipAt(e.SHA, file.Settings, &file.Error); err != nil {
			return err
		}
	}
	if d.wait, err = waitsForMember(ctx, q, e.RepoID, e.ActorID); err != nil {
		return err
	}
	if err := queueRef(ctx, q, d, tip, targets); err != nil {
		return err
	}
	return restatusAt(ctx, q, e.RepoID, e.SHA)
}

// unreachable is why target doesn't take tag, which e's push set to e's commit: the branch its reachableFrom names
// doesn't reach the commit, or is gone. Empty for a target that names none, and for a branch's delivery.
func unreachable(ctx context.Context, q *queries.Queries, e jobs.Event, tag string, target code.Target) (string, error) {
	if tag == "" || target.ReachableFrom == "" {
		return "", nil
	}
	reached, err := q.BranchReaches(ctx, e.SHA, e.RepoID, target.ReachableFrom)
	if err != nil {
		return "", fmt.Errorf("finding whether %s reaches %s: %w", target.ReachableFrom, e.SHA, err)
	}
	if reached {
		return "", nil
	}
	return fmt.Sprintf("tag %s names commit %s, which %s doesn't reach: environment %s delivers only tags of commits on %s",
		tag, e.SHA[:min(7, len(e.SHA))], target.ReachableFrom, target.Name, target.ReachableFrom), nil
}

// tagged gives env, which d's push delivers a tag to, that tag as what it runs from now on: its name, its commit and
// the /cobranch.yaml there. An environment of a branch, and one whose tag is unreachable, stay as they are.
func tagged(ctx context.Context, q *queries.Queries, d pushDelivery, env queries.Environment) (queries.Environment, error) {
	if d.tag == "" || d.unreachable != "" {
		return env, nil
	}
	given, err := q.SetEnvironmentTag(ctx, queries.SetEnvironmentTagParams{Tag: d.tag, TagCommit: d.event.SHA, TagSettingsBlob: d.tagSettingsBlob, ID: env.ID})
	if err != nil {
		return env, fmt.Errorf("giving environment %s tag %s: %w", env.ID, d.tag, err)
	}
	return given, nil
}

// headOf reads what the environment envID of branch delivers next: the branch's tip, or, for one that delivers tags
// and has no branch, the commit of the tag it was last given, with the tag's name; an empty head before its first.
func headOf(ctx context.Context, q *queries.Queries, repoID, envID uuid.UUID, branch string) (branchTip, error) {
	if branch != "" {
		return tipOf(ctx, q, repoID, branch)
	}
	row, err := q.EnvironmentTagSettings(ctx, envID)
	if errors.Is(err, pgx.ErrNoRows) {
		return branchTip{}, nil
	}
	if err != nil {
		return branchTip{}, fmt.Errorf("reading the tag of environment %s: %w", envID, err)
	}
	tip, err := tipAt(derefString(row.TagCommit), row.Settings, row.Error)
	tip.tag = derefString(row.Tag)
	return tip, err
}
