package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/mirrors"
)

// The rulesets Protect keeps on a mirror's repository, one for its branches and one for its tags, found again by name.
const (
	BranchRuleset = "Cobranch mirror: branches"
	TagRuleset    = "Cobranch mirror: tags"
)

// What Protect names of a protection it found removed or loosened, in the sentence that says so.
const (
	loosenedBranches   = "the ruleset on branches"
	loosenedTags       = "the ruleset on tags"
	loosenedVisibility = "the repository's privacy"
)

// The refusals of a protection a mirror's operator or its repository's owner acts on.
var (
	errNoAdministration = &mirrors.GitHubError{Message: "The installation's GitHub App may not administer the repository, so it can't keep it " +
		"read-only: its operator grants the App Administration read and write, and the repository's owner accepts it."}
	errNoRulesets = &mirrors.GitHubError{Message: "GitHub keeps rulesets on a private repository only on a paid plan, so anyone with write " +
		"access can still push to it: its owner upgrades the plan, or a public mirror needs none."}
)

// Protect sets the repository, through the installation, as want says, and keeps two rulesets on it, on every branch
// and on every tag, that refuse creations, updates and deletions to all but the App. It turns GitHub Actions, issues,
// the wiki and projects off. It names what of the protection it found someone had removed or loosened: a ruleset, or
// the privacy of a repository want makes private, each of which it set back. It fails with mirrors.ErrGitHubNotInstalled
// when the installation no longer covers the repository, and a *mirrors.GitHubError when GitHub refuses a protection.
func (c *Client) Protect(ctx context.Context, app mirrors.GitHubApp, installationID, repositoryID int64, want mirrors.GitHubProtection) (_ []string, err error) {
	ctx, span := tracer.Start(ctx, "github.Client.Protect", trace.WithAttributes(installationAttr(installationID), repositoryIDAttr(repositoryID)))
	defer span.End()
	defer func() { record(span, err) }()
	defer func() { err = gitHubRefusal(err) }()
	p, repo, err := c.protector(ctx, app, installationID, repositoryID)
	if err != nil {
		return nil, err
	}
	var loosened []string
	if err := p.settings(ctx, repo, want); err != nil {
		return nil, err
	}
	if want.Private && !repo.Private {
		loosened = append(loosened, loosenedVisibility)
	}
	for _, r := range []struct{ name, target, loosened string }{{BranchRuleset, "branch", loosenedBranches}, {TagRuleset, "tag", loosenedTags}} {
		set, err := p.ruleset(ctx, r.name, r.target, want.Private || repo.Private)
		if err != nil {
			return nil, err
		}
		if set {
			loosened = append(loosened, r.loosened)
		}
	}
	return loosened, p.actionsOff(ctx)
}

// Release lets the repository of a deleted mirror go, through the installation: it deletes the rulesets Protect keeps
// there, so that its owner may write there again, and stops it saying the description and homepage release names, while
// it still does. With release.Archived, it says release.ArchivedDescription instead and is archived, read-only to
// everyone. A repository archived already is left as it is. It fails as Protect does.
func (c *Client) Release(ctx context.Context, app mirrors.GitHubApp, installationID, repositoryID int64, release mirrors.GitHubRelease) (err error) {
	ctx, span := tracer.Start(ctx, "github.Client.Release", trace.WithAttributes(installationAttr(installationID), repositoryIDAttr(repositoryID),
		attribute.Bool("cobranch.github.repository.archived", release.Archived)))
	defer span.End()
	defer func() { record(span, err) }()
	defer func() { err = gitHubRefusal(err) }()
	p, repo, err := c.protector(ctx, app, installationID, repositoryID)
	if err != nil || repo.Archived {
		return err
	}
	if err := p.dropRulesets(ctx, repo.Private); err != nil {
		return err
	}
	change := map[string]any{}
	switch {
	case release.Archived:
		change["description"] = release.ArchivedDescription
	case says(repo.Description, release.Description):
		change["description"] = ""
	}
	if says(repo.Homepage, release.Homepage) {
		change["homepage"] = ""
	}
	if len(change) > 0 {
		if err := p.do(ctx, http.MethodPatch, p.repo, change, nil, "setting the repository"); err != nil {
			return err
		}
	}
	if !release.Archived {
		return nil
	}
	return p.do(ctx, http.MethodPatch, p.repo, map[string]bool{"archived": true}, nil, "archiving the repository")
}

