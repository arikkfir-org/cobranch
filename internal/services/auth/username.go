package auth

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// MaxUsernameLength is the most characters a username holds.
const MaxUsernameLength = 39

// ReservedUsernames are words no principal is given as a username, whatever its kind: the names of Cobranch itself,
// of its built-in principals and of the roles people take for Cobranch's own.
var ReservedUsernames = []string{"admin", "administrator", "anonymous", "cobranch", "everyone", "ghost", "installation", "me",
	"nobody", "root", "support", "system"}

// ErrUsernameTaken is a username another principal holds: one names a person or an agent installation-wide.
var ErrUsernameTaken = errors.New("the username is taken")

// usernamePattern is a username's shape: lower-case letters and digits, joined by single hyphens.
var usernamePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ParseUsername reads a username as a person or an agent writes it: it compares in lower case, so its lower case is
// the username, which must be 1 to MaxUsernameLength lower-case letters, digits and single hyphens, starting and ending
// with a letter or digit, and none of ReservedUsernames. It refuses one with a *ValidationError of field.
func ParseUsername(field, s string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(s))
	switch {
	case name == "":
		return "", &ValidationError{Field: field, Code: "username.invalid", Message: "a username is 1 to 39 letters, digits and single hyphens"}
	case len(name) > MaxUsernameLength || !usernamePattern.MatchString(name):
		return "", &ValidationError{Field: field, Code: "username.invalid",
			Message: "a username is 1 to 39 letters, digits and single hyphens, starting and ending with a letter or digit"}
	case slices.Contains(ReservedUsernames, name):
		return "", &ValidationError{Field: field, Code: "username.reserved", Message: "the username " + name + " is reserved"}
	}
	return name, nil
}

// SuggestUsername shapes text, such as an email's name or an agent's display name, to fit a username of at most max
// characters: lower case, each run of anything else a hyphen, without hyphens at its ends; empty when nothing of it
// fits. Whether it is reserved or taken is its caller's to find.
func SuggestUsername(text string, maxLength int) string {
	var b strings.Builder
	hyphen := false
	for _, r := range strings.ToLower(text) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if hyphen && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			hyphen = false
			continue
		}
		hyphen = true
	}
	name := b.String()
	if len(name) > maxLength {
		name = strings.TrimRight(name[:maxLength], "-")
	}
	return name
}

// NumberedUsername is base with n after it, as a username takes a number when base is taken, cutting base short to
// fit MaxUsernameLength: dana-2 for dana.
func NumberedUsername(base string, n int) string {
	suffix := "-" + strconv.Itoa(n)
	if len(base)+len(suffix) > MaxUsernameLength {
		base = strings.TrimRight(base[:MaxUsernameLength-len(suffix)], "-")
	}
	return base + suffix
}

// AnyVersion is a version that matches any, for a change made with If-Match: *.
const AnyVersion int64 = -1

// ErrChanged is a change to a principal that changed since the version it read.
var ErrChanged = errors.New("it changed since it was read")

// ChangeUsername gives the person a signs in as the username they chose, from version or from any version for
// AnyVersion; their old one is free at once, for anyone to take. Only a person changes their own here: an agent's
// changes with its settings, and an API key holds none (ErrForbidden). ErrUsernameTaken when another principal holds
// it.
func (s *Service) ChangeUsername(ctx context.Context, a Authentication, version int64, username string) (User, error) {
	if a.User.Kind != KindUser {
		return User{}, fmt.Errorf("%w: only a person changes their username here", ErrForbidden)
	}
	name, err := ParseUsername("username", username)
	if err != nil {
		return User{}, err
	}
	u, err := s.store.SetUsername(ctx, a.User.ID, version, name)
	if err != nil {
		return User{}, fmt.Errorf("changing the username: %w", err)
	}
	return u, nil
}

// UsernameTaken reads username as ParseUsername does and reports whether a principal holds it, without saying who, to
// a signed-in caller (ErrUnauthenticated for Anonymous), so that a person picks one that is free as they type it.
func (s *Service) UsernameTaken(ctx context.Context, a Authentication, username string) (string, bool, error) {
	if a.User.Kind == KindAnonymous {
		return "", false, ErrUnauthenticated
	}
	name, err := ParseUsername("username", username)
	if err != nil {
		return "", false, err
	}
	taken, err := s.store.UsernameTaken(ctx, name)
	if err != nil {
		return "", false, fmt.Errorf("finding whether %s is taken: %w", name, err)
	}
	return name, taken, nil
}
