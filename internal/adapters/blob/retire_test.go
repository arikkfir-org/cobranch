package blob

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"gocloud.dev/blob"
	"gocloud.dev/blob/memblob"

	"cobranch.dev/internal/adapters/postgres"
	"cobranch.dev/internal/services/artifacts"
)

// retiredObject is an object of the retired store: what the current store holds under its key, if anything, and what
// the rows say of it when the current store lacks it.
type retiredObject struct {
	key, retired, current string
	need                  Need
}

var (
	repoID, runID = uuid.New(), uuid.New()
	// retiredObjects are one object of each finding.
	retiredObjects = []retiredObject{
		{key: PackKey(repoID, uuid.New(), "pack-1.pack"), retired: "PACK1", current: "PACK1"},
		{key: PackKey(repoID, uuid.New(), "pack-2.pack"), retired: "PACK2", current: "PACKX"},
		{key: PackKey(repoID, uuid.New(), "pack-3.pack"), retired: "PACK3", current: "PACK33"},
		{key: LogKey(repoID, runID, "main"), retired: "kept", need: Needed},
		{key: LogKey(repoID, uuid.New(), "main"), retired: "expired", need: Unneeded},
		{key: "backups/database.dump", retired: "not ours", need: NeedUnknown},
	}
)

// writeStores writes objects to the stores, and returns needs, which answers as each object says.
func writeStores(t *testing.T, current, retired *blob.Bucket, objects []retiredObject) Needs {
	t.Helper()
	needs := map[string]Need{}
	for _, o := range objects {
		if err := retired.WriteAll(t.Context(), o.key, []byte(o.retired), nil); err != nil {
			t.Fatal(err)
		}
		if o.current != "" {
			if err := current.WriteAll(t.Context(), o.key, []byte(o.current), nil); err != nil {
				t.Fatal(err)
			}
		}
		needs[o.key] = o.need
	}
	return func(_ context.Context, key string, _ time.Time) (Need, error) { return needs[key], nil }
}

// keys lists the keys bucket holds.
func keys(t *testing.T, bucket *blob.Bucket) []string {
	t.Helper()
	var out []string
	it := bucket.List(nil)
	for {
		obj, err := it.Next(t.Context())
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, obj.Key)
	}
}

func TestRetire(t *testing.T) {
	stores := map[string]func(t *testing.T) *blob.Bucket{
		"stores that keep MD5s": func(*testing.T) *blob.Bucket { return memblob.OpenBucket(nil) },
		"stores that keep none, whose bytes are summed": func(t *testing.T) *blob.Bucket {
			bucket, err := Open(t.Context(), "file://"+t.TempDir()+"?metadata=skip", nil)
			if err != nil {
				t.Fatal(err)
			}
			return bucket
		},
	}
	tests := []struct {
		deletes     Deletes
		wantDeleted []int
	}{
		{deletes: DeletesNone},
		{deletes: DeletesIdentical, wantDeleted: []int{0}},
		{deletes: DeletesUnreferenced, wantDeleted: []int{0, 4}},
	}
	for storesName, open := range stores {
		for _, tt := range tests {
			t.Run(fmt.Sprintf("%s, deleting %s", storesName, tt.deletes), func(t *testing.T) {
				checkRetire(t, open(t), open(t), tt.deletes, tt.wantDeleted)
			})
		}
	}
}

// checkRetire retires retiredObjects from retired into current, deleting what deletes names, and checks that it
// deleted the objects wantDeleted indexes and counted each.
func checkRetire(t *testing.T, current, retired *blob.Bucket, deletes Deletes, wantDeleted []int) {
	t.Helper()
	defer func() { _ = errors.Join(current.Close(), retired.Close()) }()
	needs := writeStores(t, current, retired, retiredObjects)
	counts, err := Retire(t.Context(), current, retired, needs, deletes)
	want := RetireCounts{IdenticalCount: 1, UnreferencedCount: 1, DifferentCount: 2, NeededCount: 1, UnknownCount: 1, DeletedCount: len(wantDeleted),
		Listed: true}
	if err != nil || counts != want {
		t.Errorf("Retire() = %+v, %v; want %+v", counts, err, want)
	}
	var wantLeft []string
	for i, o := range retiredObjects {
		if !slices.Contains(wantDeleted, i) {
			wantLeft = append(wantLeft, o.key)
		}
	}
	slices.Sort(wantLeft)
	if got := keys(t, retired); !slices.Equal(got, wantLeft) || counts.LeftCount() != len(wantLeft) {
		t.Errorf("the retired store holds %q, %d by the counts; want %q", got, counts.LeftCount(), wantLeft)
	}
	if got := keys(t, current); len(got) != 3 {
		t.Errorf("the current store holds %q; want its 3 objects", got)
	}
}

