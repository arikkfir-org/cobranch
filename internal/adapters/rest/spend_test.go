package rest

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
)

// wantModel checks that the answer is anthropic's a-model at version, as withProvider has the catalog list it, the
// organization's default or not, with the agents named.
func wantModel(version int64, isDefault bool, on ...string) func(*testing.T, *orgFixture, []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		t.Helper()
		m := decode[Model](t, body)
		if m.Provider != "anthropic" || m.Name != "a-model" || m.InputPrice != "3.00" || m.CacheReadPrice != "0.30" || m.CacheWritePrice != "3.75" ||
			m.OutputPrice != "15.00" || m.MaxInputTokens == nil || *m.MaxInputTokens != 200_000 || m.MaxOutputTokens != nil || m.DeprecationDate != nil ||
			!m.Listed || m.Default != isDefault || m.Version != version || len(m.Agents) != len(on) || !m.CreatedAt.Equal(m.UpdatedAt) || m.CreatedBy != nil {
			t.Errorf("model = %s", body)
		}
		for i, name := range on {
			if m.Agents[i].DisplayName != name {
				t.Errorf("model = %s, want %v on it", body, on)
			}
		}
	}
}

// asDefault is a path with anthropic added first, and its a-model made Acme's default.
func asDefault(t *testing.T, path func(*orgFixture) string) func(*orgFixture) string {
	return func(f *orgFixture) string {
		f.withProvider(t)
		if _, err := f.agents.SetDefaultModel(t.Context(), f.olivia.User, f.acme.ID, "anthropic", "a-model", true, agents.AtVersion(agents.AnyVersion)); err != nil {
			t.Fatal(err)
		}
		return path(f)
	}
}

// unlisted is a path with Scout on anthropic's a-model, which the catalog then no longer lists.
func unlisted(t *testing.T, path func(*orgFixture) string) func(*orgFixture) string {
	return func(f *orgFixture) string {
		f.withProvider(t)
		f.withScoutOnModel(t)
		f.agentStore.Unlist("anthropic", "a-model")
		return path(f)
	}
}

// models is Acme's models' path.
const models = "/v1/orgs/acme/models"

func TestModels(t *testing.T) {
	t.Parallel()
	aModel := fixed(models + "/anthropic/a-model")
	runOrgCases(t, []orgCase{
		{name: "list", viewer: maxim, method: "GET", path: onModel(t, fixed(models)), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[ModelList](t, body); len(got.Models) != 1 || got.Models[0].Name != "a-model" || len(got.Models[0].Agents) != 1 {
					t.Errorf("models = %s", body)
				}
			}},
		{name: "list none", viewer: maxim, method: "GET", path: fixed(models), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[ModelList](t, body); got.Models == nil || len(got.Models) != 0 {
					t.Errorf("models = %s", body)
				}
			}},
		{name: "list as an outsider", viewer: nia, method: "GET", path: fixed(models), wantStatus: 404, wantCode: "organization.not_found"},
		{name: "get", viewer: maxim, method: "GET", path: onModel(t, aModel), wantStatus: 200, wantTag: `"1-`, check: wantModel(1, false, "Scout")},
		{name: "get one an agent runs on, unlisted", viewer: maxim, method: "GET", path: unlisted(t, aModel), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if m := decode[Model](t, body); m.Listed || m.Default || len(m.Agents) != 1 {
					t.Errorf("model = %s", body)
				}
			}},
		{name: "get what the caller holds", viewer: maxim, method: "GET", path: aModel, wantStatus: 304,
			headerFor: func(f *orgFixture) http.Header { f.withProvider(t); return held(maxim, aModel)(f) }},
		{name: "get one the catalog lacks", viewer: maxim, method: "GET", path: onProvider(t, fixed(models+"/anthropic/b-model")), wantStatus: 404,
			wantCode: "model.not_found"},
		{name: "get one of a provider not added", viewer: maxim, method: "GET", path: aModel, wantStatus: 404, wantCode: "model.not_found"},
	})
}

