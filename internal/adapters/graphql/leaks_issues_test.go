package graphql

import (
	"reflect"
	"slices"
	"testing"
)

// TestVisitorsReadIssues checks what a visitor, and someone signed in who belongs to neither organization, read of
// Acme's issues through the API: those attached to website, with their activity, branches and relations, and the issue
// website's branches work on, but not those attached to handbook, nor Globex's; and that they change
// none.
func TestVisitorsReadIssues(t *testing.T) {
	t.Parallel()
	s := newLeakStack(t)
	for caller, wantCode := range map[string]string{"anyone": unauthenticated, "nia": notFound} {
		t.Run(caller, func(t *testing.T) {
			s.checkReads(t, caller, issuesReads(s))
			if got := s.query(t, caller, acme(`issue(number: 1) { access { displayName } }`)); !slices.Equal(got.codes(), []string{wantCode}) {
				t.Errorf("whom an issue is shared with: %+v, want %s alone", got, wantCode)
			}
			s.checkChanges(t, caller, []string{
				`createIssue(organizationID: ` + acmeID + `, input: {title: "Spam", repositoryID: ` + websiteID + `}) { number }`,
				`updateIssue(organizationID: ` + acmeID + `, number: 1, input: {title: "Spam"}) { number }`,
				`deleteIssue(organizationID: ` + acmeID + `, number: 1)`,
				`linkBranch(organizationID: ` + acmeID + `, repositoryID: ` + websiteID + `, branch: "feature", number: 1) { __typename }`,
				`unlinkBranch(organizationID: ` + acmeID + `, repositoryID: ` + websiteID + `, branch: "feature", number: 2)`,
				`createLabel(organizationID: ` + acmeID + `, input: {name: "spam"}) { id }`,
				`addIssueRelation(organizationID: ` + acmeID + `, number: 1, kind: RELATED, other: 2) { kind }`,
				`removeIssueRelation(organizationID: ` + acmeID + `, number: 1, kind: RELATED, other: 2)`,
				`placeIssueInEpic(organizationID: ` + acmeID + `, epicNumber: 7, number: 8, beforeNumber: 1)`,
				`shareIssue(organizationID: ` + acmeID + `, number: 1, principalID: "` + openArtifactID + `", role: READER)`,
				`unshareIssue(organizationID: ` + acmeID + `, number: 1, principalID: "` + openArtifactID + `")`,
				`createIssueView(organizationID: ` + acmeID + `, input: {name: "spam"}) { id }`,
				`pinIssueView(organizationID: ` + acmeID + `, id: "all") { id }`,
			})
		})
	}
	t.Run("a visitor reads a relation only to an issue they read", func(t *testing.T) { visitorsReadRelations(t, s) })
	t.Run("a visitor reads the artifacts open on an issue they read", func(t *testing.T) { visitorsReadIssueArtifacts(t, s) })
	t.Run("a visitor lists website's issues alone", func(t *testing.T) {
		document := acme(`issues { issues { number } }`)
		for caller, want := range map[string][]any{"anyone": numbers(8, 7, 3, 2, 1), "nia": numbers(8, 7, 3, 2, 1), "max": numbers(8, 7, 3, 2, 1), "olivia": numbers(8, 7, 6, 5, 4, 3, 2, 1)} {
			got := s.query(t, caller, document)
			var listed []any
			issues, _ := lookup(got.Data, "organization", "issues", "issues").([]any)
			for _, issue := range issues {
				listed = append(listed, lookup(issue, "number"))
			}
			if len(got.Errors) > 0 || !reflect.DeepEqual(listed, want) {
				t.Errorf("%s: %+v, want issues %v", caller, got, want)
			}
		}
	})
}

// visitorsReadRelations relates Acme's ACME-1, website's, to ACME-2, website's too, and to ACME-4, handbook's, and
// checks that a visitor and someone of neither organization read the first relation alone, as website's Developer does, and the Owner
// both.
func visitorsReadRelations(t *testing.T, s *leakStack) {
	for kind, other := range map[string]int{"blocks": 2, "related": 4} {
		s.Exec(t, `INSERT INTO issue_relations (from_issue_id, to_issue_id, org_id, kind)
			SELECT i.id, o.id, i.org_id, $1 FROM issues i JOIN issues o ON o.org_id = i.org_id JOIN organizations org ON org.id = i.org_id
			WHERE org.slug = 'acme' AND i.number = 1 AND o.number = $2`, kind, other)
	}
	document := acme(`issue(number: 1) { relations { issue { number } } }`)
	for caller, want := range map[string][]any{"anyone": numbers(2), "nia": numbers(2), "max": numbers(2), "olivia": numbers(2, 4)} {
		got := s.query(t, caller, document)
		var related []any
		relations, _ := lookup(got.Data, "organization", "issue", "relations").([]any) // no relations reads as none
		for _, r := range relations {
			related = append(related, lookup(r, "issue", "number"))
		}
		if len(got.Errors) > 0 || !reflect.DeepEqual(related, want) {
			t.Errorf("%s: %+v, want relations to %v", caller, got, want)
		}
	}
}

