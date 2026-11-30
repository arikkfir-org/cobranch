package rest

import (
	"fmt"
	"net/http"
	"slices"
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
}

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
			at.read(run+"/steps"), at.read(at.path+"/environments"), at.read(at.path+"/targets"))
		for branch, letter := range at.branches {
			environment := at.path + "/environments/" + s.Environment(t, at.repo, branch).String()
			cases = append(cases, at.read(environment), at.read(environment+"/objects"), at.read(environment+"/deliveries"),
				at.read(fmt.Sprintf("%s/deliveries/%d", at.path, s.Delivery(t, at.repo, branch, letter))))
		}
	}
	return append(cases, hidden(websitePath+"/environments/"+s.Environment(t, stacktest.Handbook, "main").String()),
		hidden(websitePath+"/runs/999"), hidden(websitePath+"/deliveries/999"))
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
