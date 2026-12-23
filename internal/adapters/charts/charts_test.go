package charts_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"cobranch.dev/internal/adapters/charts"
	"cobranch.dev/internal/adapters/charts/chartstest"
)

// index is a chart repository's index.yaml listing one chart at version, its archive at url with digest, or none.
func index(name, version, url, digest string) []byte {
	entry := fmt.Sprintf("  %s:\n    - apiVersion: v2\n      name: %s\n      version: %s\n      urls: [%s]\n", name, name, version, url)
	if digest != "" {
		entry += "      digest: " + strings.TrimPrefix(digest, "sha256:") + "\n"
	}
	return []byte("apiVersion: v1\nentries:\n" + entry)
}

// fetchCase is one chart a test fetches: what the server holds, what is asked for, and what Fetch should answer.
type fetchCase struct {
	name        string
	serve       func(t *testing.T, s *chartstest.Server) string
	ref         func(s *chartstest.Server) charts.Ref
	wantURL     func(s *chartstest.Server) string
	wantVersion string
	wantErr     string
	wantRefused bool
}

// repositoryCases fetch charts of a chart repository.
func repositoryCases() []fetchCase {
	shop := func(s *chartstest.Server) charts.Ref {
		return charts.Ref{Chart: "shop", Repository: s.URL + "/charts", Version: "1.0.0"}
	}
	shopURL := func(s *chartstest.Server) string { return s.URL + "/charts/shop-1.0.0.tgz" }
	serveShop := func(name, version, indexed, url string, digested bool) func(t *testing.T, s *chartstest.Server) string {
		return func(t *testing.T, s *chartstest.Server) string {
			archive := chartstest.Archive(t, name, version, map[string]string{"templates/cm.yaml": "kind: ConfigMap\n"})
			digest := ""
			if digested {
				digest = chartstest.Digest(archive)
			}
			s.Put("/charts/index.yaml", index("shop", indexed, url, digest))
			s.Put("/charts/shop-1.0.0.tgz", archive)
			return chartstest.Digest(archive)
		}
	}
	return []fetchCase{
		{name: "a chart at its version, its archive's digest checked", serve: serveShop("shop", "1.0.0", "1.0.0", "shop-1.0.0.tgz", true),
			ref: shop, wantURL: shopURL, wantVersion: "1.0.0"},
		{name: "an index without digests", serve: serveShop("shop", "1.0.0", "1.0.0", "shop-1.0.0.tgz", false), ref: shop, wantURL: shopURL,
			wantVersion: "1.0.0"},
		{name: "a version the index writes with a leading v", serve: serveShop("shop", "v1.0.0", "v1.0.0", "shop-1.0.0.tgz", true),
			ref: shop, wantURL: shopURL, wantVersion: "v1.0.0"},
		{name: "an archive at an absolute address", serve: func(t *testing.T, s *chartstest.Server) string {
			return serveShop("shop", "1.0.0", "1.0.0", s.URL+"/charts/shop-1.0.0.tgz", true)(t, s)
		}, ref: shop, wantURL: shopURL, wantVersion: "1.0.0"},
		{name: "an archive other than the index lists", serve: func(t *testing.T, s *chartstest.Server) string {
			s.Put("/charts/index.yaml", index("shop", "1.0.0", "shop-1.0.0.tgz", chartstest.Digest([]byte("another"))))
			s.Put("/charts/shop-1.0.0.tgz", chartstest.Archive(t, "shop", "1.0.0", nil))
			return ""
		}, ref: shop, wantErr: "and the repository's index lists sha256:"},
		{name: "a version the index lacks", serve: serveShop("shop", "1.0.0", "1.0.0", "shop-1.0.0.tgz", true),
			ref: func(s *chartstest.Server) charts.Ref {
				return charts.Ref{Chart: "shop", Repository: s.URL + "/charts", Version: "2.0.0"}
			},
			wantErr: "the repository's index lists no chart shop at version 2.0.0"},
		{name: "an archive of another chart", serve: serveShop("cart", "1.0.0", "1.0.0", "shop-1.0.0.tgz", true), ref: shop,
			wantErr: "its archive holds chart cart 1.0.0, not shop 1.0.0"},
		{name: "an archive of another version", serve: serveShop("shop", "1.1.0", "1.0.0", "shop-1.0.0.tgz", true), ref: shop,
			wantErr: "its archive holds chart shop 1.1.0, not shop 1.0.0"},
		{name: "a repository without an index", serve: func(*testing.T, *chartstest.Server) string { return "" }, ref: shop,
			wantErr: "answered 404"},
		{name: "a repository over plain http", serve: serveShop("shop", "1.0.0", "1.0.0", "shop-1.0.0.tgz", true),
			ref: func(s *chartstest.Server) charts.Ref {
				return charts.Ref{Chart: "shop", Repository: strings.Replace(s.URL, "https", "http", 1) + "/charts", Version: "1.0.0"}
			}, wantRefused: true},
		{name: "an archive over plain http", serve: serveShop("shop", "1.0.0", "1.0.0", "http://charts.example.com/shop-1.0.0.tgz", true),
			ref: shop, wantRefused: true},
		{name: "a repository with credentials", serve: serveShop("shop", "1.0.0", "1.0.0", "shop-1.0.0.tgz", true),
			ref: func(s *chartstest.Server) charts.Ref {
				return charts.Ref{Chart: "shop", Repository: strings.Replace(s.URL, "https://", "https://u:p@", 1) + "/charts", Version: "1.0.0"}
			}, wantRefused: true},
	}
}

