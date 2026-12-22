package runartifacts

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"cobranch.dev/internal/services/jobs"
)

// archiveOf is a tar of headers, each regular file holding its own name.
func archiveOf(t *testing.T, headers ...tar.Header) []byte {
	t.Helper()
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	for _, h := range headers {
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(h.Name))
		}
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := w.Write([]byte(h.Name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// modes lists what a directory holds, each with its mode, and each link with its target.
func modes(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(at string, _ fs.DirEntry, err error) error {
		if err != nil || at == dir {
			return err
		}
		info, err := os.Lstat(at)
		if err != nil {
			t.Fatal(err)
		}
		name, _ := filepath.Rel(dir, at)
		if target, err := os.Readlink(at); err == nil {
			out = append(out, name+"->"+target)
			return nil
		}
		out = append(out, name+" "+info.Mode().Perm().String())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// modeOf is a directory's own mode.
func modeOf(t *testing.T, dir string) fs.FileMode {
	t.Helper()
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

// emptyRoot is an empty directory, alone in its parent.
func emptyRoot(t *testing.T) *os.Root {
	t.Helper()
	target := filepath.Join(t.TempDir(), "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(target)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestUnpack(t *testing.T) {
	file := func(name string, mode int64) tar.Header {
		return tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: mode}
	}
	dir := func(name string, mode int64) tar.Header {
		return tar.Header{Typeflag: tar.TypeDir, Name: name, Mode: mode}
	}
	link := func(name, target string) tar.Header {
		return tar.Header{Typeflag: tar.TypeSymlink, Name: name, Linkname: target}
	}
	// mine is an entry this test's user may own; another's is one only root may give away.
	mine := func(h tar.Header) tar.Header { h.Uid, h.Gid = os.Getuid(), os.Getgid(); return h }
	tests := []struct {
		name    string
		archive []tar.Header
		owned   bool
		want    []string
		// wantRoot is the mode the directory itself ends with, 0755 as made unless the archive's own applies.
		wantRoot fs.FileMode
		wantErr  string
	}{
		{name: "owners and exact modes, as root does",
			archive: []tar.Header{mine(dir("./", 0o750)), mine(dir("lib/", 0o750)), mine(file("lib/a.so", 0o600)), mine(link("b", "lib/a.so"))},
			owned:   true, want: []string{"b->lib/a.so", "lib -rwxr-x---", "lib/a.so -rw-------"}, wantRoot: 0o750},
		{name: "another's entries, as anyone else: its own",
			archive: []tar.Header{{Typeflag: tar.TypeDir, Name: "./", Mode: 0o700}, {Typeflag: tar.TypeReg, Name: "blob", Mode: 0o600}},
			want:    []string{"blob -rw-------"}},
		{name: "nested files with their modes",
			archive: []tar.Header{dir("bin/", 0o775), file("bin/run", 0o700), dir("bin/lib/", 0o500), file("bin/lib/a.so", 0o644), file("readme", 0o400)},
			want:    []string{"bin -rwxrwxr-x", "bin/lib -rwx------", "bin/lib/a.so -rw-r--r--", "bin/run -rwx------", "readme -r--------"}},
		{name: "a link within", archive: []tar.Header{file("a", 0o644), link("b", "a")}, want: []string{"a -rw-r--r--", "b->a"}},
		{name: "a link that points out is kept, a link", archive: []tar.Header{link("out", "/etc")}, want: []string{"out->/etc"}},
		{name: "an absolute name", archive: []tar.Header{file("/etc/passwd", 0o644)}, wantErr: "unpacking /etc/passwd: "},
		{name: "a name that climbs out", archive: []tar.Header{file("../escaped", 0o644)}, wantErr: "unpacking ../escaped: "},
		{name: "a name that climbs out from within", archive: []tar.Header{dir("a/", 0o755), file("a/../../escaped", 0o644)}, wantErr: "unpacking a/../../escaped: "},
		{name: "a file through a link that points out", archive: []tar.Header{link("out", ".."), file("out/escaped", 0o644)}, wantErr: "unpacking out/escaped: "},
		{name: "a directory through a link that points out", archive: []tar.Header{link("out", "/tmp"), dir("out/escaped/", 0o755)}, wantErr: "unpacking out/escaped/: "},
		{name: "a file over a link", archive: []tar.Header{link("out", "../escaped"), file("out", 0o644)}, wantErr: "unpacking out: "},
		{name: "a hard link", archive: []tar.Header{{Typeflag: tar.TypeLink, Name: "b", Linkname: "/etc/passwd"}},
			wantErr: "unpacking b: writing it: it is no file, directory or link"},
		{name: "a device", archive: []tar.Header{{Typeflag: tar.TypeChar, Name: "null"}}, wantErr: "unpacking null: writing it: it is no file, directory or link"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := emptyRoot(t)
			err := unpackAs(root, bytes.NewReader(archiveOf(t, tt.archive...)), tt.owned)
			if tt.wantErr != "" && (err == nil || !strings.HasPrefix(err.Error(), tt.wantErr)) || tt.wantErr == "" && err != nil {
				t.Fatalf("unpack() = %v, want %q", err, tt.wantErr)
			}
			if left, _ := os.ReadDir(filepath.Dir(root.Name())); len(left) != 1 {
				t.Errorf("it wrote outside its directory: %v", left)
			}
			if got := modes(t, root.Name()); tt.wantErr == "" && !slices.Equal(got, tt.want) {
				t.Errorf("it holds %q, want %q", got, tt.want)
			}
			if got, want := modeOf(t, root.Name()), cmp.Or(tt.wantRoot, 0o755); got != want {
				t.Errorf("the directory is %v, want %v", got, want)
			}
		})
	}
}

// Only root may give a file away, so an owner that can't be restored fails the entry rather than pass unnoticed.
func TestUnpackFailsOnAnOwnerItCantRestore(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may give any entry away")
	}
	another := tar.Header{Typeflag: tar.TypeReg, Name: "a", Mode: 0o600, Uid: os.Getuid() + 1, Gid: os.Getgid()}
	err := unpackAs(emptyRoot(t), bytes.NewReader(archiveOf(t, another)), true)
	if want := "unpacking a: writing it: "; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("unpackAs() = %v, want %q", err, want)
	}
}

func TestRestore(t *testing.T) {
	archive := archiveOf(t, tar.Header{Typeflag: tar.TypeReg, Name: "image.tar", Mode: 0o644})
	mux := http.NewServeMux()
	// The store that signs: the API sends the client there, and the run's token stays behind.
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write(archive)
	}))
	defer store.Close()
	mux.HandleFunc("GET /runs/{number}/artifacts/{name}/content", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "Bearer cbr_token" || r.PathValue("number") != "4":
			w.WriteHeader(http.StatusNotFound)
		case r.PathValue("name") == "signed":
			http.Redirect(w, r, strings.Replace(store.URL, "127.0.0.1", "localhost", 1), http.StatusFound)
		case r.PathValue("name") == "broken":
			_, _ = w.Write(archive[:100])
		default:
			_, _ = w.Write(archive)
		}
	})
	api := httptest.NewServer(mux)
	defer api.Close()
	take := func(name string, number int64, required bool) jobs.TakenArtifact {
		return jobs.TakenArtifact{Name: name, Job: "build", Target: "/in", Required: required, RunNumber: number}
	}
	tests := []struct {
		name     string
		take     jobs.TakenArtifact
		wantErr  string
		wantSays string
		want     []string
	}{
		{name: "streamed by the API", take: take("image", 4, true), wantSays: "restored artifact image of run #4\n", want: []string{"image.tar -rw-r--r--"}},
		{name: "from the store's signed URL", take: take("signed", 4, true), wantSays: "restored artifact signed of run #4\n", want: []string{"image.tar -rw-r--r--"}},
		{name: "none kept", take: take("image", 0, false), wantSays: "no run kept artifact image: its directory is empty\n"},
		{name: "a required one that is gone", take: take("image", 5, true), wantErr: "restoring artifact image of run #5: downloading it: 404 Not Found"},
		{name: "one not required that is gone", take: take("image", 5, false), wantSays: "skipped artifact image of run #5: downloading it: 404 Not Found\n"},
		{name: "a required one cut short", take: take("broken", 4, true), wantErr: "restoring artifact broken of run #4: reading the archive: unexpected EOF"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, tt.take.Name), 0o755); err != nil {
				t.Fatal(err)
			}
			var said bytes.Buffer
			r := Restorer{RunsURL: api.URL + "/runs", Token: "cbr_token", Dir: dir, Client: &http.Client{}, Stdout: &said, Patience: 15 * time.Millisecond}
			err := r.Restore(context.Background(), []jobs.TakenArtifact{tt.take})
			if (err == nil) != (tt.wantErr == "") || err != nil && err.Error() != tt.wantErr {
				t.Fatalf("Restore() = %v, want %q", err, tt.wantErr)
			}
			if got := modes(t, filepath.Join(dir, tt.take.Name)); said.String() != tt.wantSays || !slices.Equal(got, tt.want) {
				t.Errorf("said %q, holding %q; want %q, %q", said.String(), got, tt.wantSays, tt.want)
			}
		})
	}
}

