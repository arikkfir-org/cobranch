package issues_test

import (
	"fmt"
	"slices"
	"testing"

	"cobranch.dev/internal/services/issues"
)

func TestTextLinks(t *testing.T) {
	fixes := func(n int, origin issues.LinkOrigin) issues.TextLink {
		return issues.TextLink{Number: n, Verb: issues.VerbFixes, Origin: origin}
	}
	partOf := func(n int) issues.TextLink {
		return issues.TextLink{Number: n, Verb: issues.VerbPartOf, Origin: issues.LinkOriginDescription}
	}
	const name, description = issues.LinkOriginName, issues.LinkOriginDescription
	for _, tc := range []struct {
		name, branch, description string
		want                      []issues.TextLink
	}{
		{"the name links its first key", "acme-42-then-acme-7", "", []issues.TextLink{fixes(42, name)}},
		{"a name without a key", "login", "", nil},
		{"the default branch", "main", "Part of ACME-1", nil},
		{"a branch only Cobranch writes", "cobranch/queue/3", "Fixes ACME-1", nil},
		{"a key alone fixes", "login", "See ACME-1.", []issues.TextLink{fixes(1, description)}},
		{"fixes", "login", "Fixes ACME-1", []issues.TextLink{fixes(1, description)}},
		{"closes, in lower case", "login", "closes acme-1", []issues.TextLink{fixes(1, description)}},
		{"resolved, with a colon", "login", "Resolved: ACME-1", []issues.TextLink{fixes(1, description)}},
		{"part of", "login", "Part of ACME-1", []issues.TextLink{partOf(1)}},
		{"contributes to", "login", "This contributes to ACME-1", []issues.TextLink{partOf(1)}},
		{"refs, with a colon", "login", "Refs: ACME-1", []issues.TextLink{partOf(1)}},
		{"part of, in bold", "login", "**Part of** ACME-1", []issues.TextLink{partOf(1)}},
		{"part of a link to the issue", "login", "Part of [ACME-1](https://example.com/issues/1)", []issues.TextLink{partOf(1)}},
		{"a word that only ends in part of", "login", "A counterpart of ACME-1", []issues.TextLink{fixes(1, description)}},
		{"a list takes the verb before it", "login", "Part of ACME-1, ACME-2, and ACME-3 & ACME-4",
			[]issues.TextLink{partOf(1), partOf(2), partOf(3), partOf(4)}},
		{"a verb of its own beats the list's", "login", "Part of ACME-1, fixes ACME-2", []issues.TextLink{partOf(1), fixes(2, description)}},
		{"a line of the same paragraph goes on with the list", "login", "Part of ACME-1,\nACME-2", []issues.TextLink{partOf(1), partOf(2)}},
		{"a new paragraph ends the list", "login", "Part of ACME-1,\n\nACME-2", []issues.TextLink{partOf(1), fixes(2, description)}},
		{"so does a hard line break", "login", "Part of ACME-1,\\\nACME-2", []issues.TextLink{partOf(1), fixes(2, description)}},
		{"a new list item ends it too", "login", "- Part of ACME-1\n- ACME-2", []issues.TextLink{partOf(1), fixes(2, description)}},
		{"a key in code doesn't link", "login", "Run `acme-1` and ACME-2", []issues.TextLink{fixes(2, description)}},
		{"nor in a code block", "login", "```\nFixes ACME-1\n```\n\n    ACME-2\n\nPart of ACME-3", []issues.TextLink{partOf(3)}},
		{"nor in raw HTML", "login", "<!-- ACME-1 -->\n\n<a title=\"ACME-2\">ACME-3</a>", []issues.TextLink{fixes(3, description)}},
		{"nor in a link's address", "login", "[the ticket](https://example.com/ACME-1)", nil},
		{"nor in an address in angle brackets", "login", "<https://example.com/ACME-1>", nil},
		{"nor in a bare address", "login", "See https://example.com/ACME-1 and www.example.com/ACME-2", nil},
		{"a key stands as a word of its own", "login", "xACME-1 ACME-2x ACME-3é (ACME-4) ACME-5٣", []issues.TextLink{fixes(4, description)}},
		{"numbers out of range", "login", "ACME-0 ACME-99999999999", nil},
		{"a number with a leading zero", "acme-042-login", "Fixes ACME-07 and ACME-042", nil},
		{"another organization's key", "login", "Fixes GLOBE-1", nil},
		{"the first verb a key has wins", "login", "ACME-1. Part of ACME-1. Fixes ACME-1.", []issues.TextLink{partOf(1)}},
		{"the description beats the name on the verb", "acme-42-login", "Part of ACME-42", []issues.TextLink{partOf(42)}},
		{"and makes the link the description's", "acme-42-login", "Fixes ACME-42", []issues.TextLink{fixes(42, description)}},
		{"the name's key first", "acme-42-login", "Part of ACME-1", []issues.TextLink{fixes(42, name), partOf(1)}},
		{"each key once", "login", "Fixes ACME-1 and ACME-1", []issues.TextLink{fixes(1, description)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := issues.TextLinks(tc.branch, tc.description, "ACME")
			if !slices.Equal(got, tc.want) {
				t.Fatalf("TextLinks(%q, %q) = %v, want %v", tc.branch, tc.description, got, tc.want)
			}
		})
	}
	if got := issues.TextLinks("acme-1", "Fixes ACME-2", ""); got != nil {
		t.Errorf("TextLinks without a key = %v, want none", got)
	}
}

func ExampleTextLinks() {
	fmt.Println(issues.TextLinks("acme-42-login", "Part of ACME-7 and ACME-8. Fixes `ACME-9`.", "ACME"))
	// Output: [{42 fixes name} {7 part-of description} {8 part-of description}]
}
