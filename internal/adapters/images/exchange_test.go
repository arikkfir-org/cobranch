package images_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"cobranch.dev/internal/adapters/images"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
)

// exchangeWorld is Cobranch's ID token route and a token endpoint, with what each was asked.
type exchangeWorld struct {
	cobranch, endpoint *httptest.Server
	// asked is the audience Cobranch was asked a token for, and bearer the token it was asked with.
	asked, bearer string
	// form is what the endpoint was sent.
	form url.Values
}

// newExchangeWorld starts Cobranch's route, which answers idTokenStatus, and a token endpoint over TLS, which
// answers exchangeStatus and exchangeBody.
func newExchangeWorld(t *testing.T, idTokenStatus, exchangeStatus int, exchangeBody string) *exchangeWorld {
	t.Helper()
	w := &exchangeWorld{}
	w.cobranch = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.asked, w.bearer = r.URL.Query().Get("audience"), r.Header.Get("Authorization")
		rw.WriteHeader(idTokenStatus)
		if idTokenStatus == http.StatusOK {
			_, _ = io.WriteString(rw, `{"token":"the.id.token","expiresAt":"2026-12-20T10:10:00Z"}`) // a test's answer
			return
		}
		_, _ = io.WriteString(rw, `{"detail":"Too many ID tokens were issued."}`) // a test's answer
	}))
	t.Cleanup(w.cobranch.Close)
	w.endpoint = httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		w.form = r.PostForm
		rw.WriteHeader(exchangeStatus)
		_, _ = io.WriteString(rw, exchangeBody) // a test's answer
	}))
	t.Cleanup(w.endpoint.Close)
	return w
}

// TestExchangerSignIn trades the delivery's ID token for a registry's password, as an OAuth 2.0 token exchange, and
// says what refused when Cobranch or the endpoint does, without the token.
func TestExchangerSignIn(t *testing.T) {
	tests := []struct {
		name                          string
		scope                         string
		idTokenStatus, exchangeStatus int
		exchangeBody                  string
		want                          string
		wantErr                       string
	}{
		{name: "exchanged", scope: "registry:push", idTokenStatus: 200, exchangeStatus: 200,
			exchangeBody: `{"access_token":"an-access-token","token_type":"Bearer","expires_in":3600}`, want: "an-access-token"},
		{name: "exchanged without a scope", idTokenStatus: 200, exchangeStatus: 200, exchangeBody: `{"access_token":"an-access-token"}`, want: "an-access-token"},
		{name: "Cobranch refuses", idTokenStatus: 429, wantErr: "asking Cobranch for an ID token for the-audience: it answered 429: Too many ID tokens were issued."},
		{name: "the endpoint refuses", idTokenStatus: 200, exchangeStatus: 400,
			exchangeBody: `{"error":"invalid_grant","error_description":"The audience doesn't match."}`,
			wantErr:      "it answered 400: invalid_grant The audience doesn't match."},
		{name: "the endpoint answers a page", idTokenStatus: 200, exchangeStatus: 502, exchangeBody: "<html>Bad gateway</html>", wantErr: "it answered 502: -"},
		{name: "the endpoint answers no token", idTokenStatus: 200, exchangeStatus: 200, exchangeBody: `{}`, wantErr: "it answered no access token"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newExchangeWorld(t, tt.idTokenStatus, tt.exchangeStatus, tt.exchangeBody)
			client := w.endpoint.Client()
			client.CheckRedirect = images.NoRedirects
			e := images.Exchanger{IDTokenURL: w.cobranch.URL + "/id-token", Token: "cbd_t", Client: client}
			login := &delivery.RegistryLogin{Username: "oauth2accesstoken", IDToken: &code.RegistryIDToken{Audience: "the-audience",
				Exchange: code.TokenExchange{URL: w.endpoint.URL + "/v1/token", Audience: "//the-audience", Scope: tt.scope}}}
			got, err := e.SignIn(context.Background(), login)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) || strings.Contains(err.Error(), "the.id.token") {
					t.Fatalf("SignIn() = %+v, %v, want an error with %q and without the token", got, err, tt.wantErr)
				}
				return
			}
			if err != nil || got == nil || got.Username != "oauth2accesstoken" || got.Password != tt.want || got.IDToken != nil {
				t.Fatalf("SignIn() = %+v, %v, want oauth2accesstoken with %q", got, err, tt.want)
			}
			wantForm := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:token-exchange"}, "subject_token": {"the.id.token"},
				"subject_token_type":   {"urn:ietf:params:oauth:token-type:id_token"},
				"requested_token_type": {"urn:ietf:params:oauth:token-type:access_token"}, "audience": {"//the-audience"}}
			if tt.scope != "" {
				wantForm.Set("scope", tt.scope)
			}
			if w.asked != "the-audience" || w.bearer != "Bearer cbd_t" || w.form.Encode() != wantForm.Encode() {
				t.Errorf("asked Cobranch for %q with %q and sent the endpoint %v, want the-audience, the delivery's token and %v", w.asked, w.bearer, w.form, wantForm)
			}
		})
	}
}

