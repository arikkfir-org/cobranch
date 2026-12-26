package rest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	contract "cobranch.dev/api"
	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/services/auth"
)

// admission is who an operation admits: a caller with a credential who holds something of their own in the
// organization its path names, if it names one, the default; a visitor too, for a read of what an organization or a
// repository makes public (x-visitor in api/openapi.yaml); anyone signed in, member or not, for asking to join
// (outsidersReach); or anyone, for an operation that reads nothing of an organization's, such as the version (an empty
// security in api/openapi.yaml).
type admission int

// The admissions.
const (
	admitsSignedIn admission = iota
	admitsVisitors
	admitsOutsiders
	admitsAnyone
)

// outsidersReach are the operations of an organization's path that a signed-in caller who holds nothing there reaches
// as themselves rather than as a visitor: what someone does before they belong.
var outsidersReach = []string{"requestToJoin"}

// costlyReads are the operations visitors reach that take the most of a server and of what it calls, which draw on
// their address's costly reads besides its requests (server.CostlyReads): diffs, a Markdown file's rendered change,
// blame, a tree's last commits and runs' and deliveries' logs.
var costlyReads = []string{"getBranchDiff", "getBranchDiffCounts", "getArchivedBranchDiff", "getArchivedBranchDiffCounts", "getCommitDiff",
	"getMarkdownDiff", "getBlame", "getTreeCommits", "getRunLogs", "getRunLog", "getRunLogStream", "getDeliveryLogs", "getDeliveryLog",
	"getDeliveryLogStream"}

// reviewsReach are the changes a review task's token may ask for (auth.RefuseReviews): its review, comments and
// replies on branches and issues, resolving the threads it opened, and its own transcript and spend. A preview of an
// issue's description only reads.
var reviewsReach = []string{"submitReview", "startChatThread", "postChatMessage", "updateChatThread", "startArchivedChatThread",
	"postArchivedChatMessage", "updateArchivedChatThread", "startIssueChatThread", "postIssueChatMessage", "updateIssueChatThread",
	"appendTranscript", "recordMyTaskSpend", "previewIssueDescription"}

// operationAdmissions is what each operation of api/openapi.yaml admits (readAdmissions), read once: every handler
// the server builds holds its operations to the same document, which takes a tenth of a second to read.
var operationAdmissions = sync.OnceValues(readAdmissions)

// costlyPatterns are the patterns the operations in costlyReads are served at, read once, as operationAdmissions.
var costlyPatterns = sync.OnceValues(func() (map[string]bool, error) { return readPatterns(costlyReads) })

// reviewPatterns are the patterns the operations in reviewsReach are served at, read once, as operationAdmissions.
var reviewPatterns = sync.OnceValues(func() (map[string]bool, error) { return readPatterns(reviewsReach) })

// readPatterns reads the patterns of the operations operationIDs names from api/openapi.yaml.
func readPatterns(operationIDs []string) (map[string]bool, error) {
	spec, err := contract.REST()
	if err != nil {
		return nil, fmt.Errorf("reading the OpenAPI document: %w", err)
	}
	patterns := map[string]bool{}
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			if slices.ContainsFunc(operationIDs, func(id string) bool { return handlerName(id) == handlerName(op.OperationID) }) {
				patterns[method+" "+BaseURL+path] = true
			}
		}
	}
	return patterns, nil
}

// readAdmissions reads what each operation of api/openapi.yaml admits, by the pattern its route is served at
// ("GET /v1/orgs/{org}", as http.Request.Pattern names it): those it leaves out admit a caller with a credential
// alone.
func readAdmissions() (map[string]admission, error) {
	spec, err := contract.REST()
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
			case slices.ContainsFunc(outsidersReach, func(id string) bool { return handlerName(id) == handlerName(op.OperationID) }):
				admissions[pattern] = admitsOutsiders
			}
		}
	}
	return admissions, nil
}

// handlerName is the name the strict handler gives operation operationID: its first letter upper-cased.
func handlerName(operationID string) string {
	first, size := utf8.DecodeRuneInString(operationID)
	return string(unicode.ToUpper(first)) + operationID[size:]
}

