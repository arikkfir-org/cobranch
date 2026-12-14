package mcpserver

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// answerLimit caps how much of a REST answer a tool reads: above the largest the API gives, a file's text of 1 MiB
// as JSON.
const answerLimit = 16 << 20

// caller calls the REST API under baseURL, its /v1, through client.
type caller struct {
	baseURL *url.URL
	client  *http.Client
}

// request is one REST request: its method, its path under the API's base with its parameters filled in, its query,
// and its JSON body, nil without one.
type request struct {
	method string
	path   string
	query  url.Values
	body   []byte
}

// answer is what the REST API answered: its status, its body, and the cursor of the next page when the answer is a
// page with one after it.
type answer struct {
	status     int
	body       []byte
	nextCursor string
}

// call sends r to the REST API with authorization, the caller's own Authorization header, and reads the answer.
func (c caller) call(ctx context.Context, authorization string, r request) (answer, error) {
	target := c.baseURL.JoinPath(r.path)
	target.RawQuery = r.query.Encode()
	var body io.Reader
	if r.body != nil {
		body = bytes.NewReader(r.body)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, target.String(), body)
	if err != nil {
		return answer{}, fmt.Errorf("building the request %s %s: %w", r.method, r.path, err)
	}
	req.Header.Set("Authorization", authorization)
	req.Header.Set("Accept", "application/json")
	if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return answer{}, fmt.Errorf("calling the REST API, %s %s: %w", r.method, r.path, err)
	}
	defer func() { _ = resp.Body.Close() }() // read to its end or abandoned; nothing to tell
	read, err := io.ReadAll(io.LimitReader(resp.Body, answerLimit+1))
	if err != nil {
		return answer{}, fmt.Errorf("reading the REST API's answer to %s %s: %w", r.method, r.path, err)
	}
	if len(read) > answerLimit {
		return answer{}, fmt.Errorf("the REST API's answer to %s %s is over %d bytes", r.method, r.path, answerLimit)
	}
	return answer{status: resp.StatusCode, body: read, nextCursor: nextCursor(resp.Header.Values("Link"))}, nil
}

// nextCursor is the cursor of the page after the one whose Link headers are links: the cursor parameter of the link
// whose relation is next, as the REST API writes it (<?cursor=...>; rel="next"), or "" on the last page.
func nextCursor(links []string) string {
	for _, link := range links {
		target, relation, found := strings.Cut(link, ">;")
		if !found || !strings.HasPrefix(target, "<") || strings.TrimSpace(relation) != `rel="next"` {
			continue
		}
		parsed, err := url.Parse(strings.TrimPrefix(target, "<"))
		if err != nil {
			return ""
		}
		return parsed.Query().Get("cursor")
	}
	return ""
}
