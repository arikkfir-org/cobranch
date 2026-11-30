package graphql

import (
	"fmt"
	"testing"

	"cobranch.dev/internal/adapters/stacktest"
)

// TestVisitorsReadJobsAndDelivery checks what a visitor, and someone signed in who belongs to neither organization,
// reads of jobs and delivery through the API: website's runs with their logs and steps, its environments, targets and
// deliveries, but not the cluster a target names, nor the subject of a commit no live ref reaches, nor runs found by
// such a commit; and nothing of handbook's.
func TestVisitorsReadJobsAndDelivery(t *testing.T) {
	t.Parallel()
	s := newLeakStack(t)
	for _, caller := range []string{"anyone", "nia"} {
		t.Run(caller, func(t *testing.T) {
			s.checkReads(t, caller, jobsAndDeliveryReads(t, s.Stack, s.archived))
			s.checkChanges(t, caller, jobsAndDeliveryChanges(t, s.Stack))
		})
	}
	gone, feature := s.Delivery(t, stacktest.Website, "gone", "e"), s.Delivery(t, stacktest.Website, "feature", "b")
	document := website(fmt.Sprintf(`deliveryTargets { name clusterSecretID } environments { branch clusterSecretID }
		feature: delivery(number: %d) { subject } gone: delivery(number: %d) { subject } runs(sha: "%s") { total runs { number } }
		archivedBranchDeliveries(id: "%s", kinds: [DELIVER]) { deliveries { subject } }`, feature, gone, stacktest.SHA("e"), s.archived.Gone))
	for _, tt := range []struct {
		name, caller string
		member       bool
	}{
		{"a visitor reads no cluster, nor the subject of a commit no live ref reaches, nor runs by it", "anyone", false},
		{"nor does someone signed in who belongs to neither organization", "nia", false},
		{"a member reads them", "max", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := s.query(t, tt.caller, document)
			repo := lookup(got.Data, "organization", "repository")
			wantCluster, wantSubject, wantTotal := any(nil), "", 0.0
			if tt.member {
				wantCluster, wantSubject, wantTotal = stacktest.ClusterSecretID.String(), "Change e", 1
			}
			if len(got.Errors) > 0 || lookup(repo, "deliveryTargets", "1", "clusterSecretID") != wantCluster ||
				lookup(repo, "feature", "subject") != "Change b" || lookup(repo, "gone", "subject") != wantSubject ||
				lookup(repo, "runs", "total") != wantTotal || lookup(repo, "archivedBranchDeliveries", "deliveries", "0", "subject") != wantSubject {
				t.Errorf("%+v; want previews' cluster %v, gone's subject %q, by number and archived, and %v runs at its commit", got, wantCluster,
					wantSubject, wantTotal)
			}
			envs, _ := lookup(repo, "environments").([]any)
			for _, e := range envs {
				if branch := lookup(e, "branch"); branch != "main" && lookup(e, "clusterSecretID") != wantCluster {
					t.Errorf("%s's environment: %+v, want its cluster %v", branch, e, wantCluster)
				}
			}
		})
	}
}

// jobsAndDeliveryReads are the reads of jobs and delivery: every field of website's runs and environments marked for
// visitors, which a visitor reads, and handbook's, which they don't, nor by their IDs under website. archived are
// website's archived branches, whose deliveries a visitor reads too.
func jobsAndDeliveryReads(t *testing.T, s *stacktest.Stack, archived stacktest.Archived) []read {
	t.Helper()
	repo := []string{"organization", "repository"}
	under := func(path ...string) []string { return append(append([]string{}, repo...), path...) }
	run, delivery := s.Run(t, stacktest.Website, "a"), s.Delivery(t, stacktest.Website, "feature", "b")
	environment := s.Environment(t, stacktest.Website, "main")
	return []read{
		{document: website(`jobPrincipals { displayName }`), path: under("jobPrincipals", "0")},
		{document: website(`runs { total runs { number } }`), path: under("runs", "runs", "0")},
		{document: website(fmt.Sprintf(`run(number: %d) { logs { text } }`, run)), path: under("run", "logs", "0", "text")},
		{document: website(fmt.Sprintf(`run(number: %d) { steps { name } }`, run)), path: under("run", "steps", "0", "name")},
		{document: website(`environments { objects { name } }`), path: under("environments", "0", "objects")},
		{document: website(`environments { deliveries { deliveries { number } } }`), path: under("environments", "0", "deliveries", "deliveries", "0")},
		{document: website(`environment(id: "` + environment.String() + `") { id }`), path: under("environment")},
		{document: website(fmt.Sprintf(`delivery(number: %d) { subject }`, delivery)), path: under("delivery", "subject")},
		{document: website(`deliveryTargets { name }`), path: under("deliveryTargets", "0")},
		{document: website(`branch(name: "feature") { environments { id } }`), path: under("branch", "environments", "0")},
		{document: website(`archivedBranchDeliveries(id: "` + archived.Old.String() + `") { deliveries { number } }`),
			path: under("archivedBranchDeliveries", "deliveries", "0")},
		{document: acme(`repository(slug: "handbook") { runs { total } environments { id } }`), path: repo, hidden: true},
		{document: website(`environment(id: "` + s.Environment(t, stacktest.Handbook, "main").String() + `") { id }`), path: under("environment"),
			hidden: true},
		{document: website(`run(number: 999) { number }`), path: under("run"), hidden: true},
		{document: website(`delivery(number: 999) { number }`), path: under("delivery"), hidden: true},
	}
}

// jobsAndDeliveryChanges are the mutations of website's runs and environments.
func jobsAndDeliveryChanges(t *testing.T, s *stacktest.Stack) []string {
	t.Helper()
	run, delivery := s.Run(t, stacktest.Website, "a"), s.Delivery(t, stacktest.Website, "main", "a")
	environment := `"` + s.Environment(t, stacktest.Website, "main").String() + `"`
	return []string{
		fmt.Sprintf(`cancelRun(repositoryID: %s, number: %d) { number }`, websiteID, run),
		fmt.Sprintf(`startRun(repositoryID: %s, number: %d) { number }`, websiteID, run),
		fmt.Sprintf(`rerunRun(repositoryID: %s, number: %d) { number }`, websiteID, run),
		`runJob(repositoryID: ` + websiteID + `, branch: "main", job: "build") { number }`,
		`postEvent(repositoryID: ` + websiteID + `, name: "deploy") { number }`,
		`redeliver(repositoryID: ` + websiteID + `, environmentID: ` + environment + `) { number }`,
		`pauseEnvironment(repositoryID: ` + websiteID + `, environmentID: ` + environment + `) { id }`,
		`resumeEnvironment(repositoryID: ` + websiteID + `, environmentID: ` + environment + `) { id }`,
		fmt.Sprintf(`startDelivery(repositoryID: %s, number: %d) { number }`, websiteID, delivery),
	}
}
