package code

import (
	"regexp"
	"strconv"
	"time"

	"go.yaml.in/yaml/v3"
)

// ArchivePolicy is the archive key of a SettingsFile, read from the default branch's only: when Cobranch archives the
// repository's branches by itself
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-archiving.mdx, "The policy"). The
// store finds the branches it names from the JSON it keeps of it, in whole seconds.
type ArchivePolicy struct {
	// MergedAfterSeconds is how long after its merge a branch merged at its head is archived; nil never.
	MergedAfterSeconds *int64 `json:"mergedAfterSeconds"`
	// InactiveAfterSeconds is how long after its last push, message in its conversation or review of its head any
	// other branch is archived; nil never.
	InactiveAfterSeconds *int64 `json:"inactiveAfterSeconds"`
}

// DefaultArchivePolicy is a repository's policy without an archive key: a merged branch at once, the others never.
func DefaultArchivePolicy() ArchivePolicy {
	atOnce := int64(0)
	return ArchivePolicy{MergedAfterSeconds: &atOnce}
}

// maxArchiveAfter is the longest wait an archive policy names: ten years, past which never says it better.
const maxArchiveAfter = 10 * 365 * 24 * time.Hour

// archiveAfterPattern is a wait an archive policy names: a whole number of days or hours.
var archiveAfterPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,5})([dh])$`)

// archiveAfterMessage is what a wait that doesn't parse is told.
const archiveAfterMessage = "must be a whole number of days or hours, such as 0d, 90d or 12h, or never"

// parseArchive reads the archive key of a SettingsFile: merged and inactive, each a wait or never, the default's where
// left out.
func parseArchive(node *yaml.Node) (ArchivePolicy, error) {
	out := DefaultArchivePolicy()
	if node == nil || isNull(node) {
		return out, nil
	}
	if err := onlyKeys(node, "archive", "merged", "inactive"); err != nil {
		return out, err
	}
	waits := []struct {
		key   string
		field **int64
	}{{"merged", &out.MergedAfterSeconds}, {"inactive", &out.InactiveAfterSeconds}}
	for _, w := range waits {
		n := valueOf(node, w.key)
		if n == nil || isNull(n) {
			continue
		}
		after, err := archiveAfter(n, "archive."+w.key)
		if err != nil {
			return out, err
		}
		*w.field = after
	}
	return out, nil
}

// archiveAfter reads one wait of an archive policy, what naming it: its seconds, or nil for never.
func archiveAfter(node *yaml.Node, what string) (*int64, error) {
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return nil, &SettingsError{Line: node.Line, Message: what + " " + archiveAfterMessage}
	}
	if node.Value == "never" {
		return nil, nil
	}
	m := archiveAfterPattern.FindStringSubmatch(node.Value)
	if m == nil {
		return nil, &SettingsError{Line: node.Line, Message: what + " " + archiveAfterMessage}
	}
	count, _ := strconv.ParseInt(m[1], 10, 64) // the pattern matched at most six digits
	unit := time.Hour
	if m[2] == "d" {
		unit = 24 * time.Hour
	}
	// In seconds, six digits of days fit, where in nanoseconds they would overflow past the maximum.
	seconds := count * int64(unit/time.Second)
	if seconds > int64(maxArchiveAfter/time.Second) {
		return nil, &SettingsError{Line: node.Line, Message: what + " must be at most 3650d, or never"}
	}
	return &seconds, nil
}
