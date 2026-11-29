package publication

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	mathbits "math/bits"
	"net/url"
	"strings"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/secrets"
)

// Match is what the scanner found in one object: a rule's pattern, or a stored secret's value, at the line of its first
// match.
type Match struct {
	Kind       FindingKind
	Rule       string
	SecretID   uuid.UUID
	SecretName string
	Line       int
}

// Scanner finds what looks like a secret in an object's bytes: Rules' patterns, and the values of the stored secrets it
// was made with, plain, in base64, in hex and URL-encoded, all at once in one pass of an index. It keeps the values
// in memory alone, and a Match names a secret, never its value.
type Scanner struct {
	rules []Rule
	// needles are the forms of the values searched for, and owners the stored secret each is a form of.
	needles *index
	owners  []int
	stored  []secrets.Label
}

// NewScanner returns a scanner of Rules and of the values of stored, but those shorter than MinSecretLength, and how
// many it left out for that. The values it searches for hold at most MaxSecretsSize together, or it answers a
// *SecretsTooLargeError: their forms take about fifteen times their size.
func NewScanner(stored []secrets.Received) (_ *Scanner, unsearched int, _ error) {
	s := &Scanner{rules: Rules}
	var forms [][]byte
	var size int64
	for _, secret := range stored {
		if len(secret.Value) < MinSecretLength {
			unsearched++
			continue
		}
		size += int64(len(secret.Value))
		if size > MaxSecretsSize {
			return nil, 0, &SecretsTooLargeError{Size: totalSize(stored)}
		}
		for _, form := range valueForms(secret.Value) {
			forms = append(forms, form)
			s.owners = append(s.owners, len(s.stored))
		}
		s.stored = append(s.stored, secret.Label)
	}
	s.needles = newIndex(forms)
	return s, unsearched, nil
}

// totalSize is how many bytes the values of stored that a scanner searches for hold together.
func totalSize(stored []secrets.Received) int64 {
	var size int64
	for _, secret := range stored {
		if len(secret.Value) >= MinSecretLength {
			size += int64(len(secret.Value))
		}
	}
	return size
}

// SecretsTooLargeError is what NewScanner answers when the stored secrets' values it would search for hold more than
// MaxSecretsSize together: a check of their organization's repository fails, saying so, since a check that searched
// for only some of them couldn't vouch for the rest.
type SecretsTooLargeError struct {
	// Size is how many bytes the values hold together.
	Size int64
}

func (e *SecretsTooLargeError) Error() string {
	return fmt.Sprintf("the stored secrets' values hold %d bytes, more than a check searches for", e.Size)
}

// SearchedCount counts the stored secrets the scanner searches for.
func (s *Scanner) SearchedCount() int {
	return len(s.stored)
}

// valueForms are the ways a value is written into a file that the scanner finds it in: as it is, in base64 (standard
// and URL-safe, also where the value starts at either other offset of a longer base64 text, as in an HTTP Basic
// credential), in hex in either case, and URL-encoded. Each form drops the characters that depend on the bytes around
// the value, and forms shorter than MinSecretLength are left out.
func valueForms(value []byte) [][]byte {
	forms := [][]byte{value, []byte(hex.EncodeToString(value)), []byte(strings.ToUpper(hex.EncodeToString(value))),
		[]byte(url.QueryEscape(string(value))), []byte(url.PathEscape(string(value)))}
	for _, encoding := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		for offset := range 3 {
			forms = append(forms, base64Form(encoding, value, offset))
		}
	}
	out := make([][]byte, 0, len(forms))
	for _, form := range forms {
		if len(form) >= MinSecretLength && !containsForm(out, form) {
			out = append(out, form)
		}
	}
	return out
}

// base64Form is value's base64 where it starts offset bytes into a group of three, without the characters its
// neighbours change: the first offset+1 characters when it starts inside a group, and the last when it ends inside one.
func base64Form(encoding *base64.Encoding, value []byte, offset int) []byte {
	padded := append(make([]byte, offset), value...)
	encoded := []byte(encoding.EncodeToString(padded))
	if offset > 0 {
		encoded = encoded[min(offset+1, len(encoded)):]
	}
	if len(padded)%3 != 0 && len(encoded) > 0 {
		encoded = encoded[:len(encoded)-1]
	}
	return encoded
}

func containsForm(forms [][]byte, form []byte) bool {
	for _, f := range forms {
		if bytes.Equal(f, form) {
			return true
		}
	}
	return false
}

// Binary reports whether content is a binary file's, as Git tells one: a NUL byte in its first 8000 bytes.
func Binary(content []byte) bool {
	return bytes.IndexByte(content[:min(len(content), 8000)], 0) >= 0
}

