package litellm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"cobranch.dev/internal/services/modelcatalog"
)

// MaxFileSize is the largest file a sync reads, in bytes: 32 MiB, several times LiteLLM's.
const MaxFileSize = 32 << 20

// errTooLarge is a file larger than MaxFileSize.
var errTooLarge = errors.New("the file is larger than 32 MiB")

// Source reads LiteLLM's file from a URL: modelcatalog.Source over HTTP, conditional on the ETag of what the catalog
// holds.
type Source struct {
	url    string
	client *http.Client
}

var _ modelcatalog.Source = (*Source)(nil)

// NewSource returns the Source of the file at url, which client fetches.
func NewSource(url string, client *http.Client) *Source {
	return &Source{url: url, client: client}
}

// URL names where s reads the file.
func (s *Source) URL() string {
	return s.url
}

// Fetch reads the file, unless the server answers that it is still what etag names (304).
func (s *Source) Fetch(ctx context.Context, etag string) (modelcatalog.Fetched, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return modelcatalog.Fetched{}, fmt.Errorf("asking for LiteLLM's file at %s: %w", s.url, err)
	}
	req.Header.Set("Accept", "application/json")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return modelcatalog.Fetched{}, fmt.Errorf("fetching LiteLLM's file: %w", err)
	}
	defer func() { _ = resp.Body.Close() }() // read whole, or abandoned: nothing to tell
	switch {
	case resp.StatusCode == http.StatusNotModified && etag != "":
		return modelcatalog.Fetched{NotModified: true, ETag: etag}, nil
	case resp.StatusCode != http.StatusOK:
		return modelcatalog.Fetched{}, fmt.Errorf("fetching LiteLLM's file: %s answered %s", s.url, resp.Status)
	case resp.ContentLength > MaxFileSize:
		return modelcatalog.Fetched{}, errTooLarge
	}
	file, err := io.ReadAll(io.LimitReader(resp.Body, MaxFileSize+1))
	if err != nil {
		return modelcatalog.Fetched{}, fmt.Errorf("reading LiteLLM's file from %s: %w", s.url, err)
	}
	if len(file) > MaxFileSize {
		return modelcatalog.Fetched{}, errTooLarge
	}
	models, err := Parse(file)
	if err != nil {
		return modelcatalog.Fetched{}, err
	}
	return modelcatalog.Fetched{ETag: resp.Header.Get("ETag"), Models: models, Providers: Providers()}, nil
}