// admit returns the middleware that holds every operation to what it admits (operationAdmissions), once its route
// and parameters are known and before its body is read. A caller with no credential reaches only those marked for
// visitors or for anyone, and gets 401 from any other. A request to one marked for visitors runs as a visitor's
// (auth.AsVisitor) when its caller visits the organization or the repository its path names (visitor), which viewer
// reads as Anonymous for a caller with no credential and the database holds to public rows. Such a caller with a
// credential gets 404 from every other operation there, but asking to join, as if it weren't there: a visitor reads
// what is public and changes nothing. A visitor's request draws on its address's allowances (drawVisitor), and answers
// 429 past them. A caller who asks for a preview (server.PreviewHeader) reads as preview lets them or refuses them
// (previewed). An app its person let only read gets 403 from every operation that changes anything
// (auth.RefuseReadOnlyApps), but asking for a Git credential, which it gets to read with alone, and a review's token
// from every one but a review's own (reviewsReach). Without the OpenAPI document every operation takes a credential,
// and a review changes nothing.
func (a api) admit(ctx context.Context, preview previewer) MiddlewareFunc {
	admissions, err := operationAdmissions()
	if err != nil {
		slog.ErrorContext(ctx, "Reading which operations visitors reach failed: every operation takes a credential", "error", err)
	}
	costly, err := costlyPatterns()
	if err != nil {
		slog.ErrorContext(ctx, "Reading which operations are costly reads failed: visitors draw on their requests alone", "error", err)
	}
	reviewable, err := reviewPatterns()
	if err != nil {
		slog.ErrorContext(ctx, "Reading which changes a review makes failed: it makes none", "error", err)
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var ctx context.Context
			var err error
			if scope := r.Header.Get(server.PreviewHeader); scope != "" {
				ctx, err = previewed(r.Context(), admissions[r.Pattern], scope, preview)
			} else if ctx, err = a.admitted(r.Context(), r, admissions[r.Pattern]); err == nil && auth.Visiting(ctx) {
				err = drawVisitor(ctx, costly[r.Pattern])
			} else if err == nil && isChange(r) {
				err = refuseChange(ctx, r.Pattern, reviewable)
			}
			var limited *server.RateLimitedError
			switch {
			case errors.As(err, &limited):
				w.Header().Set("Retry-After", strconv.Itoa(limited.RetryAfterSeconds()))
				writeProblem(w, r, http.StatusTooManyRequests, "rate.limited", "Too many "+limited.Allowance.String()+
					" from this address: try again in "+strconv.Itoa(limited.RetryAfterSeconds())+" seconds.")
			case errors.Is(err, auth.ErrReadOnlyApp):
				writeProblem(w, r, http.StatusForbidden, "app.read_only", "The app may only read: its person let it read, not change.")
			case errors.Is(err, auth.ErrReview):
				writeProblem(w, r, http.StatusForbidden, "review.read_only", "A review reads, submits its review, comments and replies. It changes nothing else.")
			case err != nil:
				internalError(w, r, err)
			default:
				next.ServeHTTP(w, r.WithContext(ctx))
			}
		})
	}
}

// refuseChange refuses the change served at pattern to an app its person let only read, but for a Git credential, whose
// handler lets it read alone, and to a review, but for those in reviewable.
func refuseChange(ctx context.Context, pattern string, reviewable map[string]bool) error {
	if pattern != gitCredentialPattern {
		if err := auth.RefuseReadOnlyApps(ctx); err != nil {
			return err //nolint:wrapcheck // the gate answers the refusal as it is
		}
	}
	if reviewable[pattern] {
		return nil
	}
	return auth.RefuseReviews(ctx) //nolint:wrapcheck // the gate answers the refusal as it is
}

// isChange reports whether r asks for a change: any method but GET, HEAD and OPTIONS.
func isChange(r *http.Request) bool {
	return r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
}

// drawVisitor takes a visitor's request from its address's requests, and a costly read from its costly reads too, or
// returns the *server.RateLimitedError that refuses it.
func drawVisitor(ctx context.Context, costly bool) error {
	if err := server.Draw(ctx, server.Requests); err != nil || !costly {
		return err //nolint:wrapcheck // the gate answers the refusal as it is
	}
	return server.Draw(ctx, server.CostlyReads) //nolint:wrapcheck // the gate answers the refusal as it is
}

// admitted returns the context r's operation runs in, which admits whom admission says, or the error that refuses r.
func (a api) admitted(ctx context.Context, r *http.Request, admission admission) (context.Context, error) {
	v, signedIn := auth.Viewer(ctx)
	switch {
	case admission == admitsAnyone:
		return ctx, nil
	case !signedIn && admission == admitsVisitors:
		return auth.AsVisitor(ctx), nil
	case !signedIn:
		return nil, errUnauthenticated
	case admission == admitsOutsiders:
		return ctx, nil
	}
	visitor, kind, err := a.visitor(ctx, v.User, r)
	switch {
	case err != nil:
		return nil, err
	case !visitor:
		return ctx, nil
	case admission == admitsVisitors:
		return auth.AsVisitor(ctx), nil
	}
	return nil, notFound(kind)
}

// visitor reports whether v visits where r reads or acts: the organization its path names, and the repository when it
// names one (orgs.Service.Visits, repos.Service.Visits), and the kind of what it names, which a request there that a
// visitor may not make finds missing. A path that names no organization has no visitors.
func (a api) visitor(ctx context.Context, v auth.User, r *http.Request) (bool, string, error) {
	orgSlug, repoSlug := r.PathValue("org"), r.PathValue("repo")
	var visitor bool
	var kind string
	var err error
	switch {
	case repoSlug != "":
		kind = "repository"
		visitor, err = a.repos.Visitor(ctx, v, orgSlug, repoSlug)
	case orgSlug != "":
		kind = "organization"
		visitor, err = a.orgs.Visitor(ctx, v, orgSlug)
	}
	if err != nil {
		return false, "", fmt.Errorf("reading whether %s visits %s: %w", v.ID, strings.TrimPrefix(r.URL.Path, BaseURL), err)
	}
	return visitor, kind, nil
}
