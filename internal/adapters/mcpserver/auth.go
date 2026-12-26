package mcpserver

import (
	"log/slog"
	"net/http"
	"strings"

	"cobranch.dev/internal/services/auth"
)

// authenticate lets through only requests whose Authorization header carries a credential the REST API signs in: an
// API key, a personal token, an app's OAuth access token or the token of an agent's task, as a bearer token. One with
// none, with something that is none of them by its form, or with one the REST API answers 401 to (unknown, expired or
// revoked) is refused with 401, which tells the client to ask for a credential again, and where to sign in with OAuth
// when the installation offers it. The check asks the REST API who the credential signs in, so a tool list never reaches
// a caller who is nobody. A request that names an Origin comes from a page in a browser, which the server answers none
// of, and is refused with 403, as the protocol asks of servers.
func authenticate(api caller, oauth OAuth, next http.Handler) http.Handler {
	refuse := func(w http.ResponseWriter, why string) {
		w.Header().Set("WWW-Authenticate", oauth.challenge())
		http.Error(w, why, http.StatusUnauthorized)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" {
			http.Error(w, "the MCP server answers no page in a browser", http.StatusForbidden)
			return
		}
		credential, found := bearer(r.Header.Get("Authorization"))
		if !found || !acceptable(credential) {
			refuse(w, "sign in with OAuth, or connect with an API key or a personal token as a bearer token")
			return
		}
		answer, err := api.call(r.Context(), r.Header.Get("Authorization"), request{method: http.MethodGet, path: "/me"})
		if err != nil {
			slog.ErrorContext(r.Context(), "Checking the credential with the REST API failed", "error", err)
			http.Error(w, "the credential could not be checked", http.StatusBadGateway)
			return
		}
		switch answer.status {
		case http.StatusOK:
			next.ServeHTTP(w, r)
		case http.StatusUnauthorized:
			refuse(w, "the credential acts as nobody: it is unknown, expired or revoked")
		default:
			slog.ErrorContext(r.Context(), "The REST API answered the credential's check unexpectedly", "status", answer.status)
			http.Error(w, "the credential could not be checked", http.StatusBadGateway)
		}
	})
}

// bearer returns the bearer token header carries, and whether it carries one.
func bearer(header string) (string, bool) {
	scheme, token, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	return strings.TrimSpace(token), true
}

// acceptable reports whether credential is, by its form, one the server takes: an API key's secret, a personal token,
// an app's access token or a task's token. A session's token, a run's, a delivery's and a Git credential are refused.
func acceptable(credential string) bool {
	for _, prefix := range []string{auth.PrefixAPIKey, auth.PrefixPersonalToken, auth.PrefixOAuthAccess, auth.PrefixTaskToken} {
		if auth.ValidSecret(prefix, credential) {
			return true
		}
	}
	return false
}