// says reports whether field, as GitHub answers it, is text, which isn't empty.
func says(field *string, text string) bool {
	return text != "" && field != nil && *field == text
}

// gitHubRefusal is err, but a refusal of GitHub's that is neither the App's permissions nor its installation, which
// becomes the *mirrors.GitHubError that says what GitHub refused.
func gitHubRefusal(err error) error {
	var refused *forbidden
	if errors.As(err, &refused) {
		return &mirrors.GitHubError{Message: "GitHub refused " + refused.what + ": " + refused.message}
	}
	return err
}

// protector is a protector for the repository, through the installation, with its token, and the repository's
// settings as it read them.
func (c *Client) protector(ctx context.Context, app mirrors.GitHubApp, installationID, repositoryID int64) (protector, repositorySettings, error) {
	token, err := c.installationToken(ctx, app, installationID, map[string]any{"repository_ids": []int64{repositoryID},
		"permissions": map[string]string{"administration": "write", "metadata": "read"}})
	if err != nil {
		return protector{}, repositorySettings{}, err
	}
	p := protector{c: c, auth: "Bearer " + token, appID: app.ID}
	var repo repositorySettings
	if err := p.do(ctx, http.MethodGet, "/repositories/"+strconv.FormatInt(repositoryID, 10), nil, &repo, "reading the repository"); err != nil {
		return protector{}, repositorySettings{}, err
	}
	owner, name, _ := strings.Cut(repo.FullName, "/")
	p.repo = "/repos/" + path(owner, name)
	return p, repo, nil
}

// protector calls GitHub with an installation's token for one repository, at repo, its path in GitHub's API.
type protector struct {
	c     *Client
	auth  string
	appID int64
	repo  string
}

// repositorySettings is what Protect reads of a repository and sets.
type repositorySettings struct {
	FullName      string  `json:"full_name"`
	Private       bool    `json:"private"`
	DefaultBranch string  `json:"default_branch"`
	HasIssues     bool    `json:"has_issues"`
	HasWiki       bool    `json:"has_wiki"`
	HasProjects   bool    `json:"has_projects"`
	Description   *string `json:"description"`
	Homepage      *string `json:"homepage"`
	Archived      bool    `json:"archived"`
}

// settings changes what of repo differs from what a mirror's repository is set to: the default branch, its privacy,
// issues, the wiki and projects off, and where it lives.
func (p protector) settings(ctx context.Context, repo repositorySettings, want mirrors.GitHubProtection) error {
	change := map[string]any{}
	if want.DefaultBranch != "" && repo.DefaultBranch != want.DefaultBranch {
		change["default_branch"] = want.DefaultBranch
	}
	if want.Private && !repo.Private {
		change["private"] = true
	}
	for key, on := range map[string]bool{"has_issues": repo.HasIssues, "has_wiki": repo.HasWiki, "has_projects": repo.HasProjects} {
		if on {
			change[key] = false
		}
	}
	if want.Description != "" && (repo.Description == nil || *repo.Description != want.Description) {
		change["description"] = want.Description
	}
	if want.Homepage != "" && (repo.Homepage == nil || *repo.Homepage != want.Homepage) {
		change["homepage"] = want.Homepage
	}
	if len(change) == 0 {
		return nil
	}
	return p.do(ctx, http.MethodPatch, p.repo, change, nil, "setting the repository")
}

