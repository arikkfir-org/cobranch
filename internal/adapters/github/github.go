// Package github reaches GitHub as a Cobranch installation's GitHub App, over GitHub's REST API: mirrors.GitHub
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/remote-mirrors.mdx, "Connecting GitHub").
// It signs as the App with its private key, learns who installed or authorized it from the code GitHub sends them back
// with, and mints its installations' tokens for one repository at a time. Every call waits out GitHub's rate limits,
// up to a bound, and tries again after GitHub's own failures.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/mirrors"
)

var tracer = otel.Tracer("cobranch.dev/internal/adapters/github")

// GitHub's own addresses: its REST API, and where it signs people in.
const (
	APIURL = "https://api.github.com"
	WebURL = mirrors.GitHubWebURL
)

// Config is how a Client reaches GitHub.
type Config struct {
	// APIURL is GitHub's REST API, and WebURL where it signs people in and exchanges their codes: APIURL and WebURL
	// when empty. A test points them at a fake.
	APIURL, WebURL string
	// HTTP sends the requests; its transport may route them through the egress guard. http.DefaultClient when nil.
	HTTP *http.Client
	// MaxWait bounds how long a call waits out a rate limit, or GitHub's failures, before it gives up.
	MaxWait time.Duration
}

// Client is mirrors.GitHub over GitHub's REST API.
type Client struct {
	api, web string
	http     *http.Client
	maxWait  time.Duration
	now      func() time.Time
	// sleep waits for d, or until ctx ends.
	sleep func(ctx context.Context, d time.Duration) error
}

var _ mirrors.GitHub = (*Client)(nil)

// New returns a Client as cfg says.
func New(cfg Config) *Client {
	c := &Client{api: strings.TrimSuffix(cfg.APIURL, "/"), web: strings.TrimSuffix(cfg.WebURL, "/"), http: cfg.HTTP, maxWait: cfg.MaxWait,
		now: time.Now, sleep: sleep}
	if c.api == "" {
		c.api = APIURL
	}
	if c.web == "" {
		c.web = WebURL
	}
	if c.http == nil {
		c.http = http.DefaultClient
	}
	return c
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("waiting for GitHub: %w", ctx.Err())
	case <-t.C:
		return nil
	}
}

