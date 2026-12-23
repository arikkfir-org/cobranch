package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"io"
	"maps"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	gocloudblob "gocloud.dev/blob"
	"golang.org/x/crypto/ssh"

	"cobranch.dev/internal/adapters/blob"
	"cobranch.dev/internal/adapters/postgres"
	"cobranch.dev/internal/adapters/postgres/postgrestest"
	"cobranch.dev/internal/system/config"
)

// TestRunGitWorkloads runs a push worker and a Git server on one database, which keeps the packs too, and checks that
// both turn ready once it is migrated, that the Git server asks a client without a credential for one, over HTTPS and
// over SSH with its host key, and that the push worker takes no calls.
func TestRunGitWorkloads(t *testing.T) {
	t.Parallel()
	worker, gitServer, sshAddr := freeAddr(t), freeAddr(t), freeAddr(t)
	hostKey := hostKeyPEM(t)
	workerEnv := variables{"COBRANCH_DATABASE_URL": postgrestest.Database(t), "COBRANCH_GIT_DATA_DIR": t.TempDir(), "COBRANCH_HTTP_ADDR": worker}
	gitServerEnv := maps.Clone(workerEnv)
	gitServerEnv["COBRANCH_HTTP_ADDR"], gitServerEnv["COBRANCH_GIT_SSH_ADDR"] = gitServer, sshAddr
	gitServerEnv["COBRANCH_GIT_SSH_HOST_KEY"] = string(pem.EncodeToMemory(hostKey.block))
	start(t, "push-worker", workerEnv, runPushWorker)
	if status, _ := waitReady(t, worker, func(status int, _ string) bool { return status != 0 }); status != 503 {
		t.Fatalf("the push worker's /readyz before cobranch migrate = %d, want 503", status)
	}
	start(t, "git-server", gitServerEnv, runGitServer)
	migrate(t, workerEnv)
	for name, addr := range map[string]string{"push worker": worker, "Git server": gitServer} {
		if status, body := waitReady(t, addr, func(status int, _ string) bool { return status == 200 }); status != 200 {
			t.Errorf("the %s's /readyz after cobranch migrate = %d %q, want 200", name, status, body)
		}
	}
	if status, body := get(gitServer, "GET", "/acme/website.git/info/refs?service=git-upload-pack", ""); status != 401 || !strings.Contains(body, "personal token") {
		t.Errorf("a fetch without a credential = %d %q, want 401", status, body)
	}
	if status, _ := get(worker, "POST", "/v1/pushes", "{}"); status != 404 {
		t.Errorf("a push sent to the push worker = %d, want 404: it serves only its health", status)
	}
	checkSSHRefuses(t, sshAddr, hostKey.public)
}

// hostKey is a new SSH host key, as a PEM block and its public half.
type hostKey struct {
	block  *pem.Block
	public ssh.PublicKey
}

// hostKeyPEM makes a new Ed25519 host key.
func hostKeyPEM(t *testing.T) hostKey {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(private, "")
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	return hostKey{block: block, public: key}
}

// checkSSHRefuses checks that the SSH server at addr shows host key want, and refuses a key nobody added.
func checkSSHRefuses(t *testing.T, addr string, want ssh.PublicKey) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{User: "git", Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyCallback: ssh.FixedHostKey(want),
		Timeout: 10 * time.Second})
	if err == nil {
		_ = conn.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "unable to authenticate") {
		t.Errorf("an SSH key nobody added = %v, want the host key accepted and the key refused", err)
	}
}

// start runs workload's run, configured by env, until the test ends, as its subcommand would.
func start(t *testing.T, workload string, env variables, run func(ctx context.Context, lookup config.Lookup, logs io.Writer) error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, env.lookup, io.Discard) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("%s = %v after it was asked to stop", workload, err)
		}
	})
}