// redirectCases fetch a chart repository's archive that its address redirects: followed over TLS, refused otherwise.
func redirectCases() []fetchCase {
	moved := func(location func(s *chartstest.Server) string) func(t *testing.T, s *chartstest.Server) string {
		return func(t *testing.T, s *chartstest.Server) string {
			archive := chartstest.Archive(t, "shop", "1.0.0", nil)
			s.Put("/charts/index.yaml", index("shop", "1.0.0", "moved/shop-1.0.0.tgz", chartstest.Digest(archive)))
			s.Put("/charts/shop-1.0.0.tgz", archive)
			s.Redirect("/charts/moved/shop-1.0.0.tgz", location(s))
			return chartstest.Digest(archive)
		}
	}
	shop := func(s *chartstest.Server) charts.Ref {
		return charts.Ref{Chart: "shop", Repository: s.URL + "/charts", Version: "1.0.0"}
	}
	return []fetchCase{
		{name: "an archive redirected over TLS", serve: moved(func(s *chartstest.Server) string { return s.URL + "/charts/shop-1.0.0.tgz" }),
			ref: shop, wantURL: func(s *chartstest.Server) string { return s.URL + "/charts/moved/shop-1.0.0.tgz" }, wantVersion: "1.0.0"},
		{name: "an archive redirected to plain http", serve: moved(func(s *chartstest.Server) string { return "http://" + s.Host() + "/charts/shop-1.0.0.tgz" }),
			ref: shop, wantRefused: true},
	}
}

