package graphql

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
)

func TestModelQueries(t *testing.T) {
	models := ofAcme(`models { provider name inputPrice cacheReadPrice cacheWritePrice outputPrice maxInputTokens maxOutputTokens deprecationDate listed ` +
		`default agents { displayName } createdBy { displayName } version }`)
	runOrgCases(t, []orgCase{
		{name: "as a Member", viewer: maxim, document: onProvider(true, models),
			want: []string{`"models":[{"provider":"anthropic","name":"a-model","inputPrice":"3.00","cacheReadPrice":"0.30","cacheWritePrice":"3.75",` +
				`"outputPrice":"15.00","maxInputTokens":200000,"maxOutputTokens":null,"deprecationDate":null,"listed":true,"default":false,` +
				`"agents":[{"displayName":"Scout"}],"createdBy":null,"version":1}]`}},
		{name: "none", viewer: maxim, document: models, want: []string{`"models":[]`}},
		{name: "an agent's cap and a task's spend", viewer: maxim,
			document: onProvider(true, withScout(`{ organization(slug: "acme") { agent(id: "SCOUT") { cap } task(number: 1) { spentUSD inputTokens outputTokens cap } } }`)),
			want:     []string{`"agent":{"cap":"8.00"}`, `"task":{"spentUSD":"0.00","inputTokens":0,"outputTokens":0,"cap":"8.00"}`}},
		{name: "an agent without a cap", viewer: maxim, document: withScout(`{ organization(slug: "acme") { agent(id: "SCOUT") { cap } } }`),
			want: []string{`"agent":{"cap":null}`}},
	})
}

// unlisted is a document with Scout on anthropic's a-model, which the catalog then no longer lists.
func unlisted(document func(*orgFixture) string) func(*orgFixture) string {
	return onProvider(true, func(f *orgFixture) string {
		f.agentStore.Unlist("anthropic", "a-model")
		return document(f)
	})
}

func TestModelMutations(t *testing.T) {
	set := `mutation { setModel(organizationID: "ACME", provider: "anthropic", model: "%m", input: {%d}%v) { name default version } }`
	doc := func(model, input, version string) func(*orgFixture) string {
		return withScout(strings.NewReplacer("%m", model, "%d", input, "%v", version).Replace(set))
	}
	remove := `mutation { removeModel(organizationID: "ACME", provider: "anthropic", model: "%m") }`
	runOrgCases(t, []orgCase{
		{name: "make it the default", viewer: olivia, document: onProvider(false, doc("a-model", "default: true", ", expectedVersion: 1")),
			want: []string{`"setModel":{"name":"a-model","default":true,"version":1}`}},
		{name: "stop it being the default", viewer: olivia, document: onProvider(false, doc("a-model", "default: false", "")),
			want: []string{`"setModel":{"name":"a-model","default":false,"version":1}`}},
		{name: "with the catalog's prices, as a client before the catalog sends them", viewer: olivia,
			document: onProvider(false, doc("a-model", `inputPrice: "3.00", outputPrice: "15", default: true`, "")),
			want:     []string{`"setModel":{"name":"a-model","default":true,"version":1}`}},
		{name: "with a price of its own", viewer: olivia, document: onProvider(false, doc("a-model", `inputPrice: "2.00", outputPrice: "15.00", default: true`, "")),
			wantCode: "BAD_USER_INPUT", wantReason: "model.price_read_only"},
		{name: "remove, which the catalog does", viewer: olivia, document: onProvider(false, withScout(strings.ReplaceAll(remove, "%m", "a-model"))),
			wantCode: "CONFLICT", wantReason: "model.catalog_kept"},
		{name: "remove one the catalog lacks", viewer: olivia, document: onProvider(false, withScout(strings.ReplaceAll(remove, "%m", "b-model"))),
			wantCode: "NOT_FOUND", wantReason: "model.not_found"},
		{name: "from a stale version", viewer: olivia, document: onProvider(false, doc("a-model", "default: true", ", expectedVersion: 2")),
			wantCode: "CONFLICT", wantReason: "precondition.failed"},
		{name: "one the catalog no longer lists", viewer: olivia, document: unlisted(doc("a-model", "default: true", "")),
			wantCode: "BAD_USER_INPUT", wantReason: "model.unlisted"},
		{name: "one the catalog lacks", viewer: olivia, document: onProvider(false, doc("b-model", "default: true", "")), wantCode: "NOT_FOUND", wantReason: "model.not_found"},
		{name: "one of a provider not added", viewer: olivia, document: doc("a-model", "default: true", ""), wantCode: "NOT_FOUND", wantReason: "model.not_found"},
		{name: "as a Member", viewer: maxim, document: onProvider(false, doc("a-model", "default: true", "")), wantCode: "FORBIDDEN"},
		{name: "with a price, as a Member", viewer: maxim, document: onProvider(false, doc("a-model", `inputPrice: "2.00"`, "")), wantCode: "FORBIDDEN"},
		{name: "remove, as a Member", viewer: maxim, document: onProvider(false, withScout(strings.ReplaceAll(remove, "%m", "a-model"))), wantCode: "FORBIDDEN"},
	})
}

