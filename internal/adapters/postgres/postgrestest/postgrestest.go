// Package postgrestest gives tests a database of their own on a real PostgreSQL server.
package postgrestest

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
)

// ServerEnv names the variable that holds the test server's URL. CI sets it; without it, tests that need a database
// are skipped, except in CI, where they fail.
const ServerEnv = "COBRANCH_TEST_DATABASE_URL"

// Database creates an empty database on the server ServerEnv names, drops it when the test ends, and returns its URL.
func Database(t testing.TB) string {
	t.Helper()
	serverURL := testServerURL(t)
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, serverURL)
	if err != nil {
		t.Fatalf("connecting to the test server: %v", err)
	}
	name := "test_" + strings.ToLower(rand.Text())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("creating database %s: %v", name, err)
	}
	t.Cleanup(func() {
		defer func() { _ = admin.Close(ctx) }()
		if _, err := admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			t.Errorf("dropping database %s: %v", name, err)
		}
	})
	return databaseURL(t, serverURL, name)
}

// testServerURL is the URL of the server ServerEnv names. It skips the test when there is none, or fails it in CI.
func testServerURL(t testing.TB) string {
	t.Helper()
	serverURL := os.Getenv(ServerEnv)
	if serverURL == "" {
		if os.Getenv("CI") != "" {
			t.Fatal(ServerEnv + " is not set, and CI must run the tests that need a database")
		}
		t.Skip(ServerEnv + " is not set")
	}
	return serverURL
}

// databaseURL is the URL of database name on the server at serverURL.
func databaseURL(t testing.TB, serverURL, name string) string {
	t.Helper()
	u, err := url.Parse(serverURL)
	if err != nil {
		t.Fatalf("parsing %s: %v", ServerEnv, err)
	}
	u.Path = "/" + name
	return u.String()
}

// Copy copies the database at sourceURL, which Database created, into a new one, as restoring a backup of it would,
// drops the copy when the test ends, and returns its URL. It ends every other session on the source first, since
// PostgreSQL copies only a database nobody is connected to; their pools connect again as they need.
func Copy(t testing.TB, sourceURL string) string {
	t.Helper()
	ctx := context.Background()
	serverURL := os.Getenv(ServerEnv)
	admin, err := pgx.Connect(ctx, serverURL)
	if err != nil {
		t.Fatalf("connecting to the test server: %v", err)
	}
	defer func() { _ = admin.Close(ctx) }()
	source, err := url.Parse(sourceURL)
	if err != nil {
		t.Fatalf("parsing the source's URL: %v", err)
	}
	from := strings.TrimPrefix(source.Path, "/")
	if _, err := admin.Exec(ctx, "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1", from); err != nil {
		t.Fatalf("ending the sessions on %s: %v", from, err)
	}
	return copyDatabase(t, serverURL, from)
}

// copyDatabase copies database from, which nobody is connected to, on the server at serverURL into a new one, drops
// the copy when the test ends, and returns its URL.
func copyDatabase(t testing.TB, serverURL, from string) string {
	t.Helper()
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, serverURL)
	if err != nil {
		t.Fatalf("connecting to the test server: %v", err)
	}
	defer func() { _ = admin.Close(ctx) }()
	name := "test_" + strings.ToLower(rand.Text())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name+" TEMPLATE "+pgx.Identifier{from}.Sanitize()); err != nil {
		t.Fatalf("copying %s into %s: %v", from, name, err)
	}
	t.Cleanup(func() {
		cleanup, err := pgx.Connect(ctx, serverURL)
		if err != nil {
			t.Errorf("connecting to the test server: %v", err)
			return
		}
		defer func() { _ = cleanup.Close(ctx) }()
		if _, err := cleanup.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			t.Errorf("dropping database %s: %v", name, err)
		}
	})
	return databaseURL(t, serverURL, name)
}

// template is a template database a test process built, once, for the tests that copy it.
type template struct {
	once      sync.Once
	serverURL string
	name      string
	buildErr  error
}

