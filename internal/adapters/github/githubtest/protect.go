package githubtest

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// Ruleset is a repository's ruleset, as GitHub reads and writes it.
type Ruleset struct {
	ID           int64         `json:"id"`
	Name         string        `json:"name"`
	Target       string        `json:"target"`
	SourceType   string        `json:"source_type"`
	Enforcement  string        `json:"enforcement"`
	BypassActors []BypassActor `json:"bypass_actors"`
	Conditions   Conditions    `json:"conditions"`
	Rules        []Rule        `json:"rules"`
}

// BypassActor is who a ruleset lets through.
type BypassActor struct {
	ActorID    int64  `json:"actor_id"`
	ActorType  string `json:"actor_type"`
	BypassMode string `json:"bypass_mode"`
}

// Conditions are the refs a ruleset applies to.
type Conditions struct {
	RefName struct {
		Include []string `json:"include"`
		Exclude []string `json:"exclude"`
	} `json:"ref_name"`
}

// Rule is a rule of a ruleset.
type Rule struct {
	Type       string          `json:"type"`
	Parameters json.RawMessage `json:"parameters,omitempty"`
}

// levels orders what a permission grants.
var levels = map[string]int{"read": 1, "write": 2}

// granted reports whether the installation grants what asked asks of each permission.
func granted(inst *Installation, asked map[string]string) bool {
	if inst.Permissions == nil {
		return true
	}
	for permission, level := range asked {
		if levels[inst.Permissions[permission]] < levels[level] {
			return false
		}
	}
	return true
}

// handleProtection serves what the App protects a repository with: its settings, its rulesets and its Actions.
func (s *Server) handleProtection(mux *http.ServeMux) {
	mux.HandleFunc("GET /repositories/{id}", s.repositoryByID)
	mux.HandleFunc("PATCH /repos/{owner}/{name}", s.administered(s.patchRepository))
	mux.HandleFunc("GET /repos/{owner}/{name}/rulesets", s.administered(s.rulesets))
	mux.HandleFunc("POST /repos/{owner}/{name}/rulesets", s.administered(s.createRuleset))
	mux.HandleFunc("GET /repos/{owner}/{name}/rulesets/{id}", s.administered(s.ruleset))
	mux.HandleFunc("PUT /repos/{owner}/{name}/rulesets/{id}", s.administered(s.updateRuleset))
	mux.HandleFunc("DELETE /repos/{owner}/{name}/rulesets/{id}", s.administered(s.deleteRuleset))
	mux.HandleFunc("GET /repos/{owner}/{name}/actions/permissions", s.administered(s.actions))
	mux.HandleFunc("PUT /repos/{owner}/{name}/actions/permissions", s.administered(s.setActions))
}

// repositoryByID answers the repository the request's token reaches by its number, with its settings.
func (s *Server) repositoryByID(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64) // a number that isn't one reaches nothing
	reached := s.Tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	for fullName, repo := range s.Repositories {
		if repo.ID == id && slices.Contains(reached[min(1, len(reached)):], id) {
			answer(w, http.StatusOK, map[string]any{"id": repo.ID, "full_name": fullName, "private": repo.Private, "default_branch": repo.DefaultBranch,
				"has_issues": repo.HasIssues, "has_wiki": repo.HasWiki, "has_projects": repo.HasProjects, "description": repo.Description,
				"homepage": repo.Homepage, "archived": repo.Archived})
			return
		}
	}
	answer(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
}

// administered serves handle for a token that reaches the repository and may administer it.
func (s *Server) administered(handle func(http.ResponseWriter, *http.Request, *Repository)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, repo := s.reachable(r)
		if repo == nil {
			answer(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
			return
		}
		want := "read"
		if r.Method != http.MethodGet {
			want = "write"
		}
		if levels[s.TokenPermissions[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]["administration"]] < levels[want] {
			answer(w, http.StatusForbidden, map[string]string{"message": "Resource not accessible by integration"})
			return
		}
		handle(w, r, repo)
	}
}

