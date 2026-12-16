package authtest

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// OAuth is the OAuth part of a Store: requests and codes by hash, grants by ID and tokens by hash.
type OAuth struct {
	Requests map[string]auth.OAuthRequest
	Codes    map[string]auth.OAuthCode
	Grants   map[uuid.UUID]auth.OAuthGrant
	Tokens   map[string]OAuthTokenRow
	// Ended records each grant ended, in order.
	Ended []uuid.UUID
}

// OAuthTokenRow is a token as the fake keeps it: what it is, and its grant's ID.
type OAuthTokenRow struct {
	Kind      auth.OAuthTokenKind
	GrantID   uuid.UUID
	ExpiresAt time.Time
	UsedAt    time.Time
}

// oauth is the fake's OAuth part, made on first use.
func (s *Store) oauth() *OAuth {
	if s.OAuthRows.Requests == nil {
		s.OAuthRows = OAuth{Requests: map[string]auth.OAuthRequest{}, Codes: map[string]auth.OAuthCode{},
			Grants: map[uuid.UUID]auth.OAuthGrant{}, Tokens: map[string]OAuthTokenRow{}}
	}
	return &s.OAuthRows
}

// CreateOAuthRequest records r under requestHash.
func (s *Store) CreateOAuthRequest(_ context.Context, requestHash []byte, r auth.OAuthRequest) error {
	if s.Fail != nil {
		return s.Fail
	}
	s.oauth().Requests[string(requestHash)] = r
	return nil
}

// OAuthRequest reads the request requestHash names, while it waits for an answer.
func (s *Store) OAuthRequest(_ context.Context, requestHash []byte) (auth.OAuthRequest, error) {
	r, ok := s.oauth().Requests[string(requestHash)]
	if !ok {
		return auth.OAuthRequest{}, auth.ErrNotFound
	}
	return r, nil
}

// AllowOAuthRequest turns the request into a code.
func (s *Store) AllowOAuthRequest(_ context.Context, requestHash []byte, approval auth.OAuthApproval, codeHash []byte, codeExpiresAt time.Time) error {
	if s.Fail != nil {
		return s.Fail
	}
	o := s.oauth()
	r, ok := o.Requests[string(requestHash)]
	if !ok {
		return auth.ErrNotFound
	}
	delete(o.Requests, string(requestHash))
	o.Codes[string(codeHash)] = auth.OAuthCode{Request: r, Approval: approval, ExpiresAt: codeExpiresAt}
	return nil
}

// DenyOAuthRequest deletes the request.
func (s *Store) DenyOAuthRequest(_ context.Context, requestHash []byte) error {
	o := s.oauth()
	if _, ok := o.Requests[string(requestHash)]; !ok {
		return auth.ErrNotFound
	}
	delete(o.Requests, string(requestHash))
	return nil
}

// OAuthCode reads the code codeHash names.
func (s *Store) OAuthCode(_ context.Context, codeHash []byte) (auth.OAuthCode, error) {
	c, ok := s.oauth().Codes[string(codeHash)]
	if !ok {
		return auth.OAuthCode{}, auth.ErrNotFound
	}
	return c, nil
}

// TradeOAuthCode records grant and its tokens, once per code.
func (s *Store) TradeOAuthCode(_ context.Context, codeHash []byte, grant auth.OAuthGrant, tokens []auth.IssuedOAuthToken) error {
	if s.Fail != nil {
		return s.Fail
	}
	o := s.oauth()
	c, ok := o.Codes[string(codeHash)]
	switch {
	case !ok:
		return auth.ErrNotFound
	case c.GrantID != uuid.Nil:
		return auth.ErrCodeTraded
	}
	c.GrantID = grant.ID
	o.Codes[string(codeHash)] = c
	o.Grants[grant.ID] = grant
	s.addOAuthTokens(grant.ID, tokens)
	return nil
}

func (s *Store) addOAuthTokens(grantID uuid.UUID, tokens []auth.IssuedOAuthToken) {
	for _, t := range tokens {
		s.oauth().Tokens[string(t.Hash)] = OAuthTokenRow{Kind: t.Kind, GrantID: grantID, ExpiresAt: t.ExpiresAt}
	}
}