// TestExchangerSignInRefuses leaves a login that holds a password as it is, and sends no token over plain HTTP, to
// an endpoint that redirects, or without a route to ask Cobranch.
func TestExchangerSignInRefuses(t *testing.T) {
	redirected := false
	elsewhere := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected = true }))
	t.Cleanup(elsewhere.Close)
	redirecting := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		http.Redirect(rw, r, elsewhere.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirecting.Close)
	w := newExchangeWorld(t, 200, 200, `{"access_token":"an-access-token"}`)
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("a token was sent over plain HTTP") }))
	t.Cleanup(plain.Close)
	idToken := func(endpoint string) *delivery.RegistryLogin {
		return &delivery.RegistryLogin{Username: "u", IDToken: &code.RegistryIDToken{Audience: "a", Exchange: code.TokenExchange{URL: endpoint, Audience: "a"}}}
	}
	password := &delivery.RegistryLogin{Username: "robot", Password: "pass"}
	tests := []struct {
		name       string
		idTokenURL string
		login      *delivery.RegistryLogin
		want       *delivery.RegistryLogin
		wantErr    string
	}{
		{name: "nobody", idTokenURL: w.cobranch.URL},
		{name: "a password", idTokenURL: w.cobranch.URL, login: password, want: password},
		{name: "no route to Cobranch", login: idToken(w.endpoint.URL), wantErr: "this pod was given no route to ask for an ID token"},
		{name: "an endpoint over plain HTTP", idTokenURL: w.cobranch.URL, login: idToken(plain.URL), wantErr: "a token is exchanged over https alone"},
		{name: "an endpoint that redirects", idTokenURL: w.cobranch.URL, login: idToken(redirecting.URL), wantErr: "it answered 307"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := redirecting.Client()
			client.CheckRedirect = images.NoRedirects
			got, err := images.Exchanger{IDTokenURL: tt.idTokenURL, Token: "cbd_t", Client: client}.SignIn(context.Background(), tt.login)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("SignIn() = %+v, %v, want an error with %q", got, err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("SignIn() = %+v, %v, want the login as it was", got, err)
			}
		})
	}
	if redirected {
		t.Error("a redirect was followed, which carries the token to another host")
	}
}

// TestCopierDoSignsIn copies with the passwords SignIn answers for registries that take an ID token, and fails the
// root, reported, when it can't sign in.
func TestCopierDoSignsIn(t *testing.T) {
	idToken := &delivery.RegistryLogin{Username: "oauth2accesstoken", IDToken: &code.RegistryIDToken{Audience: "the-audience"}}
	tests := []struct {
		name    string
		signIn  func(context.Context, *delivery.RegistryLogin) (*delivery.RegistryLogin, error)
		wantErr string
	}{
		{name: "signed in", signIn: func(_ context.Context, login *delivery.RegistryLogin) (*delivery.RegistryLogin, error) {
			return &delivery.RegistryLogin{Username: login.Username, Password: "an-access-token"}, nil
		}},
		{name: "refused", signIn: func(context.Context, *delivery.RegistryLogin) (*delivery.RegistryLogin, error) {
			return nil, io.ErrUnexpectedEOF
		}, wantErr: "signing in to the destinations' registry: unexpected EOF"},
		{name: "no way to sign in", wantErr: "signing in to the destinations' registry: it takes an ID token, and this pod can't ask for one"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, digest := stocked(t, false, nil)
			var last code.ImageRootReport
			var log strings.Builder
			copier := images.Copier{Open: r.open, SignIn: tt.signIn, Stdout: &log, Report: func(_ context.Context, report code.ImageRootReport) error {
				last = report
				return nil
			}}
			err := copier.Do(context.Background(), delivery.ImageRun{Action: delivery.ImagePublish, Name: "api", Source: source + ":3b7d0c4",
				Destinations: []string{prod + ":1"}, DestinationCredentials: idToken})
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) || last.State != code.ImageFailed {
					t.Fatalf("Do() = %v with %+v, want it failed with %q", err, last, tt.wantErr)
				}
				return
			}
			login, _ := json.Marshal(r.logins[prod])
			if err != nil || last.State != code.ImagePublished || last.SourceDigest != digest || string(login) != `{"username":"oauth2accesstoken","password":"an-access-token"}` ||
				!strings.Contains(log.String(), "Signing in to the destinations' registry with an ID token for the-audience.") || strings.Contains(log.String(), "an-access-token") {
				t.Errorf("Do() = %v with %+v, signed in as %s, log %q, want it published with the exchanged password, which the log never says", err, last, login, log.String())
			}
		})
	}
}
