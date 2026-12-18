package charts_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"cobranch.dev/internal/adapters/charts"
	"cobranch.dev/internal/adapters/charts/chartstest"
	"cobranch.dev/internal/services/deliverer"
)

// versions are the versions of chart shop that rangeCases' repository and registry hold, in no order.
var versions = []string{"1.2.0", "0.0.0-main.1860.gee5666a", "1.10.1", "2.0.0-rc.1", "0.0.0-main.1861.gab12cd3", "1.9.3+build.4", "0.9.0"}

// rangeCases are ranges of versions of chart shop, and the version each admits as the newest, or why none.
var rangeCases = []struct {
	name, versionRange, want, wantErr string
}{
	{name: "a caret range", versionRange: "^1.2", want: "1.10.1"},
	{name: "a range of two bounds", versionRange: ">=1.2.0 <1.10.0", want: "1.9.3+build.4"},
	{name: "a tilde range", versionRange: "~1.9.0", want: "1.9.3+build.4"},
	{name: "a wildcard", versionRange: "0.x", want: "0.9.0"},
	{name: "a range that names a prerelease admits prereleases", versionRange: ">=0.0.0-0 <0.0.0", want: "0.0.0-main.1861.gab12cd3"},
	{name: "a range that names none admits none", versionRange: ">=0.0.0 <1.0.0", want: "0.9.0"},
	{name: "a range of releases skips a newer prerelease", versionRange: ">=1.0.0", want: "1.10.1"},
	{name: "a range nothing is in", versionRange: "^3.0", wantErr: "in range ^3.0"},
}

// serveVersions has s hold chart shop at every one of versions, as a chart repository at /charts, its index listing
// them in no order, and as a registry at charts/shop, each tag a version with + written _, as Helm pushes it.
func serveVersions(t *testing.T, s *chartstest.Server) {
	t.Helper()
	entries := "apiVersion: v1\nentries:\n  shop:\n"
	for _, v := range versions {
		archive := chartstest.Archive(t, "shop", v, nil)
		file := "shop-" + v + ".tgz"
		entries += fmt.Sprintf("    - apiVersion: v2\n      name: shop\n      version: %s\n      urls: [%s]\n      digest: %s\n", v, file,
			strings.TrimPrefix(chartstest.Digest(archive), "sha256:"))
		s.Put("/charts/"+file, archive)
		s.Push(t, "charts/shop", strings.ReplaceAll(v, "+", "_"), "shop", v, archive)
	}
	s.Put("/charts/index.yaml", []byte(entries))
}

// sources are a chart repository's chart and a registry's, as a Helm root names each.
var sources = []struct {
	name string
	ref  func(s *chartstest.Server, versionRange string) charts.Ref
}{
	{name: "repository", ref: func(s *chartstest.Server, versionRange string) charts.Ref {
		return charts.Ref{Chart: "shop", Repository: s.URL + "/charts", Version: versionRange}
	}},
	{name: "registry", ref: func(s *chartstest.Server, versionRange string) charts.Ref {
		return charts.Ref{Chart: "oci://" + s.Host() + "/charts/shop", Version: versionRange}
	}},
}

// TestFetchRange fetches, for a range, the newest version of a chart repository's or a registry's chart the range
// admits, as Helm resolves it, and says which version it resolved before it says what it fetched.
func TestFetchRange(t *testing.T) {
	for _, src := range sources {
		for _, tt := range rangeCases {
			t.Run(src.name+": "+tt.name, func(t *testing.T) {
				t.Parallel()
				s := chartstest.NewServer(t)
				serveVersions(t, s)
				var out strings.Builder
				f, err := charts.Source{Client: s.Client(), Out: &out}.Fetch(context.Background(), src.ref(s, tt.versionRange))
				checkFetchedRange(t, f, err, out.String(), tt.versionRange, tt.want, tt.wantErr)
			})
		}
	}
}