// OAuthToken reads a token with its grant and the grant's person.
func (s *Store) OAuthToken(_ context.Context, tokenHash []byte) (auth.OAuthToken, auth.User, error) {
	if s.Fail != nil {
		return auth.OAuthToken{}, auth.User{}, s.Fail
	}
	o := s.oauth()
	row, ok := o.Tokens[string(tokenHash)]
	if !ok {
		return auth.OAuthToken{}, auth.User{}, auth.ErrNotFound
	}
	grant, ok := o.Grants[row.GrantID]
	if !ok {
		return auth.OAuthToken{}, auth.User{}, auth.ErrNotFound
	}
	return auth.OAuthToken{Kind: row.Kind, ExpiresAt: row.ExpiresAt, UsedAt: row.UsedAt, Grant: grant}, s.Users[grant.PrincipalID], nil
}

// RefreshOAuthGrant marks a refresh token used and adds tokens to its grant, once.
func (s *Store) RefreshOAuthGrant(_ context.Context, tokenHash []byte, grantID uuid.UUID, usedAt time.Time, tokens []auth.IssuedOAuthToken) error {
	if s.Fail != nil {
		return s.Fail
	}
	o := s.oauth()
	row, ok := o.Tokens[string(tokenHash)]
	if !ok || row.Kind != auth.OAuthRefreshToken || !row.UsedAt.IsZero() {
		return auth.ErrTokenUsed
	}
	row.UsedAt = usedAt
	o.Tokens[string(tokenHash)] = row
	s.addOAuthTokens(grantID, tokens)
	return nil
}

// OAuthGrant reads grant id while it lasts, with its person.
func (s *Store) OAuthGrant(_ context.Context, id uuid.UUID) (auth.OAuthGrant, auth.User, error) {
	if s.Fail != nil {
		return auth.OAuthGrant{}, auth.User{}, s.Fail
	}
	grant, ok := s.oauth().Grants[id]
	if !ok {
		return auth.OAuthGrant{}, auth.User{}, auth.ErrNotFound
	}
	return grant, s.Users[grant.PrincipalID], nil
}

// AddOAuthGrant records grant as given, as a test sets one up.
func (s *Store) AddOAuthGrant(grant auth.OAuthGrant) {
	s.oauth().Grants[grant.ID] = grant
}

// OAuthGrants lists principalID's grants, newest first.
func (s *Store) OAuthGrants(_ context.Context, principalID uuid.UUID) ([]auth.OAuthGrant, error) {
	var grants []auth.OAuthGrant
	for _, g := range s.oauth().Grants {
		if g.PrincipalID == principalID {
			grants = append(grants, g)
		}
	}
	slices.SortFunc(grants, func(a, b auth.OAuthGrant) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return grants, nil
}

// EndOAuthGrant deletes grant id of principalID and its tokens.
func (s *Store) EndOAuthGrant(_ context.Context, principalID, id uuid.UUID) error {
	o := s.oauth()
	grant, ok := o.Grants[id]
	if !ok || grant.PrincipalID != principalID {
		return auth.ErrNotFound
	}
	delete(o.Grants, id)
	for k, t := range o.Tokens {
		if t.GrantID == id {
			delete(o.Tokens, k)
		}
	}
	o.Ended = append(o.Ended, id)
	return nil
}

// DeleteExpiredOAuth deletes what expired before now, and the grants left with no token.
func (s *Store) DeleteExpiredOAuth(_ context.Context, now time.Time) (int64, error) {
	o := s.oauth()
	var deletedCount int64
	for k, r := range o.Requests {
		if r.ExpiresAt.Before(now) {
			delete(o.Requests, k)
			deletedCount++
		}
	}
	for k, c := range o.Codes {
		if c.ExpiresAt.Before(now) {
			delete(o.Codes, k)
			deletedCount++
		}
	}
	held := map[uuid.UUID]bool{}
	for k, t := range o.Tokens {
		if t.ExpiresAt.Before(now) {
			delete(o.Tokens, k)
			deletedCount++
			continue
		}
		held[t.GrantID] = true
	}
	for id := range o.Grants {
		if !held[id] {
			delete(o.Grants, id)
			deletedCount++
		}
	}
	return deletedCount, nil
}

// touchOAuthGrant marks grant id used at usedAt.
func (s *Store) touchOAuthGrant(id uuid.UUID, usedAt time.Time) {
	o := s.oauth()
	if grant, ok := o.Grants[id]; ok {
		grant.LastUsedAt = usedAt
		o.Grants[id] = grant
	}
}
