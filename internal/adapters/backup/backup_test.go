package backup_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"gocloud.dev/blob"
	"gocloud.dev/blob/memblob"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/adapters/backup"
	"cobranch.dev/internal/adapters/postgres"
	"cobranch.dev/internal/adapters/postgres/postgrestest"
	"cobranch.dev/internal/services/auth"
)

// TestMain runs the package's tests through postgrestest.Main, which drops the template TestRestore copies.
func TestMain(m *testing.M) {
	os.Exit(postgrestest.Main(m))
}

// dumper writes dump, or fails with err after writing it.
type dumper struct {
	dump string
	err  error
}

func (d dumper) Dump(_ context.Context, w io.Writer) error {
	if _, err := io.WriteString(w, d.dump); err != nil {
		return fmt.Errorf("writing the dump: %w", err)
	}
	return d.err
}

var startedAt = time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)

func TestRun(t *testing.T) {
	failed := errors.New("pg_dump: connection refused")
	tests := []struct {
		name    string
		dumper  dumper
		objects map[string]string // the object store's, nil for none: the store is the database
		want    map[string]string // the target's objects, but the manifest
		wantErr error
	}{
		{name: "the database alone", dumper: dumper{dump: "PGDMP"},
			want: map[string]string{"2026-12-15T03-00-00Z/database.dump": "PGDMP"}},
		{name: "the database and the store's objects", dumper: dumper{dump: "PGDMP"},
			objects: map[string]string{"git/r1/pack-1.pack": "PACK", "logs/r1/run1/step": "hello\n", "uploads/o1/u1": "png"},
			want: map[string]string{"2026-12-15T03-00-00Z/database.dump": "PGDMP",
				"2026-12-15T03-00-00Z/objects/git/r1/pack-1.pack": "PACK", "2026-12-15T03-00-00Z/objects/logs/r1/run1/step": "hello\n",
				"2026-12-15T03-00-00Z/objects/uploads/o1/u1": "png"}},
		{name: "an empty store", dumper: dumper{dump: "PGDMP"}, objects: map[string]string{},
			want: map[string]string{"2026-12-15T03-00-00Z/database.dump": "PGDMP"}},
		{name: "a dump that fails", dumper: dumper{dump: "PGD", err: failed}, objects: map[string]string{"git/r1/pack-1.pack": "PACK"},
			want: map[string]string{}, wantErr: failed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			target := memblob.OpenBucket(nil)
			run := backup.Backup{Target: target, Dumper: tt.dumper, Version: "abc1234", Now: func() time.Time { return startedAt }}
			if tt.objects != nil {
				run.Store = memblob.OpenBucket(nil)
				putAll(t, run.Store, tt.objects)
			}
			manifest, folder, err := run.Run(ctx)
			if folder != "2026-12-15T03-00-00Z/" {
				t.Errorf("Run() wrote folder %q, want 2026-12-15T03-00-00Z/", folder)
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Run() = %v, want %v", err, tt.wantErr)
			}
			got := readAll(t, target)
			stored, complete := got[folder+backup.ManifestKey]
			delete(got, folder+backup.ManifestKey)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("the target holds %v, want %v", got, tt.want)
			}
			if complete != (tt.wantErr == nil) {
				t.Fatalf("the target holds a manifest: %t, want %t", complete, tt.wantErr == nil)
			}
			if complete {
				checkManifest(t, stored, manifest, tt.dumper.dump, tt.objects)
			}
		})
	}
}

// checkManifest checks the stored manifest is what Run returned, and that it counts the dump and the objects.
func checkManifest(t *testing.T, stored string, manifest backup.Manifest, dump string, objects map[string]string) {
	t.Helper()
	var read backup.Manifest
	if err := json.Unmarshal([]byte(stored), &read); err != nil {
		t.Fatalf("reading the manifest: %v", err)
	}
	if !reflect.DeepEqual(read, manifest) {
		t.Errorf("the stored manifest is %+v, Run() returned %+v", read, manifest)
	}
	want := backup.Manifest{Version: "abc1234", StartedAt: startedAt, FinishedAt: startedAt,
		Database: backup.Object{Key: backup.DatabaseKey, Size: int64(len(dump))}}
	if objects != nil {
		want.Objects = &backup.Objects{Prefix: backup.ObjectsPrefix, Count: len(objects)}
		for _, body := range objects {
			want.Objects.SizeBytes += int64(len(body))
		}
	}
	if !reflect.DeepEqual(manifest, want) {
		t.Errorf("the manifest is %+v, want %+v", manifest, want)
	}
}

func putAll(t *testing.T, bucket *blob.Bucket, objects map[string]string) {
	t.Helper()
	for key, body := range objects {
		if err := bucket.WriteAll(context.Background(), key, []byte(body), nil); err != nil {
			t.Fatal(err)
		}
	}
}

