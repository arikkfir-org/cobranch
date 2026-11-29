package github

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"cobranch.dev/internal/services/mirrors"
)

// maxAnswer is the most of an answer the client reads: GitHub's are a few kilobytes.
const maxAnswer = 1 << 20

// attempts is how often a call is tried when GitHub fails or limits it.
const attempts = 3

// call sends r and decodes a 2xx answer, or a refusal's message, into out, and answers the status. It tries again,
// within the client's MaxWait in all, while GitHub fails (5xx) or rate-limits it, waiting as GitHub asks.
func (c *Client) call(ctx context.Context, r request, out any) (int, error) {
	deadline := c.now().Add(c.maxWait)
	for attempt := 1; ; attempt++ {
		status, retry, wait, err := c.send(ctx, r, out)
		switch {
		case !retry:
			return status, err
		case wait == 0:
			wait = time.Duration(attempt) * time.Second
		}
		if attempt == attempts || c.now().Add(wait).After(deadline) {
			if err != nil {
				return 0, err
			}
			return 0, fmt.Errorf("%s %s: %w (%d)", r.method, r.url, errUnavailable, status)
		}
		if err := c.sleep(ctx, wait); err != nil {
			return 0, err
		}
	}
}

// once sends r once and decodes its answer into out, when there is one to decode into.
func (c *Client) once(ctx context.Context, r request, out any) (int, error) {
	status, _, _, err := c.send(ctx, r, out)
	return status, err
}

// send sends r and decodes its answer into out, and says whether to try again, after how long (0 for the caller to
// choose): after a failure to reach GitHub, its own failure (5xx), or its rate limit.
func (c *Client) send(ctx context.Context, r request, out any) (status int, retry bool, wait time.Duration, err error) {
	req, err := r.build(ctx)
	if err != nil {
		return 0, false, 0, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, ctx.Err() == nil, 0, fmt.Errorf("%s %s: %w", r.method, r.url, err)
	}
	defer func() { _ = resp.Body.Close() }() // read in full below; a failure to close loses nothing
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return 0, true, 0, fmt.Errorf("reading GitHub's answer to %s %s: %w", r.method, r.url, err)
	}
	if wait, limited := c.limited(resp); limited {
		return resp.StatusCode, true, wait, nil
	}
	if resp.StatusCode >= 500 {
		return resp.StatusCode, true, 0, nil
	}
	if out != nil && len(body) > 0 && resp.StatusCode != http.StatusNoContent {
		if err := json.Unmarshal(body, out); err != nil && resp.StatusCode < 300 {
			return 0, false, 0, fmt.Errorf("reading GitHub's answer to %s %s: %w", r.method, r.url, err)
		}
	}
	return resp.StatusCode, false, 0, nil
}

// limited reports whether GitHub rate-limited the answer, and how long it asks the client to wait: its Retry-After,
// or until its limit resets, a second at least.
func (c *Client) limited(resp *http.Response) (time.Duration, bool) {
	if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusForbidden {
		return 0, false
	}
	if seconds, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil {
		return max(time.Duration(seconds)*time.Second, time.Second), true
	}
	if resp.Header.Get("X-RateLimit-Remaining") != "0" {
		if resp.StatusCode == http.StatusTooManyRequests {
			return time.Second, true
		}
		return 0, false
	}
	reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64)
	if err != nil {
		return time.Minute, true
	}
	return max(time.Unix(reset, 0).Sub(c.now()), time.Second), true
}

// appToken is a JSON Web Token that signs as the App for nine minutes, from a minute ago for GitHub's clock: GitHub
// takes ten at most.
func (c *Client) appToken(app mirrors.GitHubApp) (string, error) {
	key, err := privateKey(app.PrivateKey)
	if err != nil {
		return "", err
	}
	now := c.now()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(map[string]any{"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(9 * time.Minute).Unix(), "iss": strconv.FormatInt(app.ID, 10)})
	if err != nil {
		return "", fmt.Errorf("writing the App's token: %w", err)
	}
	signed := header + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signed))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("signing the App's token: %w", err)
	}
	return signed + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

// privateKey reads the App's private key, PKCS #1 or PKCS #8 in PEM, as GitHub generates and the Back-office checks it.
func privateKey(pemKey []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemKey)
	if block == nil {
		return nil, &mirrors.GitHubError{Message: "The installation's GitHub App has no private key that reads: its operator sets it again in the Back-office."}
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if key, ok := parsed.(*rsa.PrivateKey); err == nil && ok {
		return key, nil
	}
	return nil, &mirrors.GitHubError{Message: "The installation's GitHub App's private key isn't an RSA key: its operator sets it again in the Back-office."}
}
