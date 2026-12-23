// Package charts fetches the charts a Helm root installs that aren't the commit's: a chart of a chart repository, as
// `helm pull <chart> --repo <repository> --version <version>` does, and a chart of an OCI registry, as
// `helm pull oci://… --version <version>` does, public ones only and over TLS alone, at an exact version or the
// newest a range admits, which Helm's own code picks
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx, "Helm releases"). Helm root
// pods use it, through `cobranch release`, and it reaches only what their egress lets them. The controller uses it to
// read which version a range admits now, through a client that checks each address it dials (NewLook).
package charts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	repo "helm.sh/helm/v4/pkg/repo/v1"

	"cobranch.dev/internal/services/code"
)

var tracer = otel.Tracer("cobranch.dev/internal/adapters/charts")

// The most a chart repository's index and a chart's archive may hold: a large public repository's index holds tens
// of MiB, and Helm loads no chart past 100 MiB unpacked.
const (
	MaxIndexSize   = 64 << 20
	MaxArchiveSize = 100 << 20
)

// requestTimeout is how long one request to a repository or a registry may take.
const requestTimeout = 2 * time.Minute

// userAgent is how Cobranch's requests name it.
const userAgent = "Cobranch"

// ociScheme starts a chart's address in an OCI registry.
const ociScheme = "oci://"

// ErrRefused is a chart Cobranch doesn't fetch: one that isn't public, or isn't served over TLS.
var ErrRefused = errors.New("refused")

// Ref is a chart that isn't the commit's: its name in the chart repository at Repository, or its oci:// address in
// a registry, at Version, exactly or the newest version Version admits when it is a range.
type Ref struct {
	Chart, Repository, Version string
}

// String names the chart as a delivery's log does.
func (r Ref) String() string {
	if r.Repository == "" {
		return r.Chart + " " + r.Version
	}
	return r.Chart + " " + r.Version + " of " + r.Repository
}

// name is the chart's name: its own in a repository, and the last part of its address in a registry.
func (r Ref) name() string {
	return r.Chart[strings.LastIndex(r.Chart, "/")+1:]
}

// Fetched is a chart as its source served it: the chart, its archive, where it came from, and its digest as the
// source names it, sha256: then the archive's hash for a repository's chart, the manifest's digest for a registry's.
type Fetched struct {
	Chart   *chart.Chart
	Archive []byte
	URL     string
	Digest  string
}

// Source fetches charts with Client, Go's default when nil, following redirects over TLS alone either way, and says
// what it fetched on Out, when set.
type Source struct {
	Client *http.Client
	Out    io.Writer
}

// Fetch fetches the chart ref names, at its version exactly, or at the newest version its range admits, and checks
// that it is that chart: its archive is the one the repository's index lists, when the index lists its digest, and
// the chart it holds has ref's name and that version. For a range, it says on Out which version it resolved.
func (s Source) Fetch(ctx context.Context, ref Ref) (_ Fetched, err error) {
	ctx, span := tracer.Start(ctx, "charts.Source.Fetch", trace.WithAttributes(attribute.String("cobranch.chart.name", ref.Chart),
		attribute.String("cobranch.chart.repository", ref.Repository), attribute.String("cobranch.chart.version", ref.Version)))
	defer span.End()
	defer func() {
		if err != nil {
			span.SetStatus(codes.Error, err.Error())
			span.RecordError(err)
		}
	}()
	var f Fetched
	if strings.HasPrefix(ref.Chart, ociScheme) {
		f, err = s.pull(ctx, ref)
	} else {
		f, err = s.download(ctx, ref)
	}
	if err != nil {
		return Fetched{}, fmt.Errorf("fetching chart %s: %w", ref, err)
	}
	span.SetAttributes(attribute.String("cobranch.chart.resolved", f.Chart.Metadata.Version))
	if s.Out == nil {
		return f, nil
	}
	if code.IsVersionRange(ref.Version) {
		if _, err := fmt.Fprintf(s.Out, "Resolved chart %s %s to %s.\n", ref.name(), ref.Version, f.Chart.Metadata.Version); err != nil {
			return Fetched{}, fmt.Errorf("saying what it resolved: %w", err)
		}
	}
	if _, err := fmt.Fprintf(s.Out, "Fetched chart %s %s from %s, %s.\n", f.Chart.Name(), f.Chart.Metadata.Version, f.URL, f.Digest); err != nil {
		return Fetched{}, fmt.Errorf("saying what it fetched: %w", err)
	}
	return f, nil
}

