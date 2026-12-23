package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/jobs"
)

// reasonRetired is why a retired agent's tasks were cancelled.
const reasonRetired = "Cancelled: the agent is retired, since main's /" + git.SettingsFile + " no longer declares it"

// syncAgents brings the repository's agents in line with the /cobranch.yaml the push leaves at the default branch's
// tip, in the push's transaction, when the push moves that branch: it records each agent the file declares, bringing a
// retired one back, and retires the others, cancelling their tasks
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/repo-agents.mdx, "Repository agents"); and
// it returns the usernames the agents left or took, whose branches Record works out again once the push commits. It
// refuses the push, naming the line, with a *git.RefusedError for an agent that lists a permission beyond the ceiling
// or names a model the organization doesn't have. A file that doesn't parse never reaches the tip: the push is refused
// before.
func syncAgents(ctx context.Context, q *queries.Queries, orgID uuid.UUID, push git.Push) ([]string, error) {
	if !push.MovesDefault() {
		return nil, nil
	}
	declared, ceiling, err := mainAgents(push)
	if err != nil || declared == nil {
		return nil, err
	}
	current, err := q.RepositoryAgents(ctx, &push.RepoID)
	if err != nil {
		return nil, fmt.Errorf("listing the repository's agents: %w", err)
	}
	if err := holdProviders(ctx, q, orgID, declared); err != nil {
		return nil, err
	}
	if err := checkDeclared(ctx, q, orgID, declared, current, ceiling); err != nil {
		return nil, err
	}
	def, err := q.DefaultModel(ctx, orgID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("reading the organization's default model: %w", err)
	}
	names := make([]string, 0, len(declared))
	for _, d := range declared {
		if d.Provider == "" && def.Provider != "" {
			d.Provider, d.Model = def.Provider, def.Model
		}
		if err := recordAgent(ctx, q, orgID, push, current, d); err != nil {
			return nil, err
		}
		names = append(names, d.Name)
	}
	if err := retireAgents(ctx, q, orgID, push, names); err != nil {
		return nil, err
	}
	held := make([]string, 0, len(current))
	for _, r := range current {
		if u := derefString(r.Username); u != "" {
			held = append(held, u)
		}
	}
	return movedUsernames(held, names), nil
}

// movedUsernames are the usernames that one of before and after holds and the other doesn't, in any case: those a
// change of a repository's agents left or took.
func movedUsernames(before, after []string) []string {
	var out []string
	for _, pair := range [][2][]string{{before, after}, {after, before}} {
		for _, u := range pair[0] {
			if !slices.ContainsFunc(pair[1], func(v string) bool { return strings.EqualFold(u, v) }) {
				out = append(out, u)
			}
		}
	}
	return out
}

// mainAgents reads the agents the push's /cobranch.yaml at the default branch's tip declares, and the ceiling it
// names: none without the file or once the push deletes the branch; nil when the file doesn't parse, which leaves the
// agents as they are.
func mainAgents(push git.Push) ([]agents.Declared, string, error) {
	i := slices.IndexFunc(push.Settings, func(t git.TipSettings) bool { return t.Branch == git.DefaultBranch })
	switch {
	case i < 0 || push.Settings[i].Blob == "":
		return []agents.Declared{}, jobs.DefaultCeiling, nil
	case push.Settings[i].Error != "":
		return nil, "", nil
	}
	var settings code.Settings
	if err := json.Unmarshal(push.Settings[i].Settings, &settings); err != nil {
		return nil, "", fmt.Errorf("decoding the settings of %s: %w", git.DefaultBranch, err)
	}
	if settings.Agents == nil {
		settings.Agents = []agents.Declared{}
	}
	return settings.Agents, settings.Repository.Ceiling, nil
}

// holdProviders holds, against removal until the transaction ends, the providers of the models the declared agents
// name, and that of the organization's default model when one of them names none and so gets it. It comes before the
// catalog's lock, as with every change of an agent's model, so that a provider removed meanwhile is either gone before
// checkDeclared looks or waits for the push and sees its agents.
func holdProviders(ctx context.Context, q *queries.Queries, orgID uuid.UUID, declared []agents.Declared) error {
	var providers []string
	takesDefault := false
	for _, d := range declared {
		takesDefault = takesDefault || d.Provider == ""
		if d.Provider != "" && !slices.Contains(providers, d.Provider) {
			providers = append(providers, d.Provider)
		}
	}
	slices.Sort(providers)
	for _, provider := range providers {
		if _, err := q.ShareModelProvider(ctx, orgID, provider); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("holding provider %s: %w", provider, err)
		}
	}
	if !takesDefault {
		return nil
	}
	if err := q.ShareDefaultModelProvider(ctx, orgID); err != nil {
		return fmt.Errorf("holding the default model's provider: %w", err)
	}
	return nil
}