func TestUnpackWhatArchiveWrote(t *testing.T) {
	kept, err := os.OpenRoot(tree(t, "lib/", "lib/a.js", "lib/deep/", "lib/deep/b.js", "latest->lib/a.js"))
	if err != nil {
		t.Fatal(err)
	}
	var archived bytes.Buffer
	if _, err := archive(&archived, kept, true); err != nil {
		t.Fatal(err)
	}
	for tr := tar.NewReader(bytes.NewReader(archived.Bytes())); ; {
		h, err := tr.Next()
		if err != nil {
			break
		}
		if h.Uid != os.Getuid() {
			t.Errorf("%s is archived as user %d's, want its owner's, %d", h.Name, h.Uid, os.Getuid())
		}
	}
	target := t.TempDir()
	root, err := os.OpenRoot(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := unpackAs(root, &archived, true); err != nil {
		t.Fatalf("unpack() = %v", err)
	}
	if got, want := modes(t, target), modes(t, kept.Name()); !slices.Equal(got, want) {
		t.Errorf("it holds %q, want what was kept, %q", got, want)
	}
	if content, err := os.ReadFile(filepath.Join(target, "latest")); err != nil || string(content) != "content of lib/a.js" {
		t.Errorf("latest holds %q, %v", content, err)
	}
}