// TestRetireFromTheDatabase deletes from the database, the default store, which a run stopped halfway through, as a
// maintenance pod killed mid-run: the next run deletes the rest. A run that can't list it counts nothing as left.
func TestRetireFromTheDatabase(t *testing.T) {
	t.Parallel()
	pool := database(t, true)
	retired := postgres.Bucket(pool)
	current, err := Open(t.Context(), "file://"+t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = errors.Join(current.Close(), retired.Close()) }()
	var objects []retiredObject
	for i := range 6 {
		upload := uuid.MustParse(fmt.Sprintf("00000000-0000-7000-8000-%012d", i)) // in the order the store lists them
		o := retiredObject{key: PackKey(repoID, upload, fmt.Sprintf("pack-%d.pack", i)), retired: "PACK", current: "PACK"}
		if i == 3 {
			o.current, o.need = "", Unneeded
		}
		objects = append(objects, o)
	}
	needs := writeStores(t, current, retired, objects)
	unlisted, cancel := context.WithCancel(t.Context())
	cancel() // before the listing's first page
	if counts, err := Retire(unlisted, current, retired, needs, DeletesUnreferenced); err == nil || counts.Listed || counts.LeftCount() != 0 {
		t.Fatalf("Retire() of a store it can't list = %+v, %v; want an error, and the listing unfinished", counts, err)
	}
	ctx, stop := context.WithCancel(t.Context())
	interrupted := func(ctx context.Context, key string, writtenAt time.Time) (Need, error) {
		stop() // the pod is killed
		return needs(ctx, key, writtenAt)
	}
	first, err := Retire(ctx, current, retired, interrupted, DeletesUnreferenced)
	if err == nil || first.DeletedCount == 0 || first.DeletedCount >= len(objects) {
		t.Fatalf("the interrupted Retire() = %+v, %v; want some objects deleted and an error", first, err)
	}
	second, err := Retire(t.Context(), current, retired, needs, DeletesUnreferenced)
	if err != nil || first.DeletedCount+second.DeletedCount != len(objects) || second.LeftCount() != 0 || !second.Listed {
		t.Errorf("the next Retire() = %+v, %v; want the other %d objects deleted", second, err, len(objects)-first.DeletedCount)
	}
	var largeObjects int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM pg_largeobject_metadata").Scan(&largeObjects); err != nil || largeObjects != 0 {
		t.Errorf("the database holds %d large objects, %v; want none", largeObjects, err)
	}
}

func TestOpenRetired(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name, url string
		wantErr   bool
	}{
		{name: "another directory", url: "file://" + t.TempDir()},
		{name: "the same directory", url: "file://" + dir, wantErr: true},
		{name: "the same directory, written another way", url: "file://" + dir + "/?metadata=skip", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			current, err := Open(t.Context(), "file://"+dir, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = current.Close() }()
			retired, err := OpenRetired(t.Context(), current, tt.url, nil)
			if (err != nil) != tt.wantErr {
				t.Fatalf("OpenRetired(%q) = %v, want error %t", tt.url, err, tt.wantErr)
			}
			if err == nil {
				_ = retired.Close()
			}
			if got := keys(t, current); len(got) != 0 {
				t.Errorf("the current store holds %q after the probe; want nothing", got)
			}
		})
	}
}

// rows is a database's rows that name the store's objects, by the IDs they list.
type rows struct {
	uploads, runs []uuid.UUID
	artifacts     []string
	files         []string
}

func (r rows) PackUploadListed(_ context.Context, _, upload uuid.UUID) (bool, error) {
	return slices.Contains(r.uploads, upload), nil
}

func (r rows) RunListed(_ context.Context, runID, _ uuid.UUID) (bool, error) {
	return slices.Contains(r.runs, runID), nil
}

func (r rows) RunArtifactListed(_ context.Context, runID uuid.UUID, name string) (bool, error) {
	return slices.Contains(r.artifacts, runID.String()+"/"+name), nil
}

func (r rows) ListedFiles(_ context.Context, keys []string) ([]string, error) {
	return slices.DeleteFunc(slices.Clone(keys), func(key string) bool { return !slices.Contains(r.files, key) }), nil
}

func TestReferences(t *testing.T) {
	now := time.Now()
	listedFile := artifacts.FileKey(uuid.New(), uuid.New(), 1)
	listedUpload, listedRun := uuid.New(), uuid.New()
	references := References{Rows: rows{uploads: []uuid.UUID{listedUpload}, runs: []uuid.UUID{listedRun},
		artifacts: []string{listedRun.String() + "/build"}, files: []string{listedFile}}, LogsRetention: 24 * time.Hour, Now: now}
	tests := []struct {
		name      string
		key       string
		writtenAt time.Time
		want      Need
	}{
		{name: "a listed upload's pack", key: PackKey(repoID, listedUpload, "pack-1.pack"), want: Needed},
		{name: "an unlisted upload's pack", key: PackKey(repoID, uuid.New(), "pack-1.pack"), want: Unneeded},
		{name: "a run's log within the retention", key: LogKey(repoID, listedRun, "main"), writtenAt: now.Add(-time.Hour), want: Needed},
		{name: "a run's log past the retention", key: LogKey(repoID, listedRun, "main"), writtenAt: now.Add(-25 * time.Hour), want: Unneeded},
		{name: "a log of a run that is gone", key: LogKey(repoID, uuid.New(), "main"), writtenAt: now, want: Unneeded},
		{name: "a listed artifact", key: artifactKey(repoID, listedRun, "build"), want: Needed},
		{name: "an artifact that expired", key: artifactKey(repoID, listedRun, "test"), want: Unneeded},
		{name: "an artifact of another shape", key: artifactsPrefix + repoID.String() + "/" + listedRun.String() + "/build.zip", want: NeedUnknown},
		{name: "a file an artifact names", key: listedFile, want: Needed},
		{name: "a file no artifact names", key: artifacts.FileKey(uuid.New(), uuid.New(), 1), want: Unneeded},
		{name: "a probe", key: probePrefix + "abc", want: Unneeded},
		{name: "a key of no shape Cobranch writes", key: "git/website/pack-1.pack", want: NeedUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := references.Need(t.Context(), tt.key, tt.writtenAt); got != tt.want || err != nil {
				t.Errorf("Need(%q) = %v, %v; want %v", tt.key, got, err, tt.want)
			}
		})
	}
	kept := References{Rows: references.Rows, Now: now}
	if got, err := kept.Need(t.Context(), LogKey(repoID, listedRun, "main"), now.Add(-365*24*time.Hour)); got != Needed || err != nil {
		t.Errorf("Need() of a year-old log, without a retention = %v, %v; want it needed", got, err)
	}
}
