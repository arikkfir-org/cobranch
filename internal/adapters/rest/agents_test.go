package rest

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/agents/agentstest"
	"cobranch.dev/internal/services/auth"
)

// addAgents gives the fixture the agents' service, which knows the providers anthropic and openai, with Olivia's agent
// Scout and the built-in Reviewer, Scout's tasks: 1 by Max anywhere, 2 by Olivia on website's feature/login, which Max
// doesn't read, and 3 by Max, succeeded; and the secrets providerKey of Acme's and deployKey of website's.
func (f *orgFixture) addAgents(t *testing.T) {
	t.Helper()
	f.agentStore = agentstest.NewStore()
	f.agentStore.Now = now
	for _, v := range []auth.Authentication{f.olivia, f.max, f.nia} {
		f.agentStore.Names[v.User.ID] = v.User.DisplayName
	}
	f.agentStore.Repos[f.website.ID] = agentstest.Repository{Org: f.acme.ID, Slug: "website"}
	f.agentStore.OrgSlugs[f.acme.ID] = "acme"
	f.agentStore.Branches[uuid.New()] = agentstest.Branch{Repo: f.website.ID, Name: "feature/login"}
	f.agents = agents.NewService(f.agentStore, auth.NewAuthorizer(f.store)).WithProviders("anthropic", "openai")
	f.providerKey, f.deployKey = f.agentStore.AddSecret(f.acme.ID, uuid.Nil, "anthropic-key"), f.agentStore.AddSecret(f.acme.ID, f.website.ID, "deploy-key")
	f.scout = f.agentStore.AddAgent(agents.Agent{OrgID: f.acme.ID, Name: "Scout", Instructions: "Be brief.", CreatedBy: &agents.Principal{ID: f.olivia.User.ID, DisplayName: "Olivia"}})
	f.agentStore.AddAgent(agents.Agent{OrgID: f.acme.ID, Name: "Reviewer", BuiltIn: true})
	for _, a := range []struct {
		by *auth.Authentication
		in agents.TaskInput
	}{
		{&f.max, agents.TaskInput{Title: "Tidy up"}},
		{&f.olivia, agents.TaskInput{Title: "Fix the login", RepoID: f.website.ID, Branch: "feature/login"}},
		{&f.max, agents.TaskInput{Title: "Done already"}},
	} {
		if _, err := f.agents.Assign(t.Context(), a.by.User, f.acme.ID, f.scout.ID, a.in); err != nil {
			t.Fatal(err)
		}
	}
	f.agentStore.SetState(f.acme.ID, 3, agents.TaskSucceeded)
}

// loginBranch is the ID of website's branch feature/login, which Scout's task 2 works on.
func loginBranch(f *orgFixture) uuid.UUID {
	for id := range f.agentStore.Branches {
		return id
	}
	return uuid.Nil
}

func scoutPath(f *orgFixture) string { return "/v1/orgs/acme/agents/" + f.scout.ID.String() }

func matchHeader(tag string) http.Header { return http.Header{"If-Match": {tag}} }

// held is a header that names, in If-None-Match, the ETag that viewer reads at path.
func held(viewer func(*orgFixture) *auth.Authentication, path func(*orgFixture) string) func(*orgFixture) http.Header {
	return func(f *orgFixture) http.Header {
		return http.Header{"If-None-Match": {f.call(viewer(f), "GET", path(f), "").Header().Get("Etag")}}
	}
}

