package rest

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/stacktest"
)

// TestVisitorsReadJobsAndDelivery checks what a visitor, and someone signed in who belongs to neither organization,
// reads of jobs and delivery through the API: website's runs with their logs and steps, its environments, targets and
// deliveries, but not the cluster a target names, nor the subject of a commit no live ref reaches, nor runs found by
// such a commit; and nothing of handbook's.
func TestVisitorsReadJobsAndDelivery(t *testing.T) {
	t.Parallel()
	s := newLeakStack(t)
	s.check(t, append(jobsAndDeliveryReads(t, s.Stack), jobsAndDeliveryChanges(t, s.Stack)...))
	s.check(t, []leak{read(websitePath + "/archived-branches/" + s.archived.Old.String() + "/deliveries"),
		read(websitePath + "/archived-branches/" + s.archived.Gone.String() + "/deliveries")})
	t.Run("a visitor reads no cluster a target names", s.checkClusters)
	t.Run("a visitor reads no subject of a commit no live ref reaches", s.checkSubjects)
	t.Run("a visitor finds no run by a commit no live ref reaches", s.checkRunsByCommit)
	t.Run("a visitor reads no secret's name, nor what a target's cluster answered", s.checkFailures)
}

// checkFailures checks that a visitor, and someone signed in who belongs to neither organization, read a failed run's
// reason and its job's annotation without the secret they name, and a failed delivery's reason and its target's
// annotation not at all, while a member reads them as Cobranch wrote them (stacktest.FailOnSecrets).
func (s *leakStack) checkFailures(t *testing.T) {
	run, delivery := s.FailOnSecrets(t)
	environment := s.Environment(t, stacktest.Website, "main")
	for caller, want := range map[string]failures{"anyone": visitorFailures, "nia": visitorFailures, "max": memberFailures} {
		var r Run
		decodeInto(t, s.call(caller, http.MethodGet, fmt.Sprintf("%s/runs/%d", websitePath, run)), &r)
		var runs struct{ Runs []Run }
		decodeInto(t, s.call(caller, http.MethodGet, websitePath+"/runs?sha="+stacktest.SHA("a")), &runs)
		var d Delivery
		decodeInto(t, s.call(caller, http.MethodGet, fmt.Sprintf("%s/deliveries/%d", websitePath, delivery)), &d)
		var deliveries struct{ Deliveries []Delivery }
		decodeInto(t, s.call(caller, http.MethodGet, websitePath+"/environments/"+environment.String()+"/deliveries"), &deliveries)
		var env Environment
		decodeInto(t, s.call(caller, http.MethodGet, websitePath+"/environments/"+environment.String()), &env)
		s.checkImageRoots(t, caller, delivery)
		var annotations struct{ Annotations []Annotation }
		decodeInto(t, s.call(caller, http.MethodGet, websitePath+"/commits/"+stacktest.SHA("a")+"/annotations"), &annotations)
		var commit Commit
		decodeInto(t, s.call(caller, http.MethodGet, websitePath+"/commits/"+stacktest.SHA("a")), &commit)
		var branch Branch
		decodeInto(t, s.call(caller, http.MethodGet, websitePath+"/branches/main"), &branch)
		if len(runs.Runs) != 1 || len(deliveries.Deliveries) == 0 || env.LatestDelivery == nil || branch.Commit == nil {
			t.Fatalf("%s: runs %+v, deliveries %+v, environment %+v, branch %+v; want main's", caller, runs.Runs, deliveries.Deliveries, env, branch)
		}
		checkPerformanceRead(t, caller, r.Performance, d.Performance)
		for _, reason := range []string{r.Reason, runs.Runs[0].Reason} {
			if reason != want.run {
				t.Errorf("%s: a run's reason %q, want %q", caller, reason, want.run)
			}
		}
		for _, reason := range []string{d.Reason, deliveries.Deliveries[0].Reason, env.LatestDelivery.Reason} {
			if reason != want.delivery {
				t.Errorf("%s: a delivery's reason %q, want %q", caller, reason, want.delivery)
			}
		}
		for _, list := range [][]Annotation{annotations.Annotations, commit.Annotations, branch.Commit.Annotations} {
			checkSummaries(t, caller, list, want)
		}
	}
}

