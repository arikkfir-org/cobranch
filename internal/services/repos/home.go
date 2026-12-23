package repos

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

var tracer = otel.Tracer("cobranch.dev/internal/services/repos")

// HomePageSize is how many repositories a page of each of the home's groups holds.
const HomePageSize = 12

// HomeEntry is a repository as the home lists it: what a visitor reads of it and no more.
type HomeEntry struct {
	// RepoID is the repository's ID, which tells the public group what the viewer's own already lists; no API shows it.
	RepoID           uuid.UUID
	OrganizationSlug string
	OrganizationName string
	Slug             string
	Name             string
	Description      string
	Visibility       Visibility
	// PushedAt is when its last push was recorded; zero before its first.
	PushedAt time.Time
}

// HomeGroup is a page of one of the home's groups, with the cursor of the page after it: empty on the last.
type HomeGroup struct {
	Entries []HomeEntry
	Next    string
}

// Home is the installation's home as a viewer sees it: the repositories they read through a grant of their own, then
// the public ones that were pushed to and those leave out, each newest push first
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/homepage.mdx).
type Home struct {
	Yours  HomeGroup
	Public HomeGroup
}

// The home's groups, as their cursors name them.
const (
	homeYours  = "yours"
	homePublic = "public"
)

// HomeCursor is where a page of a home group starts: after the entry it names, in the groups' order.
type HomeCursor struct {
	// Group is the group whose page it starts, once a page answers it: the other group refuses it.
	Group string `json:"g"`
	// PushedAt is the entry's last push; nil for one never pushed to.
	PushedAt         *time.Time `json:"p"`
	OrganizationSlug string     `json:"o"`
	Slug             string     `json:"r"`
}

// Cursor is the cursor of the page after e.
func (e HomeEntry) Cursor() HomeCursor {
	c := HomeCursor{OrganizationSlug: e.OrganizationSlug, Slug: e.Slug}
	if !e.PushedAt.IsZero() {
		c.PushedAt = &e.PushedAt
	}
	return c
}

// String is c as the API shows it: opaque.
func (c HomeCursor) String() string {
	text, _ := json.Marshal(c) // a time and two strings always marshal
	return base64.RawURLEncoding.EncodeToString(text)
}

// parseHomeCursor reads the cursor the parameter field holds for group: nil for none, and cursor.invalid for one no
// page of group answered: one that doesn't read as a cursor, another group's, or one of public's that names no push,
// which public never lists.
func parseHomeCursor(field, group, cursor string) (*HomeCursor, error) {
	if cursor == "" {
		return nil, nil
	}
	invalid := &orgs.ValidationError{Field: field, Code: "cursor.invalid", Message: "no page of the home starts here"}
	text, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, invalid
	}
	var c HomeCursor
	if err := json.Unmarshal(text, &c); err != nil || c.Group != group || c.OrganizationSlug == "" || c.Slug == "" ||
		(group == homePublic && c.PushedAt == nil) {
		return nil, invalid
	}
	return &c, nil
}

// CompareHome orders the home's groups: newest push first, those never pushed to last, then by organization slug and
// repository slug.
func CompareHome(a, b HomeCursor) int {
	switch {
	case a.PushedAt != nil && b.PushedAt != nil && !a.PushedAt.Equal(*b.PushedAt):
		return b.PushedAt.Compare(*a.PushedAt)
	case a.PushedAt != nil && b.PushedAt == nil:
		return -1
	case a.PushedAt == nil && b.PushedAt != nil:
		return 1
	}
	return cmp.Or(cmp.Compare(a.OrganizationSlug, b.OrganizationSlug), cmp.Compare(a.Slug, b.Slug))
}

// homePage is the page of group's sorted entries that starts after the cursor after, with the cursor of the page
// after it.
func homePage(group string, entries []HomeEntry, after *HomeCursor) HomeGroup {
	if after != nil {
		i := slices.IndexFunc(entries, func(e HomeEntry) bool { return CompareHome(e.Cursor(), *after) > 0 })
		if i < 0 {
			i = len(entries)
		}
		entries = entries[i:]
	}
	if len(entries) <= HomePageSize {
		return HomeGroup{Entries: entries}
	}
	next := entries[HomePageSize-1].Cursor()
	next.Group = group
	return HomeGroup{Entries: entries[:HomePageSize], Next: next.String()}
}

