// Package limits is the domain of quotas: how many organizations a user may create, how many repositories an
// organization may hold, how many bytes of Git data, of artifacts and of run artifacts it may store and how many bytes
// of run artifacts the installation may, which limit applies to whom, and the refusal of
// whatever would cross one. The services that create organizations and repositories, record pushes and write artifacts
// check them in the transactions that would cross them
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/quotas.mdx).
package limits

import (
	"fmt"
	"math"
	"strconv"
)

// Limits are the limits that apply: each a number of 0 or more, 0 capping nothing.
type Limits struct {
	// OrganizationsPerUser caps the organizations a user creates for themselves.
	OrganizationsPerUser int64
	// RepositoriesPerOrganization caps an organization's repositories.
	RepositoriesPerOrganization int64
	// GitDataPerOrganization caps the bytes of an organization's repositories' active packs.
	GitDataPerOrganization int64
	// ArtifactsPerOrganization caps the bytes of every version of an organization's artifacts.
	ArtifactsPerOrganization int64
	// ArtifactFileSize caps the bytes of one file kept as an artifact.
	ArtifactFileSize int64
	// RunArtifactsPerOrganization caps the bytes of the archives an organization's runs registered.
	RunArtifactsPerOrganization int64
	// RunArtifactsTotal caps the bytes of the archives every organization's runs registered.
	RunArtifactsTotal int64
}

// Defaults are the built-in limits, which apply until the chart's values or an administrator set others: an
// installation open to anyone's sign-up by default is capped by default too. Run artifacts expire, so nothing caps them
// until an operator does.
var Defaults = Limits{OrganizationsPerUser: 5, RepositoriesPerOrganization: 100, GitDataPerOrganization: 1 << 30,
	ArtifactsPerOrganization: 1 << 30, ArtifactFileSize: 25 << 20}

// Settings are the installation's limits as one source gives them, the chart's values or the database: nil where it
// sets none.
type Settings struct {
	OrganizationsPerUser        *int64
	RepositoriesPerOrganization *int64
	GitDataPerOrganization      *int64
	ArtifactsPerOrganization    *int64
	ArtifactFileSize            *int64
	RunArtifactsPerOrganization *int64
	RunArtifactsTotal           *int64
}

// Overrides are an organization's own limits, which an administrator sets: nil where it takes the installation's.
type Overrides struct {
	Repositories *int64
	GitData      *int64
	Artifacts    *int64
	RunArtifacts *int64
}

// Usage is what an organization takes of what its limits cap.
type Usage struct {
	// Repositories counts its repositories.
	Repositories int64
	// GitData is the bytes of its repositories' active packs.
	GitData int64
	// Artifacts is the bytes of every version of its artifacts.
	Artifacts int64
	// RunArtifacts is the bytes of the archives its runs registered.
	RunArtifacts int64
}

// Quota is what a subject takes of one limit, against it: a user's organizations, or an organization's repositories,
// Git data or artifacts.
type Quota struct {
	// Used is what it takes.
	Used int64
	// Limit is the most it may take; 0 caps nothing.
	Limit int64
}

// Resolve returns the limits that apply to an installation whose chart's values set values and whose database sets
// db: each the values', else the database's, else the default.
func Resolve(values, db Settings) Limits {
	return Limits{
		OrganizationsPerUser:        first(Defaults.OrganizationsPerUser, values.OrganizationsPerUser, db.OrganizationsPerUser),
		RepositoriesPerOrganization: first(Defaults.RepositoriesPerOrganization, values.RepositoriesPerOrganization, db.RepositoriesPerOrganization),
		GitDataPerOrganization:      first(Defaults.GitDataPerOrganization, values.GitDataPerOrganization, db.GitDataPerOrganization),
		ArtifactsPerOrganization:    first(Defaults.ArtifactsPerOrganization, values.ArtifactsPerOrganization, db.ArtifactsPerOrganization),
		ArtifactFileSize:            first(Defaults.ArtifactFileSize, values.ArtifactFileSize, db.ArtifactFileSize),
		RunArtifactsPerOrganization: first(Defaults.RunArtifactsPerOrganization, values.RunArtifactsPerOrganization, db.RunArtifactsPerOrganization),
		RunArtifactsTotal:           first(Defaults.RunArtifactsTotal, values.RunArtifactsTotal, db.RunArtifactsTotal),
	}
}

