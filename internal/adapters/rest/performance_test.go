package rest

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
)

// did is how a job or a target did: it succeeded this many times over 7, 30 and 90 days and failed twice over each,
// its successes waiting 40 seconds and running 250.
func did(successCounts ...int) []code.Performance {
	spans := make([]code.Performance, len(successCounts))
	for i, n := range successCounts {
		spans[i] = code.Performance{Days: code.PerformanceDays[i], SuccessCount: n, FailureCount: 2, Wait: 40 * time.Second, Run: 250 * time.Second}
	}
	return spans
}

// jobDid has ci/build, withRuns' job, having done as did says.
func jobDid(successCounts ...int) func(f *orgFixture) {
	return func(f *orgFixture) {
		f.codeStore.Performance = map[uuid.UUID][]code.Performance{f.codeStore.RunList[f.website.ID][0].Job.ID: did(successCounts...)}
	}
}

// targetDid has the target of the environment of ID id having done as did says.
func targetDid(id uuid.UUID, successCounts ...int) func(f *orgFixture) {
	return func(f *orgFixture) {
		f.codeStore.Performance = map[uuid.UUID][]code.Performance{id: did(successCounts...)}
	}
}

// heldThen is held's header for Max at path, read before then changes the fixture: how a job or a target did changes
// how its runs and deliveries read, and not their versions.
func heldThen(path string, then func(f *orgFixture)) func(f *orgFixture) http.Header {
	return func(f *orgFixture) http.Header {
		header := held(maxReading, fixed(path))(f)
		then(f)
		return header
	}
}

// estimatedOver says that estimate is did's span of days, with successCount successes.
func estimatedOver(estimate *Performance, days, successCount int32) bool {
	return estimate != nil && estimate.Days == days && estimate.SuccessCount == successCount && estimate.FailureCount == 2 &&
		estimate.WaitSeconds != nil && *estimate.WaitSeconds == 40 && estimate.RunSeconds != nil && *estimate.RunSeconds == 250
}

// successesOf are the successes of each span of performance, in order, and nil without one.
func successesOf(performance *[]Performance) []int32 {
	if performance == nil {
		return nil
	}
	counts := make([]int32, len(*performance))
	for i, span := range *performance {
		counts[i] = span.SuccessCount
	}
	return counts
}

func TestRunPerformanceAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a queued one says what to estimate it from, and how its job did", viewer: withRuns(maxReading), method: http.MethodGet,
			path: fixed(runsPath + "/3"), headerFor: heldThen(runsPath+"/3", jobDid(1, 6, 40)), wantStatus: 200, wantTag: `"1-`,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				r := decode[Run](t, body)
				if !estimatedOver(r.Estimate, 30, 6) || !slices.Equal(successesOf(r.Performance), []int32{1, 6, 40}) {
					t.Errorf("run = %s, want an estimate from its job's 30 days, and its job's 7, 30 and 90 days", body)
				}
			}},
		{name: "one that ended says how its job did, and nothing to estimate it from", viewer: withRuns(maxReading), method: http.MethodGet,
			path: fixed(runsPath + "/1"), wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				r := decode[Run](t, body)
				if r.Estimate != nil || !slices.Equal(successesOf(r.Performance), []int32{0, 0, 0}) || (*r.Performance)[0].WaitSeconds != nil {
					t.Errorf("run = %s, want no estimate, and three spans in which nothing ended, without averages", body)
				}
			}},
		{name: "a list of them says what to estimate the queued one from, and not how their job did", viewer: withRuns(maxReading), method: http.MethodGet,
			path: fixed(runsPath), headerFor: heldThen(runsPath, jobDid(5, 6, 40)), wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				runs := decode[struct{ Runs []Run }](t, body).Runs
				if len(runs) != 3 || !estimatedOver(runs[0].Estimate, 7, 5) || runs[1].Estimate != nil || runs[2].Estimate != nil || runs[0].Performance != nil {
					t.Errorf("runs = %s, want an estimate over 7 days for #3 alone, and no performance", body)
				}
			}},
	})
}

func TestDeliveryPerformanceAPI(t *testing.T) {
	t.Parallel()
	production := environmentsPath + "/" + productionID.String()
	runOrgCases(t, []orgCase{
		{name: "a queued one says what to estimate it from, and how its target did", viewer: withEnvironments(maxReading), method: http.MethodGet,
			path: fixed(deliveriesPath + "/2"), headerFor: heldThen(deliveriesPath+"/2", targetDid(productionID, 0, 4, 9)), wantStatus: 200, wantTag: `"1-`,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				d := decode[Delivery](t, body)
				if !estimatedOver(d.Estimate, 90, 9) || !slices.Equal(successesOf(d.Performance), []int32{0, 4, 9}) || (*d.Performance)[0].WaitSeconds != nil {
					t.Errorf("delivery = %s, want an estimate from its target's 90 days, and its target's 7, 30 and 90 days, the first without averages", body)
				}
			}},
		{name: "one that waits for a member says how its target did, and nothing to estimate it from", viewer: withEnvironments(maxReading),
			before: targetDid(previewID, 5, 6, 7), method: http.MethodGet, path: fixed(deliveriesPath + "/3"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if d := decode[Delivery](t, body); d.Estimate != nil || !slices.Equal(successesOf(d.Performance), []int32{5, 6, 7}) {
					t.Errorf("delivery = %s, want no estimate, and how its target did", body)
				}
			}},
		{name: "a list of them says what to estimate the queued one from, and not how their target did", viewer: withEnvironments(maxReading),
			before: targetDid(productionID, 5, 6, 7), method: http.MethodGet, path: fixed(production + "/deliveries"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				list := decode[struct{ Deliveries []Delivery }](t, body).Deliveries
				if len(list) != 2 || !estimatedOver(list[0].Estimate, 7, 5) || list[1].Estimate != nil || list[0].Performance != nil {
					t.Errorf("deliveries = %s, want an estimate over 7 days for #2 alone, and no performance", body)
				}
			}},
		{name: "an environment's newest says what to estimate it from", viewer: withEnvironments(maxReading), before: targetDid(productionID, 5, 6, 7),
			method: http.MethodGet, path: fixed(production), wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if e := decode[Environment](t, body); e.LatestDelivery == nil || !estimatedOver(e.LatestDelivery.Estimate, 7, 5) {
					t.Errorf("environment = %s, want its newest delivery with an estimate over 7 days", body)
				}
			}},
	})
}
