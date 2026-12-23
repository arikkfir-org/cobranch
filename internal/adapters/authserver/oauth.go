package authserver

import (
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// oauthRoutes adds OAuth's endpoints to mux, for an Auth server that authorizes apps
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/mcp-server.mdx, "Signing in with OAuth"):
//
//   - GET /.well-known/oauth-authorization-server: the authorization server's metadata (RFC 8414).
//   - GET /authorize: an app's authorization request, which sends the browser to the Console's consent page,
//     /authorize/<token>, or back to the app with an error.
//   - POST /token: trades a code or a refresh token for tokens.
//   - POST /revoke: ends the grant of an app's token (RFC 7009).
//   - GET and POST /authorizations/<token>: the consent page reads the request, and posts its person's answer, with
//     their session cookie, from the Console's origin alone.
func (h *handler) oauthRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", h.metadata)
	mux.HandleFunc("GET /authorize", h.authorize)
	mux.HandleFunc("POST /token", h.token)
	mux.HandleFunc("POST /revoke", h.revoke)
	mux.HandleFunc("GET /authorizations/{token}", h.authorization)
	mux.HandleFunc("POST /authorizations/{token}", h.answer)
}

// metadata answers the authorization server's metadata: its endpoints at the issuer, the authorization code with PKCE
// (S256) alone, refresh tokens, apps that prove nothing but their client document's URL, and the issuer on every
// answer to an app.
func (h *handler) metadata(w http.ResponseWriter, _ *http.Request) {
	issuer := h.settings.Issuer
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         issuer,
		"authorization_endpoint":                         issuer + "/authorize",
		"token_endpoint":                                 issuer + "/token",
		"revocation_endpoint":                            issuer + "/revoke",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"revocation_endpoint_auth_methods_supported":     []string{"none"},
		"client_id_metadata_document_supported":          true,
		"authorization_response_iss_parameter_supported": true,
	})
}

// authorize checks an app's authorization request and sends the browser to the consent page; back to the app with an
// error it may be told; or to the Console's /authorize?error=<reason>&client=<ID>, which tells the person why Cobranch
// can't ask them.
func (h *handler) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	token, err := h.service.Authorize(r.Context(), auth.AuthorizeRequest{
		ResponseType: q.Get("response_type"), ClientID: q.Get("client_id"), RedirectURI: q.Get("redirect_uri"),
		State: q.Get("state"), CodeChallenge: q.Get("code_challenge"), CodeChallengeMethod: q.Get("code_challenge_method"),
		Resource: q.Get("resource"),
	})
	var (
		oauthErr  *auth.OAuthError
		clientErr *auth.ClientError
	)
	switch {
	case errors.As(err, &oauthErr):
		http.Redirect(w, r, oauthErr.Redirect(h.settings.Issuer), http.StatusFound)
	case errors.As(err, &clientErr):
		slog.InfoContext(r.Context(), "An app's authorization request was refused", "client", clientErr.ClientID, "reason", clientErr.Reason, "error", err)
		h.consentError(w, r, clientErr.Reason, clientErr.ClientID)
	case err != nil:
		slog.ErrorContext(r.Context(), "Checking an app's authorization request failed", "error", err)
		h.consentError(w, r, "internal", q.Get("client_id"))
	default:
		http.Redirect(w, r, h.console.JoinPath("/authorize", token).String(), http.StatusFound)
	}
}

// consentError sends the browser to the Console's page that tells the person why Cobranch can't ask them.
func (h *handler) consentError(w http.ResponseWriter, r *http.Request, reason, clientID string) {
	u := h.console.JoinPath("/authorize")
	u.RawQuery = url.Values{"error": {reason}, "client": {clientID}}.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

// token trades a code or a refresh token for tokens, which no cache may keep.
func (h *handler) token(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, &auth.OAuthError{Code: "invalid_request", Description: "the body is a form"})
		return
	}
	f := r.PostForm
	set, err := h.service.Exchange(r.Context(), auth.TokenRequest{
		GrantType: f.Get("grant_type"), ClientID: f.Get("client_id"), Code: f.Get("code"), CodeVerifier: f.Get("code_verifier"),
		RedirectURI: f.Get("redirect_uri"), RefreshToken: f.Get("refresh_token"), Resource: f.Get("resource"),
	})
	var oauthErr *auth.OAuthError
	if errors.As(err, &oauthErr) {
		slog.InfoContext(r.Context(), "A token request was refused", "client", f.Get("client_id"), "code", oauthErr.Code, "description", oauthErr.Description)
		writeOAuthError(w, oauthErr)
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "A token request failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": set.AccessToken, "token_type": "Bearer", "expires_in": int(set.ExpiresIn / time.Second),
		"refresh_token": set.RefreshToken,
	})
}

