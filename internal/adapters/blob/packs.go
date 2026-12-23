package blob

import (
	"strings"

	"github.com/google/uuid"
)

// PacksPrefix is where the bucket keeps every repository's packs.
const PacksPrefix = "git/"

// PackKey is where the bucket keeps a file of one upload of a repository's pack.
func PackKey(repoID, upload uuid.UUID, file string) string {
	return PacksPrefix + repoID.String() + "/" + upload.String() + "/" + file
}

// ParsePackKey reads the repository and the upload from a key PackKey made, and reports whether it is one.
func ParsePackKey(key string) (repoID, upload uuid.UUID, ok bool) {
	repoID, upload, _, ok = parseKey(key, PacksPrefix)
	return repoID, upload, ok
}

// parseKey reads the two IDs and the file of a key of the shape every key of the store's has, <prefix><id>/<id>/<file>,
// and reports whether key is one.
func parseKey(key, prefix string) (first, second uuid.UUID, file string, ok bool) {
	parts := strings.Split(strings.TrimPrefix(key, prefix), "/")
	if !strings.HasPrefix(key, prefix) || len(parts) != 3 || parts[2] == "" {
		return uuid.Nil, uuid.Nil, "", false
	}
	first, firstErr := uuid.Parse(parts[0])
	second, secondErr := uuid.Parse(parts[1])
	return first, second, parts[2], firstErr == nil && secondErr == nil
}
