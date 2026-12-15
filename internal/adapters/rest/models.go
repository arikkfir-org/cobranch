package rest

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
)

// Models is what the API needs of the agents' service for the providers and models agents run on, what tasks spend on
// them, and the secrets their tasks receive: part of Agents.
type Models interface {
	ProviderNames() []string
	ModelProviders(ctx context.Context, v agents.Viewer, orgID uuid.UUID) ([]agents.ModelProvider, error)
	FollowModelProviders(ctx context.Context, v agents.Viewer, orgID uuid.UUID) (<-chan []agents.ModelProvider, error)
	ModelProvider(ctx context.Context, v agents.Viewer, orgID uuid.UUID, name string) (agents.ModelProvider, error)
	SetModelProvider(ctx context.Context, v agents.Viewer, orgID uuid.UUID, name string, secretID uuid.UUID, version int64) (agents.ModelProvider, bool, error)
	RemoveModelProvider(ctx context.Context, v agents.Viewer, orgID uuid.UUID, name string, version int64) error
	SetModel(ctx context.Context, v agents.Viewer, orgID, id uuid.UUID, provider, model string, version int64) (agents.Agent, error)
	SetSecrets(ctx context.Context, v agents.Viewer, orgID, id uuid.UUID, secretIDsByEnv map[string]uuid.UUID, version int64) (agents.Agent, error)
	SetImage(ctx context.Context, v agents.Viewer, orgID, id uuid.UUID, image string, version int64) (agents.Agent, error)
	Models(ctx context.Context, v agents.Viewer, orgID uuid.UUID) ([]agents.Model, error)
	FollowModels(ctx context.Context, v agents.Viewer, orgID uuid.UUID) (<-chan []agents.Model, error)
	Model(ctx context.Context, v agents.Viewer, orgID uuid.UUID, provider, name string) (agents.Model, error)
	ManagedModel(ctx context.Context, v agents.Viewer, orgID uuid.UUID, provider, name string) (agents.Model, error)
	SetDefaultModel(ctx context.Context, v agents.Viewer, orgID uuid.UUID, provider, name string, isDefault bool, match agents.ModelMatch) (agents.Model, error)
	RecordSpend(ctx context.Context, v agents.Viewer, u agents.Usage) (agents.Spend, error)
	Spend(ctx context.Context, v agents.Viewer, orgID uuid.UUID, since, until time.Time) (agents.Report, error)
}

func modelProvider(p agents.ModelProvider) ModelProvider {
	return ModelProvider{Name: p.Name, SecretID: optionalID(p.SecretID), SecretName: optional(p.SecretName), Broken: p.Broken(),
		CreatedBy: agentPrincipal(p.CreatedBy), CreatedAt: p.CreatedAt.UTC(), UpdatedAt: p.UpdatedAt.UTC(), Version: p.Version}
}

// taggedProvider is p as the API shows it, with its ETag.
func taggedProvider(p agents.ModelProvider) (ModelProvider, string, error) {
	body := modelProvider(p)
	tag, err := versionTag(p.Version, body)
	return body, tag, err
}

// providerPath is the path of one of the organization's model providers from the API's base.
func providerPath(org, name string) string {
	return BaseURL + "/orgs/" + url.PathEscape(org) + "/model-providers/" + url.PathEscape(name)
}

// providerPrecondition is the version of a provider that a PUT names: If-Match's, or agents.NoVersion for
// If-None-Match *. It refuses with 428 a PUT that names neither, and with 400 one that names both or another
// If-None-Match.
func providerPrecondition(ifMatchHeader, ifNoneMatch *string) (int64, error) {
	return putPrecondition(ifMatchHeader, ifNoneMatch, "provider")
}

// putPrecondition is the version of what a PUT adds or changes, which what names, as providerPrecondition reads it.
func putPrecondition(ifMatchHeader, ifNoneMatch *string, what string) (int64, error) {
	none := ifNoneMatch != nil && strings.TrimSpace(*ifNoneMatch) != ""
	some := ifMatchHeader != nil && strings.TrimSpace(*ifMatchHeader) != ""
	switch {
	case none && some:
		return 0, refuse(http.StatusBadRequest, "precondition.invalid", "Name If-Match to change the "+what+" or If-None-Match to add it, not both.")
	case none && strings.TrimSpace(*ifNoneMatch) != "*":
		return 0, refuse(http.StatusBadRequest, "precondition.invalid", "If-None-Match takes * alone: add the "+what+" only if the organization hasn't.")
	case none:
		return agents.NoVersion, nil
	case !some:
		return 0, refuse(http.StatusPreconditionRequired, "precondition.required",
			"Name the "+what+"'s ETag in If-Match to change it, or If-None-Match: * to add it.")
	}
	return versionMatch(ifMatchHeader, agents.AnyVersion)
}

// ListModelProviders lists the providers the organization added, and those the installation knows; with If-None-Match
// and wait, it waits up to wait seconds for the list to change before it answers 304.
func (a api) ListModelProviders(ctx context.Context, req ListModelProvidersRequestObject) (ListModelProvidersResponseObject, error) {
	v, orgID, _, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	waits, err := listWait(req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) ([]agents.ModelProvider, error) {
		list, err := a.agents.ModelProviders(ctx, v, orgID)
		return list, fail(err, "organization")
	}, func(ctx context.Context) (<-chan []agents.ModelProvider, error) {
		lists, err := a.agents.FollowModelProviders(ctx, v, orgID)
		return lists, fail(err, "organization")
	}, func(list []agents.ModelProvider) (ListModelProvidersResponseObject, bool, error) {
		return a.modelProviders(list, req.Params.IfNoneMatch)
	})
}