// For returns the limits that apply to an organization with its own limits o, under the installation's l: its own
// where it has them, which win over the values' too.
func (l Limits) For(o Overrides) Limits {
	l.RepositoriesPerOrganization = first(l.RepositoriesPerOrganization, o.Repositories)
	l.GitDataPerOrganization = first(l.GitDataPerOrganization, o.GitData)
	l.ArtifactsPerOrganization = first(l.ArtifactsPerOrganization, o.Artifacts)
	l.RunArtifactsPerOrganization = first(l.RunArtifactsPerOrganization, o.RunArtifacts)
	return l
}

// first is the first of sources that is set, or fallback.
func first(fallback int64, sources ...*int64) int64 {
	for _, s := range sources {
		if s != nil {
			return *s
		}
	}
	return fallback
}

// Exceeds reports whether adding to used crosses limit; 0 caps nothing, and adding nothing crosses no limit, even one
// that used is over already.
func Exceeds(limit, used, adding int64) bool {
	return limit > 0 && adding > 0 && used+adding > limit
}

// Kind names a limit, as the APIs' problem codes do (limit.<kind>).
type Kind string

// The limits.
const (
	KindOrganizations Kind = "organizations"
	KindRepositories  Kind = "repositories"
	KindGitData       Kind = "git_data"
	KindArtifacts     Kind = "artifacts"
	KindArtifactFile  Kind = "artifact_file"
	// KindRunArtifacts is an organization's run artifacts, and KindRunArtifactsTotal the installation's.
	KindRunArtifacts      Kind = "run_artifacts"
	KindRunArtifactsTotal Kind = "run_artifacts_total"
)

// ExceededError is what a limit refuses: Used is what there is, Limit what may be, and Adding what the refused change
// brings, the bytes of a push's pack for KindGitData, of a version for KindArtifacts and of an archive for run artifacts. Its message names the limit, as clients show it.
type ExceededError struct {
	Kind   Kind
	Limit  int64
	Used   int64
	Adding int64
}

func (e *ExceededError) Error() string {
	switch e.Kind {
	case KindOrganizations:
		return fmt.Sprintf("You created %s, and a user may create at most %d here. An administrator can create more for you.",
			count(e.Used, "organization", "organizations"), e.Limit)
	case KindRepositories:
		return fmt.Sprintf("This organization holds %s, and it may hold at most %d. An administrator can raise its limit.",
			count(e.Used, "repository", "repositories"), e.Limit)
	case KindArtifacts:
		return fmt.Sprintf("This organization's artifacts take %s, and this one adds %s: over its limit of %s. Nothing changed; deleting artifacts makes room, and an administrator can raise the limit.",
			Bytes(e.Used), Bytes(e.Adding), Bytes(e.Limit))
	case KindArtifactFile:
		return fmt.Sprintf("This file is over %s, the most a file may be here. Nothing changed; an administrator can raise the limit.", Bytes(e.Limit))
	case KindRunArtifacts, KindRunArtifactsTotal:
		holder := map[Kind]string{KindRunArtifacts: "organization", KindRunArtifactsTotal: "installation"}[e.Kind]
		return fmt.Sprintf("This %s keeps %s of run artifacts, and this one adds %s: over its limit of %s. It wasn't kept; artifacts make room as they expire, and an administrator can raise the limit.",
			holder, Bytes(e.Used), Bytes(e.Adding), Bytes(e.Limit))
	default:
		return fmt.Sprintf("This organization stores %s of Git data, and this push adds %s: over its limit of %s. Nothing changed; an administrator can raise the limit.",
			Bytes(e.Used), Bytes(e.Adding), Bytes(e.Limit))
	}
}

// count writes n things, one or many of them.
func count(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.FormatInt(n, 10) + " " + many
}

// Bytes writes n bytes in binary units, as the chart's values write sizes, rounded down so it never overstates: 1 GiB,
// 980 MiB, 2.5 KiB, 300 B.
func Bytes(n int64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	value, unit := float64(n), 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	if tenths := math.Floor(value*10) / 10; unit > 0 && value < 10 && tenths != math.Floor(tenths) {
		return strconv.FormatFloat(tenths, 'f', 1, 64) + " " + units[unit]
	}
	return strconv.FormatFloat(math.Floor(value), 'f', 0, 64) + " " + units[unit]
}