// checkDeclared refuses agents that list a permission beyond the repository role ceiling names, or name a model other
// than one of the organization's that the catalog lists or the one the agent of that name, of those current lists,
// runs on, naming the line of the first. It holds the catalog against a sync until the transaction ends, so the models
// it lets agents run on stay in it.
func checkDeclared(ctx context.Context, q *queries.Queries, orgID uuid.UUID, declared []agents.Declared, current []queries.RepositoryAgentsRow,
	ceiling string) error {
	if len(declared) == 0 {
		return nil
	}
	if err := q.ShareModelCatalog(ctx); err != nil {
		return fmt.Errorf("holding the model catalog: %w", err)
	}
	allowedPermissions, err := q.RepositoryRolePermissions(ctx, ceiling)
	if errors.Is(err, pgx.ErrNoRows) {
		return refused(declared[0].Line, "repository.jobs.ceiling names no repository role, "+ceiling+", which the agents stay within")
	}
	if err != nil {
		return fmt.Errorf("reading the ceiling: %w", err)
	}
	for _, d := range declared {
		for _, p := range d.Permissions {
			if !slices.Contains(allowedPermissions, p) {
				return refused(d.Line, fmt.Sprintf("agent %s lists %s, beyond the ceiling, %s", d.Name, p, ceiling))
			}
		}
		if d.Provider == "" {
			continue
		}
		pickable, err := q.PickableModel(ctx, orgID, d.Provider, d.Model)
		if err != nil {
			return fmt.Errorf("finding model %s/%s: %w", d.Provider, d.Model, err)
		}
		runsOn := slices.ContainsFunc(current, func(r queries.RepositoryAgentsRow) bool {
			return r.Name == d.Name && derefString(r.Provider) == d.Provider && derefString(r.Model) == d.Model
		})
		if !pickable && !runsOn {
			return refused(d.Line, fmt.Sprintf("agent %s runs on %s/%s, which isn't one of the organization's models: "+
				"the installation's catalog lists no such model of a provider the organization added", d.Name, d.Provider, d.Model))
		}
	}
	return nil
}

// refused is a push refused for what main's /cobranch.yaml says at line.
func refused(line int, message string) error {
	return &git.RefusedError{Message: (&code.SettingsError{Line: line, Message: message}).Error()}
}

// recordAgent records the agent d, as main's file now declares it: a new principal of kind agent of the repository
// when it has none of d's name, which the pusher declared, and otherwise the one it has, changed. Its name is its
// username: an agent the file adds, or brings back once retired, under a username another principal holds refuses the
// push, naming its line (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/usernames.mdx,
// "Reviewers are usernames"). The one it has keeps its record when the file renames it to the username it holds,
// which the migration that gave usernames shaped from its old name.
func recordAgent(ctx context.Context, q *queries.Queries, orgID uuid.UUID, push git.Push, current []queries.RepositoryAgentsRow, d agents.Declared) error {
	secrets, err := json.Marshal(d.Secrets)
	if err != nil {
		return fmt.Errorf("encoding agent %s's secrets: %w", d.Name, err)
	}
	if d.Secrets == nil {
		secrets = []byte("{}")
	}
	if i := slices.IndexFunc(current, func(r queries.RepositoryAgentsRow) bool { return r.Name == d.Name || derefString(r.Username) == d.Name }); i >= 0 {
		return updateAgent(ctx, q, push, current[i], d, secrets)
	}
	if err := freeAgentUsername(ctx, q, d); err != nil {
		return err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("making agent %s's ID: %w", d.Name, err)
	}
	var creator *uuid.UUID
	if push.PusherID != uuid.Nil {
		creator = &push.PusherID
	}
	if err := q.InsertAgentPrincipal(ctx, queries.InsertAgentPrincipalParams{ID: id, Name: d.Name, Username: &d.Name, OrgID: &orgID, CreatedBy: creator}); err != nil {
		return fmt.Errorf("inserting agent %s's principal: %w", d.Name, err)
	}
	if err := q.InsertRepositoryAgent(ctx, queries.InsertRepositoryAgentParams{ID: id, OrgID: orgID, RepoID: &push.RepoID, Name: d.Name,
		Description: d.Description, Instructions: d.Instructions, Image: d.Image, Provider: optional(d.Provider), Model: optional(d.Model),
		Permissions: d.Permissions, Secrets: secrets, DeclarationLine: int32(d.Line), CreatedBy: creator}); err != nil { //nolint:gosec // a line of a settings file
		return fmt.Errorf("inserting agent %s: %w", d.Name, err)
	}
	return orgEvent(ctx, q, &orgID, push.PusherID, "agent.created", id, map[string]any{"name": d.Name, "repository": push.RepoID})
}