// registryCases fetch charts of an OCI registry.
func registryCases() []fetchCase {
	metrics := func(version string) func(s *chartstest.Server) charts.Ref {
		return func(s *chartstest.Server) charts.Ref {
			return charts.Ref{Chart: "oci://" + s.Host() + "/charts/metrics", Version: version}
		}
	}
	push := func(name, tag, version string) func(t *testing.T, s *chartstest.Server) string {
		return func(t *testing.T, s *chartstest.Server) string {
			return s.Push(t, "charts/metrics", tag, name, version, chartstest.Archive(t, name, version, nil))
		}
	}
	return []fetchCase{
		{name: "a chart of a registry, by the manifest's digest", serve: push("metrics", "1.4.2", "1.4.2"), ref: metrics("1.4.2"),
			wantURL: func(s *chartstest.Server) string { return "oci://" + s.Host() + "/charts/metrics:1.4.2" }, wantVersion: "1.4.2"},
		{name: "a version whose + its tag writes _", serve: push("metrics", "1.4.2_build.7", "1.4.2+build.7"), ref: metrics("1.4.2+build.7"),
			wantURL:     func(s *chartstest.Server) string { return "oci://" + s.Host() + "/charts/metrics:1.4.2_build.7" },
			wantVersion: "1.4.2+build.7"},
		{name: "a registry's chart of another name", serve: push("logs", "1.4.2", "1.4.2"), ref: metrics("1.4.2"),
			wantErr: "its archive holds chart logs 1.4.2, not metrics 1.4.2"},
		{name: "a tag the registry lacks", serve: push("metrics", "1.4.2", "1.4.2"), ref: metrics("1.5.0"), wantErr: "pulling "},
		{name: "an address with a tag", serve: push("metrics", "1.4.2", "1.4.2"),
			ref: func(s *chartstest.Server) charts.Ref {
				return charts.Ref{Chart: "oci://" + s.Host() + "/charts/metrics:1.4.2", Version: "1.4.2"}
			}, wantRefused: true},
	}
}

// TestFetch fetches a chart of a chart repository as Helm does, its archive the one the index lists, and a chart of
// an OCI registry as Helm's registry client pulls it, each the chart asked for, at its version, over TLS alone, its
// redirects included.
func TestFetch(t *testing.T) {
	for _, tt := range slices.Concat(repositoryCases(), redirectCases(), registryCases()) {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := chartstest.NewServer(t)
			wantDigest := tt.serve(t, s)
			var out strings.Builder
			f, err := charts.Source{Client: s.Client(), Out: &out}.Fetch(context.Background(), tt.ref(s))
			switch {
			case tt.wantRefused:
				if !errors.Is(err, charts.ErrRefused) {
					t.Fatalf("Fetch() = %v, want ErrRefused", err)
				}
				return
			case tt.wantErr != "":
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Fetch() = %v, want an error containing %q", err, tt.wantErr)
				}
				return
			case err != nil:
				t.Fatal(err)
			}
			if f.URL != tt.wantURL(s) || f.Digest != wantDigest || f.Chart.Metadata.Version != tt.wantVersion || len(f.Archive) == 0 {
				t.Errorf("Fetch() = chart %s %s from %s, %s, want %s from %s, %s", f.Chart.Name(), f.Chart.Metadata.Version, f.URL, f.Digest,
					tt.wantVersion, tt.wantURL(s), wantDigest)
			}
			if want := fmt.Sprintf("Fetched chart %s %s from %s, %s.\n", f.Chart.Name(), tt.wantVersion, tt.wantURL(s), wantDigest); out.String() != want {
				t.Errorf("Fetch() said %q, want %q", out.String(), want)
			}
		})
	}
}

// TestFetchLimits refuses an index or an archive past what Cobranch reads: one read up to its limit when its length
// isn't given, and one refused unread when it is.
func TestFetchLimits(t *testing.T) {
	tests := []struct {
		name    string
		serve   func(s *chartstest.Server)
		wantErr string
	}{
		{name: "an index too large", serve: func(s *chartstest.Server) { s.Put("/charts/index.yaml", make([]byte, charts.MaxIndexSize+1)) },
			wantErr: "/charts/index.yaml holds more than the 64 MiB Cobranch reads"},
		{name: "an archive too large", serve: func(s *chartstest.Server) {
			s.Put("/charts/index.yaml", index("shop", "1.0.0", "shop-1.0.0.tgz", ""))
			s.PutZeros("/charts/shop-1.0.0.tgz", charts.MaxArchiveSize+1)
		}, wantErr: "/charts/shop-1.0.0.tgz holds more than the 100 MiB Cobranch reads"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := chartstest.NewServer(t)
			tt.serve(s)
			_, err := charts.Source{Client: s.Client()}.Fetch(context.Background(), charts.Ref{Chart: "shop", Repository: s.URL + "/charts", Version: "1.0.0"})
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Fetch() = %v, want an error containing %q", err, tt.wantErr)
			}
		})
	}
}
