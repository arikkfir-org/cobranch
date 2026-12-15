package mcpserver

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// metadataPath is where the server publishes its protected resource metadata (RFC 9728), as it serves alone. Under a
// path, the chart routes the metadata's public URL here.
const metadataPath = "/.well-known/oauth-protected-resource"

// OAuth is where a client signs in with OAuth to use the server: Resource, the server's own public URL, which a client
// asks tokens for, and AuthServer, the Auth server's, which issues them. The server issues and keeps nothing; it points
// the way. Zero for an installation that offers no OAuth.
type OAuth struct {
	Resource, AuthServer *url.URL
}

// offered reports whether the installation offers OAuth.
func (o OAuth) offered() bool {
	return o.Resource != nil && o.AuthServer != nil
}

// challenge is the WWW-Authenticate header of a 401: with OAuth, the address of the server's metadata, which names the
// Auth server.
func (o OAuth) challenge() string {
	if !o.offered() {
		return `Bearer realm="cobranch"`
	}
	return `Bearer realm="cobranch", resource_metadata="` + o.metadataURL() + `"`
}

// metadataURL is the public URL of the server's metadata: the well-known path inserted between the host of the server's
// URL and its path (RFC 9728, section 3.1), where a client also finds it without the 401's pointer.
func (o OAuth) metadataURL() string {
	u := *o.Resource
	u.Path, u.RawPath = metadataPath+strings.TrimSuffix(o.Resource.Path, "/"), ""
	return u.String()
}

// serveMetadata answers the server's protected resource metadata: itself as the resource, and the Auth server as its one
// authorization server. Any page may read it.
func (o OAuth) serveMetadata(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_ = json.NewEncoder(w).Encode(map[string]any{ // the client is gone
		"resource":                 o.Resource.String(),
		"authorization_servers":    []string{o.AuthServer.String()},
		"bearer_methods_supported": []string{"header"},
		"resource_name":            "Cobranch",
	})
}
