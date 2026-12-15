package auth_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

func TestParseUsername(t *testing.T) {
	tests := []struct {
		name     string
		username string
		want     string
		wantCode string
	}{
		{name: "a plain one", username: "dana", want: "dana"},
		{name: "digits and hyphens", username: "dana-2-ops", want: "dana-2-ops"},
		{name: "capitals compare in lower case", username: "Dana", want: "dana"},
		{name: "spaces around it go", username: "  dana ", want: "dana"},
		{name: "one character", username: "d", want: "d"},
		{name: "the longest", username: strings.Repeat("d", 39), want: strings.Repeat("d", 39)},
		{name: "empty", username: "", wantCode: "username.invalid"},
		{name: "too long", username: strings.Repeat("d", 40), wantCode: "username.invalid"},
		{name: "a leading hyphen", username: "-dana", wantCode: "username.invalid"},
		{name: "a trailing hyphen", username: "dana-", wantCode: "username.invalid"},
		{name: "two hyphens together", username: "dana--ops", wantCode: "username.invalid"},
		{name: "an underscore", username: "dana_ops", wantCode: "username.invalid"},
		{name: "a dot", username: "dana.ops", wantCode: "username.invalid"},
		{name: "a letter beyond ASCII", username: "danà", wantCode: "username.invalid"},
		{name: "a reserved word", username: "admin", wantCode: "username.reserved"},
		{name: "a reserved word in capitals", username: "Cobranch", wantCode: "username.reserved"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := auth.ParseUsername("username", tt.username)
			var invalid *auth.ValidationError
			switch {
			case tt.wantCode == "" && err != nil:
				t.Fatalf("ParseUsername(%q) error = %v, want %q", tt.username, err, tt.want)
			case tt.wantCode == "" && got != tt.want:
				t.Errorf("ParseUsername(%q) = %q, want %q", tt.username, got, tt.want)
			case tt.wantCode != "" && (!errors.As(err, &invalid) || invalid.Code != tt.wantCode || invalid.Field != "username"):
				t.Errorf("ParseUsername(%q) error = %v, want a ValidationError of username, %s", tt.username, err, tt.wantCode)
			}
		})
	}
}

func TestSuggestUsername(t *testing.T) {
	tests := []struct {
		name      string
		text      string
		maxLength int
		want      string
	}{
		{name: "an email's name", text: "dana", maxLength: 39, want: "dana"},
		{name: "dots and underscores become hyphens", text: "Dana.Smith_Ops", maxLength: 39, want: "dana-smith-ops"},
		{name: "a run of others is one hyphen", text: "dana  --  smith", maxLength: 39, want: "dana-smith"},
		{name: "no hyphens at the ends", text: "_dana_", maxLength: 39, want: "dana"},
		{name: "a display name", text: "Site Checker", maxLength: 39, want: "site-checker"},
		{name: "cut to fit, without a hyphen at its end", text: "dana-smith", maxLength: 5, want: "dana"},
		{name: "nothing fits", text: "דנה", maxLength: 39, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := auth.SuggestUsername(tt.text, tt.maxLength); got != tt.want {
				t.Errorf("SuggestUsername(%q, %d) = %q, want %q", tt.text, tt.maxLength, got, tt.want)
			}
		})
	}
}

func TestNumberedUsername(t *testing.T) {
	tests := []struct {
		name string
		base string
		n    int
		want string
	}{
		{name: "a short base", base: "dana", n: 2, want: "dana-2"},
		{name: "a long base is cut short", base: strings.Repeat("d", 39), n: 12, want: strings.Repeat("d", 36) + "-12"},
		{name: "no hyphen where the cut falls", base: strings.Repeat("d", 36) + "-ops", n: 2, want: strings.Repeat("d", 36) + "-2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := auth.NumberedUsername(tt.base, tt.n); got != tt.want {
				t.Errorf("NumberedUsername(%q, %d) = %q, want %q", tt.base, tt.n, got, tt.want)
			}
		})
	}
}

// TestCompleteUsername signs people up with the username they start with: their email's name, else their name, else
// user, shaped to fit.
func TestCompleteUsername(t *testing.T) {
	tests := []struct {
		name  string
		email string
		named string
		want  string
	}{
		{name: "the email's name", email: "Alice@Example.com", named: "Alice Smith", want: "alice"},
		{name: "the email's name, shaped", email: "alice.smith@example.com", named: "Alice", want: "alice-smith"},
		{name: "the name when the email's has nothing that fits", email: "_@example.com", named: "Alice Smith", want: "alice-smith"},
		{name: "user when neither has", email: "_@example.com", named: "", want: "user"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			claims := alice
			claims.Email, claims.Name = tt.email, tt.named
			s, store, _ := newService(auth.Settings{SignUp: auth.PolicyAnyone}, claims)
			_, user, err := store.Session(context.Background(), auth.Hash(signedIn(t, s)))
			if err != nil {
				t.Fatal(err)
			}
			if user.Username != tt.want {
				t.Errorf("the new user's username = %q, want %q", user.Username, tt.want)
			}
		})
	}
}

