package helmrelease

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"hash"
	"slices"
	"strings"

	"helm.sh/helm/v4/pkg/chart/common"
	chart "helm.sh/helm/v4/pkg/chart/v2"
)

// digestLength is how many hex digits of a SHA-256 a digest keeps: a label's value holds at most 63 characters, and
// 128 bits tell any two charts or values apart.
const digestLength = 32

// ChartDigest is the digest of chrt as its files hold it, each its path, its length and its content, in the order of
// their paths: the same for the same chart at any commit, whatever its directory is called, and another when any of
// its files changes, those under charts/ included, which the loader keeps among the chart's own files.
func ChartDigest(chrt *chart.Chart) string {
	files := slices.Clone(chrt.Raw)
	slices.SortFunc(files, func(a, b *common.File) int { return strings.Compare(a.Name, b.Name) })
	h := sha256.New()
	for _, f := range files {
		writeField(h, []byte(f.Name))
		writeField(h, f.Data)
	}
	return hex.EncodeToString(h.Sum(nil))[:digestLength]
}

// writeField writes b to h after its length, so that no two lists of fields write the same bytes.
func writeField(h hash.Hash, b []byte) {
	_ = binary.Write(h, binary.BigEndian, uint64(len(b))) // a hash's Write never fails
	_, _ = h.Write(b)                                     // a hash's Write never fails
}

// ValuesDigest is the digest of values, the merged values a release is made with, as JSON writes them, its keys in
// order.
func ValuesDigest(values map[string]any) string {
	if values == nil {
		values = map[string]any{}
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		// Values a YAML document decoded to always encode; one that doesn't digests as its error, unlike any other.
		encoded = []byte(err.Error())
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])[:digestLength]
}
