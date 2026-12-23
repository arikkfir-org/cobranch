// Package clientdocs fetches the client documents of apps that sign in with OAuth, from the URLs that are their IDs:
// over HTTPS, never into the cluster or another private range, checked at each address it dials rather than at the name
// it resolved, following no redirect, within a few seconds and a few kilobytes
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/mcp-server.mdx, "Signing in with OAuth").
package clientdocs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"cobranch.dev/internal/adapters/egress"
	"cobranch.dev/internal/services/auth"
)

var tracer = otel.Tracer("cobranch.dev/internal/adapters/clientdocs")

const (
	// timeout is how long one fetch may take, connecting included.
	timeout = 5 * time.Second
	// maxBytes is the largest document read: a client document is a few hundred bytes.
	maxBytes = 16 << 10
)

// ErrUnreachable is a document at an address Cobranch may not connect to.
var ErrUnreachable = errors.New("the address is one Cobranch may not reach")

// Fetcher fetches client documents (auth.ClientDocuments).
type Fetcher struct {
	client *http.Client
}

var _ auth.ClientDocuments = (*Fetcher)(nil)

// New returns a Fetcher that never connects to an address in except, the ranges runs may not reach, nor to an
// unspecified one.
func New(except []string) (*Fetcher, error) {
	deny, err := egress.Prefixes(except)
	if err != nil {
		return nil, fmt.Errorf("reading the ranges client documents may not be in: %w", err)
	}
	dialer := egress.Guard{Deny: deny, Refused: ErrUnreachable}.Dialer(timeout)
	transport := &http.Transport{DialContext: dialer.DialContext, TLSHandshakeTimeout: timeout, ForceAttemptHTTP2: true,
		MaxIdleConns: 10, IdleConnTimeout: 90 * time.Second}
	// No Proxy: a proxy would connect for it, past the address check.
	return &Fetcher{client: &http.Client{Transport: transport, Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// Fetch reads the document at clientID, an https URL, which must answer 200 with at most maxBytes.
func (f *Fetcher) Fetch(ctx context.Context, clientID string) (_ []byte, err error) {
	ctx, span := tracer.Start(ctx, "clientdocs.Fetcher.Fetch")
	defer span.End()
	defer func() {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
	}()
	u, err := url.Parse(clientID)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, errors.New("an app's ID is an https URL")
	}
	span.SetAttributes(attribute.String("server.address", u.Hostname()))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, clientID, nil)
	if err != nil {
		return nil, fmt.Errorf("making the request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetching from %s: %w", u.Host, err)
	}
	defer func() { _ = resp.Body.Close() }() // read whole below; a failed close leaves nothing to report
	span.SetAttributes(attribute.Int("http.response.status_code", resp.StatusCode))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", u.Host, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("reading the document from %s: %w", u.Host, err)
	}
	if len(body) > maxBytes {
		return nil, fmt.Errorf("the document at %s is over %d bytes", u.Host, maxBytes)
	}
	return body, nil
}
