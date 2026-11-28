package publication

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/secrets"
)

// repeat is n copies of s. The tests build every credential-shaped text from parts, so that no source file holds one
// that a scanner of this repository, ours or a code host's, would take for a leak.
func repeat(s string, n int) string {
	return strings.Repeat(s, n)
}

func TestRules(t *testing.T) {
	t.Parallel()
	valid := auth.NewSecret(auth.PrefixAPIKey)
	forged := valid[:len(valid)-1] + map[bool]string{true: "y", false: "x"}[strings.HasSuffix(valid, "x")]
	for _, tc := range []struct {
		rule    string
		found   string
		missing string
	}{
		{rule: "cobranch-token", found: "key: " + valid, missing: "key: " + forged},
		{rule: "private-key", found: "-----BEGIN RSA " + "PRIVATE KEY-----\nMIIE", missing: "-----BEGIN PUBLIC KEY-----"},
		{rule: "private-key", found: "-----BEGIN OPENSSH " + "PRIVATE KEY-----", missing: "a PRIVATE KEY, in words"},
		{rule: "aws-access-key-id", found: "id=" + "AKIA" + repeat("Z7", 8), missing: "id=" + "AKIA" + repeat("Z", 8)},
		{rule: "github-token", found: "ghp_" + repeat("aB3", 12), missing: "ghp_" + repeat("a", 20)},
		{rule: "github-fine-grained-token", found: "github_pat_" + repeat("A1_", 27) + "x", missing: "github_pat_" + repeat("a", 30)},
		{rule: "gitlab-token", found: "glpat-" + repeat("x9", 10), missing: "glpat-" + repeat("x", 5)},
		{rule: "google-api-key", found: "AIza" + repeat("q", 35), missing: "AIza" + repeat("q", 34)},
		{rule: "slack-token", found: "xoxb-" + repeat("1", 12), missing: "xoxb-" + repeat("1", 3)},
		{rule: "slack-webhook", found: "https://hooks.slack" + ".com/services/" + repeat("T0", 12), missing: "https://hooks.slack" + ".com/services/T0"},
		{rule: "stripe-secret-key", found: "sk_live_" + repeat("4e", 12), missing: "sk_test_" + repeat("4e", 12)},
		{rule: "anthropic-api-key", found: "sk-ant-api03-" + repeat("Ab", 41), missing: "sk-ant-api03-" + repeat("Ab", 10)},
		{rule: "openai-api-key", found: "sk-proj-" + repeat("a", 20) + "T3Blbk" + "FJ" + repeat("b", 20), missing: "sk-" + repeat("a", 40)},
		{rule: "npm-token", found: "npm_" + repeat("n", 36), missing: "npm_" + repeat("n", 35)},
		{rule: "pypi-token", found: "pypi-AgEIcHlwaS5v" + "cmc" + repeat("p", 50), missing: "pypi-" + repeat("p", 60)},
		{rule: "sendgrid-api-key", found: "SG." + repeat("s", 22) + "." + repeat("g", 43), missing: "SG." + repeat("s", 22)},
		{rule: "digitalocean-token", found: "dop_v1_" + repeat("ab", 32), missing: "dop_v1_" + repeat("zz", 32)},
		{rule: "hashicorp-vault-token", found: "hvs." + repeat("v", 90), missing: "hvs." + repeat("v", 30)},
		{rule: "azure-storage-key", found: "AccountKey=" + repeat("k", 86) + "==", missing: "AccountKey=" + repeat("k", 40) + "=="},
	} {
		t.Run(tc.rule, func(t *testing.T) {
			s, _ := NewScanner(nil)
			want := []Match{{Kind: KindPattern, Rule: tc.rule, Line: 2}}
			if got := s.Scan([]byte("first line\n" + tc.found + "\n")); !slices.Equal(got, want) {
				t.Errorf("Scan(%q) = %+v, want %+v", tc.found, got, want)
			}
			if got := s.Scan([]byte(tc.missing)); len(got) != 0 {
				t.Errorf("Scan(%q) = %+v, want nothing", tc.missing, got)
			}
		})
	}
}