// visitorsReadIssueArtifacts puts two artifacts of Max's on Acme's ACME-1, website's, one open and one closed, and the
// open one on ACME-4, handbook's, and checks that a visitor and someone of neither organization see the open one alone
// and read it, that their activity names no other, and that a member sees both.
func visitorsReadIssueArtifacts(t *testing.T, s *leakStack) {
	for id, title := range map[string]string{openArtifactID: "Open", closedArtifactID: "Closed"} {
		s.Exec(t, `INSERT INTO artifacts (id, org_id, title, kind, repository_access, organization_access)
			SELECT $1, id, $2, 'document', 'none', 'none' FROM organizations WHERE slug = 'acme'`, id, title)
		s.Exec(t, "INSERT INTO artifact_versions (artifact_id, number, id, media_type, body) VALUES ($1, 1, gen_random_uuid(), 'text/markdown', $2)", id, title)
	}
	for _, on := range []struct {
		number     int
		artifactID string
		open       bool
	}{{1, openArtifactID, true}, {1, closedArtifactID, false}, {4, closedArtifactID, true}} {
		s.Exec(t, `INSERT INTO issue_artifacts (issue_id, artifact_id, org_id, open_to_readers)
			SELECT i.id, $1, i.org_id, $2 FROM issues i JOIN organizations o ON o.id = i.org_id WHERE o.slug = 'acme' AND i.number = $3`,
			on.artifactID, on.open, on.number)
		s.Exec(t, `INSERT INTO events (actor_id, org_id, kind, subject_id, details)
			SELECT i.created_by, i.org_id, 'issue.artifact_added', i.id, jsonb_build_object('artifactID', $1::text)
			FROM issues i JOIN organizations o ON o.id = i.org_id WHERE o.slug = 'acme' AND i.number = $2`, on.artifactID, on.number)
	}
	document := acme(`issue(number: 1) { artifacts { title readable } activity { artifact { title } } } open: artifact(id: "` + openArtifactID +
		`") { title } closed: artifact(id: "` + closedArtifactID + `") { title }`)
	opened := []any{map[string]any{"title": "Open", "readable": true}}
	for caller, want := range map[string]struct {
		artifacts  []any
		eventCount int
		closed     any
	}{
		"anyone": {opened, 1, nil},
		"nia":    {opened, 1, nil},
		// Max, a Member with a role on website, sees that the other is there. Olivia reads ACME-4 too, where it is open.
		"max":    {append(slices.Clone(opened), map[string]any{"title": "Closed", "readable": false}), 2, nil},
		"olivia": {append(slices.Clone(opened), map[string]any{"title": "Closed", "readable": true}), 2, map[string]any{"title": "Closed"}},
	} {
		got := s.query(t, caller, document)
		named := 0
		events, _ := lookup(got.Data, "organization", "issue", "activity").([]any) // no activity reads as none
		for _, e := range events {
			if lookup(e, "artifact") != nil {
				named++
			}
		}
		if list, _ := lookup(got.Data, "organization", "issue", "artifacts").([]any); !sameItems(list, want.artifacts) || named != want.eventCount ||
			lookup(got.Data, "organization", "open", "title") != "Open" || !reflect.DeepEqual(lookup(got.Data, "organization", "closed"), want.closed) {
			t.Errorf("%s: %+v, want artifacts %v, %d events naming one, and the closed one %v", caller, got, want.artifacts, want.eventCount, want.closed)
		}
	}
}

// The artifacts of visitorsReadIssueArtifacts.
const (
	openArtifactID   = "0198c0de-0000-7000-8000-000000000001"
	closedArtifactID = "0198c0de-0000-7000-8000-000000000002"
)

// sameItems reports whether a and b hold the same items, in any order.
func sameItems(a, b []any) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(item any) bool {
		return !slices.ContainsFunc(b, func(other any) bool { return reflect.DeepEqual(item, other) })
	})
}

// numbers are issues' numbers as a GraphQL answer holds them.
func numbers(of ...float64) []any {
	out := make([]any, len(of))
	for i, n := range of {
		out[i] = n
	}
	return out
}

// issuesReads are the reads of Acme's issues: website's 1 and 2, the issue website's feature and archived old work
// on, which a visitor reads, and handbook's 4 and 6 and Globex's, which they don't.
func issuesReads(s *leakStack) []read {
	issue := func(number, selection string) string {
		return acme(`issue(number: ` + number + `) { ` + selection + ` }`)
	}
	in := func(path ...string) []string { return append([]string{"organization"}, path...) }
	cases := []read{
		{document: acme(`issues { issues { number } }`), path: in("issues", "issues", "0")},
		{document: acme(`issueGroups(groupBy: [REPOSITORY]) { groups { repository { slug } } }`), path: in("issueGroups", "groups", "0", "repository", "slug")},
		{document: acme(`issueViews { id }`), path: in("issueViews", "0", "id")},
		{document: `{ organization(slug: "globex") { issueGroups { count } } }`, path: in("issueGroups"), hidden: true},
		{document: website(`branch(name: "feature") { issues { issue { number } } }`), path: in("repository", "branch", "issues", "0", "issue", "number")},
		{document: website(`archivedBranch(id: "` + s.archived.Old.String() + `") { issues { issue { number } } }`),
			path: in("repository", "archivedBranch", "issues", "0", "issue", "number")},
		{document: `{ organization(slug: "globex") { issue(number: 1) { number } } }`, path: in("issue"), hidden: true},
	}
	for number, hidden := range map[string]bool{"1": false, "2": false, "4": true, "6": true} {
		cases = append(cases, read{document: issue(number, `number activity { kind } branches { name } relations { kind }`), path: in("issue", "number"),
			hidden: hidden})
	}
	return append(cases, read{document: issue("2", `branches { name }`), path: in("issue", "branches", "1", "name")},
		read{document: issue("1", `activity { kind }`), path: in("issue", "activity", "0", "kind")})
}