// TestWorkloadsStopWhenTheyCantServe runs workloads that can't serve all they should: each returns the error instead
// of serving the rest, the push worker without its health endpoints, the Git server without SSH.
func TestWorkloadsStopWhenTheyCantServe(t *testing.T) {
	t.Parallel()
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() }) // once the subtests end
	key := string(pem.EncodeToMemory(hostKeyPEM(t).block))
	database, store := postgrestest.Database(t), t.TempDir()
	tests := []struct {
		name    string
		run     func(ctx context.Context, lookup config.Lookup, logs io.Writer) error
		env     variables
		wantErr string
	}{
		{name: "a push worker on a held address", run: runPushWorker, env: variables{"COBRANCH_HTTP_ADDR": held.Addr().String()},
			wantErr: "address already in use"},
		{name: "a Git server on a held SSH address", run: runGitServer,
			env:     variables{"COBRANCH_HTTP_ADDR": freeAddr(t), "COBRANCH_GIT_SSH_ADDR": held.Addr().String(), "COBRANCH_GIT_SSH_HOST_KEY": key},
			wantErr: "listening for SSH"},
		{name: "a Git server with a host key that isn't one", run: runGitServer,
			env:     variables{"COBRANCH_HTTP_ADDR": freeAddr(t), "COBRANCH_GIT_SSH_ADDR": freeAddr(t), "COBRANCH_GIT_SSH_HOST_KEY": "nope"},
			wantErr: "reading COBRANCH_GIT_SSH_HOST_KEY"},
		{name: "a Git server moving its store to itself", run: runGitServer,
			env:     variables{"COBRANCH_HTTP_ADDR": freeAddr(t), "COBRANCH_BLOB_URL": "", "COBRANCH_BLOB_MOVE_FROM_URL": "postgres://"},
			wantErr: "objects can't move from the database to itself"},
		{name: "maintenance moving its store to itself", run: runMaintenance,
			env:     variables{"COBRANCH_BLOB_URL": "postgres://", "COBRANCH_BLOB_MOVE_FROM_URL": "postgres://"},
			wantErr: "objects can't move from the database to itself"},
		{name: "maintenance deleting from the store objects are in", run: runMaintenance,
			env:     variables{"COBRANCH_BLOB_URL": "file://" + store, "COBRANCH_BLOB_RETIRED_URL": "file://" + store + "/"},
			wantErr: "holds the objects: it is no store they moved from"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := variables{"COBRANCH_DATABASE_URL": database, "COBRANCH_BLOB_URL": "file://" + t.TempDir(), "COBRANCH_GIT_DATA_DIR": t.TempDir()}
			maps.Copy(env, tt.env)
			checkStops(t, env, tt.run, tt.wantErr)
		})
	}
}

// checkStops checks that run, configured by env, returns an error that says want by itself, within 10 seconds.
func checkStops(t *testing.T, env variables, run func(ctx context.Context, lookup config.Lookup, logs io.Writer) error, want string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx, env.lookup, io.Discard) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("the workload = %v, want an error that says %q", err, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the workload didn't return")
	}
}

