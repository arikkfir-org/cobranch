package idtokens

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestPublished(t *testing.T) {
	t.Parallel()
	day := 24 * time.Hour
	tests := []struct {
		name string
		// sweptAt are the controller's sweeps and at when the keys are read, since the first key was made.
		sweptAt []time.Duration
		at      time.Duration
		// wantSigning is the signing key's place among the keys, and wantNext when the next signs, since the first
		// key was made.
		wantKeys, wantSigning int
		wantNext              time.Duration
	}{
		{name: "the first key signs, and the next is a rotation away", sweptAt: []time.Duration{0}, at: time.Hour, wantKeys: 1, wantNext: 30 * day},
		{name: "a key published ahead is the next", sweptAt: []time.Duration{0, 29 * day}, at: 29*day + time.Hour, wantKeys: 2, wantNext: 30 * day},
		{name: "once it took over it signs, and the next is a rotation after it", sweptAt: []time.Duration{0, 29 * day}, at: 30 * day,
			wantKeys: 2, wantSigning: 1, wantNext: 60 * day},
		{name: "a key long past its turn is followed a day after the controller's next sweep at the earliest", sweptAt: []time.Duration{0},
			at: 90 * day, wantKeys: 1, wantNext: 91 * day},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			store := &memoryStore{}
			for _, at := range tt.sweptAt {
				rotateAt(t, store, plainSealer{}, start.Add(at))
			}
			now := start.Add(tt.at)
			got, err := NewService(store, nil).WithClock(func() time.Time { return now }).Published(context.Background())
			if err != nil || len(got.Keys) != tt.wantKeys {
				t.Fatalf("Published() = %+v, %v, want %d keys", got, err, tt.wantKeys)
			}
			for i, k := range got.Keys {
				if k.ID != store.keys[i].ID || !k.SignsFrom.Equal(store.keys[i].SignsFrom) || k.Signing != (i == tt.wantSigning) {
					t.Errorf("key %d = %+v, want key %s, signing: %v", i, k, store.keys[i].ID, i == tt.wantSigning)
				}
			}
			if next := got.NextSignsFrom.Sub(start); next != tt.wantNext {
				t.Errorf("the next key signs %v after the first, want %v", next, tt.wantNext)
			}
		})
	}
}

func TestPublishedWithoutKeys(t *testing.T) {
	t.Parallel()
	got, err := NewService(&memoryStore{}, nil).Published(context.Background())
	if err != nil || len(got.Keys) != 0 || !got.NextSignsFrom.IsZero() {
		t.Errorf("Published() = %+v, %v, want no keys and no rotation", got, err)
	}
	store := &memoryStore{err: errors.New("database down")}
	if _, err := NewService(store, nil).Published(context.Background()); !errors.Is(err, store.err) {
		t.Errorf("Published() = %v, want the store's failure", err)
	}
}

func TestReplace(t *testing.T) {
	t.Parallel()
	store := &memoryStore{}
	for _, at := range []time.Duration{0, 29 * 24 * time.Hour} {
		rotateAt(t, store, plainSealer{}, start.Add(at))
	}
	oldIDs := []uuid.UUID{store.keys[0].ID, store.keys[1].ID}
	now := start.Add(29*24*time.Hour + time.Hour)
	actor := uuid.New()
	s := NewService(store, plainSealer{}).WithClock(func() time.Time { return now })
	if err := s.Replace(context.Background(), actor); err != nil {
		t.Fatalf("Replace() = %v", err)
	}
	if len(store.keys) != 1 || store.keys[0].ID == oldIDs[0] || store.keys[0].ID == oldIDs[1] || !store.keys[0].SignsFrom.Equal(now) {
		t.Fatalf("keys = %+v, want one new key that signs from %v", store.keys, now)
	}
	if store.actorID != actor {
		t.Errorf("the change acted for %s, want %s", store.actorID, actor)
	}
	if _, err := s.open(store.keys[0]); err != nil {
		t.Errorf("the new key doesn't open: %v", err)
	}
	// The controller's next sweep keeps it.
	if err := s.Rotate(context.Background()); err != nil || len(store.keys) != 1 {
		t.Errorf("after a sweep: %v, %d keys, want the one", err, len(store.keys))
	}
}

func TestReplaceRefused(t *testing.T) {
	t.Parallel()
	if err := NewService(&memoryStore{}, nil).Replace(context.Background(), uuid.New()); !errors.Is(err, ErrNoSecretsKey) {
		t.Errorf("Replace() without a secrets key = %v, want ErrNoSecretsKey", err)
	}
	store := &memoryStore{err: errors.New("database down")}
	if err := NewService(store, plainSealer{}).Replace(context.Background(), uuid.New()); !errors.Is(err, store.err) {
		t.Errorf("Replace() = %v, want the store's failure", err)
	}
}
