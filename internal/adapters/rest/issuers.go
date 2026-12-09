package rest

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/idtokens"
)

// IDTokens is the domain of the ID tokens job runs prove themselves to other systems with: idtokens.Service.
type IDTokens interface {
	Discovery(ctx context.Context, orgID uuid.UUID) (idtokens.Discovery, error)
	KeySet(ctx context.Context) (idtokens.KeySet, error)
}

// WithIDTokens serves the organizations' issuers from idTokens. Without it the handler has none.
func WithIDTokens(idTokens IDTokens) Option {
	return func(o *options) { o.idTokens = idTokens }
}

// errNoIssuers answers a request for an issuer in an installation that publishes none.
var errNoIssuers = refuse(http.StatusNotFound, "issuer.not_found", "This installation publishes no issuers: its REST API has no public URL.")

// GetIssuerDiscovery answers the OpenID Provider metadata of the issuer of the organization with the path's ID, to
// anyone, whether or not an organization has it.
func (a api) GetIssuerDiscovery(ctx context.Context, request GetIssuerDiscoveryRequestObject) (GetIssuerDiscoveryResponseObject, error) {
	if a.idTokens == nil {
		return nil, errNoIssuers
	}
	d, err := a.idTokens.Discovery(ctx, request.OrgID)
	if errors.Is(err, idtokens.ErrNoIssuers) {
		return nil, errNoIssuers
	}
	if err != nil {
		return nil, fmt.Errorf("reading the metadata of issuer %s: %w", request.OrgID, err)
	}
	return GetIssuerDiscovery200JSONResponse{Issuer: d.Issuer, JwksUri: d.JWKSURI, ResponseTypesSupported: d.ResponseTypesSupported,
		SubjectTypesSupported: d.SubjectTypesSupported, IdTokenSigningAlgValuesSupported: d.IDTokenSigningAlgValuesSupported,
		ClaimsSupported: d.ClaimsSupported}, nil
}

// GetIssuerKeys answers the installation's published ID token keys, to anyone, under any organization's issuer.
func (a api) GetIssuerKeys(ctx context.Context, request GetIssuerKeysRequestObject) (GetIssuerKeysResponseObject, error) {
	if a.idTokens == nil {
		return nil, errNoIssuers
	}
	set, err := a.idTokens.KeySet(ctx)
	if errors.Is(err, idtokens.ErrNoIssuers) {
		return nil, errNoIssuers
	}
	if err != nil {
		return nil, fmt.Errorf("reading the keys of issuer %s: %w", request.OrgID, err)
	}
	keys := make([]JSONWebKey, 0, len(set.Keys))
	for _, k := range set.Keys {
		keys = append(keys, JSONWebKey{Kty: k.KeyType, Use: k.Use, Alg: k.Algorithm, Kid: k.KeyID, N: k.Modulus, E: k.Exponent})
	}
	return GetIssuerKeys200JSONResponse{Keys: keys}, nil
}

// GetRunIDToken issues the run the request comes from an ID token for the audience it names, never to be cached.
func (a api) GetRunIDToken(ctx context.Context, req GetRunIDTokenRequestObject) (GetRunIDTokenResponseObject, error) {
	if _, err := viewer(ctx); err != nil {
		return nil, err
	}
	// Not codeRepo: a job that declares no repo.read still gets its run's token.
	repo, err := a.repos.OfRun(ctx, req.Org, req.Repo)
	if err != nil {
		return nil, fail(err, "run")
	}
	token, err := a.code.RunIDToken(ctx, repo.ID, req.Number, req.Params.Audience)
	if err != nil {
		return nil, idTokenFail(err, "run")
	}
	return GetRunIDToken200JSONResponse{Body: RunIDToken{Token: token.Signed, ExpiresAt: token.ExpiresAt.UTC()},
		Headers: GetRunIDToken200ResponseHeaders{CacheControl: "no-store"}}, nil
}

// GetDeliveryIDToken issues the delivery the request comes from an ID token for the audience it names, never to be
// cached.
func (a api) GetDeliveryIDToken(ctx context.Context, req GetDeliveryIDTokenRequestObject) (GetDeliveryIDTokenResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	token, err := a.code.DeliveryIDToken(ctx, repo.ID, req.Number, req.Params.Audience)
	if err != nil {
		return nil, idTokenFail(err, "delivery")
	}
	return GetDeliveryIDToken200JSONResponse{Body: DeliveryIDToken{Token: token.Signed, ExpiresAt: token.ExpiresAt.UTC()},
		Headers: GetDeliveryIDToken200ResponseHeaders{CacheControl: "no-store"}}, nil
}

// idTokenFail maps what a run or a delivery, holder, asking for an ID token is refused with to problems, and leaves
// the rest to fail.
func idTokenFail(err error, holder string) error {
	switch {
	case errors.Is(err, idtokens.ErrAudience):
		return refuse(http.StatusBadRequest, "request.invalid", "Name an audience of at most 255 characters.")
	case errors.Is(err, idtokens.ErrNoIssuers):
		return errNoIssuers
	case errors.Is(err, idtokens.ErrNoSecretsKey):
		return refuse(http.StatusConflict, "secrets_key.missing", "This installation has no secrets key to keep its signing keys with: its operator sets one.")
	case errors.Is(err, idtokens.ErrNoSigningKey):
		return refuse(http.StatusConflict, "id_token.no_key", "This installation hasn't made its first signing key yet: try again in a minute.")
	case errors.Is(err, code.ErrIDTokenLimit):
		return refuse(http.StatusTooManyRequests, "id_token.limited", "This "+holder+" was issued 60 ID tokens within the hour: try again later.")
	}
	return fail(err, holder)
}