func TestAgents(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "list", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme/agents"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[struct{ Agents []Agent }](t, body)
				if len(got.Agents) != 2 || got.Agents[0].Name != "Reviewer" || !got.Agents[0].BuiltIn || got.Agents[1].Name != "Scout" ||
					got.Agents[1].CreatedBy == nil || got.Agents[1].CreatedBy.DisplayName != "Olivia" || got.Agents[1].Grants == nil {
					t.Errorf("agents = %s", body)
				}
			}},
		{name: "list as an outsider", viewer: nia, method: "GET", path: fixed("/v1/orgs/acme/agents"), wantStatus: 404, wantCode: "organization.not_found"},
		{name: "create", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/agents"),
			body: `{"name":"Helper","description":"Helps","grants":[{"roleID":"` + auth.RoleMember.String() + `"}]}`, wantStatus: 201, wantTag: `"1-`,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				a := decode[Agent](t, body)
				if a.Name != "Helper" || a.Description != "Helps" || a.Version != 1 || len(a.Grants) != 1 || a.Grants[0].RoleName != "Member" || a.Grants[0].RepositoryID != nil {
					t.Errorf("agent = %s", body)
				}
			}},
		{name: "create with a name taken", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/agents"), body: `{"name":"scout"}`, wantStatus: 409, wantCode: "agent.name_taken"},
		{name: "create without a name", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/agents"), body: `{"name":" "}`, wantStatus: 400, wantCode: "agent.name_invalid"},
		{name: "create with a role beyond the creator's", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/agents"),
			body: `{"name":"Root","grants":[{"roleID":"` + auth.RoleOwner.String() + `"}]}`, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "create on a repository the creator doesn't read", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/agents"), wantStatus: 400, wantCode: "repository.invalid",
			bodyOf: func(f *orgFixture) string {
				return `{"name":"Peek","grants":[{"roleID":"` + auth.RoleReader.String() + `","repositoryID":"` + f.website.ID.String() + `"}]}`
			}},
		{name: "create as an outsider", viewer: nia, method: "POST", path: fixed("/v1/orgs/acme/agents"), body: `{"name":"Mine"}`, wantStatus: 404, wantCode: "organization.not_found"},
		{name: "get", viewer: maxim, method: "GET", path: scoutPath, wantStatus: 200, wantTag: `"1-`,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				if a := decode[Agent](t, body); a.Id != f.scout.ID || a.Name != "Scout" {
					t.Errorf("agent = %s", body)
				}
			}},
		{name: "get what the caller holds", viewer: maxim, method: "GET", path: scoutPath, headerFor: held(maxim, scoutPath), wantStatus: 304},
		{name: "get an agent not there", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme/agents/" + uuid.NewString()), wantStatus: 404, wantCode: "agent.not_found"},
		{name: "update", viewer: olivia, method: "PATCH", path: scoutPath, header: matchHeader(`"1"`), body: `{"name":"Seeker","instructions":"Look first."}`, wantStatus: 200,
			wantTag: `"2-`,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if a := decode[Agent](t, body); a.Name != "Seeker" || a.Instructions != "Look first." || a.Version != 2 {
					t.Errorf("agent = %s", body)
				}
			}},
		{name: "update without If-Match", viewer: olivia, method: "PATCH", path: scoutPath, body: `{"name":"Seeker"}`, wantStatus: 428, wantCode: "precondition.required"},
		{name: "update from a stale version", viewer: olivia, method: "PATCH", path: scoutPath, header: matchHeader(`"2"`), body: `{"name":"Seeker"}`, wantStatus: 412, wantCode: "precondition.failed"},
		{name: "update another's agent", viewer: maxim, method: "PATCH", path: scoutPath, header: matchHeader("*"), body: `{"name":"Mine"}`, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "delete", viewer: olivia, method: "DELETE", path: scoutPath, header: matchHeader("*"), wantStatus: 204,
			check: func(t *testing.T, f *orgFixture, _ []byte) {
				if _, err := f.agentStore.Agent(t.Context(), f.acme.ID, f.scout.ID); err == nil {
					t.Error("Scout is still there")
				}
			}},
		{name: "delete without If-Match", viewer: olivia, method: "DELETE", path: scoutPath, wantStatus: 428, wantCode: "precondition.required"},
		{name: "delete as a Member", viewer: maxim, method: "DELETE", path: scoutPath, header: matchHeader(`"1"`), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "delete a built-in agent", viewer: olivia, method: "DELETE", header: matchHeader("*"), wantStatus: 409, wantCode: "agent.built_in",
			path: func(f *orgFixture) string {
				list, _ := f.agentStore.Agents(t.Context(), f.acme.ID)
				return "/v1/orgs/acme/agents/" + list[0].ID.String()
			}},
	})
}

// scoutRoles gives Scout roles at Acme.
func scoutRoles(roleIDs ...uuid.UUID) func(f *orgFixture) {
	return func(f *orgFixture) {
		for _, id := range roleIDs {
			if err := f.agentStore.GrantRole(context.Background(), f.olivia.User.ID, f.acme.ID, f.scout.ID, id); err != nil {
				panic(err)
			}
		}
	}
}

// scoutHolds checks Scout's roles at Acme, by name in order.
func scoutHolds(want ...string) func(t *testing.T, f *orgFixture, _ []byte) {
	return func(t *testing.T, f *orgFixture, _ []byte) {
		a, err := f.agentStore.Agent(t.Context(), f.acme.ID, f.scout.ID)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, g := range a.Grants {
			if g.RepoID == uuid.Nil {
				names = append(names, g.RoleName)
			}
		}
		slices.Sort(names)
		if !slices.Equal(names, want) {
			t.Errorf("Scout's roles at Acme = %v, want %v", names, want)
		}
	}
}