// Home answers the installation's home for v, a page of each group: yours after the cursor yoursAfter and public after
// publicAfter, each from its start for an empty cursor. It is open to everyone the installation lets read anything:
// Anonymous gets auth.ErrUnauthenticated while the installation forbids public access. Yours are the repositories v's
// own grants let it read, organization by organization through the authorizer; a visitor has none. Public are the
// public repositories of public organizations that were pushed to, without v's own.
func (s *Service) Home(ctx context.Context, v Viewer, yoursAfter, publicAfter string) (_ Home, err error) {
	ctx, span := tracer.Start(ctx, "repos.Service.Home", trace.WithAttributes(attribute.String("enduser.id", v.ID.String())))
	defer span.End()
	defer func() {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "reading the home")
		}
	}()
	if v.ID == auth.AnonymousID {
		access, err := s.store.PublicAccess(ctx)
		if err != nil {
			return Home{}, fmt.Errorf("reading what the installation allows of public access: %w", err)
		}
		if access != orgs.PublicAccessAllowed {
			return Home{}, auth.ErrUnauthenticated
		}
	}
	yoursCursor, err := parseHomeCursor("yoursAfter", homeYours, yoursAfter)
	if err != nil {
		return Home{}, err
	}
	publicCursor, err := parseHomeCursor("publicAfter", homePublic, publicAfter)
	if err != nil {
		return Home{}, err
	}
	yours, err := s.homeYours(ctx, v)
	if err != nil {
		return Home{}, err
	}
	ownIDs := make([]uuid.UUID, 0, len(yours))
	for _, e := range yours {
		ownIDs = append(ownIDs, e.RepoID)
	}
	public, err := s.store.PublicEntries(ctx, ownIDs, publicCursor, HomePageSize+1)
	if err != nil {
		return Home{}, fmt.Errorf("listing the public repositories: %w", err)
	}
	return Home{Yours: homePage(homeYours, yours, yoursCursor), Public: homePage(homePublic, public, nil)}, nil
}

// homeYours lists every repository v's own grants let it read, in the home's order: over v's organizations, those the
// authorizer answers at each.
func (s *Service) homeYours(ctx context.Context, v Viewer) ([]HomeEntry, error) {
	if v.ID == auth.AnonymousID {
		return nil, nil
	}
	organizations, err := s.store.OrganizationsOf(ctx, v.ID)
	if err != nil {
		return nil, fmt.Errorf("listing the viewer's organizations: %w", err)
	}
	var entries []HomeEntry
	for _, org := range organizations {
		ids, err := s.authz.OwnRepositories(ctx, v.ID, org.ID, PermRead)
		if err != nil {
			return nil, fmt.Errorf("listing what the viewer reads in organization %s: %w", org.ID, err)
		}
		if len(ids) == 0 {
			continue
		}
		list, err := s.store.Among(ctx, org.ID, ids)
		if err != nil {
			return nil, fmt.Errorf("listing the repositories of organization %s: %w", org.ID, err)
		}
		summaries, err := s.store.Summaries(ctx, org.ID, ids)
		if err != nil {
			return nil, fmt.Errorf("reading the last pushes of organization %s: %w", org.ID, err)
		}
		for _, r := range list {
			entries = append(entries, HomeEntry{RepoID: r.ID, OrganizationSlug: org.Slug, OrganizationName: org.Name, Slug: r.Slug,
				Name: r.Name, Description: r.Description, Visibility: r.Visibility, PushedAt: summaries[r.ID].LastPushAt})
		}
	}
	slices.SortFunc(entries, func(a, b HomeEntry) int { return CompareHome(a.Cursor(), b.Cursor()) })
	return entries, nil
}
