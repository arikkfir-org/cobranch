// Package githubtest is a fake of the parts of GitHub's REST API and its OAuth endpoint that Cobranch's GitHub App
// calls, for the tests of the adapter that calls them and of the workloads that wire it: an App's installations on
// repositories, the accounts that authorize it, and the tokens it mints. It checks the App's tokens with its public
// key, as GitHub does.
package githubtest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Repository is a repository on the fake GitHub: its number, whether it is private, what each login holds on it, and
// its settings and rulesets, which the App sets to protect it.
type Repository struct {
	ID          int64
	Private     bool
	Permissions map[string]string
	// DefaultBranch, Description and Homepage are what GitHub shows of it; HasIssues, HasWiki, HasProjects and
	// ActionsEnabled what it turns on.
	DefaultBranch, Description, Homepage            string
	HasIssues, HasWiki, HasProjects, ActionsEnabled bool
	// Rulesets holds its rulesets by ID; NoRulesets has GitHub refuse them, as it does on a private repository of a
	// free plan.
	Rulesets   map[int64]*Ruleset
	NoRulesets bool
	// Archived is whether it is archived, read-only to everyone: GitHub then refuses every change but its unarchiving.
	Archived bool
	// Patches counts the changes to its settings.
	Patches int
}

// Installation is an installation of the App on an account, covering the repositories it names by owner/name.
type Installation struct {
	ID           int64
	AccountID    int64
	AccountLogin string
	AccountType  string
	Repositories []string
	Suspended    bool
	// Permissions are what the App may do on its repositories, by permission; nil grants every permission.
	Permissions map[string]string
}

// User is a GitHub account that may authorize the App.
type User struct {
	ID    int64
	Login string
}

// Server is the fake GitHub. Its fields hold what it knows, and may be changed between calls under Lock.
type Server struct {
	*httptest.Server
	sync.Mutex
	// AppID, ClientID and ClientSecret are the App's, and Key its private key.
	AppID                  int64
	ClientID, ClientSecret string
	Key                    *rsa.PrivateKey
	// Repositories holds the repositories by owner/name; Installations the App's installations by ID.
	Repositories  map[string]*Repository
	Installations map[int64]*Installation
	// Codes holds the user each unused authorization code is of.
	Codes map[string]User
	// Tokens holds what each token the server minted reaches: the installation, and the repository IDs it covers;
	// user tokens reach the user under their login.
	Tokens     map[string][]int64
	UserTokens map[string]User
	// TokenPermissions holds what each installation token may do, as it was asked for.
	TokenPermissions map[string]map[string]string
	// Revoked counts the user tokens revoked.
	Revoked int
	// Fail, when set, answers every call with it as status.
	Fail int
	// Limited is how many of the next calls GitHub's rate limit refuses, asking the client to wait a second.
	Limited int
	// Calls counts the calls, by method and path pattern.
	Calls map[string]int
}

// NewServer starts a fake GitHub with an App, its key generated, and nothing installed; the test's cleanup stops it.
func NewServer(t testing.TB) *Server {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{AppID: 42, ClientID: "Iv23liTest", ClientSecret: "client-secret", Key: key, Repositories: map[string]*Repository{},
		Installations: map[int64]*Installation{}, Codes: map[string]User{}, Tokens: map[string][]int64{}, UserTokens: map[string]User{},
		TokenPermissions: map[string]map[string]string{}, Calls: map[string]int{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/{owner}/{name}/installation", s.installation)
	mux.HandleFunc("POST /app/installations/{id}/access_tokens", s.accessToken)
	mux.HandleFunc("POST /login/oauth/access_token", s.exchange)
	mux.HandleFunc("GET /user", s.user)
	mux.HandleFunc("DELETE /applications/{client}/token", s.revoke)
	mux.HandleFunc("GET /repos/{owner}/{name}", s.repository)
	mux.HandleFunc("GET /repos/{owner}/{name}/collaborators/{login}/permission", s.permission)
	s.handleProtection(mux)
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.Lock()
		defer s.Unlock()
		_, pattern := mux.Handler(r)
		s.Calls[pattern]++
		switch {
		case s.Fail != 0:
			w.WriteHeader(s.Fail)
			return
		case s.Limited > 0:
			s.Limited--
			w.Header().Set("Retry-After", "1")
			answer(w, http.StatusTooManyRequests, map[string]string{"message": "API rate limit exceeded"})
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

// PrivateKeyPEM is the App's private key, as GitHub generates it.
func (s *Server) PrivateKeyPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(s.Key)})
}

// Install installs the App on the account owner as installation id, on the repository owner/name, numbered repoID,
// which login administers and authorized the App with code.
func (s *Server) Install(id int64, owner, name string, repoID int64, login, code string) {
	s.Lock()
	defer s.Unlock()
	fullName := owner + "/" + name
	s.Repositories[fullName] = &Repository{ID: repoID, Private: true, Permissions: map[string]string{login: "admin"}, DefaultBranch: "main",
		HasIssues: true, HasWiki: true, HasProjects: true, ActionsEnabled: true, Rulesets: map[int64]*Ruleset{}}
	s.Installations[id] = &Installation{ID: id, AccountID: id * 10, AccountLogin: owner, AccountType: "Organization", Repositories: []string{fullName}}
	s.Codes[code] = User{ID: repoID * 10, Login: login}
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body) // a test's answer; its client reports what it couldn't read
}

