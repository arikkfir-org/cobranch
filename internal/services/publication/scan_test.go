package publication

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"net/url"
	"runtime"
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
		{rule: "cobranch-token", found: "access: " + auth.NewSecret(auth.PrefixOAuthAccess), missing: "access: " + auth.PrefixOAuthAccess + repeat("a", 49)},
		{rule: "cobranch-token", found: "refresh: " + auth.NewSecret(auth.PrefixOAuthRefresh), missing: "refresh: " + auth.PrefixOAuthRefresh + repeat("a", 49)},
		{rule: "cobranch-token", found: "git password: " + auth.NewSecret(auth.PrefixGitCredential), missing: "git password: " + auth.PrefixGitCredential + repeat("a", 49)},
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

func TestIndex(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		needles []string
		text    string
		want    []string
	}{
		{name: "needles that overlap", needles: []string{"abcdefghij", "efghijklmn"}, text: "xxabcdefghijklmnxx", want: []string{"abcdefghij@2", "efghijklmn@6"}},
		{name: "a needle inside another", needles: []string{"abcdefghijkl", "cdefghij"}, text: "abcdefghijkl", want: []string{"abcdefghijkl@0", "cdefghij@2"}},
		{name: "a needle found where it overlaps itself", needles: []string{"aaaaaaaaa"}, text: "aaaaaaaaaaa",
			want: []string{"aaaaaaaaa@0", "aaaaaaaaa@1", "aaaaaaaaa@2"}},
		{name: "one needle given twice", needles: []string{"abcdefgh", "abcdefgh"}, text: "-abcdefgh-", want: []string{"abcdefgh@1", "abcdefgh@1"}},
		{name: "needles that share every window but one", needles: []string{"aaaaaaaaab", "aaaaaaaaac"}, text: "aaaaaaaaac",
			want: []string{"aaaaaaaaac@0"}},
		{name: "a needle at the text's end", needles: []string{"12345678"}, text: "0012345678", want: []string{"12345678@2"}},
		{name: "a needle cut off by the text's end", needles: []string{"123456789"}, text: "0012345678"},
		{name: "nothing found", needles: []string{"zzzzzzzz"}, text: "abcdefghijkl"},
		{name: "a text shorter than a window", needles: []string{"abcdefgh"}, text: "abc"},
		{name: "no needles", text: "abcdefghijkl"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := found(newIndex(byteStrings(tc.needles)), tc.needles, tc.text)
			slices.Sort(tc.want)
			if !slices.Equal(got, tc.want) {
				t.Errorf("search found %q, want %q", got, tc.want)
			}
		})
	}
}

// TestIndexFindsWhatASearchFinds compares the index with a plain search of each needle, over needles and texts of two
// letters, which share windows often.
func TestIndexFindsWhatASearchFinds(t *testing.T) {
	t.Parallel()
	random := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // test data, not a secret
	letters := func(n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = "ab"[random.IntN(2)]
		}
		return string(b)
	}
	for range 200 {
		needles := make([]string, 1+random.IntN(30))
		for i := range needles {
			needles[i] = letters(windowSize + random.IntN(12))
		}
		text := letters(random.IntN(300))
		var want []string
		for _, needle := range needles {
			for start := 0; start+len(needle) <= len(text); start++ {
				if text[start:start+len(needle)] == needle {
					want = append(want, fmt.Sprintf("%s@%d", needle, start))
				}
			}
		}
		slices.Sort(want)
		if got := found(newIndex(byteStrings(needles)), needles, text); !slices.Equal(got, want) {
			t.Fatalf("in %q, the index of %q found %q, want %q", text, needles, got, want)
		}
	}
}

func byteStrings(strs []string) [][]byte {
	out := make([][]byte, 0, len(strs))
	for _, s := range strs {
		out = append(out, []byte(s))
	}
	return out
}

// found is what the index of needles finds in text, as needle@start, sorted, each where the text holds it.
func found(x *index, needles []string, text string) []string {
	var out []string
	x.search([]byte(text), func(needle, start int) {
		out = append(out, fmt.Sprintf("%s@%d", needles[needle], start))
		if text[start:start+len(needles[needle])] != needles[needle] {
			out = append(out, "not there: "+needles[needle])
		}
	})
	slices.Sort(out)
	return out
}

// TestNewScannerMemory builds scanners of what a check opens at most, MaxSecretCount secrets that hold MaxSecretsSize
// together and secrets of the largest value up to MaxSecretsSize, each of random bytes, which share no forms: each
// finds the last of them, and holds less than maxScannerSize. It measures the heap, so it runs alone.
func TestNewScannerMemory(t *testing.T) {
	const maxScannerSize = 128 << 20
	for _, tc := range []struct {
		name         string
		count, value int
	}{
		{name: "the most secrets", count: MaxSecretCount, value: MaxSecretsSize / MaxSecretCount},
		{name: "the largest secrets", count: MaxSecretsSize / secrets.MaxValueLength, value: secrets.MaxValueLength},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stored := randomSecrets(tc.count, tc.value)
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			s, unsearched := NewScanner(stored)
			runtime.GC()
			runtime.ReadMemStats(&after)
			if size := int64(after.HeapAlloc) - int64(before.HeapAlloc); size > maxScannerSize { //nolint:gosec // heap sizes, far below 2^63
				t.Errorf("the scanner holds %d MiB, want less than %d MiB", size>>20, maxScannerSize>>20)
			}
			last := stored[len(stored)-1]
			if got := s.Scan(append([]byte("x\n"), last.Value...)); unsearched != 0 || len(got) != 1 || got[0].SecretID != last.ID || got[0].Line != 2 {
				t.Errorf("Scan of the last secret = %+v, %d unsearched; want it found on line 2", got, unsearched)
			}
		})
	}
}

// randomSecrets are count stored secrets, each of size random bytes.
func randomSecrets(count, size int) []secrets.Received {
	random := rand.New(rand.NewPCG(3, 4)) //nolint:gosec // test data, not a secret
	out := make([]secrets.Received, count)
	for i := range out {
		value := make([]byte, size)
		for j := range value {
			value[j] = byte(random.Uint32())
		}
		out[i] = secrets.Received{Label: secrets.Label{ID: uuid.New(), Name: fmt.Sprintf("secret-%d", i)}, Value: value}
	}
	return out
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