func TestAgentRoles(t *testing.T) {
	t.Parallel()
	scoutRolesPath := func(f *orgFixture) string { return scoutPath(f) + "/roles" }
	scoutRolePath := func(role uuid.UUID) func(f *orgFixture) string {
		return func(f *orgFixture) string { return scoutPath(f) + "/roles/" + role.String() }
	}
	runOrgCases(t, []orgCase{
		{name: "grant", viewer: olivia, method: "POST", path: scoutRolesPath, before: scoutRoles(auth.RoleGuest),
			body: `{"roleID":"` + auth.RoleMember.String() + `"}`, wantStatus: 204, check: scoutHolds("Guest", "Member")},
		{name: "grant a role it holds", viewer: olivia, method: "POST", path: scoutRolesPath, before: scoutRoles(auth.RoleGuest),
			body: `{"roleID":"` + auth.RoleGuest.String() + `"}`, wantStatus: 409, wantCode: "grant.exists"},
		{name: "grant a repository's role", viewer: olivia, method: "POST", path: scoutRolesPath,
			body: `{"roleID":"` + auth.RoleReader.String() + `"}`, wantStatus: 400, wantCode: "role.invalid"},
		{name: "grant as a Member", viewer: maxim, method: "POST", path: scoutRolesPath,
			body: `{"roleID":"` + auth.RoleGuest.String() + `"}`, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "grant to an agent not there", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/agents/" + uuid.NewString() + "/roles"),
			body: `{"roleID":"` + auth.RoleGuest.String() + `"}`, wantStatus: 404, wantCode: "agent.not_found"},
		{name: "revoke", viewer: olivia, method: "DELETE", path: scoutRolePath(auth.RoleMember), before: scoutRoles(auth.RoleGuest, auth.RoleMember),
			wantStatus: 204, check: scoutHolds("Guest")},
		{name: "revoke the last role that reads Acme", viewer: olivia, method: "DELETE", path: scoutRolePath(auth.RoleGuest), before: scoutRoles(auth.RoleGuest),
			wantStatus: 409, wantCode: "agent.sees_organization", check: scoutHolds("Guest")},
		{name: "revoke a role it doesn't hold", viewer: olivia, method: "DELETE", path: scoutRolePath(auth.RoleMember), before: scoutRoles(auth.RoleGuest),
			wantStatus: 404, wantCode: "grant.not_found"},
		{name: "revoke as a Member", viewer: maxim, method: "DELETE", path: scoutRolePath(auth.RoleMember), before: scoutRoles(auth.RoleGuest, auth.RoleMember),
			wantStatus: 403, wantCode: "auth.forbidden", check: scoutHolds("Guest", "Member")},
	})
}

func TestAgentUsernames(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "create with a username", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/agents"), body: `{"name":"Helper","username":"Keeper"}`,
			wantStatus: 201, wantTag: `"1-`,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if a := decode[Agent](t, body); a.Username == nil || *a.Username != "keeper" {
					t.Errorf("agent = %s, want username keeper", body)
				}
			}},
		{name: "create with a username another holds", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/agents"), body: `{"name":"Helper","username":"scout"}`,
			wantStatus: 409, wantCode: "username.taken"},
		{name: "create with a reserved username", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/agents"), body: `{"name":"Helper","username":"system"}`,
			wantStatus: 400, wantCode: "username.reserved"},
		{name: "change its username", viewer: olivia, method: "PATCH", path: scoutPath, header: matchHeader(`"1"`), body: `{"username":"Ranger"}`,
			wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if a := decode[Agent](t, body); a.Username == nil || *a.Username != "ranger" || a.Name != "Scout" {
					t.Errorf("agent = %s, want Scout as ranger", body)
				}
			}},
		{name: "change its username to another's", viewer: olivia, method: "PATCH", path: scoutPath, header: matchHeader("*"), body: `{"username":"reviewer"}`,
			wantStatus: 409, wantCode: "username.taken"},
		{name: "change its username to one of the wrong shape", viewer: olivia, method: "PATCH", path: scoutPath, header: matchHeader("*"), body: `{"username":"-ranger"}`,
			wantStatus: 400, wantCode: "username.invalid"},
	})
}

func taskNumbers(t *testing.T, body []byte) []int64 {
	t.Helper()
	var out []int64
	for _, task := range decode[struct{ Tasks []Task }](t, body).Tasks {
		out = append(out, task.Number)
	}
	return out
}

func wantTasks(want ...int64) func(*testing.T, *orgFixture, []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		if got := taskNumbers(t, body); !slices.Equal(got, want) {
			t.Errorf("tasks = %v, want %v", got, want)
		}
	}
}