// appSigned reports whether the request signs as the App, with a token its key signed that names it.
func (s *Server) appSigned(r *http.Request) bool {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	parts := strings.Split(token, ".")
	if !ok || len(parts) != 3 {
		return false
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err != nil || rsa.VerifyPKCS1v15(&s.Key.PublicKey, crypto.SHA256, digest[:], signature) != nil {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Issuer string `json:"iss"`
	}
	return err == nil && json.Unmarshal(payload, &claims) == nil && claims.Issuer == strconv.FormatInt(s.AppID, 10)
}

// covering is the installation that covers the repository fullName.
func (s *Server) covering(fullName string) *Installation {
	for _, inst := range s.Installations {
		for _, repo := range inst.Repositories {
			if strings.EqualFold(repo, fullName) {
				return inst
			}
		}
	}
	return nil
}

func (s *Server) installation(w http.ResponseWriter, r *http.Request) {
	if !s.appSigned(r) {
		answer(w, http.StatusUnauthorized, map[string]string{"message": "A JSON web token could not be decoded"})
		return
	}
	inst := s.covering(r.PathValue("owner") + "/" + r.PathValue("name"))
	if inst == nil {
		answer(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	answer(w, http.StatusOK, map[string]any{"id": inst.ID, "account": map[string]any{"id": inst.AccountID, "login": inst.AccountLogin, "type": inst.AccountType}})
}

func (s *Server) accessToken(w http.ResponseWriter, r *http.Request) {
	if !s.appSigned(r) {
		answer(w, http.StatusUnauthorized, map[string]string{"message": "A JSON web token could not be decoded"})
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64) // an unknown installation is answered below
	inst := s.Installations[id]
	switch {
	case inst == nil:
		answer(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	case inst.Suspended:
		answer(w, http.StatusForbidden, map[string]string{"message": "This installation has been suspended"})
		return
	}
	var body struct {
		Repositories  []string          `json:"repositories"`
		RepositoryIDs []int64           `json:"repository_ids"`
		Permissions   map[string]string `json:"permissions"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		answer(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
		return
	}
	if !granted(inst, body.Permissions) {
		answer(w, http.StatusUnprocessableEntity, map[string]string{"message": "The permissions requested are not granted to this installation."})
		return
	}
	ids, ok := s.reached(inst, body.Repositories, body.RepositoryIDs)
	if !ok {
		answer(w, http.StatusUnprocessableEntity, map[string]string{"message": "There is at least one repository that does not exist or is not accessible to the parent installation."})
		return
	}
	token := fmt.Sprintf("ghs_%d_%d", id, len(s.Tokens)+1)
	s.Tokens[token] = append([]int64{id}, ids...)
	s.TokenPermissions[token] = body.Permissions
	answer(w, http.StatusCreated, map[string]any{"token": token})
}

// reached is the IDs of the repositories the installation covers that names and ids ask for, or false when it doesn't
// cover one.
func (s *Server) reached(inst *Installation, names []string, ids []int64) ([]int64, bool) {
	var out []int64
	for _, name := range names {
		repo := s.Repositories[inst.AccountLogin+"/"+name]
		if repo == nil || s.covering(inst.AccountLogin+"/"+name) != inst {
			return nil, false
		}
		out = append(out, repo.ID)
	}
	for _, id := range ids {
		found := false
		for _, fullName := range inst.Repositories {
			if repo := s.Repositories[fullName]; repo != nil && repo.ID == id {
				found = true
			}
		}
		if !found {
			return nil, false
		}
		out = append(out, id)
	}
	return out, true
}

func (s *Server) exchange(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || r.PostForm.Get("client_id") != s.ClientID || r.PostForm.Get("client_secret") != s.ClientSecret {
		answer(w, http.StatusOK, map[string]string{"error": "incorrect_client_credentials"})
		return
	}
	user, ok := s.Codes[r.PostForm.Get("code")]
	if !ok {
		answer(w, http.StatusOK, map[string]string{"error": "bad_verification_code"})
		return
	}
	delete(s.Codes, r.PostForm.Get("code"))
	token := fmt.Sprintf("ghu_%s_%d", user.Login, len(s.UserTokens)+1)
	s.UserTokens[token] = user
	answer(w, http.StatusOK, map[string]string{"access_token": token, "token_type": "bearer"})
}

func (s *Server) user(w http.ResponseWriter, r *http.Request) {
	user, ok := s.UserTokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if !ok {
		answer(w, http.StatusUnauthorized, map[string]string{"message": "Bad credentials"})
		return
	}
	answer(w, http.StatusOK, map[string]any{"id": user.ID, "login": user.Login, "type": "User"})
}

func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	client, secret, ok := r.BasicAuth()
	var body struct {
		AccessToken string `json:"access_token"`
	}
	if !ok || client != s.ClientID || secret != s.ClientSecret || json.NewDecoder(r.Body).Decode(&body) != nil {
		answer(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	delete(s.UserTokens, body.AccessToken)
	s.Revoked++
	w.WriteHeader(http.StatusNoContent)
}

// reachable is the repository the request's installation token reaches, by owner/name, or nil.
func (s *Server) reachable(r *http.Request) (string, *Repository) {
	fullName := r.PathValue("owner") + "/" + r.PathValue("name")
	reached := s.Tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	for name, repo := range s.Repositories {
		if !strings.EqualFold(name, fullName) {
			continue
		}
		for _, id := range reached[min(1, len(reached)):] {
			if id == repo.ID {
				return name, repo
			}
		}
	}
	return "", nil
}

func (s *Server) repository(w http.ResponseWriter, r *http.Request) {
	fullName, repo := s.reachable(r)
	if repo == nil {
		answer(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	answer(w, http.StatusOK, map[string]any{"id": repo.ID, "full_name": fullName, "private": repo.Private})
}

func (s *Server) permission(w http.ResponseWriter, r *http.Request) {
	_, repo := s.reachable(r)
	if repo == nil {
		answer(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	permission := repo.Permissions[r.PathValue("login")]
	if permission == "" {
		permission = "none"
	}
	answer(w, http.StatusOK, map[string]string{"permission": permission})
}
