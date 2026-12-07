package idtokens

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

// memoryStore keeps keys in memory, in signing order.
type memoryStore struct {
	keys  []Key
	reads int
	err   error
}

func (m *memoryStore) Keys(context.Context) ([]Key, error) {
	m.reads++
	return slices.Clone(m.keys), m.err
}

func (m *memoryStore) Change(_ context.Context, decide func([]Key) (Changes, error)) error {
	if m.err != nil {
		return m.err
	}
	changes, err := decide(slices.Clone(m.keys))
	if err != nil {
		return err
	}
	m.keys = slices.DeleteFunc(append(m.keys, changes.Add...), func(k Key) bool { return slices.Contains(changes.Remove, k.ID) })
	slices.SortFunc(m.keys, func(a, b Key) int { return a.SignsFrom.Compare(b.SignsFrom) })
	return nil
}

// plainSealer seals nothing: what it "seals" is the plain text after what it is about.
type plainSealer struct{}

func (plainSealer) Seal(plain []byte, about string) ([]byte, error) {
	return append([]byte(about+"\n"), plain...), nil
}

func (plainSealer) Open(sealed []byte, about string) ([]byte, error) {
	prefix := about + "\n"
	if len(sealed) < len(prefix) || string(sealed[:len(prefix)]) != prefix {
		return nil, errors.New("sealed for something else")
	}
	return sealed[len(prefix):], nil
}

var start = time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)

func TestRotate(t *testing.T) {
	t.Parallel()
	day := 24 * time.Hour
	// Each step sweeps at a time since the first key was made, and names how many keys are then published and how
	// long after the start the newest signs from.
	type step struct {
		at         time.Duration
		wantKeys   int
		wantNewest time.Duration
	}
	tests := []struct {
		name  string
		steps []step
	}{
		{name: "the first key signs at once", steps: []step{{at: 0, wantKeys: 1, wantNewest: 0}}},
		{name: "a sweep before the next is due changes nothing", steps: []step{{at: 0, wantKeys: 1}, {at: 28 * day, wantKeys: 1}}},
		{name: "the next key is published a day before it signs", steps: []step{{at: 0, wantKeys: 1}, {at: 29 * day, wantKeys: 2, wantNewest: 30 * day},
			{at: 29*day + time.Hour, wantKeys: 2, wantNewest: 30 * day}}},
		{name: "the old key stays published a day and a token's life after the next took over", steps: []step{{at: 0, wantKeys: 1},
			{at: 29 * day, wantKeys: 2, wantNewest: 30 * day}, {at: 31 * day, wantKeys: 2, wantNewest: 30 * day},
			{at: 31*day + TokenLifetime, wantKeys: 1, wantNewest: 30 * day}}},
		{name: "a key long past its turn is followed by one that waits to be fetched", steps: []step{{at: 0, wantKeys: 1},
			{at: 90 * day, wantKeys: 2, wantNewest: 91 * day}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			store := &memoryStore{}
			now := start
			s := NewService(store, plainSealer{}).WithClock(func() time.Time { return now })
			for _, st := range tt.steps {
				now = start.Add(st.at)
				if err := s.Rotate(context.Background()); err != nil {
					t.Fatalf("Rotate() at %v = %v", st.at, err)
				}
				if len(store.keys) != st.wantKeys {
					t.Fatalf("at %v: %d keys, want %d", st.at, len(store.keys), st.wantKeys)
				}
				if got := store.keys[len(store.keys)-1].SignsFrom.Sub(start); got != st.wantNewest {
					t.Errorf("at %v: the newest key signs from %v, want %v", st.at, got, st.wantNewest)
				}
			}
		})
	}
}

func TestRotateWithoutASecretsKey(t *testing.T) {
	t.Parallel()
	store := &memoryStore{}
	if err := NewService(store, nil).Rotate(context.Background()); err != nil {
		t.Fatalf("Rotate() = %v", err)
	}
	if len(store.keys) != 0 {
		t.Errorf("%d keys made without a secrets key, want none", len(store.keys))
	}
}

func TestRotateFails(t *testing.T) {
	t.Parallel()
	store := &memoryStore{err: errors.New("database down")}
	if err := NewService(store, plainSealer{}).Rotate(context.Background()); !errors.Is(err, store.err) {
		t.Errorf("Rotate() = %v, want the store's failure", err)
	}
}

