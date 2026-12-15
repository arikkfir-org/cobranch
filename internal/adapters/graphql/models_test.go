package graphql

import (
	"context"
	"strings"
	"testing"

	"cobranch.dev/internal/services/agents"
)

// withKeys is a document that names, besides what withScout replaces, providerKey where it says @KEY@ and deployKey
// where it says @DEPLOY@.
func withKeys(document string) func(*orgFixture) string {
	return func(f *orgFixture) string {
		return withScout(strings.NewReplacer("@KEY@", f.providerKey.String(), "@DEPLOY@", f.deployKey.String()).Replace(document))(f)
	}
}

// onProvider is a document with anthropic added to Acme first, its key in providerKey, with the catalog listing its
// a-model at $3 a million fresh tokens read, $0.30 read from the cache, $3.75 written to it and $15 written, with Scout
// on it, under a cap of $8 a task, when onModel.
func onProvider(onModel bool, document func(*orgFixture) string) func(*orgFixture) string {
	return func(f *orgFixture) string {
		ctx := context.Background()
		if _, _, err := f.agents.SetModelProvider(ctx, f.olivia.User, f.acme.ID, "anthropic", f.providerKey, agents.NoVersion); err != nil {
			panic(err)
		}
		f.agentStore.AddModel(agents.Model{Provider: "anthropic", Name: "a-model",
			Prices: agents.ListPrices{Input: 3_000_000, CacheRead: 300_000, CacheWrite: 3_750_000, Output: 15_000_000}, MaxInputTokens: 200_000})
		if onModel {
			if _, err := f.agents.SetModel(ctx, f.olivia.User, f.acme.ID, f.scout.ID, "anthropic", "a-model", agents.AnyVersion); err != nil {
				panic(err)
			}
			if _, err := f.agents.UpdateAgent(ctx, f.olivia.User, f.acme.ID, f.scout.ID, agents.AnyVersion, agents.Change{Cap: new(agents.USD(8_000_000))}); err != nil {
				panic(err)
			}
		}
		return document(f)
	}
}

func TestModelProviderQueries(t *testing.T) {
	providers := ofAcme(`availableModelProviders modelProviders { name secretName broken createdBy { displayName } version }`)
	runOrgCases(t, []orgCase{
		{name: "as an Owner", viewer: olivia, document: onProvider(false, providers),
			want: []string{`"availableModelProviders":["anthropic","openai"]`,
				`"modelProviders":[{"name":"anthropic","secretName":"anthropic-key","broken":false,"createdBy":{"displayName":"Olivia"},"version":1}]`}},
		{name: "as a Member", viewer: maxim, document: onProvider(false, providers), want: []string{`"secretName":null`}},
		{name: "none", viewer: maxim, document: providers, want: []string{`"modelProviders":[]`}},
		{name: "an agent's model and secrets", viewer: maxim, document: onProvider(true, withScout(`{ organization(slug: "acme") { agent(id: "SCOUT") { provider model secrets { name } } } }`)),
			want: []string{`"agent":{"provider":"anthropic","model":"a-model","secrets":[]}`}},
	})
}

func TestModelProviderMutations(t *testing.T) {
	set := `mutation { setModelProvider(organizationID: "ACME", provider: "anthropic", secretID: "@KEY@"%s) { name secretName version } }`
	runOrgCases(t, []orgCase{
		{name: "add", viewer: olivia, document: withKeys(strings.Replace(set, "%s", ", expectedVersion: 0", 1)),
			want: []string{`"setModelProvider":{"name":"anthropic","secretName":"anthropic-key","version":1}`}},
		{name: "add one added", viewer: olivia, document: onProvider(false, withKeys(strings.Replace(set, "%s", ", expectedVersion: 0", 1))),
			wantCode: "CONFLICT", wantReason: "precondition.failed"},
		{name: "change", viewer: olivia, document: onProvider(false, withKeys(strings.Replace(set, "%s", ", expectedVersion: 1", 1))),
			want: []string{`"version":2`}},
		{name: "change at any version", viewer: olivia, document: onProvider(false, withKeys(strings.Replace(set, "%s", "", 1))), want: []string{`"version":2`}},
		{name: "change one not added", viewer: olivia, document: withKeys(strings.Replace(set, "%s", "", 1)), wantCode: "CONFLICT", wantReason: "precondition.failed"},
		{name: "add one the installation doesn't know", viewer: olivia,
			document: withKeys(`mutation { setModelProvider(organizationID: "ACME", provider: "acme-ai", secretID: "@KEY@", expectedVersion: 0) { name } }`),
			wantCode: "NOT_FOUND", wantReason: "model_provider.not_found"},
		{name: "add with a repository's secret", viewer: olivia,
			document: withKeys(`mutation { setModelProvider(organizationID: "ACME", provider: "anthropic", secretID: "@DEPLOY@", expectedVersion: 0) { name } }`),
			wantCode: "BAD_USER_INPUT", wantReason: "model_provider.secret_invalid"},
		{name: "add with a secret of no ID", viewer: olivia,
			document: withKeys(`mutation { setModelProvider(organizationID: "ACME", provider: "anthropic", secretID: "x", expectedVersion: 0) { name } }`),
			wantCode: "BAD_USER_INPUT", wantReason: "model_provider.secret_invalid"},
		{name: "add as a Member", viewer: maxim, document: withKeys(strings.Replace(set, "%s", ", expectedVersion: 0", 1)), wantCode: "FORBIDDEN"},
		{name: "remove", viewer: olivia, document: onProvider(false, withScout(`mutation { removeModelProvider(organizationID: "ACME", provider: "anthropic", expectedVersion: 1) }`)),
			want: []string{`"removeModelProvider":true`}},
		{name: "remove one an agent runs on", viewer: olivia, document: onProvider(true, withScout(`mutation { removeModelProvider(organizationID: "ACME", provider: "anthropic") }`)),
			wantCode: "CONFLICT", wantReason: "model_provider.in_use"},
		{name: "remove one not added", viewer: olivia, document: withScout(`mutation { removeModelProvider(organizationID: "ACME", provider: "anthropic") }`),
			wantCode: "NOT_FOUND", wantReason: "model_provider.not_found"},
	})
}

