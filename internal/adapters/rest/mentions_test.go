package rest

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"cobranch.dev/internal/adapters/stacktest"
)

// TestPrincipalAddresses looks usernames up through the API, over the seeded people (stacktest): Max, a Member of
// Acme and Globex's Owner, finds Olivia, Acme's Owner, with Acme alone, and himself with both; Nia, who belongs to
// neither, finds herself alone; anyone without a credential signs in first.
func TestPrincipalAddresses(t *testing.T) {
	t.Parallel()
	s := newLeakStack(t)
	tests := []struct {
		name       string
		caller     string
		username   string
		wantStatus int
		wantOrgs   []string
		wantCode   string
	}{
		{name: "a member of the same organization", caller: "max", username: "olivia", wantStatus: http.StatusOK, wantOrgs: []string{"acme"}},
		{name: "oneself, in capitals", caller: "max", username: "MAX", wantStatus: http.StatusOK, wantOrgs: []string{"acme", "globex"}},
		{name: "oneself, in no organization", caller: "nia", username: "nia", wantStatus: http.StatusOK, wantOrgs: []string{}},
		{name: "someone who shares no organization", caller: "nia", username: "olivia", wantStatus: http.StatusNotFound, wantCode: "principal.not_found"},
		{name: "a username nobody holds", caller: "max", username: "nobody", wantStatus: http.StatusNotFound, wantCode: "principal.not_found"},
		{name: "without a credential", caller: "anyone", username: "olivia", wantStatus: http.StatusUnauthorized, wantCode: "auth.unauthenticated"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.call(tt.caller, http.MethodGet, "/v1/principals/"+tt.username)
			if rec.Code != tt.wantStatus || !strings.Contains(rec.Body.String(), tt.wantCode) {
				t.Fatalf("status = %d: %s, want %d %s", rec.Code, rec.Body, tt.wantStatus, tt.wantCode)
			}
			if tt.wantStatus != http.StatusOK {
				return
			}
			var got Profile
			decodeInto(t, rec, &got)
			var slugs []string
			for _, org := range got.Organizations {
				slugs = append(slugs, org.Slug)
			}
			if got.Kind != ProfileKindUser || got.Username != strings.ToLower(tt.username) || got.DisplayName == "" || !slices.Equal(slugs, tt.wantOrgs) {
				t.Errorf("profile %+v, want %s, a person, in %v", got, tt.username, tt.wantOrgs)
			}
		})
	}
	t.Run("unchanged since its ETag", func(t *testing.T) {
		tag := s.call("max", http.MethodGet, "/v1/principals/olivia").Header().Get("ETag")
		r := httptest.NewRequest(http.MethodGet, "/v1/principals/olivia", nil)
		r.Header.Set("Authorization", "Bearer "+s.tokens["max"])
		r.Header.Set("If-None-Match", tag)
		rec := httptest.NewRecorder()
		s.handler.ServeHTTP(rec, r)
		if tag == "" || rec.Code != http.StatusNotModified {
			t.Errorf("status = %d with ETag %q, want 304", rec.Code, tag)
		}
	})
}

// TestMentionsThroughTheAPI checks that a message mentions the people of its organization that it names, for a member
// and a visitor alike, and leaves anyone else's username as written.
func TestMentionsThroughTheAPI(t *testing.T) {
	t.Parallel()
	s := newLeakStack(t)
	thread, message := s.BranchThread(t, stacktest.Website, "feature")
	s.Exec(t, `UPDATE chat_messages SET body = 'Thanks @olivia, and @nia' WHERE id = $1`, message)
	path := websitePath + "/branches/feature/chat/threads/" + thread.String() + "/messages/" + message.String()
	for _, caller := range []string{"max", "anyone"} {
		var m ChatMessage
		decodeInto(t, s.call(caller, http.MethodGet, path), &m)
		if !strings.Contains(m.Html, `<a href="/@olivia" class="mention" data-username="olivia" data-kind="user" data-id="`+stacktest.Olivia.String()+`">Olivia`) ||
			!strings.Contains(m.Html, "and @nia") {
			t.Errorf("%s reads %s, want Olivia mentioned and @nia as written", caller, m.Html)
		}
	}
}

// TestCitationsThroughTheAPI checks that a message links the branches it cites by their numbers, for a member and a
// visitor alike.
func TestCitationsThroughTheAPI(t *testing.T) {
	t.Parallel()
	s := newLeakStack(t)
	thread, message := s.BranchThread(t, stacktest.Website, "feature")
	var number string
	if err := s.Pool.QueryRow(t.Context(), `SELECT number::text FROM branches WHERE repo_id = $1 AND name = 'main'`, stacktest.Website).Scan(&number); err != nil {
		t.Fatalf("reading main's number: %v", err)
	}
	s.Exec(t, `UPDATE chat_messages SET body = 'After #' || $2 || ', not #9999; see acme/website#' || $2 WHERE id = $1`, message, number)
	path := websitePath + "/branches/feature/chat/threads/" + thread.String() + "/messages/" + message.String()
	want := `After <a href="/acme/website/` + number + `" title="main">#` + number + `</a>, not #9999; see <a href="/acme/website/` +
		number + `">acme/website#` + number + `</a>`
	for _, caller := range []string{"max", "anyone"} {
		var m ChatMessage
		decodeInto(t, s.call(caller, http.MethodGet, path), &m)
		if !strings.Contains(m.Html, want) {
			t.Errorf("%s reads %s, want it to hold %s", caller, m.Html, want)
		}
	}
}
