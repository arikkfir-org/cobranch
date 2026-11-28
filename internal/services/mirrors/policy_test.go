package mirrors_test

import (
	"errors"
	"testing"

	"cobranch.dev/internal/services/mirrors"
)

// TestPolicy checks what an installation's policy admits and how many mirrors it lets a repository keep.
func TestPolicy(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		policy    mirrors.Policy
		url       string
		want      error
		wantLimit int
	}{
		{name: "the zero policy admits any host", url: "https://git.example.com/acme/website.git", wantLimit: mirrors.MaxPerRepository},
		{name: "a forbidding policy admits none", policy: mirrors.Policy{Forbidden: true}, url: "https://git.example.com/a.git", want: mirrors.ErrForbidden,
			wantLimit: mirrors.MaxPerRepository},
		{name: "forbidding wins over a listed host", policy: mirrors.Policy{Forbidden: true, Hosts: []string{"git.example.com"}},
			url: "https://git.example.com/a.git", want: mirrors.ErrForbidden, wantLimit: mirrors.MaxPerRepository},
		{name: "a listed host", policy: mirrors.Policy{Hosts: []string{"code.example.com", "git.example.com"}, MaxPerRepository: 2},
			url: "https://git.example.com/a.git", wantLimit: 2},
		{name: "a listed host over SSH, on a port", policy: mirrors.Policy{Hosts: []string{"git.example.com"}}, url: "ssh://git.example.com:2222/a.git",
			wantLimit: mirrors.MaxPerRepository},
		{name: "a host that isn't listed", policy: mirrors.Policy{Hosts: []string{"git.example.com"}}, url: "https://code.example.com/a.git",
			want: mirrors.ErrHostRefused, wantLimit: mirrors.MaxPerRepository},
		{name: "a subdomain of a listed host isn't it", policy: mirrors.Policy{Hosts: []string{"example.com"}}, url: "https://git.example.com/a.git",
			want: mirrors.ErrHostRefused, wantLimit: mirrors.MaxPerRepository},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if err := tt.policy.Admit(tt.url); !errors.Is(err, tt.want) {
				t.Errorf("Admit(%s) = %v, want %v", tt.url, err, tt.want)
			}
			if got := tt.policy.Limit(); got != tt.wantLimit {
				t.Errorf("Limit() = %d, want %d", got, tt.wantLimit)
			}
		})
	}
}

// TestMirrorsUnderPolicy checks that the installation's policy holds a repository's mirrors: none is added, synced or
// resumed while it forbids them, none is added on, or aimed at, a host it doesn't list, while one already there syncs
// and is resumed, and a repository keeps only as many as it says.
func TestMirrorsUnderPolicy(t *testing.T) {
	t.Parallel()
	elsewhere := "https://code.example.com/w.git"
	paused, active := mirrors.StatePaused, mirrors.StateActive
	const add, sync, change = "add", "sync", "change"
	tests := []struct {
		name   string
		policy mirrors.Policy
		do     string
		from   mirrors.State
		patch  mirrors.Patch
		want   error
	}{
		{name: "forbidden, none is added", policy: mirrors.Policy{Forbidden: true}, do: add, want: mirrors.ErrForbidden},
		{name: "forbidden, none syncs now", policy: mirrors.Policy{Forbidden: true}, do: sync, want: mirrors.ErrForbidden},
		{name: "forbidden, a paused mirror stays paused", policy: mirrors.Policy{Forbidden: true}, do: change, from: paused, patch: mirrors.Patch{State: &active},
			want: mirrors.ErrForbidden},
		{name: "forbidden, a mirror is still paused", policy: mirrors.Policy{Forbidden: true}, do: change, patch: mirrors.Patch{State: &paused}},
		{name: "none is added on a host that isn't listed", policy: mirrors.Policy{Hosts: []string{"git.example.com"}}, do: add, want: mirrors.ErrHostRefused},
		{name: "one is added on a listed host", policy: mirrors.Policy{Hosts: []string{"code.example.com"}}, do: add},
		{name: "none is aimed at a host that isn't listed", policy: mirrors.Policy{Hosts: []string{"git.example.com"}}, do: change,
			patch: mirrors.Patch{URL: &elsewhere}, want: mirrors.ErrHostRefused},
		{name: "one on a host no longer listed syncs now", policy: mirrors.Policy{Hosts: []string{"code.example.com"}}, do: sync},
		{name: "one on a host no longer listed is resumed", policy: mirrors.Policy{Hosts: []string{"code.example.com"}}, do: change, from: paused,
			patch: mirrors.Patch{State: &active}},
		{name: "a repository keeps as many as the policy says", policy: mirrors.Policy{MaxPerRepository: 1}, do: add, want: mirrors.ErrTooMany},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.store.Allowed = tt.policy
			if tt.from != "" {
				f.store.Mirrors[0].State = tt.from
			}
			var err error
			switch tt.do {
			case add:
				_, err = f.service.Create(t.Context(), f.olivia, f.acme, f.website, withToken(elsewhere)(f))
			case sync:
				_, err = f.service.Sync(t.Context(), f.olivia, f.acme, f.website, f.origin.ID, "")
			case change:
				_, err = f.service.Change(t.Context(), f.olivia, f.acme, f.website, f.origin.ID, mirrors.AnyVersion, tt.patch)
			}
			assertErr(t, err, tt.want)
		})
	}
}