func TestTasks(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "list", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/tasks"), wantStatus: 200, check: wantTasks(3, 2, 1)},
		{name: "list leaves out repositories the viewer doesn't read", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme/tasks"), wantStatus: 200, check: wantTasks(3, 1)},
		{name: "list a page", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/tasks?state=queued&state=running&limit=1"), wantStatus: 200,
			wantHeader: http.Header{"Link": {`<?cursor=2&limit=1&state=queued&state=running>; rel="next"`}}, check: wantTasks(2)},
		{name: "list the next page", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/tasks?cursor=2&limit=1&state=queued"), wantStatus: 200, check: wantTasks(1)},
		{name: "list a repository's and an agent's", viewer: olivia, method: "GET", wantStatus: 200, check: wantTasks(2),
			path: func(f *orgFixture) string {
				return "/v1/orgs/acme/tasks?repositoryID=" + f.website.ID.String() + "&agent=" + f.scout.ID.String()
			}},
		{name: "list a branch's", viewer: olivia, method: "GET", wantStatus: 200, check: wantTasks(2),
			path: func(f *orgFixture) string { return "/v1/orgs/acme/tasks?branchID=" + loginBranch(f).String() }},
		{name: "list another branch's", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/tasks?branchID=0190b3a0-0000-7000-8000-000000000009"),
			wantStatus: 200, check: wantTasks()},
		{name: "list a state not there", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/tasks?state=lost"), wantStatus: 400},
		{name: "list from a bad cursor", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/tasks?cursor=x"), wantStatus: 400, wantCode: "cursor.invalid"},
		{name: "list as an outsider", viewer: nia, method: "GET", path: fixed("/v1/orgs/acme/tasks"), wantStatus: 404, wantCode: "organization.not_found"},
	})
}

func TestTaskChanges(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "assign", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/tasks"), wantStatus: 201,
			wantTag: `"1-`, wantHeader: http.Header{"Location": {"/v1/orgs/acme/tasks/4"}},
			bodyOf: func(f *orgFixture) string {
				return `{"agentID":"` + f.scout.ID.String() + `","title":"Write the notes","instructions":"Short ones."}`
			},
			check: func(t *testing.T, f *orgFixture, body []byte) {
				task := decode[Task](t, body)
				if task.Number != 4 || task.State != "queued" || task.Kind != "assigned" || task.AssignedBy == nil || task.AssignedBy.Id != f.max.User.ID ||
					task.Agent.Id != f.scout.ID || task.RepositoryID != nil || task.StartedAt != nil {
					t.Errorf("task = %s", body)
				}
			}},
		{name: "assign on a branch", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/tasks"), wantStatus: 201,
			bodyOf: func(f *orgFixture) string {
				return `{"agentID":"` + f.scout.ID.String() + `","title":"Fix it","repositoryID":"` + f.website.ID.String() + `","branch":"refs/heads/feature/login"}`
			},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if task := decode[Task](t, body); task.Branch == nil || *task.Branch != "feature/login" || task.RepositorySlug == nil || *task.RepositorySlug != "website" {
					t.Errorf("task = %s", body)
				}
			}},
		{name: "assign on a repository the assigner doesn't read", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/tasks"), wantStatus: 400, wantCode: "repository.invalid",
			bodyOf: func(f *orgFixture) string {
				return `{"agentID":"` + f.scout.ID.String() + `","title":"Peek","repositoryID":"` + f.website.ID.String() + `"}`
			}},
		{name: "assign to an agent not there", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/tasks"), wantStatus: 400, wantCode: "agent.invalid",
			body: `{"agentID":"` + uuid.NewString() + `","title":"Lost"}`},
		{name: "assign as an outsider", viewer: nia, method: "POST", path: fixed("/v1/orgs/acme/tasks"), wantStatus: 404, wantCode: "organization.not_found",
			bodyOf: func(f *orgFixture) string { return `{"agentID":"` + f.scout.ID.String() + `","title":"Mine"}` }},
		{name: "get", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/tasks/2"), wantStatus: 200, wantTag: `"1-`,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				if task := decode[Task](t, body); task.Number != 2 || task.Title != "Fix the login" || task.RepositoryID == nil || *task.RepositoryID != f.website.ID {
					t.Errorf("task = %s", body)
				}
			}},
		{name: "get what the caller holds", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/tasks/2"), headerFor: held(olivia, fixed("/v1/orgs/acme/tasks/2")), wantStatus: 304},
		{name: "get on a repository the viewer doesn't read", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme/tasks/2"), wantStatus: 404, wantCode: "task.not_found"},
		{name: "cancel", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/tasks/1/cancel"), wantStatus: 200, wantTag: `"2-`,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				task := decode[Task](t, body)
				if task.State != "cancelled" || task.CancelledBy == nil || task.CancelledBy.Id != f.max.User.ID || task.EndedAt == nil {
					t.Errorf("task = %s", body)
				}
			}},
		{name: "cancel from a stale version", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/tasks/1/cancel"), header: matchHeader(`"2"`), wantStatus: 412, wantCode: "precondition.failed"},
		{name: "cancel one that ended", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/tasks/3/cancel"), wantStatus: 409, wantCode: "task.ended"},
		{name: "cancel on a repository the viewer doesn't read", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/tasks/2/cancel"), wantStatus: 404, wantCode: "task.not_found"},
	})
}

