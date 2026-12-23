package blob_test

import (
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/blob"
)

func TestParsePackKey(t *testing.T) {
	repo, upload := uuid.New(), uuid.New()
	tests := []struct {
		name   string
		key    string
		wantOK bool
	}{
		{name: "a pack's index", key: blob.PackKey(repo, upload, "pack-1.idx"), wantOK: true},
		{name: "a pack", key: blob.PackKey(repo, upload, "pack-1.pack"), wantOK: true},
		{name: "an upload without a file", key: blob.PackKey(repo, upload, "")},
		{name: "a file deeper down", key: blob.PackKey(repo, upload, "x/pack-1.pack")},
		{name: "a repository's directory", key: "git/" + repo.String() + "/pack-1.pack"},
		{name: "an upload that isn't one", key: "git/" + repo.String() + "/upload/pack-1.pack"},
		{name: "a repository that isn't one", key: "git/website/" + upload.String() + "/pack-1.pack"},
		{name: "another prefix", key: "blobs/" + repo.String() + "/" + upload.String() + "/pack-1.pack"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotRepo, gotUpload, ok := blob.ParsePackKey(tt.key)
			if ok != tt.wantOK || (ok && (gotRepo != repo || gotUpload != upload)) {
				t.Errorf("ParsePackKey(%q) = %s, %s, %t, want %s, %s, %t", tt.key, gotRepo, gotUpload, ok, repo, upload, tt.wantOK)
			}
		})
	}
}