func TestAgentModelMutations(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "pick", viewer: olivia,
			document: onProvider(false, withScout(`mutation { setAgentModel(organizationID: "ACME", id: "SCOUT", provider: "anthropic", model: "a-model", expectedVersion: 1) { provider model version } }`)),
			want:     []string{`"setAgentModel":{"provider":"anthropic","model":"a-model","version":2}`}},
		{name: "pick none", viewer: olivia, document: onProvider(true, withScout(`mutation { setAgentModel(organizationID: "ACME", id: "SCOUT") { provider model } }`)),
			want: []string{`"setAgentModel":{"provider":null,"model":null}`}},
		{name: "pick a provider not added", viewer: olivia, document: withScout(`mutation { setAgentModel(organizationID: "ACME", id: "SCOUT", provider: "openai", model: "a-model") { model } }`),
			wantCode: "BAD_USER_INPUT", wantReason: "agent.provider_invalid"},
		{name: "pick as a Member", viewer: maxim, document: onProvider(false, withScout(`mutation { setAgentModel(organizationID: "ACME", id: "SCOUT", provider: "anthropic", model: "a-model") { model } }`)),
			wantCode: "FORBIDDEN"},
		{name: "pick for an agent not there", viewer: olivia, document: withScout(`mutation { setAgentModel(organizationID: "ACME", id: "x") { model } }`),
			wantCode: "NOT_FOUND", wantReason: "agent.not_found"},
		{name: "name an image", viewer: olivia,
			document: withScout(`mutation { setAgentImage(organizationID: "ACME", id: "SCOUT", image: "ghcr.io/acme/site-tools:1.4", expectedVersion: 1) { image version } }`),
			want:     []string{`"setAgentImage":{"image":"ghcr.io/acme/site-tools:1.4","version":2}`}},
		{name: "name the installation's image", viewer: olivia, document: withScout(`mutation { setAgentImage(organizationID: "ACME", id: "SCOUT", image: "") { image } }`),
			want: []string{`"setAgentImage":{"image":null}`}},
		{name: "name an image that isn't a reference", viewer: olivia, document: withScout(`mutation { setAgentImage(organizationID: "ACME", id: "SCOUT", image: "python 3") { image } }`),
			wantCode: "BAD_USER_INPUT", wantReason: "agent.image_invalid"},
		{name: "name an image as a Member", viewer: maxim, document: withScout(`mutation { setAgentImage(organizationID: "ACME", id: "SCOUT", image: "python:3.14") { image } }`),
			wantCode: "FORBIDDEN"},
		{name: "name secrets", viewer: olivia,
			document: withKeys(`mutation { setAgentSecrets(organizationID: "ACME", id: "SCOUT", secrets: [{name: "NPM_TOKEN", secretID: "@KEY@"}, {name: "DEPLOY_KEY", secretID: "@DEPLOY@"}], expectedVersion: 1) { secrets { name secretID } version } }`),
			check: func(t *testing.T, f *orgFixture, body string) {
				want := `"secrets":[{"name":"DEPLOY_KEY","secretID":"` + f.deployKey.String() + `"},{"name":"NPM_TOKEN","secretID":"` + f.providerKey.String() + `"}],"version":2`
				if !strings.Contains(body, want) {
					t.Errorf("body = %s, want %s", body, want)
				}
			}},
		{name: "name a variable twice", viewer: olivia,
			document: withKeys(`mutation { setAgentSecrets(organizationID: "ACME", id: "SCOUT", secrets: [{name: "TOKEN", secretID: "@KEY@"}, {name: "TOKEN", secretID: "@DEPLOY@"}]) { version } }`),
			wantCode: "BAD_USER_INPUT", wantReason: "agent.secrets_invalid"},
		{name: "name a variable the harness sets", viewer: olivia,
			document: withKeys(`mutation { setAgentSecrets(organizationID: "ACME", id: "SCOUT", secrets: [{name: "HOME", secretID: "@KEY@"}]) { version } }`),
			wantCode: "BAD_USER_INPUT", wantReason: "agent.secrets_invalid"},
		{name: "name secrets from a stale version", viewer: olivia,
			document: withKeys(`mutation { setAgentSecrets(organizationID: "ACME", id: "SCOUT", secrets: [], expectedVersion: 2) { version } }`),
			wantCode: "CONFLICT", wantReason: "precondition.failed"},
		{name: "name secrets as a Member", viewer: maxim, document: withKeys(`mutation { setAgentSecrets(organizationID: "ACME", id: "SCOUT", secrets: []) { version } }`),
			wantCode: "FORBIDDEN"},
	})
}
