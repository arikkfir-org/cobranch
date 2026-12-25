package code

import (
	"bytes"
	"path"
	"strings"
)

// The signs of a generated file (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/reviews.mdx,
// "Generated files"). Review agents leave such files out of what they read and count. Each sign is one that a tool or
// a repository gives on purpose, so a file that a person wrote is hardly ever taken for one. A repository that
// disagrees says so in its .gitattributes.

// GeneratedAttribute is what a repository's .gitattributes says of a file through linguist-generated, the attribute
// GitHub's Linguist reads too.
type GeneratedAttribute string

// What .gitattributes says of a file through linguist-generated, in the words git check-attr answers.
const (
	// AttributeUnspecified says nothing, so the file's path and first lines decide.
	AttributeUnspecified GeneratedAttribute = "unspecified"
	// AttributeSet, from linguist-generated or linguist-generated=true, says the file is generated.
	AttributeSet GeneratedAttribute = "set"
	// AttributeUnset, from -linguist-generated or linguist-generated=false, says the file isn't, whatever its path and
	// first lines say.
	AttributeUnset GeneratedAttribute = "unset"
)

// GeneratedAttributeOf is the attribute git check-attr answers as value: set, unset, unspecified, or the value it was
// given, of which true and false count as set and unset.
func GeneratedAttributeOf(value string) GeneratedAttribute {
	switch value {
	case "set", "true":
		return AttributeSet
	case "unset", "false":
		return AttributeUnset
	}
	return AttributeUnspecified
}

// GeneratedHeadBytes is how much of a file's start holds the marker GeneratedHead looks for: enough for a license
// above it.
const GeneratedHeadBytes = 4 << 10

// generatedHeadLines is how many of a file's first lines may hold its marker.
const generatedHeadLines = 30

// lockFiles are the base names of the files that package managers write for themselves.
var lockFiles = map[string]bool{
	"package-lock.json": true, "npm-shrinkwrap.json": true, "yarn.lock": true, "pnpm-lock.yaml": true, "bun.lock": true,
	"bun.lockb": true, "deno.lock": true, "Cargo.lock": true, "Gemfile.lock": true, "composer.lock": true,
	"poetry.lock": true, "Pipfile.lock": true, "uv.lock": true, "go.sum": true, "go.work.sum": true, "flake.lock": true,
	"Podfile.lock": true, "Package.resolved": true, "pubspec.lock": true, "mix.lock": true, "packages.lock.json": true,
	"gradle.lockfile": true, ".terraform.lock.hcl": true,
}

// copiedDirs are the directories that tools fill with the code a project depends on.
var copiedDirs = []string{"vendor", "node_modules"}

// minifiedSuffixes end the names of minified scripts and stylesheets, and of their source maps.
var minifiedSuffixes = []string{".min.js", ".min.css", ".js.map", ".css.map"}

// commentStarts are how a comment's line starts in the languages whose generated files carry a marker.
var commentStarts = []string{"//", "#", "/*", "*", "--", "<!--", ";"}

// proseCommentStarts are how a comment's line starts in prose, where # starts a heading and * a list's item, so that
// a page that quotes a marker isn't taken for generated: an HTML comment in Markdown, MDX's own too, and none in plain
// text.
var proseCommentStarts = map[string][]string{
	".md": {"<!--"}, ".markdown": {"<!--"}, ".mdx": {"<!--", "{/*"}, ".txt": nil, ".rst": nil,
}

// Generated says whether the file at path is generated: what attribute says of it, or when it says nothing, whether its
// path is a well-known generated file's (GeneratedPath) or head, its first GeneratedHeadBytes, holds a marker
// (GeneratedHead).
func Generated(path string, attribute GeneratedAttribute, head []byte) bool {
	switch attribute {
	case AttributeSet:
		return true
	case AttributeUnset:
		return false
	}
	return GeneratedPath(path) || GeneratedHead(path, head)
}

// GeneratedPath says whether path is a well-known generated file's: a package manager's lockfile, a file under a
// vendor or node_modules directory, or a minified script, stylesheet or source map.
func GeneratedPath(p string) bool {
	if lockFiles[path.Base(p)] {
		return true
	}
	for _, dir := range copiedDirs {
		if strings.HasPrefix(p, dir+"/") || strings.Contains(p, "/"+dir+"/") {
			return true
		}
	}
	for _, suffix := range minifiedSuffixes {
		if strings.HasSuffix(p, suffix) {
			return true
		}
	}
	return false
}

// GeneratedHead says whether head, the first bytes of the file at p, marks the file generated: one of its first lines
// is a comment that says @generated, or says both generated and do not edit, in any case. That covers Go's convention,
// "// Code generated … DO NOT EDIT.", and the markers most other generators write. A line of code that only quotes a
// marker, such as a generator's own, doesn't start as a comment, so it doesn't count.
func GeneratedHead(p string, head []byte) bool {
	starts, prose := proseCommentStarts[strings.ToLower(path.Ext(p))]
	if !prose {
		starts = commentStarts
	}
	for i, line := range bytes.Split(head, []byte("\n")) {
		if i == generatedHeadLines {
			break
		}
		text := strings.ToLower(strings.TrimSpace(string(line)))
		if !commentLine(text, starts) {
			continue
		}
		if strings.Contains(text, "@generated") || (strings.Contains(text, "generated") && strings.Contains(text, "do not edit")) {
			return true
		}
	}
	return false
}

// commentLine says whether text, a trimmed line, starts as a comment does: with one of starts.
func commentLine(text string, starts []string) bool {
	for _, start := range starts {
		if strings.HasPrefix(text, start) {
			return true
		}
	}
	return false
}
