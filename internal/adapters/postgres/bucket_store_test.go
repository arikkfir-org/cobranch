package postgres

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	plans "cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/idtokens"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/limits"
	"cobranch.dev/internal/services/repos"
)

// bucketFile is a /cobranch.yaml whose job ci/site keeps artifact dist, which bucket root site publishes to prod's
// bucket web, signed in with an ID token.
const bucketFile = `jobs:
  ci/site:
    on: {push: }
    script: make site
    artifacts: [{source: /dist}]
delivery:
  roots:
    bucket:
      site:
        source: {artifact: dist}
        bucket: web
        prefix: ${environment}/
        headers:
          "bundles/**": {Cache-Control: immutable}
  environments:
    prod:
      branches: [main]
      buckets:
        web:
          url: gs://example-bucket
          driftInterval: 1h
          credentials:
            idToken:
              audience: //iam.example.com/pool
              exchange: {url: https://sts.example.com/v1/token}
`

// publishing is a delivery of file, bucketFile or one like it, whose root site took artifact dist from the run with
// RunID and whose pod runs.
type publishing struct {
	deliverer.Delivery
	RunID uuid.UUID
	Site  deliverer.Root
}

// publishBucket pushes file to main at commit a, has ci/site's run keep artifact dist, claims the commit's delivery
// and starts its root site with that run recorded on it.
func (f *deliveryFixture) publishBucket(t *testing.T, runs *RunStore, file string) publishing {
	t.Helper()
	ctx := context.Background()
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", file))
	run, ok, err := runs.Claim(ctx, time.Now().Add(time.Hour))
	if err != nil || !ok {
		t.Fatalf("Claim() of ci/site's run = %t, %v", ok, err)
	}
	if err := errors.Join(f.c.RegisterRunArtifact(ctx, uuid.Nil, run.ID, code.RunArtifact{Name: "dist", Size: 3}, limits.Limits{}), runs.SettleArtifact(ctx, run.ID, "dist", true)); err != nil {
		t.Fatal(err)
	}
	if _, err := runs.Finish(ctx, run.ID, jobs.StateSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	d := f.claim(t)
	want := deliverer.Buckets{Commit: shaA, Roots: []plans.BucketRoot{{Name: "site", Bucket: "web", URL: "gs://example-bucket", Prefix: "prod/",
		DeleteAbsent: true, Headers: []code.HeaderRule{{Pattern: "bundles/**", Headers: code.ObjectHeaders{CacheControl: "immutable"}}},
		Artifact: &jobs.TakenArtifact{Name: "dist", Job: "ci/site", Target: "/cobranch-bucket/dist", Required: true},
		Credentials: &code.BucketCredentials{IDToken: &code.RegistryIDToken{Audience: "//iam.example.com/pool",
			Exchange: code.TokenExchange{URL: "https://sts.example.com/v1/token", Audience: "//iam.example.com/pool"}}}}}}
	if d.Buckets == nil || !reflect.DeepEqual(*d.Buckets, want) || d.Namespace != "" || d.Terraform != nil || d.Images != nil {
		t.Fatalf("Claim() = %+v with %+v, want prod's bucket root at a: %+v", d, d.Buckets, want)
	}
	if planned := f.plannedRoots(t, d.ID); !slices.Equal(planned, []string{"site"}) {
		t.Fatalf("Claim() planned roots %v, want site", planned)
	}
	if err := f.c.ReportBucketRoot(ctx, d.ID, code.BucketRootReport{Name: "site", State: code.BucketPublishing}); !errors.Is(err, code.ErrNotPublishingBucket) {
		t.Errorf("ReportBucketRoot() of a delivery whose pods don't run yet = %v, want %v", err, code.ErrNotPublishingBucket)
	}
	if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	d.Buckets.Roots[0].Artifact.RunNumber, d.Buckets.Roots[0].Artifact.Size, d.Buckets.Roots[0].Source = run.Number, 3, "artifact dist of run"
	if err := f.d.KeepBuckets(ctx, d.ID, *d.Buckets); err != nil {
		t.Fatal(err)
	}
	held, ok, err := f.d.HoldRoots(ctx, d.ID, time.Now().Add(time.Hour))
	if err != nil || !ok || len(held.Roots) != 1 || !held.Roots[0].Bucket || !reflect.DeepEqual(held.Delivery.Buckets, d.Buckets) {
		t.Fatalf("HoldRoots() = %+v, %t, %v, want bucket root site with the run it took", held, ok, err)
	}
	if started, err := f.d.StartRoot(ctx, held.Roots[0].ID); !started || err != nil {
		t.Fatalf("StartRoot() = %t, %v", started, err)
	}
	return publishing{Delivery: d, RunID: run.ID, Site: held.Roots[0]}
}

// applyBucket ends d's root site, as its pod does, succeeded, and takes d's apply.
func (f *deliveryFixture) applyBucket(t *testing.T, d publishing) deliverer.Apply {
	t.Helper()
	ctx := context.Background()
	if err := f.d.EndRoot(ctx, d.Site.ID, deliverer.RootSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	if why, err := f.d.JoinRenders(ctx, d.ID); why != "" || err != nil {
		t.Fatalf("JoinRenders() = %q, %v", why, err)
	}
	a, ok, err := f.d.TakeApply(ctx, d.ID, time.Now().Add(time.Hour))
	if err != nil || !ok || a.Namespace != "" || len(a.Manifests) != 0 {
		t.Fatalf("TakeApply() = %+v, %t, %v, want its empty render and no namespace", a, ok, err)
	}
	return a
}

// expiredRuns lists the runs whose artifacts kept before an hour from now have expired.
func expiredRuns(t *testing.T, runs *RunStore) []uuid.UUID {
	t.Helper()
	expired, err := runs.ExpiredArtifacts(context.Background(), time.Now().Add(2*time.Hour), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var ids []uuid.UUID
	for _, a := range expired {
		ids = append(ids, a.RunID)
	}
	return ids
}

// TestDeliveryStorePublishesBuckets has a claim plan the bucket root a commit's delivery publishes, keep what its
// pod reports, refusing a root it doesn't publish, hold the artifact it takes past its retention while it runs,
// issue it an ID token, and end the delivery, which renders nothing, with its environment delivered.
func TestDeliveryStorePublishesBuckets(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx, runs := context.Background(), NewRunStore(f.pool)
	d := f.publishBucket(t, runs, bucketFile)
	if got := expiredRuns(t, runs); len(got) != 0 {
		t.Errorf("ExpiredArtifacts() while the delivery that takes it runs = %v, want none", got)
	}
	published := code.BucketRootReport{Name: "site", State: code.BucketPublished, Source: "artifact dist of run", Bucket: "web", Destination: "gs://example-bucket/prod/",
		Counts:  map[code.ObjectState]int{code.ObjectWritten: 1, code.ObjectDeleted: 1},
		Objects: []code.BucketObject{{Key: "prod/setup.sh", State: code.ObjectWritten}, {Key: "prod/old.html", State: code.ObjectDeleted}}}
	for _, report := range []code.BucketRootReport{{Name: "site", State: code.BucketPublishing, Source: published.Source, Destination: published.Destination}, published} {
		if err := f.c.ReportBucketRoot(ctx, d.ID, report); err != nil {
			t.Fatalf("ReportBucketRoot(%s) = %v", report.State, err)
		}
	}
	if err := f.c.ReportBucketRoot(ctx, d.ID, code.BucketRootReport{Name: "docs", State: code.BucketPublishing}); !errors.Is(err, code.ErrNotPublishingBucket) {
		t.Errorf("ReportBucketRoot() of a root it doesn't publish = %v, want %v", err, code.ErrNotPublishingBucket)
	}
	reports, err := f.c.BucketRoots(ctx, d.ID)
	if err != nil || len(reports) != 1 || reports[0].ReportedAt.IsZero() {
		t.Fatalf("BucketRoots() = %+v, %v, want root site's report", reports, err)
	}
	if reports[0].ReportedAt = (time.Time{}); !reflect.DeepEqual(reports[0], published) {
		t.Errorf("BucketRoots() = %+v, want %+v", reports[0], published)
	}
	f.checkBucketIDToken(t, d.Delivery, nil)
	a := f.applyBucket(t, d)
	if err := f.d.Record(ctx, deliverer.Outcome{Apply: a, Health: code.Healthy, State: code.DeliverySucceeded,
		Report: code.AnnotationInput{Status: code.AnnotationSuccessful, Summary: "Applied"}}); err != nil {
		t.Fatalf("Record() = %v", err)
	}
	if e := f.state(t, d.EnvironmentID); e.Sync != code.Synced || e.Revision != shaA {
		t.Errorf("prod once its files are published = %+v, want synced at a", e)
	}
	f.checkBucketIDToken(t, d.Delivery, repos.ErrNotFound)
	if got := expiredRuns(t, runs); len(got) != 0 {
		t.Errorf("ExpiredArtifacts() while prod's files are that delivery's = %v, want none: a look writes from it", got)
	}
	exec(ctx, t, f.pool, "UPDATE environments SET deleted_at = now() WHERE id = $1", d.EnvironmentID)
	if got := expiredRuns(t, runs); !slices.Equal(got, []uuid.UUID{d.RunID}) {
		t.Errorf("ExpiredArtifacts() once prod is gone = %v, want run %s's", got, d.RunID)
	}
}

// lookAtBucket makes prod's files due a look, has the schedule queue it, and runs it: a resync at d's commit whose
// bucket root is d's, with the run d took its artifact from, whose pod reports report.
func (f *deliveryFixture) lookAtBucket(t *testing.T, d publishing, report code.BucketRootReport) deliverer.Delivery {
	t.Helper()
	ctx := context.Background()
	exec(ctx, t, f.pool, "UPDATE environments SET buckets_observed_at = now() - interval '2 hours' WHERE id = $1", d.EnvironmentID)
	if n, observations := f.schedule(t, 24*time.Hour); n != 1 || len(observations) != 0 {
		t.Fatalf("Schedule() = %d, %+v, want a look at prod's files, an hour after the last as its file says", n, observations)
	}
	f.scheduleNothing(t, time.Nanosecond, "the look is queued")
	look := f.claim(t)
	if look.Kind != code.Resync || look.SHA != shaA || look.Terraform != nil || look.Images != nil || !reflect.DeepEqual(look.Buckets, d.Buckets) {
		t.Fatalf("Claim() = %+v with %+v, want a look at a's bucket root, %+v", look, look.Buckets, d.Buckets)
	}
	if planned := f.plannedRoots(t, look.ID); !slices.Equal(planned, []string{"site"}) {
		t.Fatalf("Claim() planned roots %v, want site", planned)
	}
	if marked, err := f.d.MarkRendering(ctx, look.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	working, err := f.d.Working(ctx)
	if err != nil || len(working) != 1 || !working[0].Buckets || working[0].Images || working[0].Kind != code.Resync {
		t.Fatalf("Working() = %+v, %v, want the look, which publishes files", working, err)
	}
	site := f.hold(t, look.ID)["site"]
	if started, err := f.d.StartRoot(ctx, site.ID); !started || err != nil {
		t.Fatalf("StartRoot() = %t, %v", started, err)
	}
	if err := errors.Join(f.c.ReportBucketRoot(ctx, look.ID, report), f.d.EndRoot(ctx, site.ID, deliverer.RootSucceeded, "")); err != nil {
		t.Fatal(err)
	}
	if finished, err := f.d.Finish(ctx, look.ID, code.DeliverySucceeded, ""); !finished || err != nil {
		t.Fatalf("Finish() = %t, %v", finished, err)
	}
	return look
}

// siteReport is root site's report in state, of objects.
func siteReport(state code.BucketRootState, objects ...code.BucketObject) code.BucketRootReport {
	counts := map[code.ObjectState]int{}
	for _, o := range objects {
		counts[o.State]++
	}
	return code.BucketRootReport{Name: "site", State: state, Source: "artifact dist of run", Destination: "gs://example-bucket/prod/",
		Counts: counts, Objects: objects}
}

// TestDeliveryStoreLooksAtBuckets has the schedule queue a look at the files an environment published once their
// drift interval passed: a resync whose bucket root is the delivery's, taking the artifact that delivery took. A
// look whose pod wrote an object again ends with the environment in sync and says what had drifted, and one that
// found every object as its file is says nothing. A delivery recorded when an environment named one bucket, whose
// root names none, is looked at where it published all the same.
func TestDeliveryStoreLooksAtBuckets(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx, runs := context.Background(), NewRunStore(f.pool)
	d := f.publishBucket(t, runs, bucketFile)
	if err := f.c.ReportBucketRoot(ctx, d.ID, siteReport(code.BucketPublished, code.BucketObject{Key: "prod/setup.sh", State: code.ObjectWritten})); err != nil {
		t.Fatal(err)
	}
	if err := f.d.Record(ctx, deliverer.Outcome{Apply: f.applyBucket(t, d), Health: code.Healthy, State: code.DeliverySucceeded,
		Report: code.AnnotationInput{Status: code.AnnotationSuccessful, Summary: "Applied"}}); err != nil {
		t.Fatal(err)
	}
	f.scheduleNothing(t, 24*time.Hour, "its files were published just now")
	for _, tt := range []struct {
		name       string
		unnamed    bool
		report     code.BucketRootReport
		wantReason string
	}{
		{name: "an object that was changed", report: siteReport(code.BucketPublished, code.BucketObject{Key: "prod/setup.sh", State: code.ObjectWritten},
			code.BucketObject{Key: "prod/bundles/a", State: code.ObjectUnchanged}),
			wantReason: "drift: object prod/setup.sh of gs://example-bucket/prod/ was missing or changed, and is written again"},
		{name: "an object without a file", report: siteReport(code.BucketPublished, code.BucketObject{Key: "prod/stray", State: code.ObjectDeleted}),
			wantReason: "drift: object prod/stray of gs://example-bucket/prod/ had no file, and is deleted"},
		{name: "every object as its file is", report: siteReport(code.BucketUnchanged, code.BucketObject{Key: "prod/setup.sh", State: code.ObjectUnchanged})},
		{name: "an object of a delivery whose root names no bucket", unnamed: true, report: siteReport(code.BucketPublished, code.BucketObject{Key: "prod/setup.sh", State: code.ObjectWritten}),
			wantReason: "drift: object prod/setup.sh of gs://example-bucket/prod/ was missing or changed, and is written again"},
	} {
		if tt.unnamed {
			exec(ctx, t, f.pool, `UPDATE deliveries SET buckets = buckets #- '{roots,0,bucket}' WHERE id = $1`, d.ID)
			d.Buckets.Roots[0].Bucket = ""
		}
		look := f.lookAtBucket(t, d, tt.report)
		f.wantState(t, d.EnvironmentID, code.InSync, "after a look that found "+tt.name)
		if ended, err := f.c.Delivery(ctx, f.website.ID, look.Number); err != nil || ended.Trigger != code.TriggeredBySchedule || ended.Reason != tt.wantReason {
			t.Errorf("Delivery(#%d) = %+v, %v, want the schedule's look, saying %q", look.Number, ended, err, tt.wantReason)
		}
		if reports, err := f.c.BucketRoots(ctx, look.ID); err != nil || len(reports) != 1 || reports[0].Bucket != "" || reports[0].Destination != "gs://example-bucket/prod/" {
			t.Errorf("BucketRoots(#%d) = %+v, %v, want root site's report of gs://example-bucket/prod/, naming no bucket", look.Number, reports, err)
		}
		f.scheduleNothing(t, 24*time.Hour, "its files were looked at just now")
		if got := expiredRuns(t, runs); len(got) != 0 {
			t.Errorf("ExpiredArtifacts() after a look = %v, want none: prod's files are still the delivery's", got)
		}
	}
	// A delivery that recorded no run leaves nothing a look can write from: its files are looked at no more.
	exec(ctx, t, f.pool, `UPDATE deliveries SET buckets = jsonb_set(buckets, '{roots,0,artifact,runNumber}', '0') WHERE id = $1`, d.ID)
	exec(ctx, t, f.pool, "UPDATE environments SET buckets_observed_at = now() - interval '2 hours' WHERE id = $1", d.EnvironmentID)
	f.scheduleNothing(t, 24*time.Hour, "its files can be read no more")
	var held bool
	if err := f.pool.QueryRow(ctx, "SELECT buckets_delivery_id IS NOT NULL FROM environments WHERE id = $1", d.EnvironmentID).Scan(&held); err != nil || held {
		t.Errorf("prod still holds its bucket roots = %t, %v, want them forgotten", held, err)
	}
}

// checkBucketIDToken checks that delivery d, which runs a bucket root alone, is issued an ID token that says prod,
// the commit and no Terraform workspace, for its pod to sign in to the bucket with, or wantErr once it ended.
func (f *deliveryFixture) checkBucketIDToken(t *testing.T, d deliverer.Delivery, wantErr error) {
	t.Helper()
	var got idtokens.Delivery
	err := f.c.IssueDeliveryIDToken(context.Background(), d.RepoID, d.Number, "//iam.example.com/pool", 2, time.Now().Add(-time.Hour),
		func(d idtokens.Delivery) (uuid.UUID, error) {
			got = d
			return uuid.New(), nil
		})
	if wantErr != nil {
		if !errors.Is(err, wantErr) {
			t.Errorf("IssueDeliveryIDToken() of a delivery of buckets that ended = %v, want %v", err, wantErr)
		}
		return
	}
	if err != nil || got.ID != d.ID || got.Environment != "prod" || got.Ref != "refs/heads/main" || got.SHA != shaA || got.Workspace != "" ||
		got.Action != idtokens.ActionApply {
		t.Errorf("IssueDeliveryIDToken() of a delivery of buckets = %+v, %v, want prod's delivery of a, applying, in no workspace", got, err)
	}
}

// TestDeliveryStoreDryBuckets has an environment in dry mode say which objects its bucket root would write, its
// pod having only looked, and leaves it in drift.
func TestDeliveryStoreDryBuckets(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx, runs := context.Background(), NewRunStore(f.pool)
	d := f.publishBucket(t, runs, strings.Replace(bucketFile, "branches: [main]", "branches: [main]\n      dryRun: true", 1))
	pending := code.BucketRootReport{Name: "site", State: code.BucketPending, Source: "artifact dist of run", Destination: "gs://example-bucket/prod/",
		Counts: map[code.ObjectState]int{code.ObjectMissing: 1, code.ObjectDiffers: 1, code.ObjectUnchanged: 1, code.ObjectExtra: 1},
		Objects: []code.BucketObject{{Key: "prod/setup.sh", State: code.ObjectDiffers}, {Key: "prod/bundles/a", State: code.ObjectMissing},
			{Key: "prod/index.html", State: code.ObjectUnchanged}, {Key: "prod/old.html", State: code.ObjectExtra}}}
	if err := f.c.ReportBucketRoot(ctx, d.ID, pending); err != nil {
		t.Fatal(err)
	}
	a := f.applyBucket(t, d)
	wantChanges := []string{"object prod/setup.sh of gs://example-bucket/prod/ differs", "object prod/bundles/a of gs://example-bucket/prod/ is missing",
		"object prod/old.html of gs://example-bucket/prod/ has no file"}
	if !a.DryRun || !slices.Equal(a.BucketChanges, wantChanges) {
		t.Fatalf("TakeApply() = %+v, want a dry apply whose bucket root would write or delete %q", a, wantChanges)
	}
	if err := f.d.Record(ctx, deliverer.Outcome{Apply: a, Health: code.Healthy, State: code.DeliverySucceeded, BucketsDrifted: true,
		Reason: "dry run: " + wantChanges[0], Report: code.AnnotationInput{Status: code.AnnotationSuccessful, Summary: "Dry run"}}); err != nil {
		t.Fatalf("Record() = %v", err)
	}
	f.wantState(t, d.EnvironmentID, code.Drift, "after a dry delivery that found objects to write")
	o := deliverer.Observation{Environment: deliverer.Environment{ID: d.EnvironmentID, OrgID: d.OrgID, RepoID: d.RepoID}, Revision: shaA, DryRun: true}
	if err := f.d.Matched(ctx, o); err != nil {
		t.Fatalf("Matched() = %v", err)
	}
	f.wantState(t, d.EnvironmentID, code.Drift, "while its bucket root would still write, whatever its cluster matches")
	missing := code.BucketObject{Key: "prod/bundles/a", State: code.ObjectMissing}
	for _, tt := range []struct {
		report code.BucketRootReport
		want   code.State
		when   string
	}{
		{report: siteReport(code.BucketPending, missing), want: code.Drift, when: "after a dry look that found an object still missing"},
		{report: siteReport(code.BucketUnchanged, code.BucketObject{Key: "prod/bundles/a", State: code.ObjectUnchanged}), want: code.InSync,
			when: "after a dry look that found every object in place"},
		{report: siteReport(code.BucketPending, missing), want: code.Drift, when: "after a dry look that found an object gone again"},
	} {
		if look := f.lookAtBucket(t, d, tt.report); !look.DryRun {
			t.Fatalf("Claim() = %+v, want a dry look", look)
		}
		f.wantState(t, d.EnvironmentID, tt.want, tt.when)
	}
	if n, _ := f.schedule(t, 24*time.Hour); n != 1 {
		t.Fatalf("Schedule() queued %d deliveries, want the dry delivery that lists what the look found as it left sync", n)
	}
}

// TestBucketsDue has an environment's files due a look as its images are: once it holds some, stands where looks
// run, and they were last looked at its interval ago.
func TestBucketsDue(t *testing.T) {
	deliveryID, revision := uuid.New(), shaA
	ago := func(d time.Duration) *time.Time {
		at := time.Now().Add(-d)
		return &at
	}
	short := int32(600)
	synced := queries.Environment{BucketsDeliveryID: &deliveryID, Revision: &revision, SyncStatus: string(code.Synced), CreatedAt: time.Now().Add(-48 * time.Hour)}
	with := func(change func(*queries.Environment)) queries.Environment {
		env := synced
		change(&env)
		return env
	}
	tests := []struct {
		name string
		env  queries.Environment
		want bool
	}{
		{name: "never looked at, made long ago", env: synced, want: true},
		{name: "looked at within the installation's interval", env: with(func(e *queries.Environment) { e.BucketsObservedAt = ago(30 * time.Minute) })},
		{name: "its target's shorter interval", env: with(func(e *queries.Environment) {
			e.BucketsObservedAt, e.BucketsDriftIntervalSeconds = ago(30*time.Minute), &short
		}), want: true},
		{name: "no files", env: with(func(e *queries.Environment) { e.BucketsDeliveryID = nil })},
		{name: "out of sync", env: with(func(e *queries.Environment) { e.SyncStatus = string(code.OutOfSync) })},
		{name: "in drift in dry mode", env: with(func(e *queries.Environment) { e.SyncStatus, e.DryRun = string(code.OutOfSync), true }), want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := bucketsDue(tt.env, time.Hour); got != tt.want {
				t.Errorf("bucketsDue() = %t, want %t", got, tt.want)
			}
		})
	}
}