// TestKeyHalvesMatch checks that a key's published half is its sealed private half's, named by the key's ID.
func TestKeyHalvesMatch(t *testing.T) {
	t.Parallel()
	store := &memoryStore{}
	if err := NewService(store, plainSealer{}).Rotate(context.Background()); err != nil {
		t.Fatal(err)
	}
	key := store.keys[0]
	der, err := plainSealer{}.Open(key.SealedPrivateKey, SealedAbout(key.ID))
	if err != nil {
		t.Fatalf("opening the private half: %v", err)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		t.Fatalf("parsing the private half: %v", err)
	}
	private, ok := parsed.(*rsa.PrivateKey)
	if !ok || private.N.BitLen() != keyBits {
		t.Fatalf("the private half is %T, want an RSA key of %d bits", parsed, keyBits)
	}
	var jwk JWK
	if err := json.Unmarshal(key.PublicJWK, &jwk); err != nil {
		t.Fatal(err)
	}
	modulus, err := base64.RawURLEncoding.DecodeString(jwk.Modulus)
	if err != nil {
		t.Fatal(err)
	}
	exponent, err := base64.RawURLEncoding.DecodeString(jwk.Exponent)
	if err != nil {
		t.Fatal(err)
	}
	if new(big.Int).SetBytes(modulus).Cmp(private.N) != 0 || int(new(big.Int).SetBytes(exponent).Int64()) != private.E {
		t.Error("the published half isn't the private half's")
	}
	want := JWK{KeyType: "RSA", Use: "sig", Algorithm: "RS256", KeyID: key.ID.String(), Modulus: jwk.Modulus, Exponent: jwk.Exponent}
	if jwk != want {
		t.Errorf("published %+v, want %+v", jwk, want)
	}
}

func TestKeySet(t *testing.T) {
	t.Parallel()
	store := &memoryStore{}
	now := start
	s := NewService(store, plainSealer{}).WithIssuers("https://api.example.com/").WithClock(func() time.Time { return now })
	ctx := context.Background()
	if set, err := s.KeySet(ctx); err != nil || len(set.Keys) != 0 {
		t.Fatalf("KeySet() before any key = %v, %v, want no keys", set, err)
	}
	if err := s.Rotate(ctx); err != nil {
		t.Fatal(err)
	}
	// Within keySetTTL the answer comes from memory, without the new key; past it, from the store.
	if set, err := s.KeySet(ctx); err != nil || len(set.Keys) != 0 || store.reads != 1 {
		t.Fatalf("KeySet() within its TTL = %d keys, %v, after %d reads; want the remembered none after 1", len(set.Keys), err, store.reads)
	}
	now = now.Add(keySetTTL)
	set, err := s.KeySet(ctx)
	if err != nil || len(set.Keys) != 1 || set.Keys[0].KeyID != store.keys[0].ID.String() || store.reads != 2 {
		t.Fatalf("KeySet() past its TTL = %+v, %v, after %d reads; want the key after 2", set, err, store.reads)
	}
	if _, err := NewService(store, plainSealer{}).KeySet(ctx); !errors.Is(err, ErrNoIssuers) {
		t.Errorf("KeySet() without a public URL = %v, want ErrNoIssuers", err)
	}
}

func TestDiscovery(t *testing.T) {
	t.Parallel()
	orgID := uuid.MustParse("0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90")
	tests := []struct {
		name       string
		restURL    string
		wantIssuer string
		wantErr    error
	}{
		{name: "under the REST API's URL, by the organization's ID", restURL: "https://api.example.com",
			wantIssuer: "https://api.example.com/v1/oidc/orgs/0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90"},
		{name: "under a path prefix, without its trailing slash", restURL: "https://example.com/api/",
			wantIssuer: "https://example.com/api/v1/oidc/orgs/0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90"},
		{name: "no public URL, no issuers", wantErr: ErrNoIssuers},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d, err := NewService(&memoryStore{}, nil).WithIssuers(tt.restURL).Discovery(context.Background(), orgID)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Discovery() = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				return
			}
			if d.Issuer != tt.wantIssuer || d.JWKSURI != tt.wantIssuer+"/jwks" {
				t.Errorf("Discovery() issuer %q, keys at %q; want %q and its /jwks", d.Issuer, d.JWKSURI, tt.wantIssuer)
			}
			if !slices.Equal(d.IDTokenSigningAlgValuesSupported, []string{"RS256"}) {
				t.Errorf("signs with %v, want RS256 alone", d.IDTokenSigningAlgValuesSupported)
			}
		})
	}
}