func TestAgentCapMutations(t *testing.T) {
	update := func(input string) func(*orgFixture) string {
		return onProvider(true, withScout(`mutation { updateAgent(organizationID: "ACME", id: "SCOUT", input: {`+input+`}) { cap } }`))
	}
	runOrgCases(t, []orgCase{
		{name: "change it", viewer: olivia, document: update(`cap: "2"`), want: []string{`"updateAgent":{"cap":"2.00"}`}},
		{name: "clear it", viewer: olivia, document: update(`cap: null`), want: []string{`"updateAgent":{"cap":null}`}},
		{name: "leave it", viewer: olivia, document: update(`name: "Scout"`), want: []string{`"updateAgent":{"cap":"8.00"}`}},
		{name: "one that isn't an amount", viewer: olivia, document: update(`cap: "two"`), wantCode: "BAD_USER_INPUT", wantReason: "agent.cap_invalid"},
	})
}

// spending is working on Acme's task number, running on a-model.
func spending(number int64) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		f.agentStore.SetState(f.acme.ID, number, agents.TaskRunning)
		return working(number)(f)
	}
}

func TestRecordTaskSpend(t *testing.T) {
	record := func(id string, input, output string) func(*orgFixture) string {
		return onProvider(true, func(*orgFixture) string {
			return `mutation { recordTaskSpend(input: {id: "` + id + `", model: "a-model", inputTokens: ` + input + `, outputTokens: ` + output + `}) { spentUSD inputTokens cacheReadTokens cacheWriteTokens outputTokens cap ended } }`
		})
	}
	runOrgCases(t, []orgCase{
		{name: "a call", viewer: spending(1), document: record(uuid.NewString(), "100000", "10000"),
			want: []string{`"recordTaskSpend":{"spentUSD":"0.45","inputTokens":100000,"cacheReadTokens":0,"cacheWriteTokens":0,"outputTokens":10000,"cap":"8.00","ended":false}`}},
		{name: "the call that reaches the cap", viewer: spending(1), document: record(uuid.NewString(), "0", "600000"),
			want: []string{`"spentUSD":"9.00"`, `"ended":true`}},
		{name: "cache tokens, at the provider's cost", viewer: spending(1), document: record(uuid.NewString(), `10, cacheReadTokens: 4, cacheWriteTokens: 2`,
			`1, reasoningTokens: 1, costUSD: "0.5"`),
			want: []string{`"recordTaskSpend":{"spentUSD":"0.50","inputTokens":10,"cacheReadTokens":4,"cacheWriteTokens":2,"outputTokens":1,"cap":"8.00","ended":false}`}},
		{name: "a cost that isn't an amount", viewer: spending(1), document: record(uuid.NewString(), "1", `1, costUSD: "half"`), wantCode: "BAD_USER_INPUT",
			wantReason: "spend.cost_invalid"},
		{name: "an ID that isn't one", viewer: spending(1), document: record("x", "1", "1"), wantCode: "BAD_USER_INPUT", wantReason: "spend.id_invalid"},
		{name: "a task that ended", viewer: working(3), document: record(uuid.NewString(), "1", "1"), wantCode: "CONFLICT", wantReason: "task.ended"},
		{name: "a person", viewer: maxim, document: record(uuid.NewString(), "1", "1"), wantCode: "FORBIDDEN"},
	})
}
