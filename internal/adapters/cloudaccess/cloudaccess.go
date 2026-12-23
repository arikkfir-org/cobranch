// Package cloudaccess signs a run's containers in to the clouds its job names, from inside its pod, as `cobranch
// cloud` does: it writes each cloud's own credential file, which holds no secret, and beside it one of the run's ID
// tokens, which it replaces before it expires. The cloud's tools then sign in by themselves, for as long as the run
// takes (https://docs.dev.kfirs.com/cobranch/designs/job-cloud-access.mdx).
package cloudaccess

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"cobranch.dev/internal/services/jobs"
)

// The files of Google Cloud in a Keeper's directory: the credential configuration Google's tools are pointed at, and
// the ID token it names.
const (
	GoogleCredentials = "google/credentials.json"
	googleToken       = "google/token"
)

// retryInterval is how long a Keeper waits after a failure, and the least it waits between two tokens.
const retryInterval = 15 * time.Second

// answerLimit is the most a Keeper reads of an answer: a token is a few kilobytes.
const answerLimit = 1 << 20

// GoogleConfig is Google's credential configuration (an external account's, https://google.aip.dev/auth/4117) for g:
// it tells Google's tools to read the ID token in tokenPath, exchange it at Google's token service for the provider's
// trust, and act as the service account, if g names one. It holds no secret.
func GoogleConfig(g jobs.GoogleCloud, tokenPath string) ([]byte, error) {
	config := map[string]any{
		"type":               "external_account",
		"audience":           g.Audience(),
		"subject_token_type": "urn:ietf:params:oauth:token-type:jwt",
		"token_url":          "https://sts.googleapis.com/v1/token",
		"credential_source":  map[string]any{"file": tokenPath, "format": map[string]string{"type": "text"}},
	}
	if g.ServiceAccount != "" {
		config["service_account_impersonation_url"] = "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/" +
			g.ServiceAccount + ":generateAccessToken"
	}
	encoded, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encoding Google's credential configuration: %w", err)
	}
	return encoded, nil
}

// Keeper keeps a run signed in to its job's clouds.
type Keeper struct {
	// IDTokenURL is the run's ID token route, and Token the run's own, which it takes.
	IDTokenURL, Token string
	// Dir is where the files go: the volume the job's containers read.
	Dir    string
	Client *http.Client
	Stdout io.Writer
	// Now is the time, and After a channel that answers once a duration passed: time.Now and time.After.
	Now   func() time.Time
	After func(time.Duration) <-chan time.Time
}

// SignIn writes each cloud's credential file and a fresh ID token for it, and answers when the token expires.
func (k Keeper) SignIn(ctx context.Context, cloud jobs.Cloud) (time.Time, error) {
	g := cloud.Google
	if g == nil {
		return time.Time{}, errors.New("the job names no cloud")
	}
	tokenPath := filepath.Join(k.Dir, googleToken)
	config, err := GoogleConfig(*g, tokenPath)
	if err != nil {
		return time.Time{}, err
	}
	token, expiresAt, err := k.idToken(ctx, g.Audience())
	if err != nil {
		return time.Time{}, fmt.Errorf("asking Cobranch for an ID token for %s: %w", g.Audience(), err)
	}
	// The token first: the configuration names a file that is there.
	if err := replace(tokenPath, []byte(token)); err != nil {
		return time.Time{}, err
	}
	if err := replace(filepath.Join(k.Dir, GoogleCredentials), config); err != nil {
		return time.Time{}, err
	}
	k.say("signed in to Google Cloud through %s until %s", g.Provider, expiresAt.UTC().Format(time.RFC3339))
	return expiresAt, nil
}

// Start signs in before the job's containers start. It tries for as long as patience, since a pod starts a moment
// before its run's token and its namespace's network do.
func (k Keeper) Start(ctx context.Context, cloud jobs.Cloud, patience time.Duration) error {
	deadline := k.Now().Add(patience)
	// An API that never answers is given up on then too.
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	for {
		_, err := k.SignIn(ctx, cloud)
		if err == nil {
			return nil
		}
		if !k.Now().Before(deadline) {
			return fmt.Errorf("this run can't sign in to its cloud: %w", err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("this run can't sign in to its cloud: %w", err)
		case <-k.After(patience / 15):
		}
	}
}

// Keep signs in again and again until ctx ends, each time once half of the token's life has passed, so that the file
// always holds a token a cloud takes. A failure is said and tried again after retryInterval: the token there stays.
func (k Keeper) Keep(ctx context.Context, cloud jobs.Cloud) {
	var wait time.Duration
	for {
		select {
		case <-ctx.Done():
			return
		case <-k.After(wait):
		}
		wait = retryInterval
		expiresAt, err := k.SignIn(ctx, cloud)
		if err != nil {
			k.say("signing in again failed, and is tried again in %s: %v", retryInterval, err)
			continue
		}
		// Never sooner than retryInterval: a clock ahead of Cobranch's would ask for token after token.
		wait = max(expiresAt.Sub(k.Now())/2, retryInterval)
	}
}

// idToken asks Cobranch for the run's ID token for audience, and when it expires.
func (k Keeper) idToken(ctx context.Context, audience string) (string, time.Time, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.IDTokenURL+"?"+url.Values{"audience": {audience}}.Encode(), nil)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("building the request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+k.Token)
	res, err := k.Client.Do(req)
	if err != nil {
		// Not the transport's own error, which may quote the request.
		return "", time.Time{}, errors.New("reaching Cobranch's REST API failed")
	}
	defer func() { _ = res.Body.Close() }() // read already; nothing to tell
	var answer struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expiresAt"`
		Detail    string    `json:"detail"`
	}
	err = json.NewDecoder(io.LimitReader(res.Body, answerLimit)).Decode(&answer)
	switch {
	case res.StatusCode != http.StatusOK:
		return "", time.Time{}, fmt.Errorf("it answered %d: %s", res.StatusCode, answer.Detail)
	case err != nil:
		return "", time.Time{}, fmt.Errorf("reading its answer: %w", err)
	case answer.Token == "":
		return "", time.Time{}, errors.New("it answered no token")
	}
	return answer.Token, answer.ExpiresAt, nil
}

// replace writes content at path in one step, so that whoever reads the file finds all of the old or all of the new,
// readable by every user: the job's containers run as any.
func replace(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("making %s's directory: %w", path, err)
	}
	next := path + ".next"
	if err := os.WriteFile(next, content, 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", next, err)
	}
	if err := os.Rename(next, path); err != nil {
		return fmt.Errorf("replacing %s: %w", path, err)
	}
	return nil
}

// say tells the run's log what happened.
func (k Keeper) say(format string, args ...any) {
	_, _ = fmt.Fprintf(k.Stdout, format+"\n", args...) // stdout is gone; nothing to tell
}