// TestRunMaintenanceDeletesFromTheDatabase runs maintenance once packs moved out of the database into a directory: it
// deletes them from the database and vacuums it to give their disk back, past an object it fails to delete, which fails the run.
func TestRunMaintenanceDeletesFromTheDatabase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	databaseURL := postgrestest.Database(t)
	env := variables{"COBRANCH_DATABASE_URL": databaseURL, "COBRANCH_GIT_DATA_DIR": t.TempDir()}
	migrate(t, env)
	pool, err := postgres.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dir := t.TempDir()
	current, err := blob.Open(ctx, "file://"+dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = current.Close() }()
	pack := make([]byte, 1<<20)
	_, _ = rand.Read(pack) // never fails
	movedKey, failingKey := blob.PackKey(uuid.New(), uuid.Nil, "pack-1.pack"), blob.PackKey(uuid.New(), uuid.New(), "pack-2.pack")
	for _, store := range []*gocloudblob.Bucket{postgres.Bucket(pool), current} {
		if err := store.WriteAll(ctx, movedKey, pack, nil); err != nil {
			t.Fatal(err)
		}
	}
	// A row whose large object is gone: deleting it fails.
	if _, err := pool.Exec(ctx, "INSERT INTO blobs (key, content_oid, size, md5) VALUES ($1, 4000000000, 1, '\\x00')",
		[]byte(failingKey)); err != nil {
		t.Fatal(err)
	}
	env["COBRANCH_BLOB_URL"], env["COBRANCH_BLOB_RETIRED_URL"] = "file://"+dir, "postgres://"
	env["COBRANCH_BLOB_RETIRED_DELETES"] = "unreferenced"
	const fileQuery = "SELECT pg_relation_filenode('pg_catalog.pg_largeobject')::bigint"
	var fileBefore, fileAfter int64
	if err := pool.QueryRow(ctx, fileQuery).Scan(&fileBefore); err != nil {
		t.Fatal(err)
	}
	if err := runMaintenance(ctx, env.lookup, io.Discard); err == nil || !strings.Contains(err.Error(), "pack-2.pack") {
		t.Errorf("runMaintenance() = %v, want it to fail on pack-2.pack", err)
	}
	var leftKeys []string
	if err := pool.QueryRow(ctx, "SELECT array_agg(convert_from(key, 'UTF8')) FROM blobs").Scan(&leftKeys); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(leftKeys, []string{failingKey}) {
		t.Errorf("the database holds %q; want only %s", leftKeys, failingKey)
	}
	// The vacuum writes a new file. Its size says nothing here: PostgreSQL keeps the deleted rows in it while a
	// transaction of another test's database is open.
	if err := pool.QueryRow(ctx, fileQuery).Scan(&fileAfter); err != nil {
		t.Fatal(err)
	}
	if fileAfter == fileBefore {
		t.Error("the database's large objects are in the same file; want it vacuumed")
	}
	if got, err := current.ReadAll(ctx, movedKey); !bytes.Equal(got, pack) || err != nil {
		t.Errorf("the directory holds %d bytes of %s, %v; want the pack", len(got), movedKey, err)
	}
}

// TestRunMaintenanceMoves runs maintenance while packs move from a directory into the database: it copies them over
// and leaves the directory as it was. Once the move is over, it deletes from the directory what the database holds and
// what nothing needs, and leaves what Cobranch didn't write.
func TestRunMaintenanceMoves(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	databaseURL := postgrestest.Database(t)
	env := variables{"COBRANCH_DATABASE_URL": databaseURL, "COBRANCH_GIT_DATA_DIR": t.TempDir()}
	migrate(t, env)
	dir := t.TempDir()
	old, err := blob.Open(ctx, "file://"+dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = old.Close() }()
	if err := old.WriteAll(ctx, "git/repo/upload/pack-1.pack", []byte("PACK"), nil); err != nil {
		t.Fatal(err)
	}
	env["COBRANCH_BLOB_MOVE_FROM_URL"] = "file://" + dir
	if err := runMaintenance(ctx, env.lookup, io.Discard); err != nil {
		t.Fatalf("runMaintenance() = %v", err)
	}
	pool, err := postgres.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for name, store := range map[string]*gocloudblob.Bucket{"the database": postgres.Bucket(pool), "the directory": old} {
		if got, err := store.ReadAll(ctx, "git/repo/upload/pack-1.pack"); string(got) != "PACK" || err != nil {
			t.Errorf("%s holds %q, %v; want PACK", name, got, err)
		}
	}
	logKey := blob.LogKey(uuid.New(), uuid.New(), "main")
	for _, key := range []string{logKey, "notes/readme"} {
		if err := old.WriteAll(ctx, key, []byte("left behind"), nil); err != nil {
			t.Fatal(err)
		}
	}
	delete(env, "COBRANCH_BLOB_MOVE_FROM_URL")
	env["COBRANCH_BLOB_RETIRED_URL"] = "file://" + dir
	env["COBRANCH_BLOB_RETIRED_DELETES"] = "unreferenced"
	if err := runMaintenance(ctx, env.lookup, io.Discard); err != nil {
		t.Fatalf("runMaintenance() = %v", err)
	}
	for _, key := range []string{"git/repo/upload/pack-1.pack", logKey} {
		if ok, err := old.Exists(ctx, key); ok || err != nil {
			t.Errorf("the directory holds %s: %t, %v; want it deleted", key, ok, err)
		}
	}
	if ok, err := old.Exists(ctx, "notes/readme"); !ok || err != nil {
		t.Errorf("the directory holds notes/readme: %t, %v; want it kept, as Cobranch doesn't write it", ok, err)
	}
}
