package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
)

// clientDocument is what Cobranch reads of an app's client document, OAuth's client metadata
// (draft-ietf-oauth-client-id-metadata-document): its ID, name, redirects, and how it proves itself at the token
// endpoint, which must be not at all.
type clientDocument struct {
	ClientID                string   `json:"client_id"`
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	ClientSecret            string   `json:"client_secret"`
}

// errClientDocument is a client document Cobranch can't sign an app in with.
var errClientDocument = errors.New("not a client document of an app that signs in without a secret")

// validClientID reports why clientID can't be an app's ID, or nil when it can: an https URL with a host and a path, and
// no user, fragment or dot segments.
func validClientID(clientID string) error {
	u, err := url.Parse(clientID)
	switch {
	case err != nil:
		return fmt.Errorf("reading the app's ID: %w", err)
	case u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" || strings.Contains(clientID, "#"):
		return errors.New("an app's ID is the https URL of its client document, with no user or fragment")
	case u.Path == "" || u.Path == "/":
		return errors.New("an app's ID has a path")
	}
	for segment := range strings.SplitSeq(u.EscapedPath(), "/") {
		if segment == "." || segment == ".." {
			return errors.New("an app's ID has no dot segments")
		}
	}
	return nil
}

// client fetches and reads the client document of app clientID: who it is and where it may send its person back.
func (s *Service) client(ctx context.Context, clientID string) (OAuthClient, []string, error) {
	if err := validClientID(clientID); err != nil {
		return OAuthClient{}, nil, &ClientError{ClientID: clientID, Reason: ClientReasonID, Err: err}
	}
	body, err := s.oauth.documents.Fetch(ctx, clientID)
	if err != nil {
		return OAuthClient{}, nil, &ClientError{ClientID: clientID, Reason: ClientReasonDocument, Err: err}
	}
	var doc clientDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		return OAuthClient{}, nil, &ClientError{ClientID: clientID, Reason: ClientReasonDocument, Err: fmt.Errorf("reading the document: %w", err)}
	}
	if err := doc.check(clientID); err != nil {
		return OAuthClient{}, nil, &ClientError{ClientID: clientID, Reason: ClientReasonDocument, Err: err}
	}
	name := strings.TrimSpace(doc.ClientName)
	if name == "" {
		u, _ := url.Parse(clientID) // validClientID parsed it
		name = u.Hostname()
	}
	return OAuthClient{ID: clientID, Name: truncate(name, 100)}, doc.RedirectURIs, nil
}

// check refuses a document that isn't clientID's, lists no redirect or one OAuth 2.1 refuses, holds a secret or an
// endpoint method that proves with one, or names grant or response types without the authorization code's.
func (d clientDocument) check(clientID string) error {
	invalid := slices.IndexFunc(d.RedirectURIs, func(uri string) bool { return validRedirect(uri) != nil })
	switch {
	case d.ClientID != clientID:
		return fmt.Errorf("%w: its client_id is not its URL", errClientDocument)
	case len(d.RedirectURIs) == 0:
		return fmt.Errorf("%w: it lists no redirect_uris", errClientDocument)
	case invalid >= 0:
		return fmt.Errorf("%w: redirect %q: %w", errClientDocument, d.RedirectURIs[invalid], validRedirect(d.RedirectURIs[invalid]))
	case d.ClientSecret != "" || (d.TokenEndpointAuthMethod != "" && d.TokenEndpointAuthMethod != "none"):
		return fmt.Errorf("%w: it proves itself with a secret", errClientDocument)
	case d.GrantTypes != nil && !slices.Contains(d.GrantTypes, "authorization_code"):
		return fmt.Errorf("%w: its grant_types leave out authorization_code", errClientDocument)
	case d.ResponseTypes != nil && !slices.Contains(d.ResponseTypes, "code"):
		return fmt.Errorf("%w: its response_types leave out code", errClientDocument)
	}
	return nil
}

// validRedirect reports why uri can't be where an app's person is sent back to, or nil when it can: an https URL with
// a host, or an http one to this computer, which a native app listens on (RFC 8252, section 7.3), with no user or
// fragment. Anything else would carry the authorization code in the clear or run in the person's browser.
func validRedirect(uri string) error {
	u, err := url.Parse(uri)
	switch {
	case err != nil:
		return fmt.Errorf("reading the redirect: %w", err)
	case u.User != nil || u.Fragment != "" || strings.Contains(uri, "#"):
		return errors.New("a redirect has no user or fragment")
	case u.Scheme == "https" && u.Host != "", u.Scheme == "http" && Loopback(u.Hostname()):
		return nil
	}
	return errors.New("a redirect is an https URL, or an http one to this computer")
}

// truncate is s cut to n runes.
func truncate(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}

// redirectFor is the redirect an authorization sends its answer to: asked, when the app's document lists it, or the one
// it lists when it asked none. A loopback redirect the document lists matches asked on any port, as a native app's
// listener takes whatever port is free (RFC 8252, section 7.3).
func redirectFor(asked string, listed []string) (string, bool) {
	if asked == "" {
		return listed[0], len(listed) == 1
	}
	u, err := url.Parse(asked)
	if err != nil || u.Fragment != "" || strings.Contains(asked, "#") {
		return "", false
	}
	for _, l := range listed {
		if l == asked || sameLoopback(l, u) {
			return asked, true
		}
	}
	return "", false
}

// sameLoopback reports whether listed is a loopback http redirect that asked matches but for its port.
func sameLoopback(listed string, asked *url.URL) bool {
	l, err := url.Parse(listed)
	if err != nil || l.Scheme != "http" || !Loopback(l.Hostname()) {
		return false
	}
	return asked.Scheme == "http" && asked.Hostname() == l.Hostname() && asked.EscapedPath() == l.EscapedPath() &&
		asked.RawQuery == l.RawQuery && asked.User == nil
}

// Loopback reports whether host names this computer: localhost or a loopback address.
func Loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
