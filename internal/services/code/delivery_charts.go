package code

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/Masterminds/semver/v3"
	"go.yaml.in/yaml/v3"
)

// The parts of a chart's address that a Helm root reads.
var (
	// chartName is a chart's name in a chart repository's index.
	chartName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,249}$`)
	// ociChart is a chart's address in an OCI registry, without a tag or digest: oci://, the registry's host and port,
	// then the repository's path, as the OCI distribution spec writes one.
	ociChart = regexp.MustCompile(`^oci://` +
		`[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)*(:[0-9]{1,5})?` +
		`(/[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*)+$`)
	// chartVersion is a chart's exact version: SemVer 2, with the leading v some charts' versions have.
	chartVersion = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)` +
		`(-(0|[1-9][0-9]*|[0-9]*[a-zA-Z-][0-9a-zA-Z-]*)(\.(0|[1-9][0-9]*|[0-9]*[a-zA-Z-][0-9a-zA-Z-]*))*)?` +
		`(\+[0-9a-zA-Z-]+(\.[0-9a-zA-Z-]+)*)?$`)
)

// The messages of a chart's address that can't be read.
const (
	chartMessage = "chart must be a chart's name in repository, such as traefik, or a chart's oci://host/path/name in a " +
		"registry, without a tag or digest: version names its version"
	repositoryMessage = "repository must be a chart repository's https:// address, without credentials: Cobranch fetches " +
		"public charts only, over TLS, which a plain http:// address would let anyone on the way change"
	versionMessage = "version must be the chart's exact version, such as 42.0.0 or v1.21.2, or a range of versions as " +
		"Helm reads one, such as ^1.2 or >=1.2.0 <2.0.0, quoted where YAML would read a number"
)

// chartSource reads into h the chart a Helm root named name installs when it isn't the commit's, from node, the
// root's mapping: a chart's name with the repository it is in, or a chart's oci:// address, each with its version,
// exact or a range Helm reads. None of them takes variables: the same commit names the same chart in every
// environment. A root that names a chart has no path, and one that names none takes no repository or version, since
// a chart of the commit has its own in its Chart.yaml.
func chartSource(name string, node *yaml.Node, h *HelmRoot) error {
	chart, repository, version := valueOf(node, "chart"), valueOf(node, "repository"), valueOf(node, "version")
	switch {
	case chart == nil || isNull(chart):
		for _, n := range []*yaml.Node{repository, version} {
			if n != nil {
				return &SettingsError{Line: n.Line, Message: name + " has no chart, and a chart of the commit has its own version and needs no repository"}
			}
		}
		return nil
	case valueOf(node, "path") != nil:
		return &SettingsError{Line: chart.Line, Message: name + " takes a path or a chart, not both"}
	}
	var err error
	if h.Chart, err = literal(chart, chartMessage); err != nil {
		return err
	}
	switch oci := strings.HasPrefix(h.Chart, OCIScheme); {
	case oci && !ociChart.MatchString(h.Chart), !oci && !chartName.MatchString(h.Chart):
		return &SettingsError{Line: chart.Line, Message: chartMessage}
	case oci && repository != nil:
		return &SettingsError{Line: repository.Line, Message: "a chart's oci:// address names its registry: " + name + " takes no repository"}
	case !oci && (repository == nil || isNull(repository)):
		return &SettingsError{Line: chart.Line, Message: name + " needs the repository its chart is in, such as https://charts.example.com"}
	case !oci:
		if h.Repository, err = chartRepository(repository); err != nil {
			return err
		}
	}
	h.Version, err = chartVersionOf(name, chart, version)
	return err
}

// chartVersionOf reads the version of the chart a Helm root named name installs, from node, the root's version key,
// which a root that names chart needs: an exact version, or a range of versions as Helm reads one.
func chartVersionOf(name string, chart, node *yaml.Node) (string, error) {
	if node == nil || isNull(node) {
		return "", &SettingsError{Line: chart.Line, Message: name + " needs its chart's version"}
	}
	version, err := literal(node, versionMessage)
	if err != nil {
		return "", err
	}
	if !chartVersion.MatchString(version) {
		if _, err := semver.NewConstraint(version); err != nil {
			return "", &SettingsError{Line: node.Line, Message: versionMessage}
		}
	}
	return version, nil
}

// IsVersionRange reports whether version, as a Helm root names its chart's, is a range of versions rather than one
// exact version: what Helm resolves to the newest version it admits.
func IsVersionRange(version string) bool {
	return !chartVersion.MatchString(version)
}

// chartRepository reads a chart repository's address: https, with a host and no credentials.
func chartRepository(node *yaml.Node) (string, error) {
	s, err := literal(node, repositoryMessage)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Opaque != "" {
		return "", &SettingsError{Line: node.Line, Message: repositoryMessage}
	}
	return s, nil
}

// literal reads a non-empty string that takes no variables, or answers a *SettingsError of message.
func literal(node *yaml.Node, message string) (string, error) {
	s, err := stringOf(node, message)
	if err != nil {
		return "", err
	}
	if strings.Contains(s, "${") {
		return "", &SettingsError{Line: node.Line, Message: message + "; it takes no variables"}
	}
	return s, nil
}
