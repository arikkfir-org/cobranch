package rest

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"

	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/services/auth"
)

// admission is who an operation admits: a caller with a credential, the default; a visitor too, for a read of what an
// organization or a repository makes public (x-visitor in api/openapi.yaml); or anyone, for an operation that reads
// nothing of an organization's, such as the version (an empty security in api/openapi.yaml).
type admission int

// The admissions.
const (
	admitsSignedIn admission = iota
	admitsVisitors
	admitsAnyone
)

// operationAdmissions is what each operation of api/openapi.yaml admits (readAdmissions), read once: every handler
// the server builds holds its operations to the same document, which takes a tenth of a second to decode.
var operationAdmissions = sync.OnceValues(readAdmissions)

// readAdmissions reads what each operation of api/openapi.yaml admits, by the pattern its route is served at
// ("GET /v1/orgs/{org}", as http.Request.Pattern names it): those it leaves out admit a caller with a credential
// alone.
func readAdmissions() (map[string]admission, error) {
	spec, err := GetSwagger()
	if err != nil {
		return nil, fmt.Errorf("reading the OpenAPI document: %w", err)
	}
	admissions := map[string]admission{}
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			pattern := method + " " + BaseURL + path
			switch {
			case op.Extensions["x-visitor"] == true:
				admissions[pattern] = admitsVisitors
			case op.Security != nil && len(*op.Security) == 0:
				admissions[pattern] = admitsAnyone
			}
		}
	}
	return admissions, nil
}

// admit returns the middleware that holds every operation to what it admits (operationAdmissions), once its route
// and parameters are known and before its body is read. A caller with no credential reaches only those marked for
// visitors or for anyone, the former as a visitor (auth.AsVisitor), which viewer reads as Anonymous and the database
// holds to public rows, and gets 401 from any other. A caller with a credential reaches every operation as
// themselves, and its services answer them, unless they ask for a preview (server.PreviewHeader), which preview
// lets them make or refuses (previewed). Without the OpenAPI document every operation takes a credential.
func admit(ctx context.Context, preview previewer) MiddlewareFunc {
	admissions, err := operationAdmissions()
	if err != nil {
		slog.ErrorContext(ctx, "Reading which operations visitors reach failed: every operation takes a credential", "error", err)
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, err := admitted(r.Context(), admissions[r.Pattern])
			if scope := r.Header.Get(server.PreviewHeader); scope != "" {
				ctx, err = previewed(r.Context(), admissions[r.Pattern], scope, preview)
			}
			if err != nil {
				internalError(w, r, err)
				return
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// admitted returns the context an operation that admits admission runs in, or the error that refuses its caller.
func admitted(ctx context.Context, admission admission) (context.Context, error) {
	if _, signedIn := auth.Viewer(ctx); signedIn || admission == admitsAnyone {
		return ctx, nil
	}
	if admission == admitsVisitors {
		return auth.AsVisitor(ctx), nil
	}
	return nil, errUnauthenticated
}
