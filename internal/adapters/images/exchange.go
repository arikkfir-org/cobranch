package images

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
)

// The token types an Exchanger names in its exchange (RFC 8693, section 3).
const (
	grantTokenExchange = "urn:ietf:params:oauth:grant-type:token-exchange"
	tokenTypeIDToken   = "urn:ietf:params:oauth:token-type:id_token"
	tokenTypeAccess    = "urn:ietf:params:oauth:token-type:access_token"
)

// answerLimit is the most an Exchanger reads of an answer: a token is a few kilobytes.
const answerLimit = 1 << 20

// Exchanger gets the password of a registry that takes an ID token in a password's place: it asks Cobranch for the
// delivery's ID token, at IDTokenURL with the delivery's Token, and exchanges it for an access token at the endpoint
// the registry's credentials name, as an OAuth 2.0 token exchange (RFC 8693). Cobranch then stores no password for
// that registry: whoever runs the endpoint decides what the delivery's environment may do. `cobranch image` signs in
// with it (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/image-delivery.mdx#id-tokens).
type Exchanger struct {
	// IDTokenURL is the delivery's ID token route, and Token the delivery's token, which it takes.
	IDTokenURL, Token string
	// Client sends both requests. It should follow no redirect: one would carry a token to another host.
	Client *http.Client
}

// SignIn answers login as a registry takes it: itself when it holds a password or is nil, and otherwise its
// username with the access token its ID token was exchanged for.
func (e Exchanger) SignIn(ctx context.Context, login *delivery.RegistryLogin) (_ *delivery.RegistryLogin, err error) {
	if login == nil || login.IDToken == nil {
		return login, nil
	}
	ctx, span := tracer.Start(ctx, "images.Exchanger.SignIn")
	defer span.End()
	defer func() {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "signing in with an ID token")
		}
	}()
	settings := *login.IDToken
	span.SetAttributes(attribute.String("cobranch.id_token.audience", settings.Audience))
	if e.IDTokenURL == "" {
		return nil, errors.New("this pod was given no route to ask for an ID token")
	}
	idToken, err := e.idToken(ctx, settings.Audience)
	if err != nil {
		return nil, fmt.Errorf("asking Cobranch for an ID token for %s: %w", settings.Audience, err)
	}
	accessToken, err := e.exchange(ctx, settings.Exchange, idToken)
	if err != nil {
		return nil, fmt.Errorf("exchanging the ID token at %s: %w", settings.Exchange.URL, err)
	}
	return &delivery.RegistryLogin{Username: login.Username, Password: accessToken}, nil
}

// idToken asks Cobranch for the delivery's ID token for audience.
func (e Exchanger) idToken(ctx context.Context, audience string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.IDTokenURL+"?"+url.Values{"audience": {audience}}.Encode(), nil)
	if err != nil {
		return "", fmt.Errorf("building the request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+e.Token)
	var answer struct {
		Token  string `json:"token"`
		Detail string `json:"detail"`
	}
	status, err := e.send(req, &answer)
	switch {
	case err != nil:
		return "", err
	case status != http.StatusOK:
		return "", fmt.Errorf("it answered %d: %s", status, clip(answer.Detail))
	case answer.Token == "":
		return "", errors.New("it answered no token")
	}
	return answer.Token, nil
}

// exchange trades idToken for an access token at x's endpoint, which must be reached over HTTPS: the request holds
// the token.
func (e Exchanger) exchange(ctx context.Context, x code.TokenExchange, idToken string) (string, error) {
	endpoint, err := url.Parse(x.URL)
	if err != nil || endpoint.Scheme != "https" {
		return "", errors.New("a token is exchanged over https alone")
	}
	form := url.Values{"grant_type": {grantTokenExchange}, "subject_token": {idToken}, "subject_token_type": {tokenTypeIDToken},
		"requested_token_type": {tokenTypeAccess}, "audience": {x.Audience}}
	if x.Scope != "" {
		form.Set("scope", x.Scope)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, x.URL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("building the request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	var answer struct {
		AccessToken string `json:"access_token"`
		// Error and Description are how a token endpoint refuses (RFC 6749, section 5.2).
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	status, err := e.send(req, &answer)
	switch {
	case err != nil:
		return "", err
	case status != http.StatusOK:
		return "", fmt.Errorf("it answered %d: %s", status, clip(strings.TrimSpace(answer.Error+" "+answer.Description)))
	case answer.AccessToken == "":
		return "", errors.New("it answered no access token")
	}
	return answer.AccessToken, nil
}

// send sends req and decodes its answer into answer, when it is JSON, and answers its status. Neither the request
// nor a transport's failure is quoted in its error, since both may hold a token.
func (e Exchanger) send(req *http.Request, answer any) (int, error) {
	client := e.Client
	if client == nil {
		client = http.DefaultClient
	}
	req.Header.Set("User-Agent", userAgent)
	res, err := client.Do(req)
	if err != nil {
		var failure *url.Error
		if errors.As(err, &failure) {
			// url.Error quotes the URL, whose query holds nothing secret, but never the body or the headers.
			return 0, fmt.Errorf("reaching %s: %w", req.URL.Host, failure.Err)
		}
		return 0, fmt.Errorf("reaching %s: %w", req.URL.Host, err)
	}
	defer func() { _ = res.Body.Close() }() // the answer is read; a failed close loses nothing
	body, err := io.ReadAll(io.LimitReader(res.Body, answerLimit))
	if err != nil {
		return 0, fmt.Errorf("reading %s's answer: %w", req.URL.Host, err)
	}
	// An answer that isn't JSON, a proxy's error page, leaves answer empty: the status then says what went wrong.
	_ = json.Unmarshal(body, answer)
	return res.StatusCode, nil
}

// clip is text short enough for a log line, a dash when there is none.
func clip(text string) string {
	const limit = 300
	if text == "" {
		return "-"
	}
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return text
}

// NoRedirects is an http.Client's CheckRedirect that follows none, for the client an Exchanger sends tokens with.
func NoRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}