// revoke ends the grant of the app's token the form names, and answers 200 whether or not there was one.
func (h *handler) revoke(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, &auth.OAuthError{Code: "invalid_request", Description: "the body is a form"})
		return
	}
	if err := h.service.RevokeOAuth(r.Context(), r.PostForm.Get("token"), r.PostForm.Get("client_id")); err != nil {
		slog.ErrorContext(r.Context(), "Revoking an app's token failed", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "server_error"})
		return
	}
	w.WriteHeader(http.StatusOK)
}

// writeOAuthError answers a token endpoint's error, as OAuth words it.
func writeOAuthError(w http.ResponseWriter, e *auth.OAuthError) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": e.Code, "error_description": e.Description})
}

// pendingRequest is an authorization request as the consent page shows it.
type pendingRequest struct {
	Client      oauthClient `json:"client"`
	RedirectURI string      `json:"redirectURI"`
	Resource    string      `json:"resource"`
	ExpiresAt   time.Time   `json:"expiresAt"`
}

type oauthClient struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// authorization answers the request the path names to the person the session cookie signs in.
func (h *handler) authorization(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	person, ok := h.person(w, r)
	if !ok {
		return
	}
	request, err := h.service.OAuthRequest(r.Context(), person, r.PathValue("token"))
	if h.consentFailed(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, pendingRequest{Client: oauthClient{ID: request.Client.ID, Name: request.Client.Name},
		RedirectURI: request.RedirectURI, Resource: request.Resource, ExpiresAt: request.ExpiresAt.UTC()})
}

// consentAnswer is the consent page's answer: allow or deny, and when allow, the access and the organizations, null for
// every one.
type consentAnswer struct {
	Allow         bool        `json:"allow"`
	Access        string      `json:"access"`
	Organizations []uuid.UUID `json:"organizations"`
}

// answer records the answer of the person the session cookie signs in, posted as JSON from the Console's own origin,
// and answers where their browser goes next.
func (h *handler) answer(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !sameOriginAs(r, origin(h.console)) || !isJSONRequest(r) {
		http.Error(w, "an answer is the consent page's to post, as JSON from the Console's origin", http.StatusForbidden)
		return
	}
	person, ok := h.person(w, r)
	if !ok {
		return
	}
	var in consentAnswer
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "oauth.answer_invalid", "message": "the answer is JSON"})
		return
	}
	next, err := h.service.AnswerOAuth(r.Context(), person, r.PathValue("token"),
		auth.OAuthAnswer{Allow: in.Allow, Access: auth.OAuthAccess(in.Access), OrgIDs: in.Organizations})
	if h.consentFailed(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"redirectURL": next})
}

// person is who the request's session cookie signs in, or false once it answered 401.
func (h *handler) person(w http.ResponseWriter, r *http.Request) (auth.Authentication, bool) {
	c, _ := r.Cookie(h.cookie.Name)
	if c == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"code": "auth.unauthenticated", "message": "Sign in first."})
		return auth.Authentication{}, false
	}
	a, err := h.service.Authenticate(r.Context(), c.Value)
	if errors.Is(err, auth.ErrUnauthenticated) || (err == nil && a.Session.ID == uuid.Nil) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"code": "auth.unauthenticated", "message": "Sign in first."})
		return auth.Authentication{}, false
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "Checking the session failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"code": "internal", "message": "The session could not be checked."})
		return auth.Authentication{}, false
	}
	return a, true
}

// consentFailed answers the consent page's error, if err is one: true when it did.
func (h *handler) consentFailed(w http.ResponseWriter, r *http.Request, err error) bool {
	var validationErr *auth.ValidationError
	switch {
	case err == nil:
		return false
	case errors.Is(err, auth.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"code": "oauth.request_not_found", "message": "The request was answered already or expired."})
	case errors.Is(err, auth.ErrForbidden):
		writeJSON(w, http.StatusForbidden, map[string]string{"code": "oauth.session_required", "message": "Only you, signed in, answer an app."})
	case errors.As(err, &validationErr):
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": validationErr.Code, "message": validationErr.Message})
	default:
		slog.ErrorContext(r.Context(), "Answering an app's request failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"code": "internal", "message": "The answer could not be recorded."})
	}
	return true
}

// sameOriginAs reports whether the request names its Origin, and it is want.
func sameOriginAs(r *http.Request, want string) bool {
	return want != "" && r.Header.Get("Origin") == want
}

// isJSONRequest reports whether the request's body is JSON, which no form sends.
func isJSONRequest(r *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && mediaType == "application/json"
}

// writeJSON answers status with v as JSON.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) // the caller is gone
}
