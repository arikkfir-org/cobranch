package mcpserver

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// answerLimit caps how much of a REST answer a tool reads: above the largest JSON the API gives, a file's text of 1 MiB
// as JSON. A file's bytes above it are the tool's error.
const answerLimit = 16 << 20

// errAnswerTooLarge is the error of an answer over answerLimit, which the tool answers as its error rather than
// failing the call.
var errAnswerTooLarge = errors.New("the answer is too large for a tool to read")

// caller calls the REST API under baseURL, its /v1, through client.
type caller struct {
	baseURL *url.URL
	client  *http.Client
}

// request is one REST request: its method, its path under the API's base with its parameters filled in, its query,
// its headers but those every request carries, and its body, nil without one, with the body's media type, and the
// media type it accepts, JSON's when "".
type request struct {
	method      string
	path        string
	query       url.Values
	header      http.Header
	body        []byte
	contentType string
	accept      string
}

// answer is what the REST API answered: its status, its body and its media type, the cursor of the next page when the
// answer is a page with one after it, and its ETag, "" without one.
type answer struct {
	status      int
	body        []byte
	contentType string
	nextCursor  string
	etag        string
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
	for name, values := range r.header {
		req.Header[name] = values
	}
	req.Header.Set("Authorization", authorization)
	req.Header.Set("Accept", cmp.Or(r.accept, "application/json"))
	if r.body != nil {
		req.Header.Set("Content-Type", r.contentType)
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
		return answer{}, fmt.Errorf("the REST API's answer to %s %s is over %d bytes: %w", r.method, r.path, answerLimit, errAnswerTooLarge)
	}
	return answer{status: resp.StatusCode, body: read, contentType: resp.Header.Get("Content-Type"), nextCursor: nextCursor(resp.Header.Values("Link")),
		etag: resp.Header.Get("ETag")}, nil
}

// nextCursor is the cursor of the page after the one whose Link headers are links: the whole query of the link whose
// relation is next, as the REST API writes it (<?cursor=...&limit=...>; rel="next"), encoded as one opaque string, or
// "" on the last page. The REST API's next link repeats the page's filters and size beside its cursor, and its cursor
// means nothing without them, so a tool's cursor carries them all: a client passes it back alone.
func nextCursor(links []string) string {
	for _, link := range links {
		target, relation, found := strings.Cut(link, ">;")
		if !found || !strings.HasPrefix(target, "<") || strings.TrimSpace(relation) != `rel="next"` {
			continue
		}
		parsed, err := url.Parse(strings.TrimPrefix(target, "<"))
		if err != nil || !parsed.Query().Has("cursor") {
			return ""
		}
		return base64.RawURLEncoding.EncodeToString([]byte(parsed.RawQuery))
	}
	return ""
}

// pageQuery is the query that cursor, a tool's nextCursor, stands for, and whether cursor is one: any other string is
// a cursor of the REST API's own, which goes to it as it is.
func pageQuery(cursor string) (url.Values, bool) {
	decoded, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, false
	}
	query, err := url.ParseQuery(string(decoded))
	if err != nil || !query.Has("cursor") {
		return nil, false
	}
	return query, true
}