// ruleset is a repository ruleset, as GitHub reads and writes it.
type ruleset struct {
	ID           int64         `json:"id,omitempty"`
	Name         string        `json:"name"`
	Target       string        `json:"target"`
	SourceType   string        `json:"source_type,omitempty"`
	Enforcement  string        `json:"enforcement"`
	BypassActors []bypassActor `json:"bypass_actors"`
	Conditions   struct {
		RefName struct {
			Include []string `json:"include"`
			Exclude []string `json:"exclude"`
		} `json:"ref_name"`
	} `json:"conditions"`
	Rules []rule `json:"rules"`
}

// bypassActor is who a ruleset lets through.
type bypassActor struct {
	ActorID    int64  `json:"actor_id"`
	ActorType  string `json:"actor_type"`
	BypassMode string `json:"bypass_mode"`
}

// rule is a rule of a ruleset: its type, and for an update, whether it lets a fork's branch be synced from GitHub.
type rule struct {
	Type       string `json:"type"`
	Parameters *struct {
		UpdateAllowsFetchAndMerge bool `json:"update_allows_fetch_and_merge"`
	} `json:"parameters,omitempty"`
}

// wanted is the ruleset named name on target, every ref of it, that refuses creations, updates and deletions to all
// but the App.
func (p protector) wanted(name, target string) ruleset {
	r := ruleset{Name: name, Target: target, Enforcement: "active",
		BypassActors: []bypassActor{{ActorID: p.appID, ActorType: "Integration", BypassMode: "always"}},
		Rules:        []rule{{Type: "creation"}, {Type: "update"}, {Type: "deletion"}}}
	r.Conditions.RefName.Include, r.Conditions.RefName.Exclude = []string{"~ALL"}, []string{}
	return r
}

// whole reports whether found refuses at least what want does, to as many, on as many refs.
func whole(found, want ruleset) bool {
	types := map[string]bool{}
	for _, r := range found.Rules {
		types[r.Type] = r.Type != "update" || r.Parameters == nil || !r.Parameters.UpdateAllowsFetchAndMerge
	}
	return found.Enforcement == want.Enforcement && found.Target == want.Target && slices.Equal(found.BypassActors, want.BypassActors) &&
		slices.Equal(found.Conditions.RefName.Include, want.Conditions.RefName.Include) && len(found.Conditions.RefName.Exclude) == 0 &&
		types["creation"] && types["update"] && types["deletion"]
}

// ruleset keeps the ruleset named name on target whole, and reports whether it set it, having found it missing or
// loosened. On a private repository, a refusal GitHub gives for its plan is errNoRulesets.
func (p protector) ruleset(ctx context.Context, name, target string, private bool) (bool, error) {
	want := p.wanted(name, target)
	var listed []ruleset
	if err := p.rulesetCall(ctx, http.MethodGet, p.repo+"/rulesets?includes_parents=false&per_page=100", nil, &listed, private); err != nil {
		return false, err
	}
	i := slices.IndexFunc(listed, func(r ruleset) bool { return r.Name == name && r.SourceType == "Repository" })
	if i < 0 {
		return true, p.rulesetCall(ctx, http.MethodPost, p.repo+"/rulesets", want, nil, private)
	}
	at := p.repo + "/rulesets/" + strconv.FormatInt(listed[i].ID, 10)
	var found ruleset
	if err := p.rulesetCall(ctx, http.MethodGet, at, nil, &found, private); err != nil {
		return false, err
	}
	if whole(found, want) {
		return false, nil
	}
	return true, p.rulesetCall(ctx, http.MethodPut, at, want, nil, private)
}

// dropRulesets deletes the rulesets Protect keeps on the repository, and nobody else's. A private repository on a plan
// without rulesets holds none, and one deleted meanwhile is gone already.
func (p protector) dropRulesets(ctx context.Context, private bool) error {
	var listed []ruleset
	err := p.rulesetCall(ctx, http.MethodGet, p.repo+"/rulesets?includes_parents=false&per_page=100", nil, &listed, private)
	switch {
	case errors.Is(err, errNoRulesets):
		return nil
	case err != nil:
		return err
	}
	for _, r := range listed {
		if (r.Name != BranchRuleset && r.Name != TagRuleset) || r.SourceType != "Repository" {
			continue
		}
		status, message, err := p.send(ctx, http.MethodDelete, p.repo+"/rulesets/"+strconv.FormatInt(r.ID, 10), nil, nil)
		switch {
		case err != nil:
			return err
		case status != http.StatusNoContent && status != http.StatusNotFound:
			return p.refused(status, message, "deleting the repository's rulesets")
		}
	}
	return nil
}