// checkPerformanceRead checks that caller reads how a run's job and a delivery's target did, over its three spans of
// days: a visitor reads those of a public repository as a member does.
func checkPerformanceRead(t *testing.T, caller string, read ...*[]Performance) {
	t.Helper()
	for _, performance := range read {
		if performance == nil || len(*performance) != 3 {
			t.Errorf("%s: performance %+v, want three spans of days", caller, performance)
		}
	}
}

// checkImageRoots checks that only a member lists delivery's image roots and its bucket roots, whose routes are
// closed to visitors as its Terraform roots' is: anyone without a credential is asked to sign in, and someone signed
// in who visits is answered as for a repository that isn't there.
func (s *leakStack) checkImageRoots(t *testing.T, caller string, delivery int64) {
	t.Helper()
	for _, roots := range []string{"image-roots", "bucket-roots"} {
		rec := s.call(caller, http.MethodGet, fmt.Sprintf("%s/deliveries/%d/%s", websitePath, delivery, roots))
		want := map[string]int{"anyone": http.StatusUnauthorized, "nia": http.StatusNotFound, "max": http.StatusOK}[caller]
		if rec.Code != want {
			t.Errorf("%s: %s answered %d, want %d: %s", caller, roots, rec.Code, want, rec.Body)
		}
	}
}

// checkSummaries checks the summaries of the annotations of list, the build job's and a target's, against want.
func checkSummaries(t *testing.T, caller string, list []Annotation, want failures) {
	t.Helper()
	jobs := 0
	for _, a := range list {
		switch {
		case a.Name == "build":
			jobs++
			if a.Summary != stacktest.Capitalized(want.run) {
				t.Errorf("%s: annotation build's summary %q, want %q", caller, a.Summary, stacktest.Capitalized(want.run))
			}
		case strings.HasPrefix(a.Name, "delivery/") && a.Summary != want.target:
			t.Errorf("%s: annotation %s's summary %q, want %q", caller, a.Name, a.Summary, want.target)
		}
	}
	if jobs != 1 || len(list) < 2 {
		t.Errorf("%s: annotations %+v; want build's and a target's", caller, list)
	}
}

// failures is what a caller reads of a failed run, a failed delivery and its target's annotation; the job's annotation
// says the run's reason, capitalized.
type failures struct{ run, delivery, target string }

var (
	visitorFailures = failures{run: stacktest.UnnamedRunReason}
	memberFailures  = failures{run: stacktest.RunReason, delivery: stacktest.DeliveryReason, target: stacktest.Capitalized(stacktest.DeliveryReason)}
)

// checkClusters checks that a visitor, and someone signed in who belongs to neither organization, read no cluster that
// a target of website names, of the target or its environments, and a member reads it.
func (s *leakStack) checkClusters(t *testing.T) {
	for caller, wantCluster := range map[string]bool{"anyone": false, "nia": false, "max": true} {
		var targets struct{ Targets []DeliveryTarget }
		decodeInto(t, s.call(caller, http.MethodGet, websitePath+"/targets"), &targets)
		var envs struct{ Environments []Environment }
		decodeInto(t, s.call(caller, http.MethodGet, websitePath+"/environments?branch=feature"), &envs)
		var env Environment
		decodeInto(t, s.call(caller, http.MethodGet, websitePath+"/environments/"+s.Environment(t, stacktest.Website, "feature").String()), &env)
		if len(targets.Targets) != 2 || len(envs.Environments) != 1 {
			t.Fatalf("%s: targets %+v, environments %+v; want production and previews, and feature's", caller, targets.Targets, envs.Environments)
		}
		got := []bool{targets.Targets[1].ClusterSecretID != nil, envs.Environments[0].ClusterSecretID != nil, env.ClusterSecretID != nil}
		if !slices.Equal(got, []bool{wantCluster, wantCluster, wantCluster}) {
			t.Errorf("%s: the target's, the listed environment's and the environment's cluster read: %v, want %t", caller, got, wantCluster)
		}
	}
}