func readAll(t *testing.T, bucket *blob.Bucket) map[string]string {
	t.Helper()
	ctx := context.Background()
	objects := map[string]string{}
	it := bucket.List(nil)
	for {
		obj, err := it.Next(ctx)
		if errors.Is(err, io.EOF) {
			return objects
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := bucket.ReadAll(ctx, obj.Key)
		if err != nil {
			t.Fatal(err)
		}
		objects[obj.Key] = string(body)
	}
}

// TestRestore backs up a database of Cobranch's schema whose objects are large objects, with pg_dump, restores the
// backup into an empty database with pg_restore, as the design's restore does, and reads the objects and the schema's
// version back. It needs pg_dump and pg_restore of the test server's major version or newer, and skips without them.
func TestRestore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sourceURL := postgrestest.FromTemplate(t, "Cobranch's schema", migrate)
	restoredURL := postgrestest.Database(t)
	source, err := postgres.Connect(ctx, sourceURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(source.Close)
	checkPgTools(ctx, t, source)
	objects := map[string]string{"git/r1/pack-1.pack": "PACK", "uploads/o1/u1": "png"}
	putAll(t, postgres.Bucket(source), objects)
	recordEvent(ctx, t, source)

	target := memblob.OpenBucket(nil)
	_, folder, err := backup.Backup{Target: target, Dumper: backup.PgDump{DatabaseURL: sourceURL}, Version: "abc1234"}.Run(ctx)
	if err != nil {
		t.Fatalf("Run() = %v", err)
	}
	dump, err := target.ReadAll(ctx, folder+backup.DatabaseKey)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), backup.DatabaseKey)
	if err := os.WriteFile(path, dump, 0o600); err != nil {
		t.Fatal(err)
	}
	restore := exec.CommandContext(ctx, "pg_restore", "--no-owner", "--exit-on-error", "--single-transaction",
		"--dbname="+restoredURL, path)
	if out, err := restore.CombinedOutput(); err != nil {
		t.Fatalf("pg_restore: %v: %s", err, out)
	}
	restored, err := postgres.Connect(ctx, restoredURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restored.Close)
	if got := readAll(t, postgres.Bucket(restored)); !reflect.DeepEqual(got, objects) {
		t.Errorf("the restored database holds objects %v, want %v", got, objects)
	}
	if got, want := schemaVersion(ctx, t, restored), schemaVersion(ctx, t, source); got != want {
		t.Errorf("the restored database's schema is at %d, want %d", got, want)
	}
	if got := count(ctx, t, restored, "organizations"); got != 1 {
		t.Errorf("the restored database holds %d organizations, want the one", got)
	}
	if got := count(ctx, t, restored, "recent_events"); got != 0 {
		t.Errorf("the restored database holds %d recent events, want none: their transactions' IDs are the old server's", got)
	}
}

// migrate brings the database at url to Cobranch's schema: the template TestRestore's databases copy.
func migrate(ctx context.Context, url string) error {
	pool, err := postgres.Connect(ctx, url)
	if err != nil {
		return fmt.Errorf("connecting to %s: %w", url, err)
	}
	defer pool.Close()
	schema, err := postgres.NewSchema(pool, migrations.FS, migrations.Go...)
	if err != nil {
		return fmt.Errorf("reading the schema's migrations: %w", err)
	}
	defer func() { _ = schema.Close() }() // holds nothing once migrated
	if err := schema.MigrateUntilDone(ctx, time.Second); err != nil {
		return fmt.Errorf("migrating: %w", err)
	}
	return nil
}

// checkPgTools skips the test unless pg_dump and pg_restore are on the PATH, of the server's major version or newer, and
// fails it in CI, which installs them (.tekton/scripts/pg-client.sh).
func checkPgTools(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	skip := t.Skipf
	if os.Getenv("CI") != "" {
		skip = t.Fatalf
	}
	var serverVersion int
	if err := pool.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&serverVersion); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"pg_dump", "pg_restore"} {
		out, err := exec.CommandContext(ctx, tool, "--version").Output()
		if err != nil {
			skip("%s isn't on the PATH: %v", tool, err)
		}
		m := regexp.MustCompile(`\) (\d+)`).FindSubmatch(out)
		if m == nil {
			t.Fatalf("%s --version says %q", tool, strings.TrimSpace(string(out)))
		}
		if major, _ := strconv.Atoi(string(m[1])); major < serverVersion/10000 {
			skip("%s is of PostgreSQL %d, older than the server's %d", tool, major, serverVersion/10000)
		}
	}
}

// recordEvent writes an organization and an event of it into the database pool reaches, as Cobranch records them.
func recordEvent(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	orgID := uuid.New()
	for _, statement := range []string{
		"INSERT INTO organizations (id, slug, name, membership_role_id) VALUES ($1, 'acme', 'Acme', '" + auth.RoleMember.String() + "')",
		`INSERT INTO recent_events (id, org_id, kind, event) VALUES (uuidv7(), $1, 'push', '{"kind": "push"}')`,
	} {
		if _, err := pool.Exec(ctx, statement, orgID); err != nil {
			t.Fatal(err)
		}
	}
}

// count counts the rows of table in the database pool reaches.
func count(ctx context.Context, t *testing.T, pool *pgxpool.Pool, table string) int64 {
	t.Helper()
	var rows int64
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func schemaVersion(ctx context.Context, t *testing.T, pool *pgxpool.Pool) int64 {
	t.Helper()
	var version int64
	if err := pool.QueryRow(ctx, "SELECT max(version_id) FROM goose_db_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	return version
}