// TestChangeModels checks what changes an organization's models: making one the default, and the adds, prices and
// removals that the catalog took over, which are refused, announcing their end.
// modelTag is the whole ETag of anthropic's a-model as an administrator reads it now.
func modelTag(t *testing.T, f *orgFixture) string {
	t.Helper()
	m, err := f.agents.Model(t.Context(), f.olivia.User, f.acme.ID, "anthropic", "a-model")
	if err != nil {
		t.Fatal(err)
	}
	_, tag, err := taggedModel(m)
	if err != nil {
		t.Fatal(err)
	}
	return tag
}

// staleTag is the whole ETag of anthropic's a-model as read before another administrator made it the default.
func staleTag(t *testing.T) func(*orgFixture) http.Header {
	return func(f *orgFixture) http.Header {
		f.withProvider(t)
		tag := modelTag(t, f)
		if _, err := f.agents.SetDefaultModel(t.Context(), f.olivia.User, f.acme.ID, "anthropic", "a-model", true, agents.AtVersion(agents.AnyVersion)); err != nil {
			t.Fatal(err)
		}
		return matchHeader(tag)
	}
}

func TestChangeModels(t *testing.T) {
	t.Parallel()
	aModel := fixed(models + "/anthropic/a-model")
	runOrgCases(t, []orgCase{
		{name: "make it the default", viewer: olivia, method: "PUT", path: onProvider(t, aModel), header: matchHeader(`"1"`), body: `{"default":true}`,
			wantStatus: 200, wantTag: `"1-`, check: wantModel(1, true)},
		{name: "stop it being the default", viewer: olivia, method: "PUT", path: asDefault(t, aModel), header: matchHeader("*"), body: `{"default":false}`,
			wantStatus: 200, check: wantModel(1, false)},
		{name: "stop it being the default, saying nothing", viewer: olivia, method: "PUT", path: asDefault(t, aModel), header: matchHeader("*"), body: `{}`,
			wantStatus: 200, check: wantModel(1, false)},
		{name: "from its whole ETag", viewer: olivia, method: "PUT", before: func(f *orgFixture) { f.withProvider(t) }, path: aModel,
			headerFor: func(f *orgFixture) http.Header { return matchHeader(modelTag(t, f)) }, body: `{"default":true}`, wantStatus: 200,
			check: wantModel(1, true)},
		{name: "from its whole ETag, read before its default changed", viewer: olivia, method: "PUT", path: aModel, headerFor: staleTag(t),
			body: `{"default":false}`, wantStatus: 412, wantCode: "precondition.failed"},
		{name: "from an ETag of its version with another digest", viewer: olivia, method: "PUT", path: onProvider(t, aModel),
			header: matchHeader(`"1-000000000000000000000000"`), body: `{"default":true}`, wantStatus: 412, wantCode: "precondition.failed"},
		{name: "without If-Match", viewer: olivia, method: "PUT", path: onProvider(t, aModel), body: `{"default":true}`, wantStatus: 428,
			wantCode: "precondition.required"},
		{name: "from a stale version", viewer: olivia, method: "PUT", path: onProvider(t, aModel), header: matchHeader(`"2"`), body: `{"default":true}`,
			wantStatus: 412, wantCode: "precondition.failed"},
		{name: "one the catalog no longer lists", viewer: olivia, method: "PUT", path: unlisted(t, aModel), header: matchHeader("*"),
			body: `{"default":true}`, wantStatus: 400, wantCode: "model.unlisted"},
		{name: "one the catalog lacks", viewer: olivia, method: "PUT", path: onProvider(t, fixed(models+"/anthropic/b-model")), header: matchHeader("*"),
			body: `{"default":true}`, wantStatus: 404, wantCode: "model.not_found"},
		{name: "as a Member", viewer: maxim, method: "PUT", path: onProvider(t, aModel), header: matchHeader("*"), body: `{"default":true}`,
			wantStatus: 403, wantCode: "auth.forbidden"},
	})
}