// installationAnswer is an installation of the App as GitHub answers it.
type installationAnswer struct {
	ID      int64 `json:"id"`
	Account struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"account"`
}

// Installation finds the App's installation that covers owner/name: mirrors.ErrGitHubNotInstalled when none does.
func (c *Client) Installation(ctx context.Context, app mirrors.GitHubApp, owner, name string) (_ mirrors.GitHubInstallation, err error) {
	ctx, span := tracer.Start(ctx, "github.Client.Installation", trace.WithAttributes(repoAttr(owner, name)))
	defer span.End()
	defer func() { record(span, err) }()
	token, err := c.appToken(app)
	if err != nil {
		return mirrors.GitHubInstallation{}, err
	}
	var answer installationAnswer
	status, err := c.call(ctx, request{method: http.MethodGet, url: c.api + "/repos/" + path(owner, name) + "/installation", auth: "Bearer " + token}, &answer)
	switch {
	case err != nil:
		return mirrors.GitHubInstallation{}, err
	case status == http.StatusNotFound:
		return mirrors.GitHubInstallation{}, mirrors.ErrGitHubNotInstalled
	case status != http.StatusOK:
		return mirrors.GitHubInstallation{}, c.refused(status, "finding the App's installation")
	}
	return mirrors.GitHubInstallation{ID: answer.ID, Account: mirrors.GitHubAccount{ID: answer.Account.ID, Login: answer.Account.Login,
		Type: answer.Account.Type}}, nil
}

// Authorized exchanges an authorization code of the App's OAuth client for the account that gave it, then lets the
// token it got go: mirrors.ErrGitHubUnauthorized when GitHub refuses the code.
func (c *Client) Authorized(ctx context.Context, app mirrors.GitHubApp, code string) (_ mirrors.GitHubAccount, err error) {
	ctx, span := tracer.Start(ctx, "github.Client.Authorized")
	defer span.End()
	defer func() { record(span, err) }()
	var exchanged struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	form := url.Values{"client_id": {app.ClientID}, "client_secret": {app.ClientSecret}, "code": {code}}
	// A code is good once: a second try of a request that reached GitHub would be refused, so this one is tried once.
	status, err := c.once(ctx, request{method: http.MethodPost, url: c.web + "/login/oauth/access_token", form: form}, &exchanged)
	switch {
	case err != nil:
		return mirrors.GitHubAccount{}, err
	case status == http.StatusOK && exchanged.Error == "bad_verification_code":
		return mirrors.GitHubAccount{}, mirrors.ErrGitHubUnauthorized
	case status >= http.StatusInternalServerError, status == http.StatusTooManyRequests:
		return mirrors.GitHubAccount{}, fmt.Errorf("exchanging the authorization code: %w (%d)", errUnavailable, status)
	case status != http.StatusOK || exchanged.AccessToken == "":
		return mirrors.GitHubAccount{}, &mirrors.GitHubError{Message: "GitHub refused the installation's GitHub App's client (" + cmpOr(exchanged.Error, strconv.Itoa(status)) +
			"): its operator checks the client ID and secret in the Back-office."}
	}
	defer c.revoke(ctx, app, exchanged.AccessToken)
	var user struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Type  string `json:"type"`
	}
	status, err = c.call(ctx, request{method: http.MethodGet, url: c.api + "/user", auth: "Bearer " + exchanged.AccessToken}, &user)
	switch {
	case err != nil:
		return mirrors.GitHubAccount{}, err
	case status != http.StatusOK:
		return mirrors.GitHubAccount{}, c.refused(status, "reading who authorized the App")
	}
	return mirrors.GitHubAccount{ID: user.ID, Login: user.Login, Type: user.Type}, nil
}

// revoke lets the token a code was exchanged for go, which Cobranch needed only to learn who gave the code.
func (c *Client) revoke(ctx context.Context, app mirrors.GitHubApp, token string) {
	body, _ := json.Marshal(map[string]string{"access_token": token}) // a map of strings always marshals
	req := request{method: http.MethodDelete, url: c.api + "/applications/" + url.PathEscape(app.ClientID) + "/token", body: body, basic: [2]string{app.ClientID, app.ClientSecret}}
	// The token expires by itself; failing to revoke it early leaves nothing for anyone to do.
	_, _ = c.once(context.WithoutCancel(ctx), req, nil)
}

// Repository reads owner/name through the installation, with the permission login holds on it:
// mirrors.ErrGitHubNotInstalled when the installation doesn't cover it.
func (c *Client) Repository(ctx context.Context, app mirrors.GitHubApp, installationID int64, owner, name, login string) (_ mirrors.GitHubRepository, err error) {
	ctx, span := tracer.Start(ctx, "github.Client.Repository", trace.WithAttributes(repoAttr(owner, name), installationAttr(installationID)))
	defer span.End()
	defer func() { record(span, err) }()
	token, err := c.installationToken(ctx, app, installationID, map[string]any{"repositories": []string{name}, "permissions": map[string]string{"metadata": "read"}})
	if err != nil {
		return mirrors.GitHubRepository{}, err
	}
	var repo struct {
		ID       int64  `json:"id"`
		FullName string `json:"full_name"`
		Private  bool   `json:"private"`
	}
	status, err := c.call(ctx, request{method: http.MethodGet, url: c.api + "/repos/" + path(owner, name), auth: "Bearer " + token}, &repo)
	switch {
	case err != nil:
		return mirrors.GitHubRepository{}, err
	case status == http.StatusNotFound:
		return mirrors.GitHubRepository{}, mirrors.ErrGitHubNotInstalled
	case status != http.StatusOK:
		return mirrors.GitHubRepository{}, c.refused(status, "reading the repository")
	}
	var permission struct {
		Permission string `json:"permission"`
	}
	status, err = c.call(ctx, request{method: http.MethodGet, url: c.api + "/repos/" + path(owner, name) + "/collaborators/" + url.PathEscape(login) + "/permission",
		auth: "Bearer " + token}, &permission)
	switch {
	case err != nil:
		return mirrors.GitHubRepository{}, err
	case status == http.StatusNotFound:
		permission.Permission = "none"
	case status != http.StatusOK:
		return mirrors.GitHubRepository{}, c.refused(status, "reading what the account holds on the repository")
	}
	return mirrors.GitHubRepository{ID: repo.ID, FullName: repo.FullName, Private: repo.Private, Permission: permission.Permission}, nil
}

// Token mints a token of the installation that writes the one repository's contents and workflows:
// mirrors.ErrGitHubNotInstalled when the installation is gone, suspended or no longer covers it.
func (c *Client) Token(ctx context.Context, app mirrors.GitHubApp, installationID, repositoryID int64) (_ string, err error) {
	ctx, span := tracer.Start(ctx, "github.Client.Token", trace.WithAttributes(installationAttr(installationID),
		attribute.Int64("cobranch.github.repository.id", repositoryID)))
	defer span.End()
	defer func() { record(span, err) }()
	return c.installationToken(ctx, app, installationID, map[string]any{"repository_ids": []int64{repositoryID},
		"permissions": map[string]string{"contents": "write", "workflows": "write", "metadata": "read"}})
}

// Private reports whether GitHub has the repository private, read through the installation with a token that only
// reads its metadata: mirrors.ErrGitHubNotInstalled when the installation is gone, suspended or no longer covers it.
func (c *Client) Private(ctx context.Context, app mirrors.GitHubApp, installationID, repositoryID int64) (_ bool, err error) {
	ctx, span := tracer.Start(ctx, "github.Client.Private", trace.WithAttributes(installationAttr(installationID), repositoryIDAttr(repositoryID)))
	defer span.End()
	defer func() { record(span, err) }()
	token, err := c.installationToken(ctx, app, installationID, map[string]any{"repository_ids": []int64{repositoryID},
		"permissions": map[string]string{"metadata": "read"}})
	if err != nil {
		return false, err
	}
	var repo struct {
		Private bool `json:"private"`
	}
	status, err := c.call(ctx, request{method: http.MethodGet, url: c.api + "/repositories/" + strconv.FormatInt(repositoryID, 10), auth: "Bearer " + token}, &repo)
	switch {
	case err != nil:
		return false, err
	case status == http.StatusNotFound:
		return false, mirrors.ErrGitHubNotInstalled
	case status != http.StatusOK:
		return false, c.refused(status, "reading whether the repository is private")
	}
	return repo.Private, nil
}

// installationToken mints a token of the installation as body asks.
func (c *Client) installationToken(ctx context.Context, app mirrors.GitHubApp, installationID int64, body map[string]any) (string, error) {
	jwt, err := c.appToken(app)
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("asking for the installation's token: %w", err)
	}
	var answer struct {
		Token   string `json:"token"`
		Message string `json:"message"`
	}
	status, err := c.call(ctx, request{method: http.MethodPost, url: c.api + "/app/installations/" + strconv.FormatInt(installationID, 10) + "/access_tokens",
		auth: "Bearer " + jwt, body: encoded}, &answer)
	switch {
	case err != nil:
		return "", err
	case status == http.StatusCreated && answer.Token != "":
		return answer.Token, nil
	case status == http.StatusNotFound, status == http.StatusForbidden && strings.Contains(answer.Message, "suspended"):
		return "", mirrors.ErrGitHubNotInstalled
	case status == http.StatusUnprocessableEntity && strings.Contains(answer.Message, "permission"):
		return "", &mirrors.GitHubError{Message: "The installation's GitHub App lacks a permission mirrors need (" + answer.Message +
			"): its operator grants it Contents, Workflows and Administration read and write, and the repository's owner accepts them."}
	case status == http.StatusUnprocessableEntity:
		return "", mirrors.ErrGitHubNotInstalled
	}
	return "", c.refused(status, "minting the installation's token")
}

// refused is a status GitHub answered that no caller acts on: the App's own key refused, or GitHub failing.
func (c *Client) refused(status int, what string) error {
	if status == http.StatusUnauthorized {
		return &mirrors.GitHubError{Message: "GitHub refused the installation's GitHub App: its operator checks its ID and private key in the Back-office."}
	}
	return fmt.Errorf("%s: GitHub answered %d", what, status)
}

// path is owner/name escaped for a URL's path.
func path(owner, name string) string {
	return url.PathEscape(owner) + "/" + url.PathEscape(name)
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// request is a call to GitHub: its method and URL, how it authenticates, and its JSON body or form.
type request struct {
	method, url string
	// auth is the Authorization header; basic, when set, authenticates as a user and password instead.
	auth  string
	basic [2]string
	body  []byte
	form  url.Values
}

// build makes the HTTP request for r.
func (r request) build(ctx context.Context) (*http.Request, error) {
	var body io.Reader
	switch {
	case r.form != nil:
		body = strings.NewReader(r.form.Encode())
	case r.body != nil:
		body = bytes.NewReader(r.body)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, r.url, body)
	if err != nil {
		return nil, fmt.Errorf("making the request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "Cobranch")
	switch {
	case r.form != nil:
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
	case r.body != nil:
		req.Header.Set("Content-Type", "application/json")
	}
	if r.auth != "" {
		req.Header.Set("Authorization", r.auth)
	}
	if r.basic[0] != "" {
		req.SetBasicAuth(r.basic[0], r.basic[1])
	}
	return req, nil
}

// errors GitHub's answers say nothing more of than their status.
var errUnavailable = errors.New("GitHub is unavailable")

func repoAttr(owner, name string) attribute.KeyValue {
	return attribute.String("cobranch.github.repository", owner+"/"+name)
}

func installationAttr(id int64) attribute.KeyValue {
	return attribute.Int64("cobranch.github.installation.id", id)
}

// record records err on span unless it is an answer of GitHub's that its caller acts on.
func record(span trace.Span, err error) {
	var refused *mirrors.GitHubError
	switch {
	case err == nil, errors.Is(err, mirrors.ErrGitHubNotInstalled), errors.Is(err, mirrors.ErrGitHubUnauthorized), errors.As(err, &refused):
		return
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
}
