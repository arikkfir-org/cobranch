package rest

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// anyoneReaches are the operations that take no credential and read nothing of an organization's: one more must be
// named here, so that taking none is a choice someone made.
var anyoneReaches = []string{"getVersion", "reportPageViews"}

// TestOperationAdmissions holds every operation of api/openapi.yaml to what it admits. One marked for visitors is a GET
// of an organization's path, and a caller with no credential reaches it as a visitor; one that takes no credential is
// named in anyoneReaches; any other answers 401 to a caller with no credential before its handler runs. A caller with
// a credential reaches every operation as themselves.
func TestOperationAdmissions(t *testing.T) {
	spec, err := GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	gate := admit(t.Context())
	signedIn := auth.Authentication{User: auth.User{Principal: auth.Principal{ID: uuid.New(), Kind: auth.KindUser, DisplayName: "Nia"}}}
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			t.Run(op.OperationID, func(t *testing.T) {
				visitors := op.Extensions["x-visitor"] == true
				anyone := op.Security != nil && len(*op.Security) == 0
				checkMarks(t, method, path, op.OperationID, visitors, anyone)
				got := answered(gate, httptest.NewRequest(method, BaseURL+path, nil), method+" "+BaseURL+path)
				want := "401"
				switch {
				case visitors:
					want = servedAsVisitor
				case anyone:
					want = ""
				}
				if got != want {
					t.Errorf("with no credential: %q, want %q", got, want)
				}
				r := httptest.NewRequest(method, BaseURL+path, nil)
				if got := answered(gate, r.WithContext(auth.WithViewer(r.Context(), signedIn)), method+" "+BaseURL+path); got != "" {
					t.Errorf("with a credential: %q, want it served as its caller's", got)
				}
			})
		}
	}
}

// checkMarks fails the test of the operation operationID, at method and path, unless what marks it admit is one of
// the admissions: visitors on a GET of an organization's path, or anyone named in anyoneReaches.
func checkMarks(t *testing.T, method, path, operationID string, visitors, anyone bool) {
	t.Helper()
	switch {
	case visitors && anyone:
		t.Fatalf("%s %s is marked for visitors and takes no credential: one or the other", method, path)
	case visitors && (method != http.MethodGet || !strings.HasPrefix(path, "/orgs/{org}")):
		t.Fatalf("%s %s is marked for visitors: only a GET of an organization's path may be", method, path)
	case anyone && !slices.ContainsFunc(anyoneReaches, func(id string) bool { return strings.EqualFold(id, operationID) }):
		t.Fatalf("%s %s takes no credential: name it in anyoneReaches, or mark it for visitors", method, path)
	}
}

// servedAsVisitor is what answered says of a request its handler served as a visitor's.
const servedAsVisitor = "as a visitor"

// answered serves r, routed to pattern, through gate, and says how: "" when its handler served it as its caller's own,
// servedAsVisitor when as a visitor's, and otherwise the status it was refused with.
func answered(gate MiddlewareFunc, r *http.Request, pattern string) string {
	r.Pattern = pattern
	rec := httptest.NewRecorder()
	how := ""
	gate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		how = "served"
		if auth.Visiting(r.Context()) {
			how = servedAsVisitor
		}
		w.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(rec, r)
	switch how {
	case "":
		return strconv.Itoa(rec.Code)
	case "served":
		return ""
	}
	return how
}