// checkSubjects checks that a visitor, and someone signed in who belongs to neither organization, read no subject of
// the delivery of a commit no live ref reaches, gone's, by its number or in gone's archived deliveries, but that of
// feature's, and a member reads both.
func (s *leakStack) checkSubjects(t *testing.T) {
	gone, feature := s.Delivery(t, stacktest.Website, "gone", "e"), s.Delivery(t, stacktest.Website, "feature", "b")
	for caller, want := range map[string]string{"anyone": "", "nia": "", "max": "Change e"} {
		var d, f Delivery
		decodeInto(t, s.call(caller, http.MethodGet, fmt.Sprintf("%s/deliveries/%d", websitePath, gone)), &d)
		decodeInto(t, s.call(caller, http.MethodGet, fmt.Sprintf("%s/deliveries/%d", websitePath, feature)), &f)
		var archived struct{ Deliveries []Delivery }
		decodeInto(t, s.call(caller, http.MethodGet, websitePath+"/archived-branches/"+s.archived.Gone.String()+"/deliveries?kind=deliver"), &archived)
		if d.Subject != want || f.Subject != "Change b" || len(archived.Deliveries) == 0 || archived.Deliveries[0].Subject != want {
			t.Errorf("%s: gone's delivery's subject %q, feature's %q, gone's archived deliveries %+v; want %q, then Change b",
				caller, d.Subject, f.Subject, archived.Deliveries, want)
		}
	}
}

// checkRunsByCommit checks that a visitor, and someone signed in who belongs to neither organization, find no run by
// a commit no live ref reaches, gone's, and a member finds its run.
func (s *leakStack) checkRunsByCommit(t *testing.T) {
	for caller, want := range map[string]int{"anyone": 0, "nia": 0, "max": 1} {
		var page struct {
			Runs  []Run
			Total *int
		}
		decodeInto(t, s.call(caller, http.MethodGet, websitePath+"/runs?sha="+stacktest.SHA("e")), &page)
		if len(page.Runs) != want || page.Total == nil || *page.Total != want {
			t.Errorf("%s: runs %+v, total %v; want %d", caller, page.Runs, page.Total, want)
		}
	}
}

// jobsAndDeliveryReads are the reads of jobs and delivery: website's, which a visitor reads, and handbook's, which they
// don't, by its numbers and IDs, under handbook and under website alike. Each reads main's run, which ended with a
// step and its log, and the environment and delivery of each branch given.
func jobsAndDeliveryReads(t *testing.T, s *stacktest.Stack) []leak {
	t.Helper()
	var cases []leak
	for _, at := range []struct {
		repo     uuid.UUID
		path     string
		read     func(string) leak
		branches map[string]string // the letter of each branch's commit
	}{{stacktest.Website, websitePath, read, map[string]string{"main": "a", "feature": "b"}}, {stacktest.Handbook, handbookPath, hidden, map[string]string{"main": "c"}}} {
		run := fmt.Sprintf("%s/runs/%d", at.path, s.Run(t, at.repo, at.branches["main"]))
		cases = append(cases, at.read(at.path+"/jobs"), at.read(at.path+"/runs"), at.read(run), at.read(run+"/logs"), at.read(run+"/logs/main"),
			at.read(run+"/steps"), at.read(run+"/artifacts"), at.read(at.path+"/environments"), at.read(at.path+"/targets"))
		for branch, letter := range at.branches {
			environment := at.path + "/environments/" + s.Environment(t, at.repo, branch).String()
			cases = append(cases, at.read(environment), at.read(environment+"/objects"), at.read(environment+"/deliveries"),
				at.read(fmt.Sprintf("%s/deliveries/%d", at.path, s.Delivery(t, at.repo, branch, letter))))
		}
	}
	return append(cases, hidden(websitePath+"/environments/"+s.Environment(t, stacktest.Handbook, "main").String()),
		hidden(websitePath+"/runs/999"), hidden(websitePath+"/runs/999/artifacts"), hidden(websitePath+"/deliveries/999"))
}

// jobsAndDeliveryChanges are the changes to website's runs and environments, which no visitor reaches.
func jobsAndDeliveryChanges(t *testing.T, s *stacktest.Stack) []leak {
	t.Helper()
	run := fmt.Sprintf("%s/runs/%d", websitePath, s.Run(t, stacktest.Website, "a"))
	environment := websitePath + "/environments/" + s.Environment(t, stacktest.Website, "main").String()
	delivery := fmt.Sprintf("%s/deliveries/%d", websitePath, s.Delivery(t, stacktest.Website, "main", "a"))
	var cases []leak
	for _, path := range []string{run + "/cancel", run + "/start", run + "/rerun", environment + "/redeliver", environment + "/pause",
		environment + "/resume", delivery + "/start", delivery + "/manifests", websitePath + "/branches/main/jobs/build/runs", websitePath + "/events"} {
		cases = append(cases, closed(http.MethodPost, path))
	}
	return cases
}