// modelProviders is list as ListModelProviders answers it: 304 while it is the one tag names, which it says.
func (a api) modelProviders(list []agents.ModelProvider, tag *IfNoneMatch) (ListModelProvidersResponseObject, bool, error) {
	body := ModelProviderList{ModelProviders: mapAll(list, modelProvider), AvailableProviders: nonNil(a.agents.ProviderNames())}
	return listAnswer("model_providers", body, tag,
		func(etag string) ListModelProvidersResponseObject {
			return ListModelProviders200JSONResponse{Body: body, Headers: ListModelProviders200ResponseHeaders{ETag: etag}}
		},
		func(etag string) ListModelProvidersResponseObject {
			return ListModelProviders304Response{Headers: ListModelProviders304ResponseHeaders{ETag: etag}}
		})
}

// GetModelProvider answers a provider the organization added.
func (a api) GetModelProvider(ctx context.Context, req GetModelProviderRequestObject) (GetModelProviderResponseObject, error) {
	v, orgID, _, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	p, err := a.agents.ModelProvider(ctx, v, orgID, req.Provider)
	if err != nil {
		return nil, fail(err, "model_provider")
	}
	body, tag, err := taggedProvider(p)
	if err != nil {
		return nil, err
	}
	if matches(req.Params.IfNoneMatch, tag) {
		return GetModelProvider304Response{Headers: GetModelProvider304ResponseHeaders{ETag: tag}}, nil
	}
	return GetModelProvider200JSONResponse{Body: body, Headers: GetModelProvider200ResponseHeaders{ETag: tag}}, nil
}

// SetModelProvider adds a provider to the organization with the secret its API key is in, or names another secret.
func (a api) SetModelProvider(ctx context.Context, req SetModelProviderRequestObject) (SetModelProviderResponseObject, error) {
	v, orgID, slug, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	version, err := providerPrecondition(req.Params.IfMatch, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	p, created, err := a.agents.SetModelProvider(ctx, v, orgID, req.Provider, req.Body.SecretID, version)
	if err != nil {
		return nil, fail(err, "model_provider")
	}
	body, tag, err := taggedProvider(p)
	if err != nil {
		return nil, err
	}
	if created {
		return SetModelProvider201JSONResponse{Body: body, Headers: SetModelProvider201ResponseHeaders{ETag: tag, Location: providerPath(slug, p.Name)}}, nil
	}
	return SetModelProvider200JSONResponse{Body: body, Headers: SetModelProvider200ResponseHeaders{ETag: tag}}, nil
}

// RemoveModelProvider removes a provider no agent runs on from the organization.
func (a api) RemoveModelProvider(ctx context.Context, req RemoveModelProviderRequestObject) (RemoveModelProviderResponseObject, error) {
	v, orgID, _, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	match, err := versionMatch(req.Params.IfMatch, agents.AnyVersion)
	if err != nil {
		return nil, err
	}
	if err := a.agents.RemoveModelProvider(ctx, v, orgID, req.Provider, match); err != nil {
		return nil, fail(err, "model_provider")
	}
	return RemoveModelProvider204Response{}, nil
}

// SetAgentModel puts an agent on a model of a provider the organization added, or on none.
func (a api) SetAgentModel(ctx context.Context, req SetAgentModelRequestObject) (SetAgentModelResponseObject, error) {
	v, orgID, _, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	match, err := versionMatch(req.Params.IfMatch, agents.AnyVersion)
	if err != nil {
		return nil, err
	}
	updatedAgent, err := a.agents.SetModel(ctx, v, orgID, req.AgentID, orEmpty(req.Body.Provider), orEmpty(req.Body.Model), match)
	if err != nil {
		return nil, fail(err, "agent")
	}
	body, tag, err := taggedAgent(updatedAgent)
	if err != nil {
		return nil, err
	}
	return SetAgentModel200JSONResponse{Body: body, Headers: SetAgentModel200ResponseHeaders{ETag: tag}}, nil
}

// SetAgentImage names the container image an agent's tasks run in, or the installation's.
func (a api) SetAgentImage(ctx context.Context, req SetAgentImageRequestObject) (SetAgentImageResponseObject, error) {
	v, orgID, _, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	match, err := versionMatch(req.Params.IfMatch, agents.AnyVersion)
	if err != nil {
		return nil, err
	}
	updatedAgent, err := a.agents.SetImage(ctx, v, orgID, req.AgentID, req.Body.Image, match)
	if err != nil {
		return nil, fail(err, "agent")
	}
	body, tag, err := taggedAgent(updatedAgent)
	if err != nil {
		return nil, err
	}
	return SetAgentImage200JSONResponse{Body: body, Headers: SetAgentImage200ResponseHeaders{ETag: tag}}, nil
}

// SetAgentSecrets names the secrets an agent's tasks receive.
func (a api) SetAgentSecrets(ctx context.Context, req SetAgentSecretsRequestObject) (SetAgentSecretsResponseObject, error) {
	v, orgID, _, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	match, err := versionMatch(req.Params.IfMatch, agents.AnyVersion)
	if err != nil {
		return nil, err
	}
	updatedAgent, err := a.agents.SetSecrets(ctx, v, orgID, req.AgentID, req.Body.Secrets, match)
	if err != nil {
		return nil, fail(err, "agent")
	}
	body, tag, err := taggedAgent(updatedAgent)
	if err != nil {
		return nil, err
	}
	return SetAgentSecrets200JSONResponse{Body: body, Headers: SetAgentSecrets200ResponseHeaders{ETag: tag}}, nil
}