func (s *Server) patchRepository(w http.ResponseWriter, r *http.Request, repo *Repository) {
	var change struct {
		DefaultBranch *string `json:"default_branch"`
		Private       *bool   `json:"private"`
		HasIssues     *bool   `json:"has_issues"`
		HasWiki       *bool   `json:"has_wiki"`
		HasProjects   *bool   `json:"has_projects"`
		Description   *string `json:"description"`
		Homepage      *string `json:"homepage"`
		Archived      *bool   `json:"archived"`
	}
	if err := json.NewDecoder(r.Body).Decode(&change); err != nil {
		answer(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
		return
	}
	if repo.Archived && (change.Archived == nil || *change.Archived) {
		answer(w, http.StatusForbidden, map[string]string{"message": "Repository was archived so is read-only."})
		return
	}
	for field, value := range map[*string]*string{&repo.DefaultBranch: change.DefaultBranch, &repo.Description: change.Description, &repo.Homepage: change.Homepage} {
		if value != nil {
			*field = *value
		}
	}
	for field, value := range map[*bool]*bool{&repo.Private: change.Private, &repo.HasIssues: change.HasIssues, &repo.HasWiki: change.HasWiki,
		&repo.HasProjects: change.HasProjects, &repo.Archived: change.Archived} {
		if value != nil {
			*field = *value
		}
	}
	repo.Patches++
	answer(w, http.StatusOK, map[string]any{"id": repo.ID})
}

// noRulesets refuses a call on the rulesets of a repository whose plan has none, as GitHub does.
func noRulesets(w http.ResponseWriter, repo *Repository) bool {
	if repo.NoRulesets {
		answer(w, http.StatusForbidden, map[string]string{"message": "Upgrade to GitHub Pro or make this repository public to enable this feature."})
	}
	return repo.NoRulesets
}

func (s *Server) rulesets(w http.ResponseWriter, _ *http.Request, repo *Repository) {
	if noRulesets(w, repo) {
		return
	}
	out := []map[string]any{}
	for _, id := range slices.Sorted(maps.Keys(repo.Rulesets)) {
		rs := repo.Rulesets[id]
		out = append(out, map[string]any{"id": rs.ID, "name": rs.Name, "target": rs.Target, "source_type": rs.SourceType, "enforcement": rs.Enforcement})
	}
	answer(w, http.StatusOK, out)
}

func (s *Server) createRuleset(w http.ResponseWriter, r *http.Request, repo *Repository) {
	if noRulesets(w, repo) {
		return
	}
	var rs Ruleset
	if err := json.NewDecoder(r.Body).Decode(&rs); err != nil {
		answer(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
		return
	}
	for _, other := range repo.Rulesets {
		if other.Name == rs.Name {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"message": "Name must be unique"})
			return
		}
	}
	rs.ID, rs.SourceType = 100, "Repository" // the first hundred no ruleset holds, so the IDs are those a test names
	for repo.Rulesets[rs.ID] != nil {
		rs.ID += 100
	}
	repo.Rulesets[rs.ID] = &rs
	answer(w, http.StatusCreated, rs)
}

// rulesetOf is the repository's ruleset the request names, or nil once it answered that it has none.
func rulesetOf(w http.ResponseWriter, r *http.Request, repo *Repository) *Ruleset {
	if noRulesets(w, repo) {
		return nil
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64) // a number that isn't one names none
	rs, ok := repo.Rulesets[id]
	if !ok {
		answer(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return nil
	}
	return rs
}

func (s *Server) ruleset(w http.ResponseWriter, r *http.Request, repo *Repository) {
	if rs := rulesetOf(w, r, repo); rs != nil {
		answer(w, http.StatusOK, rs)
	}
}

func (s *Server) updateRuleset(w http.ResponseWriter, r *http.Request, repo *Repository) {
	rs := rulesetOf(w, r, repo)
	if rs == nil {
		return
	}
	updated := Ruleset{ID: rs.ID, SourceType: rs.SourceType}
	if err := json.NewDecoder(r.Body).Decode(&updated); err != nil {
		answer(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
		return
	}
	updated.ID, updated.SourceType = rs.ID, rs.SourceType
	*rs = updated
	answer(w, http.StatusOK, rs)
}

func (s *Server) deleteRuleset(w http.ResponseWriter, r *http.Request, repo *Repository) {
	if rs := rulesetOf(w, r, repo); rs != nil {
		delete(repo.Rulesets, rs.ID)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) actions(w http.ResponseWriter, _ *http.Request, repo *Repository) {
	answer(w, http.StatusOK, map[string]any{"enabled": repo.ActionsEnabled})
}

func (s *Server) setActions(w http.ResponseWriter, r *http.Request, repo *Repository) {
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		answer(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
		return
	}
	repo.ActionsEnabled = body.Enabled
	w.WriteHeader(http.StatusNoContent)
}
