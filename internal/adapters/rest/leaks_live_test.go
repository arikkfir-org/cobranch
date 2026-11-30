package rest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"cobranch.dev/internal/adapters/stacktest"
)

// TestVisitorsFollowLive checks that a visitor, and someone signed in who belongs to neither organization, follow what
// they read of a public repository live, as the Console does: each list marked for visitors that a client may follow
// waits while it holds the list and answers 304, a change a member makes meanwhile answers the new list, and a chat's
// updates wait for the next one; a private repository's list answers 404 at once.
func TestVisitorsFollowLive(t *testing.T) {
	t.Parallel()
	s := newLeakStack(t)
	t.Run("each list waits while the caller holds it", s.checkWaits)
	t.Run("a change ends the wait", s.checkChange)
	t.Run("a private repository's list doesn't wait", func(t *testing.T) {
		for _, caller := range []string{"anyone", "nia"} {
			if rec := s.follow(caller, handbookPath+"/branches", `"any"`, 1); rec.Code != http.StatusNotFound {
				t.Errorf("%s: %d, want 404: %s", caller, rec.Code, rec.Body)
			}
		}
	})
}

// followed are the lists marked for visitors that a client may follow, website's and Acme's.
func followed(t *testing.T, s *leakStack) []string {
	t.Helper()
	acme, sha := "/v1/orgs/acme", stacktest.SHA("a")
	environment := websitePath + "/environments/" + s.Environment(t, stacktest.Website, "main").String()
	archived := websitePath + "/archived-branches/" + s.archived.Old.String()
	return []string{
		acme + "/repos", acme + "/issues", acme + "/issues/2", acme + "/issues/2/branches", acme + "/issues/2/activity", acme + "/artifacts",
		websitePath, websitePath + "/branches", websitePath + "/branches/main", websitePath + "/archived-branches", archived,
		websitePath + "/commits?ref=main", websitePath + "/commits/" + sha + "/annotations", websitePath + "/commits/" + sha + "/reviews",
		websitePath + "/runs", websitePath + "/environments", environment, environment + "/objects", environment + "/deliveries",
		websitePath + "/targets", websitePath + "/artifacts",
	}
}

// checkWaits checks that each followed list, and each chat's updates, wait for a change while the caller holds them,
// all at once, so the subtest takes one wait.
func (s *leakStack) checkWaits(t *testing.T) {
	type wait struct {
		caller, path string
		rec          *httptest.ResponseRecorder
		took         time.Duration
	}
	var waits []*wait
	for _, caller := range []string{"anyone", "nia"} {
		for _, path := range followed(t, s) {
			waits = append(waits, &wait{caller: caller, path: path})
		}
		for _, chat := range []string{websitePath + "/branches/feature/chat", websitePath + "/archived-branches/" + s.archived.Old.String() + "/chat",
			"/v1/orgs/acme/issues/2/chat"} {
			waits = append(waits, &wait{caller: caller, path: chat + "/updates"})
		}
	}
	var wg sync.WaitGroup
	for _, w := range waits {
		wait := s.waiting(t, w.caller, w.path)
		wg.Go(func() {
			start := time.Now()
			w.rec = wait()
			w.took = time.Since(start)
		})
	}
	wg.Wait()
	for _, w := range waits {
		want := http.StatusNotModified
		if strings.HasSuffix(w.path, "/updates") {
			want = http.StatusOK
		}
		if w.rec.Code != want || w.took < time.Second {
			t.Errorf("%s %s: %d after %s, want %d after a second: %s", w.caller, w.path, w.rec.Code, w.took, want, w.rec.Body)
		}
	}
}

// waiting reads the list, or the chat's updates, at path as caller, and returns the request that waits a second for
// what it read to change: the list's, holding its ETag, or the updates after the cursor it read.
func (s *leakStack) waiting(t *testing.T, caller, path string) func() *httptest.ResponseRecorder {
	t.Helper()
	if strings.HasSuffix(path, "/updates") {
		var page struct{ UpdatesCursor string }
		decodeInto(t, s.call(caller, http.MethodGet, path+"?updatesCursor=0"), &page)
		return func() *httptest.ResponseRecorder {
			return s.call(caller, http.MethodGet, path+"?waitSeconds=1&updatesCursor="+page.UpdatesCursor)
		}
	}
	first := s.call(caller, http.MethodGet, path)
	if first.Code != http.StatusOK {
		t.Fatalf("%s %s: %d, want 200: %s", caller, path, first.Code, first.Body)
	}
	return func() *httptest.ResponseRecorder { return s.follow(caller, path, first.Header().Get("ETag"), 1) }
}

// checkChange checks that a visitor following Acme's issues reads an issue a member retitled meanwhile.
func (s *leakStack) checkChange(t *testing.T) {
	first := s.call("anyone", http.MethodGet, "/v1/orgs/acme/issues")
	if first.Code != http.StatusOK {
		t.Fatalf("issues: %d, want 200: %s", first.Code, first.Body)
	}
	answer := make(chan *httptest.ResponseRecorder)
	go func() { answer <- s.follow("anyone", "/v1/orgs/acme/issues", first.Header().Get("ETag"), 10) }()
	time.Sleep(200 * time.Millisecond)
	s.Exec(t, "UPDATE issues SET title = 'Retitled while followed' WHERE org_id = $1 AND number = 2", stacktest.Acme)
	select {
	case rec := <-answer:
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Retitled while followed") {
			t.Errorf("%d: %s; want the retitled issue", rec.Code, rec.Body)
		}
	case <-time.After(10 * time.Second):
		t.Error("the wait didn't end with the change")
	}
}

// follow asks for the list at path as caller, holding the list etag names, waiting up to seconds for it to change.
func (s *leakStack) follow(caller, path, etag string, seconds int) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, withParam(path, fmt.Sprintf("waitSeconds=%d", seconds)), nil)
	r.Header.Set("If-None-Match", etag)
	if token, ok := s.tokens[caller]; ok {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, r)
	return rec
}

// withParam is path with param added to its query.
func withParam(path, param string) string {
	if strings.Contains(path, "?") {
		return path + "&" + param
	}
	return path + "?" + param
}