// TestTaskCommit checks that a task answers the commit it works at, such as a review task's head, and leaves sha out
// for none.
func TestTaskCommit(t *testing.T) {
	t.Parallel()
	head := "0123456789abcdef0123456789abcdef01234567"
	for _, tt := range []struct {
		name string
		sha  string
		want *string
	}{
		{name: "a review task at its head", sha: head, want: &head},
		{name: "a task at no commit"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := task(agents.Task{Kind: agents.KindReview, SHA: tt.sha}).Sha
			if (got == nil) != (tt.want == nil) || got != nil && *got != *tt.want {
				t.Errorf("sha = %v, want %v", got, tt.want)
			}
		})
	}
}

// addChecker gives website the agent checker, which its main /cobranch.yaml declares.
func addChecker(f *orgFixture) {
	f.agentStore.AddAgent(agents.Agent{ID: checkerID, OrgID: f.acme.ID, RepoID: f.website.ID, RepoSlug: "website", Name: "checker",
		Permissions: []string{"repo.read"}, Line: 4})
}

var checkerID = uuid.MustParse("00000000-0000-7000-8000-00000000c4ec")

func checkerPath(*orgFixture) string { return "/v1/orgs/acme/agents/" + checkerID.String() }

// TestTaskRun checks that a job's task answers the number of the run it is, and leaves run out for any other.
func TestTaskRun(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		task agents.Task
		want int64
	}{
		{name: "a job's task", task: agents.Task{Kind: agents.KindJob, RunID: uuid.New(), RunNumber: 4}, want: 4},
		{name: "a job's task whose run is gone", task: agents.Task{Kind: agents.KindJob}},
		{name: "an assigned task", task: agents.Task{Kind: agents.KindAssigned}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := task(tt.task).Run
			if (got == nil) != (tt.want == 0) || got != nil && *got != tt.want {
				t.Errorf("run = %v, want %d", got, tt.want)
			}
		})
	}
}

func TestRepositoryAgents(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "listed to a reader of its repository", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/agents"), before: addChecker, wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				list := decode[struct{ Agents []Agent }](t, body).Agents
				i := slices.IndexFunc(list, func(a Agent) bool { return a.Id == checkerID })
				if i < 0 || list[i].RepositoryID == nil || *list[i].RepositoryID != f.website.ID || *list[i].RepositorySlug != "website" ||
					!slices.Equal(*list[i].Permissions, []string{"repo.read"}) || *list[i].Line != 4 || list[i].RetiredAt != nil {
					t.Errorf("agents = %s", body)
				}
			}},
		{name: "hidden from one who doesn't read it", viewer: maxim, method: "GET", path: checkerPath, before: addChecker, wantStatus: 404, wantCode: "agent.not_found"},
		{name: "not renamed", viewer: olivia, method: "PATCH", path: checkerPath, before: addChecker, header: matchHeader("*"), body: `{"name":"checked"}`,
			wantStatus: 409, wantCode: "agent.declared"},
		{name: "not given an image", viewer: olivia, method: "PUT", path: func(f *orgFixture) string { return checkerPath(f) + "/image" }, before: addChecker,
			header: matchHeader("*"), body: `{"image":"python:3.14.0"}`, wantStatus: 409, wantCode: "agent.declared"},
		{name: "not deleted", viewer: olivia, method: "DELETE", path: checkerPath, before: addChecker, header: matchHeader("*"), wantStatus: 409, wantCode: "agent.declared"},
		{name: "assigned nowhere", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/tasks"), before: addChecker,
			body: `{"agentID":"` + checkerID.String() + `","title":"Check"}`, wantStatus: 400, wantCode: "agent.elsewhere"},
	})
}