// usernameCase is a change of username, or a check of one, by a principal of kind as.
type usernameCase struct {
	name     string
	as       auth.Kind
	version  int64
	username string
	want     string
	wantErr  error
	wantCode string
}

func TestChangeUsername(t *testing.T) {
	tests := []usernameCase{
		{name: "a free one", as: auth.KindUser, version: 1, username: "dana-ops", want: "dana-ops"},
		{name: "any version", as: auth.KindUser, version: auth.AnyVersion, username: "Dana-Ops", want: "dana-ops"},
		{name: "their own again", as: auth.KindUser, version: 1, username: "dana", want: "dana"},
		{name: "another's", as: auth.KindUser, version: 1, username: "scout", wantErr: auth.ErrUsernameTaken},
		{name: "from another version", as: auth.KindUser, version: 2, username: "dana-ops", wantErr: auth.ErrChanged},
		{name: "of the wrong shape", as: auth.KindUser, version: 1, username: "dana_ops", wantCode: "username.invalid"},
		{name: "a reserved one", as: auth.KindUser, version: 1, username: "root", wantCode: "username.reserved"},
		{name: "an agent's changes with its settings", as: auth.KindAgent, version: 1, username: "dana-ops", wantErr: auth.ErrForbidden},
		{name: "an API key holds none", as: auth.KindAPIKey, version: 1, username: "dana-ops", wantErr: auth.ErrForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, store, _ := newService(auth.Settings{SignUp: auth.PolicyAnyone}, alice)
			dana := withUsernames(store.Users, store.Principals)
			a := auth.Authentication{User: auth.User{Principal: auth.Principal{ID: dana, Kind: tt.as}}}
			got, err := s.ChangeUsername(context.Background(), a, tt.version, tt.username)
			if !checkUsernameErr(t, err, tt) {
				return
			}
			if got.Username != tt.want || store.Users[dana].Username != tt.want || got.Version != 2 {
				t.Errorf("ChangeUsername() = %q at version %d, stored %q, want %q at version 2", got.Username, got.Version, store.Users[dana].Username, tt.want)
			}
		})
	}
}

func TestUsernameTaken(t *testing.T) {
	tests := []usernameCase{
		{name: "a free one", as: auth.KindUser, username: "dana-ops", want: "dana-ops"},
		{name: "a person's", as: auth.KindUser, username: "dana", want: "dana"},
		{name: "an agent's, in capitals", as: auth.KindAPIKey, username: "Scout", want: "scout"},
		{name: "of the wrong shape", as: auth.KindUser, username: "-dana", wantCode: "username.invalid"},
		{name: "a reserved one", as: auth.KindUser, username: "me", wantCode: "username.reserved"},
		{name: "signed out", as: auth.KindAnonymous, username: "dana", wantErr: auth.ErrUnauthenticated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, store, _ := newService(auth.Settings{SignUp: auth.PolicyAnyone}, alice)
			withUsernames(store.Users, store.Principals)
			a := auth.Authentication{User: auth.User{Principal: auth.Principal{ID: uuid.New(), Kind: tt.as}}}
			name, taken, err := s.UsernameTaken(context.Background(), a, tt.username)
			if !checkUsernameErr(t, err, tt) {
				return
			}
			if wantTaken := tt.want == "dana" || tt.want == "scout"; name != tt.want || taken != wantTaken {
				t.Errorf("UsernameTaken(%q) = %q, %t, want %q, %t", tt.username, name, taken, tt.want, wantTaken)
			}
		})
	}
}

// withUsernames adds Dana, a person holding dana at version 1, and Scout, an agent holding scout, and answers Dana's ID.
func withUsernames(users map[uuid.UUID]auth.User, principals map[uuid.UUID]auth.Principal) uuid.UUID {
	dana, scout := uuid.New(), uuid.New()
	users[dana] = auth.User{Principal: auth.Principal{ID: dana, Kind: auth.KindUser, DisplayName: "Dana", Username: "dana"}, Version: 1}
	principals[scout] = auth.Principal{ID: scout, Kind: auth.KindAgent, DisplayName: "Scout", Username: "scout"}
	return dana
}

// checkUsernameErr fails t unless err is what tt wants, and reports whether the call succeeded.
func checkUsernameErr(t *testing.T, err error, tt usernameCase) bool {
	t.Helper()
	var invalid *auth.ValidationError
	switch {
	case tt.wantCode != "":
		if !errors.As(err, &invalid) || invalid.Code != tt.wantCode {
			t.Errorf("error = %v, want a ValidationError %s", err, tt.wantCode)
		}
		return false
	case !errors.Is(err, tt.wantErr):
		t.Fatalf("error = %v, want %v", err, tt.wantErr)
	}
	return err == nil
}