// templates are the template databases this test process built, by the key their tests asked for them under, which
// Main drops once the tests end.
var templates = struct {
	sync.Mutex
	byKey map[string]*template
}{byKey: map[string]*template{}}

// FromTemplate returns the URL of a new database, dropped when the test ends, copied from the template database that
// build brought to the state key names. The first test of the process to ask for key builds the template, on a
// database of its own at the URL build is given, and every test that asks for key after it copies that: copying a
// database takes a fraction of the time that migrating one does, and the tests of a package migrate hundreds. A
// package whose tests call it runs them through Main, which drops the templates once they end.
func FromTemplate(t testing.TB, key string, build func(ctx context.Context, url string) error) string {
	t.Helper()
	serverURL := testServerURL(t)
	templates.Lock()
	tpl, ok := templates.byKey[key]
	if !ok {
		tpl = &template{serverURL: serverURL}
		templates.byKey[key] = tpl
	}
	templates.Unlock()
	tpl.once.Do(func() { tpl.name, tpl.buildErr = buildTemplate(context.Background(), serverURL, build) })
	if tpl.buildErr != nil {
		t.Fatalf("building the template database of %s: %v", key, tpl.buildErr)
	}
	return copyDatabase(t, serverURL, tpl.name)
}

// buildTemplate creates a database on the server at serverURL, lets build bring it to its state, and marks it a
// template nobody connects to again, which only copies read. It returns the database's name.
func buildTemplate(ctx context.Context, serverURL string, build func(ctx context.Context, url string) error) (string, error) {
	admin, err := pgx.Connect(ctx, serverURL)
	if err != nil {
		return "", fmt.Errorf("connecting to the test server: %w", err)
	}
	defer func() { _ = admin.Close(ctx) }()
	name := "test_template_" + strings.ToLower(rand.Text())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		return "", fmt.Errorf("creating database %s: %w", name, err)
	}
	u, err := url.Parse(serverURL)
	if err != nil {
		return "", fmt.Errorf("parsing %s: %w", ServerEnv, err)
	}
	u.Path = "/" + name
	buildErr := build(ctx, u.String())
	if buildErr == nil {
		_, buildErr = admin.Exec(ctx, "ALTER DATABASE "+name+" WITH ALLOW_CONNECTIONS false IS_TEMPLATE true")
	}
	if buildErr == nil {
		// Whatever build left connected would make every copy fail.
		_, buildErr = admin.Exec(ctx, "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1", name)
	}
	if buildErr != nil {
		if err := dropTemplate(ctx, serverURL, name); err != nil {
			buildErr = errors.Join(buildErr, err)
		}
		return "", fmt.Errorf("building database %s: %w", name, buildErr)
	}
	return name, nil
}

// dropTemplate drops the template database name on the server at serverURL.
func dropTemplate(ctx context.Context, serverURL, name string) error {
	admin, err := pgx.Connect(ctx, serverURL)
	if err != nil {
		return fmt.Errorf("connecting to the test server: %w", err)
	}
	defer func() { _ = admin.Close(ctx) }()
	// PostgreSQL refuses to drop a template.
	if _, err := admin.Exec(ctx, "ALTER DATABASE "+name+" WITH IS_TEMPLATE false"); err != nil {
		return fmt.Errorf("unmarking template %s: %w", name, err)
	}
	if _, err := admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
		return fmt.Errorf("dropping template %s: %w", name, err)
	}
	return nil
}

// Main runs the tests of m, drops the template databases FromTemplate built for them, and returns the code the test
// binary exits with: a package whose tests call FromTemplate calls it from its TestMain.
func Main(m *testing.M) int {
	code := m.Run()
	templates.Lock()
	defer templates.Unlock()
	for key, tpl := range templates.byKey {
		if tpl.name == "" {
			continue
		}
		if err := dropTemplate(context.Background(), tpl.serverURL, tpl.name); err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "dropping the template database of %s: %v\n", key, err) // stderr is all a test binary has
			code = 1
		}
	}
	return code
}
