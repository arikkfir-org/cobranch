package mirrors

import (
	"errors"
	"net/url"
	"slices"
	"strings"
)

// MaxPerRepositoryLimit is the most mirrors an installation lets a repository keep.
const MaxPerRepositoryLimit = 50

// MaxPolicyHosts is the most hosts a policy lists.
const MaxPolicyHosts = 100

var (
	// ErrForbidden is a mirror asked for, or asked to sync, on an installation that forbids mirrors.
	ErrForbidden = errors.New("the installation forbids mirrors")
	// ErrHostRefused is a mirror's remote on a host the installation doesn't allow.
	ErrHostRefused = errors.New("the installation doesn't allow mirrors on this host")
)

// Policy is what the installation allows of mirrors, as its operator set it in the Back-office: none at all, only
// those whose remotes are on the hosts it lists, and so many a repository. The zero Policy allows every host and
// MaxPerRepository mirrors.
type Policy struct {
	// Forbidden is whether the installation forbids mirrors: none is added, resumed or synced, and those there are
	// stay as they stand until it allows them again.
	Forbidden bool
	// Hosts are the hosts a mirror's remote may be on, lowercase and without a port; none for any.
	Hosts []string
	// MaxPerRepository is the most mirrors a repository keeps; 0 for MaxPerRepository.
	MaxPerRepository int
}

// Limit is the most mirrors the policy lets a repository keep.
func (p Policy) Limit() int {
	if p.MaxPerRepository <= 0 {
		return MaxPerRepository
	}
	return p.MaxPerRepository
}

// Admit answers nil for a mirror whose remote the policy allows, ErrForbidden when it allows none and ErrHostRefused
// for a remote on a host it doesn't list. Adding a mirror and aiming one anew ask it.
func (p Policy) Admit(remoteURL string) error {
	if p.Forbidden {
		return ErrForbidden
	}
	if len(p.Hosts) == 0 {
		return nil
	}
	u, err := url.Parse(remoteURL)
	if err != nil || !slices.Contains(p.Hosts, strings.ToLower(u.Hostname())) {
		return ErrHostRefused
	}
	return nil
}