// TestModelsTheCatalogKeeps covers what v1 still takes from a client written before the catalog: adding a model,
// setting its prices and removing it, which the catalog took over.
func TestModelsTheCatalogKeeps(t *testing.T) {
	t.Parallel()
	adding := http.Header{"If-None-Match": {"*"}}
	deprecated := http.Header{"Deprecation": {catalogDeprecation}, "Sunset": {catalogSunset}}
	aModel, bModel := fixed(models+"/anthropic/a-model"), fixed(models+"/anthropic/b-model")
	runOrgCases(t, []orgCase{
		{name: "with the catalog's prices, as a client before the catalog sends them", viewer: olivia, method: "PUT", path: onProvider(t, aModel),
			header: matchHeader("*"), body: `{"inputPrice":"3.00","outputPrice":"15","default":true}`, wantStatus: 200, check: wantModel(1, true)},
		{name: "with a price of its own", viewer: olivia, method: "PUT", path: onProvider(t, aModel), header: matchHeader("*"),
			body: `{"inputPrice":"2.00","outputPrice":"15.00","default":true}`, wantStatus: 400, wantCode: "model.price_read_only", wantHeader: deprecated},
		{name: "with a price that isn't an amount", viewer: olivia, method: "PUT", path: onProvider(t, aModel), header: matchHeader("*"),
			body: `{"outputPrice":"fifteen"}`, wantStatus: 400, wantCode: "model.price_read_only", wantHeader: deprecated},
		{name: "with a price, of one the catalog lacks", viewer: olivia, method: "PUT", path: onProvider(t, bModel),
			header: matchHeader("*"), body: `{"inputPrice":"3.00","outputPrice":"15.00"}`, wantStatus: 404, wantCode: "model.not_found"},
		{name: "with a price, as a Member", viewer: maxim, method: "PUT", path: onProvider(t, aModel), header: matchHeader("*"),
			body: `{"inputPrice":"2.00"}`, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "add one, which the catalog does", viewer: olivia, method: "PUT", path: onProvider(t, bModel), header: adding,
			body: `{"inputPrice":"3.00","outputPrice":"15.00"}`, wantStatus: 409, wantCode: "model.catalog_kept", wantHeader: deprecated},
		{name: "add one the organization has", viewer: olivia, method: "PUT", path: onProvider(t, aModel), header: adding,
			body: `{"inputPrice":"3.00","outputPrice":"15.00"}`, wantStatus: 412, wantCode: "precondition.failed"},
		{name: "add one, naming If-Match too", viewer: olivia, method: "PUT", path: onProvider(t, aModel), header: http.Header{"If-None-Match": {"*"}, "If-Match": {"*"}},
			body: `{"default":true}`, wantStatus: 400, wantCode: "precondition.invalid"},
		{name: "add one, as a Member", viewer: maxim, method: "PUT", path: onProvider(t, bModel), header: adding,
			body: `{"inputPrice":"3.00","outputPrice":"15.00"}`, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "remove, which the catalog does", viewer: olivia, method: "DELETE", path: onProvider(t, aModel), header: matchHeader("*"), wantStatus: 409,
			wantCode: "model.catalog_kept", wantHeader: deprecated},
		{name: "remove one the catalog lacks", viewer: olivia, method: "DELETE", path: onProvider(t, bModel),
			header: matchHeader("*"), wantStatus: 404, wantCode: "model.not_found"},
		{name: "remove, as a Member", viewer: maxim, method: "DELETE", path: onProvider(t, aModel), header: matchHeader("*"), wantStatus: 403,
			wantCode: "auth.forbidden"},
	})
}

// wantCap checks that the answer is an agent with the cap, nil for none.
func wantCap(want *string) func(*testing.T, *orgFixture, []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		t.Helper()
		if a := decode[Agent](t, body); (a.Cap == nil) != (want == nil) || (a.Cap != nil && *a.Cap != *want) {
			t.Errorf("agent = %s", body)
		}
	}
}

