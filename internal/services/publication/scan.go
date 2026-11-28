package publication

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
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
// was made with, plain, in base64, in hex and URL-encoded, all at once in one pass of an automaton. It keeps the values
// in memory alone, and a Match names a secret, never its value.
type Scanner struct {
	rules []Rule
	// needles are the forms of the values searched for, and owners the stored secret each is a form of.
	needles *automaton
	owners  []int
	stored  []secrets.Label
}

// NewScanner returns a scanner of Rules and of the values of stored, but those shorter than MinSecretLength, and how
// many it left out for that.
func NewScanner(stored []secrets.Received) (_ *Scanner, unsearched int) {
	s := &Scanner{rules: Rules}
	var forms [][]byte
	for _, secret := range stored {
		if len(secret.Value) < MinSecretLength {
			unsearched++
			continue
		}
		for _, form := range valueForms(secret.Value) {
			forms = append(forms, form)
			s.owners = append(s.owners, len(s.stored))
		}
		s.stored = append(s.stored, secret.Label)
	}
	s.needles = newAutomaton(forms)
	return s, unsearched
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
	s.needles.search(content, func(needle, end int) {
		owner := s.owners[needle]
		start := end - s.needles.lengths[needle]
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

// automaton finds many needles in one pass over a text (Aho and Corasick's): a trie of the needles whose states each
// know where to go on a byte that doesn't continue them, and which needles end there.
type automaton struct {
	next    []map[byte]int32
	fail    []int32
	ends    [][]int
	lengths []int
}

// newAutomaton builds the automaton of needles.
func newAutomaton(needles [][]byte) *automaton {
	a := &automaton{next: []map[byte]int32{{}}, fail: []int32{0}, ends: [][]int{nil}}
	for i, needle := range needles {
		state := int32(0)
		for _, b := range needle {
			to, found := a.next[state][b]
			if !found {
				to = int32(len(a.next)) //nolint:gosec // the needles' bytes, far fewer than 2^31
				a.next = append(a.next, map[byte]int32{})
				a.fail = append(a.fail, 0)
				a.ends = append(a.ends, nil)
				a.next[state][b] = to
			}
			state = to
		}
		a.ends[state] = append(a.ends[state], i)
		a.lengths = append(a.lengths, len(needle))
	}
	a.link()
	return a
}

// link sets each state's failure, the longest proper suffix of its path that is a state too, breadth first, and lets
// each state end what its failure ends.
func (a *automaton) link() {
	queue := make([]int32, 0, len(a.next))
	for _, to := range a.next[0] {
		queue = append(queue, to)
	}
	for len(queue) > 0 {
		state := queue[0]
		queue = queue[1:]
		for b, to := range a.next[state] {
			queue = append(queue, to)
			fail := a.fail[state]
			for fail != 0 && !a.has(fail, b) {
				fail = a.fail[fail]
			}
			if next, found := a.next[fail][b]; found && next != to {
				a.fail[to] = next
			}
			a.ends[to] = append(a.ends[to], a.ends[a.fail[to]]...)
		}
	}
}

func (a *automaton) has(state int32, b byte) bool {
	_, found := a.next[state][b]
	return found
}

// search calls found with each needle that text holds and the offset just past where it ends, as text is read.
func (a *automaton) search(text []byte, found func(needle, end int)) {
	if len(a.lengths) == 0 {
		return
	}
	state := int32(0)
	for i, b := range text {
		for state != 0 && !a.has(state, b) {
			state = a.fail[state]
		}
		if to, ok := a.next[state][b]; ok {
			state = to
		}
		for _, needle := range a.ends[state] {
			found(needle, i+1)
		}
	}
}