// rulesetCall is do for a call on rulesets, which GitHub refuses on a private repository of a free plan.
func (p protector) rulesetCall(ctx context.Context, method, at string, body, out any, private bool) error {
	err := p.do(ctx, method, at, body, out, "keeping the repository's rulesets")
	var refused *forbidden
	if private && errors.As(err, &refused) {
		return errNoRulesets
	}
	return err
}

// actionsOff turns GitHub Actions off on the repository, unless they are already: a mirror's workflows would
// otherwise run on GitHub for every sync. An organization's policy that decides for its repositories leaves them.
func (p protector) actionsOff(ctx context.Context) error {
	var permissions struct {
		Enabled bool `json:"enabled"`
	}
	if err := p.do(ctx, http.MethodGet, p.repo+"/actions/permissions", nil, &permissions, "reading the repository's Actions"); err != nil || !permissions.Enabled {
		return err
	}
	status, message, err := p.send(ctx, http.MethodPut, p.repo+"/actions/permissions", map[string]bool{"enabled": false}, nil)
	switch {
	case err != nil:
		return err
	case status == http.StatusNoContent, status == http.StatusConflict:
		return nil
	}
	return p.refused(status, message, "turning the repository's Actions off")
}

// forbidden is a 403 GitHub answered to what, with its message, other than for the App's permissions: a plan's limit,
// or an organization's policy.
type forbidden struct{ what, message string }

func (e *forbidden) Error() string { return "GitHub refused " + e.what + ": " + e.message }

// do sends method on at, with body as JSON, and decodes a 2xx answer into out; otherwise it fails as refused says.
func (p protector) do(ctx context.Context, method, at string, body, out any, what string) error {
	status, message, err := p.send(ctx, method, at, body, out)
	if err != nil || status/100 == 2 {
		return err
	}
	return p.refused(status, message, what)
}

// send sends method on at, with body as JSON, decodes a 2xx answer into out, and answers the status, and the message
// of a refusal.
func (p protector) send(ctx context.Context, method, at string, body, out any) (int, string, error) {
	r := request{method: method, url: p.c.api + at, auth: p.auth}
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return 0, "", fmt.Errorf("encoding %s %s: %w", method, at, err)
		}
		r.body = encoded
	}
	var answer json.RawMessage
	status, err := p.c.call(ctx, r, &answer)
	if err != nil {
		return 0, "", err
	}
	if status/100 != 2 {
		var refusal struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(answer, &refusal) // a refusal without a message is named by its status
		return status, refusal.Message, nil
	}
	if out != nil && len(answer) > 0 {
		if err := json.Unmarshal(answer, out); err != nil {
			return 0, "", fmt.Errorf("reading GitHub's answer to %s %s: %w", method, at, err)
		}
	}
	return status, "", nil
}

// refused is a protection call GitHub refused with status and message: the installation no longer covering the
// repository, the App without Administration, any other 403, or what Client.refused makes of the rest.
func (p protector) refused(status int, message, what string) error {
	switch {
	case status == http.StatusNotFound:
		return mirrors.ErrGitHubNotInstalled
	case status == http.StatusForbidden && strings.Contains(message, "not accessible by integration"):
		return errNoAdministration
	case status == http.StatusForbidden:
		return &forbidden{what: what, message: message}
	}
	return p.c.refused(status, what)
}

func repositoryIDAttr(id int64) attribute.KeyValue {
	return attribute.Int64("cobranch.github.repository.id", id)
}
