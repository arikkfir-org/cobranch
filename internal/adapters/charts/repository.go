package charts

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	repo "helm.sh/helm/v4/pkg/repo/v1"
	"sigs.k8s.io/yaml"
)

// download fetches ref's chart from its chart repository, as Helm does: the repository's index.yaml, the entry of
// ref's chart at its version, and the archive at that entry's first address, resolved against the repository's. The
// entry is the one of exactly that version, or else the one whose version differs only by a leading v, as Helm would
// find it. The archive must be the one the index lists, when it lists its digest.
func (s Source) download(ctx context.Context, ref Ref) (Fetched, error) {
	if err := tls(ref.Repository); err != nil {
		return Fetched{}, err
	}
	indexURL, err := repo.ResolveReferenceURL(ref.Repository, "index.yaml")
	if err != nil {
		return Fetched{}, fmt.Errorf("finding the repository's index: %w", err)
	}
	body, err := s.get(ctx, indexURL, MaxIndexSize)
	if err != nil {
		return Fetched{}, fmt.Errorf("reading the repository's index: %w", err)
	}
	var index repo.IndexFile
	if err := yaml.Unmarshal(body, &index); err != nil {
		return Fetched{}, fmt.Errorf("reading the repository's index at %s: %w", indexURL, err)
	}
	entry, err := find(index, ref)
	if err != nil {
		return Fetched{}, err
	}
	archiveURL, err := repo.ResolveReferenceURL(ref.Repository, entry.URLs[0])
	if err != nil {
		return Fetched{}, fmt.Errorf("finding its archive: %w", err)
	}
	if err := tls(archiveURL); err != nil {
		return Fetched{}, err
	}
	archive, err := s.get(ctx, archiveURL, MaxArchiveSize)
	if err != nil {
		return Fetched{}, fmt.Errorf("downloading its archive: %w", err)
	}
	sum := digest(archive)
	if listed := strings.TrimPrefix(entry.Digest, "sha256:"); listed != "" && "sha256:"+listed != sum {
		return Fetched{}, fmt.Errorf("its archive at %s has digest %s, and the repository's index lists sha256:%s", archiveURL, sum, listed)
	}
	chrt, err := load(archive, ref.Chart, entry.Version)
	if err != nil {
		return Fetched{}, fmt.Errorf("%s: %w", archiveURL, err)
	}
	return Fetched{Chart: chrt, Archive: archive, URL: archiveURL, Digest: sum}, nil
}

// find is the entry of ref's chart at its version in index, which must list where its archive is.
func find(index repo.IndexFile, ref Ref) (*repo.ChartVersion, error) {
	var found *repo.ChartVersion
	for _, v := range index.Entries[ref.Chart] {
		if v == nil || v.Metadata == nil {
			continue
		}
		if v.Version == ref.Version {
			found = v
			break
		}
		if found == nil && strings.TrimPrefix(v.Version, "v") == strings.TrimPrefix(ref.Version, "v") {
			found = v
		}
	}
	switch {
	case found == nil:
		return nil, fmt.Errorf("the repository's index lists no chart %s at version %s", ref.Chart, ref.Version)
	case len(found.URLs) == 0:
		return nil, fmt.Errorf("the repository's index lists no address for chart %s %s", ref.Chart, found.Version)
	}
	return found, nil
}

// get reads what address answers, at most limit bytes of it, refusing a longer answer before reading it when its
// length is given.
func (s Source) get(ctx context.Context, address string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, fmt.Errorf("asking %s: %w", address, err)
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := s.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("asking %s: %w", address, err)
	}
	defer func() { _ = resp.Body.Close() }() // a body read in full or given up on; closing it tells nothing more
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", address, resp.Status)
	}
	if resp.ContentLength > limit {
		return nil, fmt.Errorf("%s holds more than the %d MiB Cobranch reads", address, limit>>20)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	switch {
	case err != nil:
		return nil, fmt.Errorf("reading %s: %w", address, err)
	case int64(len(body)) > limit:
		return nil, fmt.Errorf("%s holds more than the %d MiB Cobranch reads", address, limit>>20)
	}
	return body, nil
}

// tls refuses an address that isn't https: what reaches Cobranch over plain HTTP, anyone on the way could change.
func tls(address string) error {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("%w: %s isn't an https address, and Cobranch fetches charts over TLS alone", ErrRefused, address)
	}
	if u.User != nil {
		return fmt.Errorf("%w: %s holds credentials, and Cobranch fetches public charts alone", ErrRefused, u.Redacted())
	}
	return nil
}