// updateAgent records what main's file now says of the repository's agent r: d, under the name d gives it, which is
// its username. An agent the file brings back once retired takes its username again, or refuses the push when another
// principal took it meanwhile; one whose username another held first, when usernames were given, still holds none.
func updateAgent(ctx context.Context, q *queries.Queries, push git.Push, r queries.RepositoryAgentsRow, d agents.Declared, secrets []byte) error {
	renamed := r.Name != d.Name
	if username := derefString(r.Username); username != d.Name && (r.RetiredAt != nil || username != "") {
		if err := freeAgentUsername(ctx, q, d); err != nil {
			return err
		}
		if _, err := q.SetUsername(ctx, &d.Name, r.PrincipalID, auth.AnyVersion); err != nil {
			return fmt.Errorf("giving agent %s its username: %w", d.Name, err)
		}
	}
	_, err := q.UpdateRepositoryAgent(ctx, queries.UpdateRepositoryAgentParams{Name: d.Name, Description: d.Description, Instructions: d.Instructions,
		Image: d.Image, Provider: optional(d.Provider), Model: optional(d.Model), Permissions: d.Permissions, Secrets: secrets,
		DeclarationLine: int32(d.Line), ID: r.PrincipalID, RepoID: &push.RepoID}) //nolint:gosec // a line of a settings file
	if err != nil {
		return fmt.Errorf("updating agent %s: %w", d.Name, err)
	}
	if renamed {
		if err := q.RenameAgentPrincipal(ctx, d.Name, r.PrincipalID); err != nil {
			return fmt.Errorf("renaming agent %s's principal: %w", d.Name, err)
		}
	}
	return nil
}

// freeAgentUsername refuses the push, naming the line of d's name, when another principal holds d's name as its
// username: a name in the file means the same principal everywhere.
func freeAgentUsername(ctx context.Context, q *queries.Queries, d agents.Declared) error {
	taken, err := q.UsernameTaken(ctx, d.Name)
	if err != nil {
		return fmt.Errorf("finding whether %s is taken: %w", d.Name, err)
	}
	if taken {
		return refused(d.Line, fmt.Sprintf("agent %s: the username %s is another's, a person's or an agent's; name the agent otherwise", d.Name, d.Name))
	}
	return nil
}

// retireAgents retires the repository's agents main's file no longer declares, those but names, which frees their
// usernames, and cancels their active tasks.
func retireAgents(ctx context.Context, q *queries.Queries, orgID uuid.UUID, push git.Push, names []string) error {
	retired, err := q.RetireRepositoryAgents(ctx, &push.RepoID, names)
	if err != nil {
		return fmt.Errorf("retiring the agents %s's file no longer declares: %w", git.DefaultBranch, err)
	}
	if err := q.FreeUsernames(ctx, retired); err != nil {
		return fmt.Errorf("freeing the retired agents' usernames: %w", err)
	}
	for _, id := range retired {
		if err := orgEvent(ctx, q, &orgID, push.PusherID, "agent.retired", id, map[string]any{"repository": push.RepoID}); err != nil {
			return err
		}
	}
	if len(retired) == 0 {
		return nil
	}
	cancelled, err := q.CancelAgentTasks(ctx, reasonRetired, retired)
	if err != nil {
		return fmt.Errorf("cancelling the retired agents' tasks: %w", err)
	}
	for _, t := range cancelled {
		if err := orgEvent(ctx, q, &orgID, push.PusherID, "task.cancelled", t.ID, map[string]any{"number": t.Number}); err != nil {
			return err
		}
	}
	return nil
}