// Newest is the newest version of ref's chart that ref's version admits, as its chart repository's index or its
// registry's tags list it now, found as Fetch finds it, the version itself when it is exact. It downloads no chart,
// and ends within requestTimeout, however many requests the registry's tags take.
func (s Source) Newest(ctx context.Context, ref Ref) (_ string, err error) {
	ctx, span := tracer.Start(ctx, "charts.Source.Newest", trace.WithAttributes(attribute.String("cobranch.chart.name", ref.Chart),
		attribute.String("cobranch.chart.repository", ref.Repository), attribute.String("cobranch.chart.version", ref.Version)))
	defer span.End()
	defer func() {
		if err != nil {
			span.SetStatus(codes.Error, err.Error())
			span.RecordError(err)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	var version string
	if strings.HasPrefix(ref.Chart, ociScheme) {
		version, err = s.newestTag(ctx, ref)
	} else {
		var entry *repo.ChartVersion
		if entry, _, err = s.entry(ctx, ref); err == nil {
			version = entry.Version
		}
	}
	if err != nil {
		return "", fmt.Errorf("reading the versions of chart %s: %w", ref, err)
	}
	span.SetAttributes(attribute.String("cobranch.chart.resolved", version))
	return version, nil
}

// load loads the chart archive holds, which must be named name, at version.
func load(archive []byte, name, version string) (*chart.Chart, error) {
	chrt, err := loader.LoadArchive(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("loading its archive: %w", err)
	}
	if chrt.Metadata == nil || chrt.Name() != name || chrt.Metadata.Version != version {
		got := "a chart without a Chart.yaml"
		if chrt.Metadata != nil {
			got = "chart " + chrt.Name() + " " + chrt.Metadata.Version
		}
		return nil, fmt.Errorf("its archive holds %s, not %s %s", got, name, version)
	}
	return chrt, nil
}

// digest is archive's digest, as a chart repository's index lists it, after sha256:.
func digest(archive []byte) string {
	sum := sha256.Sum256(archive)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// client is the client s reaches repositories with: a copy of Client, or of Go's default, that sends no request but
// over TLS, follows redirects over TLS alone, and gives each request requestTimeout unless Client sets its own. Each
// request runs within ctx, whatever context its caller gave it: Helm's registry client gives none.
func (s Source) client(ctx context.Context) *http.Client {
	var c http.Client
	if s.Client != nil {
		c = *s.Client
	}
	if c.Timeout == 0 {
		c.Timeout = requestTimeout
	}
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	c.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		// A registry's paging links and its sign-in's address are requests no redirect rule sees.
		if req.URL.Scheme != "https" {
			if req.Body != nil {
				_ = req.Body.Close() // a transport closes the body it doesn't send; nothing else reads it
			}
			return nil, fmt.Errorf("%w: a request to %s, which isn't https", ErrRefused, req.URL.Redacted())
		}
		return base.RoundTrip(req.WithContext(ctx)) //nolint:wrapcheck // the client that sent it wraps its error
	})
	c.CheckRedirect = tlsOnly
	return &c
}

// transportFunc is a function that sends a request, as an http.RoundTripper.
type transportFunc func(*http.Request) (*http.Response, error)

// RoundTrip sends req.
func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// tlsOnly follows a redirect to an https address, as Go's client does, and refuses any other.
func tlsOnly(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return fmt.Errorf("%w: a redirect to %s, which isn't https", ErrRefused, req.URL.Redacted())
	}
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	return nil
}