func TestAgentCap(t *testing.T) {
	t.Parallel()
	patch := http.Header{"If-Match": {"*"}, "Content-Type": {"application/merge-patch+json"}}
	two, eight := new("2.00"), new("8.00")
	runOrgCases(t, []orgCase{
		{name: "get none", viewer: maxim, method: "GET", path: scoutPath, wantStatus: 200, check: wantCap(nil)},
		{name: "get one", viewer: maxim, method: "GET", path: onModel(t, scoutPath), wantStatus: 200, check: wantCap(eight)},
		{name: "change it", viewer: olivia, method: "PATCH", path: onModel(t, scoutPath), header: patch, body: `{"cap":"2"}`, wantStatus: 200,
			check: wantCap(two)},
		{name: "set one without a model", viewer: olivia, method: "PATCH", path: scoutPath, header: patch, body: `{"cap":"2"}`, wantStatus: 200,
			check: wantCap(two)},
		{name: "leave it", viewer: olivia, method: "PATCH", path: onModel(t, scoutPath), header: patch, body: `{"name":"Scout"}`, wantStatus: 200,
			check: wantCap(eight)},
		{name: "clear it", viewer: olivia, method: "PATCH", path: onModel(t, scoutPath), header: patch, body: `{"cap":null}`, wantStatus: 200,
			check: wantCap(nil)},
		{name: "one that isn't an amount", viewer: olivia, method: "PATCH", path: scoutPath, header: patch, body: `{"cap":"two"}`, wantStatus: 400,
			wantCode: "agent.cap_invalid"},
		{name: "one past the most", viewer: olivia, method: "PATCH", path: scoutPath, header: patch, body: `{"cap":"1000000.000001"}`, wantStatus: 400,
			wantCode: "agent.cap_invalid"},
	})
}

// spending is a viewer under a task token of Scout's, on a-model with a cap of $8 a task, for Acme's running task
// number.
func spending(t *testing.T, number int64) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		f.withProvider(t)
		f.withScoutOnModel(t)
		f.agentStore.SetState(f.acme.ID, number, agents.TaskRunning)
		return working(number)(f)
	}
}

func TestRecordMyTaskSpend(t *testing.T) {
	t.Parallel()
	const path = "/v1/me/task/spend"
	call := func(input, output int) string {
		return `{"id":"` + uuid.NewString() + `","model":"a-model","inputTokens":` + strconv.Itoa(input) + `,"outputTokens":` + strconv.Itoa(output) + `}`
	}
	runOrgCases(t, []orgCase{
		{name: "a call", viewer: spending(t, 1), method: "POST", path: fixed(path), body: call(100_000, 10_000), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				s := decode[TaskSpend](t, body)
				if s.SpentUSD != "0.45" || s.InputTokens != 100_000 || s.OutputTokens != 10_000 || s.Cap == nil || *s.Cap != "8.00" || s.Ended {
					t.Errorf("spend = %s", body)
				}
			}},
		{name: "the call that reaches the cap", viewer: spending(t, 1), method: "POST", path: fixed(path), body: call(0, 600_000), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if s := decode[TaskSpend](t, body); s.SpentUSD != "9.00" || !s.Ended {
					t.Errorf("spend = %s", body)
				}
			}},
		{name: "cache tokens, at the provider's cost", viewer: spending(t, 1), method: "POST", path: fixed(path),
			body:       `{"id":"` + uuid.NewString() + `","model":"a-model","inputTokens":10,"cacheReadTokens":4,"cacheWriteTokens":2,"outputTokens":1,"costUSD":"0.5"}`,
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if s := decode[TaskSpend](t, body); s.SpentUSD != "0.50" || s.InputTokens != 10 || s.CacheReadTokens != 4 || s.CacheWriteTokens != 2 || s.OutputTokens != 1 {
					t.Errorf("spend = %s", body)
				}
			}},
		{name: "a cost that isn't an amount", viewer: spending(t, 1), method: "POST", path: fixed(path),
			body: `{"id":"` + uuid.NewString() + `","model":"a-model","inputTokens":1,"outputTokens":0,"costUSD":"half"}`, wantStatus: 400, wantCode: "spend.cost_invalid"},
		{name: "cache tokens past those read", viewer: spending(t, 1), method: "POST", path: fixed(path),
			body: `{"id":"` + uuid.NewString() + `","model":"a-model","inputTokens":1,"cacheReadTokens":2,"outputTokens":0}`, wantStatus: 400, wantCode: "spend.tokens_invalid"},
		{name: "without a model", viewer: spending(t, 1), method: "POST", path: fixed(path), body: `{"id":"` + uuid.NewString() + `","model":"","inputTokens":1,"outputTokens":0}`,
			wantStatus: 400, wantCode: "spend.model_invalid"},
		{name: "a task that ended", viewer: working(3), method: "POST", path: fixed(path), body: call(1, 1), wantStatus: 409, wantCode: "task.ended"},
		{name: "a person", viewer: maxim, method: "POST", path: fixed(path), body: call(1, 1), wantStatus: 403, wantCode: "auth.forbidden"},
	})
}