// checkFetchedRange checks that a fetch of chart shop in versionRange fetched version want, and said which version it
// resolved before what it fetched, in out, or that it failed with an error containing wantErr.
func checkFetchedRange(t *testing.T, f charts.Fetched, err error, out, versionRange, want, wantErr string) {
	t.Helper()
	if wantErr != "" {
		if err == nil || !strings.Contains(err.Error(), wantErr) {
			t.Fatalf("Fetch() = %v, want an error containing %q", err, wantErr)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if f.Chart.Metadata.Version != want {
		t.Errorf("Fetch() = chart shop %s, want %s", f.Chart.Metadata.Version, want)
	}
	said := fmt.Sprintf("Resolved chart shop %s to %s.\nFetched chart shop %s from ", versionRange, want, want)
	if !strings.HasPrefix(out, said) {
		t.Errorf("Fetch() said %q, want it to start with %q", out, said)
	}
}

// TestNewest reads the newest version a range admits of a chart repository's chart from its index alone, and of a
// registry's from its tags alone, downloading no chart.
func TestNewest(t *testing.T) {
	for _, src := range sources {
		for _, tt := range rangeCases {
			t.Run(src.name+": "+tt.name, func(t *testing.T) {
				t.Parallel()
				s := chartstest.NewServer(t)
				serveVersions(t, s)
				got, err := charts.Source{Client: s.Client()}.Newest(context.Background(), src.ref(s, tt.versionRange))
				switch {
				case tt.wantErr != "":
					if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
						t.Fatalf("Newest() = %q, %v, want an error containing %q", got, err, tt.wantErr)
					}
				case err != nil:
					t.Fatal(err)
				case got != tt.want:
					t.Errorf("Newest() = %q, want %q", got, tt.want)
				}
				if i := slices.IndexFunc(s.Requests(), func(p string) bool {
					return strings.HasSuffix(p, ".tgz") || strings.Contains(p, "/manifests/") || strings.Contains(p, "/blobs/")
				}); i >= 0 {
					t.Errorf("Newest() asked for %s, want it to download no chart", s.Requests()[i])
				}
			})
		}
	}
}

// TestLook reads, as the controller, the newest version a range admits as Newest does, but refuses to connect to an
// address in the ranges it may not reach, and to follow a redirect that isn't https.
func TestLook(t *testing.T) {
	tests := []struct {
		name        string
		except      []string
		source      int
		serve       func(s *chartstest.Server)
		want        string
		wantRefused bool
	}{
		{name: "a repository outside the ranges", except: []string{"10.0.0.0/8"}, want: "1.10.1"},
		{name: "a registry outside the ranges", except: []string{"10.0.0.0/8"}, source: 1, want: "1.10.1"},
		{name: "a repository at an address in the ranges", except: []string{"10.0.0.0/8", "127.0.0.0/8"}, wantRefused: true},
		{name: "a registry at an address in the ranges", except: []string{"127.0.0.0/8", "::1/128"}, source: 1, wantRefused: true},
		{name: "an index redirected over plain http", except: []string{"10.0.0.0/8"}, wantRefused: true, serve: func(s *chartstest.Server) {
			s.Redirect("/charts/index.yaml", "http://"+s.Host()+"/charts/index.yaml")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := chartstest.NewServer(t)
			serveVersions(t, s)
			if tt.serve != nil {
				tt.serve(s)
			}
			base, ok := s.Client().Transport.(*http.Transport)
			if !ok {
				t.Fatalf("the test server's client has a %T", s.Client().Transport)
			}
			look, err := charts.NewLook(tt.except, base)
			if err != nil {
				t.Fatal(err)
			}
			ref := sources[tt.source].ref(s, "^1.2")
			got, err := look.Newest(context.Background(), deliverer.ChartSource(ref))
			switch {
			case tt.wantRefused:
				if !errors.Is(err, charts.ErrRefused) {
					t.Fatalf("Newest() = %q, %v, want ErrRefused", got, err)
				}
			case err != nil:
				t.Fatal(err)
			case got != tt.want:
				t.Errorf("Newest() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestNewLook refuses ranges that aren't address ranges.
func TestNewLook(t *testing.T) {
	if _, err := charts.NewLook([]string{"10.0.0.0/33"}, nil); err == nil || !strings.Contains(err.Error(), `"10.0.0.0/33"`) {
		t.Fatalf("NewLook() = %v, want an error naming the range", err)
	}
}