func TestScanStoredSecrets(t *testing.T) {
	t.Parallel()
	value := "p@ss/word+" + "42"
	token := secrets.Received{Label: secrets.Label{ID: uuid.New(), Name: "token"}, Value: []byte(value)}
	pin := secrets.Received{Label: secrets.Label{ID: uuid.New(), Name: "pin"}, Value: []byte("1234")}
	s, unsearched := NewScanner([]secrets.Received{pin, token})
	if unsearched != 1 || s.SearchedCount() != 1 {
		t.Fatalf("NewScanner searches %d and leaves out %d, want 1 and the short pin", s.SearchedCount(), unsearched)
	}
	for _, tc := range []struct {
		name    string
		content string
		want    bool
	}{
		{name: "as it is", content: "password = " + value, want: true},
		{name: "in hex", content: "0x" + hex.EncodeToString([]byte(value)), want: true},
		{name: "in upper-case hex", content: strings.ToUpper(hex.EncodeToString([]byte(value))), want: true},
		{name: "URL-encoded in a query", content: "https://example.com/?p=" + url.QueryEscape(value) + "&q=1", want: true},
		{name: "URL-encoded in a path", content: "https://example.com/" + url.PathEscape(value) + "/x", want: true},
		{name: "in an HTTP Basic credential", content: "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("olivia:"+value)), want: true},
		{name: "in URL-safe base64", content: base64.URLEncoding.EncodeToString([]byte("x" + value + "yz")), want: true},
		{name: "the short secret's value alone", content: "pin 1234"},
		{name: "part of the value", content: value[:len(value)-1]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := s.Scan([]byte("first\nsecond\n" + tc.content + "\n"))
			want := []Match{{Kind: KindSecret, SecretID: token.ID, SecretName: "token", Line: 3}}
			if !tc.want {
				want = nil
			}
			if !slices.Equal(got, want) {
				t.Errorf("Scan = %+v, want %+v", got, want)
			}
		})
	}
}

func TestScanOncePerRuleAndSecret(t *testing.T) {
	t.Parallel()
	secret := secrets.Received{Label: secrets.Label{ID: uuid.New(), Name: "token"}, Value: []byte("hunter-two-" + "2026")}
	s, _ := NewScanner([]secrets.Received{secret})
	key := "AKIA" + repeat("Q", 16)
	content := "a\n" + base64.StdEncoding.EncodeToString(secret.Value) + "\n" + key + "\n" + string(secret.Value) + "\n" + key + "\n"
	want := []Match{{Kind: KindPattern, Rule: "aws-access-key-id", Line: 3}, {Kind: KindSecret, SecretID: secret.ID, SecretName: "token", Line: 2}}
	if got := s.Scan([]byte(content)); !slices.Equal(got, want) {
		t.Errorf("Scan = %+v, want %+v", got, want)
	}
}

// TestBase64Form checks that each value's base64 form is in the base64 of every text that holds the value, wherever
// it starts in it and whatever follows it.
func TestBase64Form(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"abcdefgh", "abcdefghi", "abcdefghij", "\x00\xff binary \xfe"} {
		for before := range 6 {
			for after := range 4 {
				text := append(append(bytes.Repeat([]byte{'<'}, before), value...), bytes.Repeat([]byte{'>'}, after)...)
				for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding} {
					encoded := encoding.EncodeToString(text)
					raw := base64.RawStdEncoding
					if encoding == base64.URLEncoding {
						raw = base64.RawURLEncoding
					}
					if form := base64Form(raw, []byte(value), before%3); !strings.Contains(encoded, string(form)) {
						t.Errorf("the base64 of %q (%s) doesn't hold %q's form at offset %d, %s", text, encoded, value, before%3, form)
					}
				}
			}
		}
	}
}

func TestValueFormsSkipShortForms(t *testing.T) {
	t.Parallel()
	for _, form := range valueForms([]byte("12345678")) {
		if len(form) < MinSecretLength {
			t.Errorf("valueForms holds %q, shorter than %d", form, MinSecretLength)
		}
	}
}

func TestAutomaton(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		needles []string
		text    string
		want    []string
	}{
		{name: "needles that overlap", needles: []string{"he", "she", "his", "hers"}, text: "ushers", want: []string{"she", "he", "hers"}},
		{name: "a needle inside another", needles: []string{"abcd", "bc"}, text: "xabcdx", want: []string{"bc", "abcd"}},
		{name: "a needle found twice", needles: []string{"aa"}, text: "aaa", want: []string{"aa", "aa"}},
		{name: "a failure that falls back", needles: []string{"abab", "bac"}, text: "ababac", want: []string{"abab", "bac"}},
		{name: "nothing found", needles: []string{"zz"}, text: "abc"},
		{name: "no needles", text: "abc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			needles := make([][]byte, 0, len(tc.needles))
			for _, n := range tc.needles {
				needles = append(needles, []byte(n))
			}
			a := newAutomaton(needles)
			var got []string
			a.search([]byte(tc.text), func(needle, end int) {
				if found := tc.text[end-a.lengths[needle] : end]; found != tc.needles[needle] {
					t.Errorf("needle %q ends at %d, where the text holds %q", tc.needles[needle], end, found)
				}
				got = append(got, tc.needles[needle])
			})
			if !slices.Equal(got, tc.want) {
				t.Errorf("search found %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBinary(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		content []byte
		want    bool
	}{
		{name: "text", content: []byte("hello\n")},
		{name: "empty", content: nil},
		{name: "a NUL early on", content: []byte("PNG\x00\x01"), want: true},
		{name: "a NUL past where Git looks", content: append(bytes.Repeat([]byte{'a'}, 8000), 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Binary(tc.content); got != tc.want {
				t.Errorf("Binary = %t, want %t", got, tc.want)
			}
		})
	}
}