// Scan lists what content holds that looks like a secret: each rule and each stored secret once, at the line of its
// first match, rules first, in their order, then secrets, in the order the scanner was given them.
func (s *Scanner) Scan(content []byte) []Match {
	var out []Match
	for _, rule := range s.rules {
		if at, found := rule.find(content); found {
			out = append(out, Match{Kind: KindPattern, Rule: rule.Name, Line: lineOf(content, at)})
		}
	}
	first := make(map[int]int)
	s.needles.search(content, func(needle, start int) {
		owner := s.owners[needle]
		if at, seen := first[owner]; !seen || start < at {
			first[owner] = start
		}
	})
	for owner, label := range s.stored {
		if at, found := first[owner]; found {
			out = append(out, Match{Kind: KindSecret, SecretID: label.ID, SecretName: label.Name, Line: lineOf(content, at)})
		}
	}
	return out
}

// find is where rule's first valid match in content starts, if content holds one of its keywords at all.
func (r Rule) find(content []byte) (int, bool) {
	hasKeyword := false
	for _, keyword := range r.Keywords {
		if bytes.Contains(content, []byte(keyword)) {
			hasKeyword = true
			break
		}
	}
	if !hasKeyword {
		return 0, false
	}
	for _, at := range r.Pattern.FindAllIndex(content, -1) {
		if r.Valid == nil || r.Valid(string(content[at[0]:at[1]])) {
			return at[0], true
		}
	}
	return 0, false
}

// lineOf is the line, from 1, that holds content's byte at offset.
func lineOf(content []byte, offset int) int {
	return bytes.Count(content[:offset], []byte{'\n'}) + 1
}

// windowSize is how many bytes of a needle an index knows it by, and so the shortest needle it finds; no form of a
// value a check searches for is shorter (MinSecretLength).
const windowSize = 8

// golden spreads a window's bytes over the bits of its hash (Knuth's multiplicative hashing).
const golden = 0x9E3779B97F4A7C15

// index finds many needles, each at least windowSize bytes long, in one pass over a text. It knows each needle by one
// window of windowSize bytes in it, the one the fewest other needles share, and compares a needle whole only where the
// text holds its window. It keeps each distinct needle once, with a few words more, so its memory is about the
// needles' total length, however many there are and whatever they share: a trie of them takes a state for each of
// their bytes, scores of times as much. A bit set of the windows' hashes lets a search pass most of a text's offsets
// without looking further.
type index struct {
	// needles are the distinct needles, ids the positions each holds in the list it was given, and offsets where each
	// one's window starts in it.
	needles [][]byte
	ids     [][]int
	offsets []int
	// windows are the needles each window starts, and filter the bit of each window's hash, shifted by shift.
	windows map[uint64][]int32
	filter  []uint64
	shift   uint
}

// newIndex builds the index of needles, every one at least windowSize bytes long.
func newIndex(needles [][]byte) *index {
	x := &index{windows: map[uint64][]int32{}}
	distinct := map[string]int{}
	for id, needle := range needles {
		if n, seen := distinct[string(needle)]; seen {
			x.ids[n] = append(x.ids[n], id)
			continue
		}
		distinct[string(needle)] = len(x.needles)
		x.needles, x.ids = append(x.needles, needle), append(x.ids, []int{id})
	}
	bits := max(1<<12, 1<<mathbits.Len(uint(16*len(x.needles))))
	x.filter, x.shift = make([]uint64, bits/64), uint(64-mathbits.Len(uint(bits))+1)
	for n, needle := range x.needles {
		offset := x.window(needle)
		w := binary.LittleEndian.Uint64(needle[offset:])
		x.offsets = append(x.offsets, offset)
		x.windows[w] = append(x.windows[w], int32(n)) //nolint:gosec // the needles a scanner builds, far fewer than 2^31
		h := w * golden >> x.shift
		x.filter[h/64] |= 1 << (h % 64)
	}
	return x
}

// windowTries is how many of a needle's windows newIndex weighs at most, so that a long needle takes no longer to
// index than a short one.
const windowTries = 64

// window is where the window of needle that the fewest needles indexed so far share starts, of up to windowTries spread
// evenly over it from its middle: the first that none shares, or else the least shared.
func (x *index) window(needle []byte) int {
	positions := len(needle) - windowSize + 1
	tries := min(positions, windowTries)
	best, shared := 0, -1
	for k := range tries {
		at := (positions/2 + k*positions/tries) % positions
		count := len(x.windows[binary.LittleEndian.Uint64(needle[at:])])
		if count == 0 {
			return at
		}
		if shared < 0 || count < shared {
			best, shared = at, count
		}
	}
	return best
}

// search calls found with each needle that text holds, by its position in the list the index was built of, and the
// offset where it starts, as text is read.
func (x *index) search(text []byte, found func(needle, start int)) {
	if len(x.needles) == 0 {
		return
	}
	for i := 0; i+windowSize <= len(text); i++ {
		w := binary.LittleEndian.Uint64(text[i:])
		if h := w * golden >> x.shift; x.filter[h/64]&(1<<(h%64)) == 0 {
			continue
		}
		for _, n := range x.windows[w] {
			start, needle := i-x.offsets[n], x.needles[n]
			if start < 0 || start+len(needle) > len(text) || !bytes.Equal(text[start:start+len(needle)], needle) {
				continue
			}
			for _, id := range x.ids[n] {
				found(id, start)
			}
		}
	}
}
