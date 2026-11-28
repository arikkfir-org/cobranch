package mirrors_test

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/orgs"
)

// hostKey is a new SSH host key's public half, as ssh-keyscan prints it without the host.
func hostKey(t *testing.T) string {
	t.Helper()
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
}

// certificate is a new self-signed certificate, in PEM.
func certificate(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "git.example.com"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestRemote(t *testing.T) {
	tests := []struct {
		name, raw         string
		wantURL, wantUser string
		wantCode          string
	}{
		{name: "HTTPS", raw: " https://Git.Example.com/acme/website.git ", wantURL: "https://git.example.com/acme/website.git"},
		{name: "HTTPS on a port", raw: "https://git.example.com:8443/acme/website", wantURL: "https://git.example.com:8443/acme/website"},
		{name: "SSH", raw: "ssh://git.example.com/acme/website.git", wantURL: "ssh://git.example.com/acme/website.git"},
		{name: "SSH naming its user", raw: "ssh://mirror@git.example.com:2222/acme/website.git", wantURL: "ssh://git.example.com:2222/acme/website.git", wantUser: "mirror"},
		{name: "Git's short SSH form", raw: "git@github.com:acme/website.git", wantURL: "ssh://github.com/acme/website.git", wantUser: "git"},
		{name: "the short form without a user", raw: "git.example.com:acme/website.git", wantURL: "ssh://git.example.com/acme/website.git"},
		{name: "nothing", raw: "  ", wantCode: "mirror.url_invalid"},
		{name: "cleartext HTTP", raw: "http://git.example.com/acme/website.git", wantCode: "mirror.url_invalid"},
		{name: "Git's own protocol", raw: "git://git.example.com/acme/website.git", wantCode: "mirror.url_invalid"},
		{name: "a local path", raw: "/srv/git/website.git", wantCode: "mirror.url_invalid"},
		{name: "a file", raw: "file:///srv/git/website.git", wantCode: "mirror.url_invalid"},
		{name: "a transport helper", raw: "ext::sh -c id", wantCode: "mirror.url_invalid"},
		{name: "no path", raw: "https://git.example.com/", wantCode: "mirror.url_invalid"},
		{name: "no host", raw: "https:///acme/website.git", wantCode: "mirror.url_invalid"},
		{name: "a query", raw: "https://git.example.com/acme/website.git?token=x", wantCode: "mirror.url_invalid"},
		{name: "a fragment", raw: "https://git.example.com/acme/website.git#main", wantCode: "mirror.url_invalid"},
		{name: "a line break", raw: "https://git.example.com/acme/\nwebsite.git", wantCode: "mirror.url_invalid"},
		{name: "too long", raw: "https://git.example.com/" + strings.Repeat("a", mirrors.MaxURLLength), wantCode: "mirror.url_invalid"},
		{name: "an HTTPS user", raw: "https://mirror@git.example.com/acme/website.git", wantCode: "mirror.url_credentials"},
		{name: "an HTTPS password", raw: "https://mirror:hunter2@git.example.com/acme/website.git", wantCode: "mirror.url_credentials"},
		{name: "an SSH password", raw: "ssh://git:hunter2@git.example.com/acme/website.git", wantCode: "mirror.url_credentials"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotURL, gotUser, err := mirrors.Remote(tt.raw)
			var verr *orgs.ValidationError
			if gotCode := ""; errors.As(err, &verr) {
				gotCode = verr.Code
				if gotCode != tt.wantCode {
					t.Fatalf("Remote() refused with %s (%v), want %q", gotCode, err, tt.wantCode)
				}
				return
			}
			if err != nil || tt.wantCode != "" || gotURL != tt.wantURL || gotUser != tt.wantUser {
				t.Errorf("Remote() = %q, %q, %v, want %q, %q, code %q", gotURL, gotUser, err, tt.wantURL, tt.wantUser, tt.wantCode)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	key, cert := hostKey(t), certificate(t)
	tests := []struct {
		name     string
		mirror   mirrors.Mirror
		want     mirrors.Mirror
		wantCode string
	}{
		{name: "an HTTPS remote takes its defaults", mirror: mirrors.Mirror{URL: "https://git.example.com/acme/website.git"},
			want: mirrors.Mirror{URL: "https://git.example.com/acme/website.git", Username: "git", Visibility: mirrors.VisibilityPrivate,
				OnDrift: mirrors.OnDriftRepair, State: mirrors.StateActive}},
		{name: "an HTTPS remote behind its own authority", mirror: mirrors.Mirror{URL: "https://git.example.com/w.git", Username: " bot ", CACertificate: cert + "\n" + cert,
			Visibility: mirrors.VisibilityPublic, OnDrift: mirrors.OnDriftPause, State: mirrors.StatePaused},
			want: mirrors.Mirror{URL: "https://git.example.com/w.git", Username: "bot", CACertificate: strings.TrimSpace(cert + "\n" + cert),
				Visibility: mirrors.VisibilityPublic, OnDrift: mirrors.OnDriftPause, State: mirrors.StatePaused}},
		{name: "an SSH remote signs in as the user it names", mirror: mirrors.Mirror{URL: "mirror@git.example.com:acme/website.git", SSHHostKey: key + " git.example.com\n"},
			want: mirrors.Mirror{URL: "ssh://git.example.com/acme/website.git", Username: "mirror", SSHHostKey: key, Visibility: mirrors.VisibilityPrivate,
				OnDrift: mirrors.OnDriftRepair, State: mirrors.StateActive}},
		{name: "a user it is given wins over the remote's", mirror: mirrors.Mirror{URL: "ssh://mirror@git.example.com/w.git", Username: "other", SSHHostKey: key},
			want: mirrors.Mirror{URL: "ssh://git.example.com/w.git", Username: "other", SSHHostKey: key, Visibility: mirrors.VisibilityPrivate,
				OnDrift: mirrors.OnDriftRepair, State: mirrors.StateActive}},
		{name: "an SSH remote without its host key", mirror: mirrors.Mirror{URL: "ssh://git.example.com/w.git"}, wantCode: "mirror.ssh_host_key_required"},
		{name: "a host key that isn't one", mirror: mirrors.Mirror{URL: "ssh://git.example.com/w.git", SSHHostKey: "ssh-ed25519 nonsense"}, wantCode: "mirror.ssh_host_key_invalid"},
		{name: "two host keys", mirror: mirrors.Mirror{URL: "ssh://git.example.com/w.git", SSHHostKey: key + "\n" + key}, wantCode: "mirror.ssh_host_key_invalid"},
		{name: "a host key on an HTTPS remote", mirror: mirrors.Mirror{URL: "https://git.example.com/w.git", SSHHostKey: key}, wantCode: "mirror.ssh_host_key_invalid"},
		{name: "a certificate on an SSH remote", mirror: mirrors.Mirror{URL: "ssh://git.example.com/w.git", SSHHostKey: key, CACertificate: cert}, wantCode: "mirror.ca_certificate_invalid"},
		{name: "a certificate that isn't one", mirror: mirrors.Mirror{URL: "https://git.example.com/w.git", CACertificate: "-----BEGIN CERTIFICATE-----\nbm9uc2Vuc2U=\n-----END CERTIFICATE-----"}, wantCode: "mirror.ca_certificate_invalid"},
		{name: "a private key for a certificate", mirror: mirrors.Mirror{URL: "https://git.example.com/w.git", CACertificate: "-----BEGIN PRIVATE KEY-----\nbm9uc2Vuc2U=\n-----END PRIVATE KEY-----"}, wantCode: "mirror.ca_certificate_invalid"},
		{name: "text after a certificate", mirror: mirrors.Mirror{URL: "https://git.example.com/w.git", CACertificate: cert + "and more"}, wantCode: "mirror.ca_certificate_invalid"},
		{name: "a user name with a colon", mirror: mirrors.Mirror{URL: "https://git.example.com/w.git", Username: "bot:secret"}, wantCode: "mirror.username_invalid"},
		{name: "a user name with a space", mirror: mirrors.Mirror{URL: "https://git.example.com/w.git", Username: "the bot"}, wantCode: "mirror.username_invalid"},
		{name: "a remote that isn't one", mirror: mirrors.Mirror{URL: "git.example.com"}, wantCode: "mirror.url_invalid"},
		{name: "an unknown visibility", mirror: mirrors.Mirror{URL: "https://git.example.com/w.git", Visibility: "internal"}, wantCode: "mirror.visibility_invalid"},
		{name: "an unknown answer to drift", mirror: mirrors.Mirror{URL: "https://git.example.com/w.git", OnDrift: "keep"}, wantCode: "mirror.on_drift_invalid"},
		{name: "an unknown state", mirror: mirrors.Mirror{URL: "https://git.example.com/w.git", State: "deleting"}, wantCode: "mirror.state_invalid"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := mirrors.Validate(tt.mirror)
			var verr *orgs.ValidationError
			if errors.As(err, &verr) {
				if verr.Code != tt.wantCode {
					t.Fatalf("Validate() refused with %s (%v), want %q", verr.Code, err, tt.wantCode)
				}
				return
			}
			if err != nil || tt.wantCode != "" || got != tt.want {
				t.Errorf("Validate() = %+v, %v, want %+v, code %q", got, err, tt.want, tt.wantCode)
			}
		})
	}
}

func TestAimed(t *testing.T) {
	base := mirrors.Mirror{URL: "https://git.example.com/w.git", Username: "git", Visibility: mirrors.VisibilityPrivate, OnDrift: mirrors.OnDriftRepair, State: mirrors.StateActive}
	tests := []struct {
		name string
		set  func(*mirrors.Mirror)
		want bool
	}{
		{name: "nothing", set: func(*mirrors.Mirror) {}, want: true},
		{name: "what it does on drift", set: func(m *mirrors.Mirror) { m.OnDrift = mirrors.OnDriftPause }, want: true},
		{name: "its state", set: func(m *mirrors.Mirror) { m.State = mirrors.StatePaused }, want: true},
		{name: "its visibility", set: func(m *mirrors.Mirror) { m.Visibility = mirrors.VisibilityPublic }, want: true},
		{name: "its remote", set: func(m *mirrors.Mirror) { m.URL = "https://elsewhere.example.com/w.git" }},
		{name: "its user", set: func(m *mirrors.Mirror) { m.Username = "bot" }},
		{name: "its secret", set: func(m *mirrors.Mirror) { m.SecretID[0] = 1 }},
		{name: "its host key", set: func(m *mirrors.Mirror) { m.SSHHostKey = "ssh-ed25519 AAAA" }},
		{name: "its certificate authority", set: func(m *mirrors.Mirror) { m.CACertificate = "x" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			changed := base
			tt.set(&changed)
			if got := mirrors.Aimed(base, changed); got != tt.want {
				t.Errorf("Aimed() after changing %s = %v, want %v", tt.name, got, tt.want)
			}
		})
	}
}
