package issues

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"

	"cobranch.dev/internal/services/git"
)

// TextLink is an issue that a branch's text links, by the issue's number. Verb is the verb the text gives it. Origin
// says which text made the link: the branch's name or its description.
type TextLink struct {
	Number int
	Verb   Verb
	Origin LinkOrigin
}

// The words before a key that pick its verb, as the design lists them, in any case and with an optional colon.
var (
	partOfWords = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:part\s+of|contributes\s+to|refs)\s*:?\s*$`)
	fixesWords  = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:fix(?:es|ed)?|close[sd]?|resolve[sd]?)\s*:?\s*$`)
)

// TextLinks lists the issues that a branch's name and description link, under the organization's issue key. It skips the
// keys of epics, whose numbers are epicNumbers: an epic has no branches.
//
// The name links its first key, as fixes. The description links every key it holds outside code, raw HTML and
// addresses. The words before a key pick its verb: "Part of", "Contributes to" or "Refs" make it part-of, and any
// other words make it fixes. A key in a list after such words takes their verb, as ACME-2 and ACME-3 do in "Part of
// ACME-1, ACME-2 and ACME-3". When the description names a key more than once, the first time with a verb word wins.
// The description beats the name on the verb. The list keeps the order the keys first appear in, the name's first.
//
// The default branch and the branches only Cobranch writes link nothing.
func TextLinks(name, description, key string, epicNumbers ...int) []TextLink {
	if name == git.DefaultBranch || git.Hidden(name) || key == "" {
		return nil
	}
	var out []TextLink
	at := map[int]int{}
	if n, ok := IssueNumberIn(name, key, epicNumbers...); ok {
		at[n] = len(out)
		out = append(out, TextLink{Number: n, Verb: VerbFixes, Origin: LinkOriginName})
	}
	for _, k := range descriptionKeys(description, key) {
		if slices.Contains(epicNumbers, k.number) {
			continue
		}
		if i, ok := at[k.number]; ok {
			out[i].Verb, out[i].Origin = k.verb, LinkOriginDescription
			continue
		}
		at[k.number] = len(out)
		out = append(out, TextLink{Number: k.number, Verb: k.verb, Origin: LinkOriginDescription})
	}
	return out
}

// describedKey is an issue that a description names, by the issue's number, with the verb that the description gives
// it.
type describedKey struct {
	number int
	verb   Verb
}

// descriptionKeys lists the issues that a description names under the key, once each, in the order they first appear,
// each with its verb.
func descriptionKeys(description, key string) []describedKey {
	if strings.TrimSpace(description) == "" {
		return nil
	}
	words := proseOf(description)
	keyPattern := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(key) + `-([1-9][0-9]*)`)
	listJoin := regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])` + regexp.QuoteMeta(key) + `-[1-9][0-9]*\s*(?:,\s*(?:and\s+)?|and\s+|&\s*|/\s*)$`)
	var out []describedKey
	at := map[int]int{}
	explicit := map[int]bool{}
	// previous is the key just before this one, and whether a list joins them; its verb carries over the join.
	var previous struct {
		end      int
		verb     Verb
		explicit bool
	}
	for _, m := range keyPattern.FindAllStringSubmatchIndex(words, -1) {
		start, end := m[0], m[1]
		if !standsAlone(words, start, end) {
			continue
		}
		number, err := strconv.Atoi(words[m[2]:m[3]])
		if err != nil || number < 1 || number > maxNumber {
			continue
		}
		verb, stated := verbBefore(words[:start])
		if !stated && previous.end > 0 && listJoin.MatchString(words[:start]) && !strings.Contains(words[previous.end:start], "\n") {
			verb, stated = previous.verb, previous.explicit
		}
		previous.end, previous.verb, previous.explicit = end, verb, stated
		i, seen := at[number]
		if !seen {
			at[number] = len(out)
			out = append(out, describedKey{number: number, verb: verb})
			explicit[number] = stated
			continue
		}
		if stated && !explicit[number] {
			out[i].verb, explicit[number] = verb, true
		}
	}
	return out
}

// verbBefore is the verb that the words just before a key give it, on the key's own line, and whether a verb word
// stated it. Without such a word, the verb is fixes.
func verbBefore(before string) (Verb, bool) {
	if i := strings.LastIndexByte(before, '\n'); i >= 0 {
		before = before[i+1:]
	}
	switch {
	case partOfWords.MatchString(before):
		return VerbPartOf, true
	case fixesWords.MatchString(before):
		return VerbFixes, true
	}
	return VerbFixes, false
}

// standsAlone is whether the key that words holds from start to end is a word of its own: no letter or digit, of any
// script, touches it on either side.
func standsAlone(words string, start, end int) bool {
	if start > 0 {
		r, _ := utf8.DecodeLastRuneInString(words[:start])
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return false
		}
	}
	if end < len(words) {
		r, _ := utf8.DecodeRuneInString(words[end:])
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return false
		}
	}
	return true
}

// proseOf is the text of a Markdown document as a reader reads it, without its code, raw HTML and addresses.
// Each block starts a new line. A soft line break is a space.
func proseOf(markdown string) string {
	source := []byte(markdown)
	// Linkify makes bare addresses links, as the description draws them, so they are skipped too.
	doc := goldmark.New(goldmark.WithExtensions(extension.Linkify)).Parser().Parse(text.NewReader(source))
	var b strings.Builder
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) { // the walker returns no error of its own
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.CodeSpan, *ast.RawHTML, *ast.AutoLink:
			return ast.WalkSkipChildren, nil
		case *ast.Text:
			b.Write(n.Value(source))
			if n.SoftLineBreak() {
				b.WriteByte(' ')
			}
			if n.HardLineBreak() {
				b.WriteByte('\n')
			}
		case *ast.String:
			if !n.IsCode() {
				b.Write(n.Value)
			}
		default:
			if n.Type() == ast.TypeBlock {
				b.WriteByte('\n')
			}
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}
