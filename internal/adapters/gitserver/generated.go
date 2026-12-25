package gitserver

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"cobranch.dev/internal/services/code"
)

// markGenerated marks the files of a diff that runs from base, a commit or a tree, that Cobranch recognizes as
// generated (code.Generated). It reads what the .gitattributes files of base say of each path, so that a change can't
// take its own files out of a review. It reads the first lines of a file only when they and its path say nothing: the
// content after, or before for a deleted file.
func (s *Server) markGenerated(ctx context.Context, dir, base string, files []code.FileDiff) error {
	if len(files) == 0 {
		return nil
	}
	attributes, err := s.generatedAttributes(ctx, dir, base, files)
	if err != nil {
		return err
	}
	var undecided []int
	var objects []string
	for i, f := range files {
		attribute, found := attributes[f.Path]
		if !found {
			attribute = code.AttributeUnspecified
		}
		object := headObject(f)
		if attribute != code.AttributeUnspecified || code.GeneratedPath(f.Path) || object == "" {
			files[i].Generated = code.Generated(f.Path, attribute, nil)
			continue
		}
		undecided, objects = append(undecided, i), append(objects, object)
	}
	heads, err := s.heads(ctx, dir, objects)
	if err != nil {
		return err
	}
	for _, i := range undecided {
		files[i].Generated = code.GeneratedHead(files[i].Path, heads[headObject(files[i])])
	}
	return nil
}

// headObject is the object whose first lines say whether f is generated: its content after, or before for a deleted
// file; "" for a binary file, a symlink and a submodule, which hold no such lines.
func headObject(f code.FileDiff) string {
	object, mode := f.Object, f.Mode
	if object == "" {
		object, mode = f.OldObject, f.OldMode
	}
	if f.Binary || !strings.HasPrefix(mode, "100") {
		return ""
	}
	return object
}

// generatedAttributes reads what the .gitattributes files of tree, a commit or a tree, say of each of files' paths
// through linguist-generated, with git check-attr; a path missing from the answer said nothing.
func (s *Server) generatedAttributes(ctx context.Context, dir, tree string, files []code.FileDiff) (map[string]code.GeneratedAttribute, error) {
	var paths strings.Builder
	for _, f := range files {
		paths.WriteString(f.Path + "\x00")
	}
	out, err := s.read(ctx, dir, strings.NewReader(paths.String()), "check-attr", "-z", "--stdin", "--source="+tree, "linguist-generated")
	if err != nil {
		return nil, err
	}
	// Each answer is three tokens: the path, the attribute's name and its value.
	tokens := strings.Split(string(out), "\x00")
	attributes := make(map[string]code.GeneratedAttribute, len(files))
	for i := 0; i+2 < len(tokens); i += 3 {
		attributes[tokens[i]] = code.GeneratedAttributeOf(tokens[i+2])
	}
	return attributes, nil
}

// The bounds on reading heads, so that marking a diff's files costs a bounded read however many and however large
// they are.
const (
	// headWholeBytes is the most an object holds for the one batch to read it whole.
	headWholeBytes = 64 << 10
	// headBatchBytes is the most that batch reads in all, as much as a diff's patch holds.
	headBatchBytes = code.MaxDiffBytes
	// headLargeBytes is the most an object holds for its head to be read at all.
	headLargeBytes = 16 << 20
	// headLargeCount is the most objects whose heads are read one by one.
	headLargeCount = 16
)

// heads reads the first code.GeneratedHeadBytes of objects, by their names, within the bounds above. One git cat-file
// --batch reads the small objects whole, and git cat-file blob reads each other's head alone and stops there. An
// object past the bounds has no head, so only its attributes and its path can mark it.
func (s *Server) heads(ctx context.Context, dir string, objects []string) (map[string][]byte, error) {
	if len(objects) == 0 {
		return nil, nil
	}
	sizes, err := s.sizes(ctx, dir, objects)
	if err != nil {
		return nil, err
	}
	whole, large := headReads(objects, sizes)
	heads := make(map[string][]byte, len(whole)+len(large))
	if len(whole) > 0 {
		out, err := s.read(ctx, dir, strings.NewReader(strings.Join(whole, "\n")+"\n"), "cat-file", "--batch")
		if err != nil {
			return nil, err
		}
		if err := readHeads(bufio.NewReader(bytes.NewReader(out)), len(whole), heads); err != nil {
			return nil, err
		}
	}
	for _, object := range large {
		if heads[object], err = s.content(ctx, dir, code.Entry{SHA: object, Size: sizes[object]}, code.GeneratedHeadBytes); err != nil {
			return nil, err
		}
	}
	return heads, nil
}

// sizes reads the size of each of objects that git finds, by its name, with git cat-file --batch-check, which reads
// no content.
func (s *Server) sizes(ctx context.Context, dir string, objects []string) (map[string]int64, error) {
	out, err := s.read(ctx, dir, strings.NewReader(strings.Join(objects, "\n")+"\n"), "cat-file", "--batch-check=%(objectname) %(objectsize)")
	if err != nil {
		return nil, err
	}
	sizes := make(map[string]int64, len(objects))
	for line := range strings.Lines(string(out)) {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, fmt.Errorf("git cat-file printed %q", strings.TrimSpace(line))
		}
		if fields[1] == "missing" {
			continue
		}
		size, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("git cat-file printed %q", strings.TrimSpace(line))
		}
		sizes[fields[0]] = size
	}
	return sizes, nil
}

// headReads splits objects, by their sizes, into those the one batch reads whole and those whose heads are read one by
// one, each once, however many files hold it. It leaves out an object git didn't find, and those past the bounds.
func headReads(objects []string, sizes map[string]int64) (whole, large []string) {
	var batchBytes int64
	taken := map[string]bool{}
	for _, object := range objects {
		size, found := sizes[object]
		switch {
		case !found || size > headLargeBytes || taken[object]:
		case size <= headWholeBytes && batchBytes+size <= headBatchBytes:
			whole, batchBytes, taken[object] = append(whole, object), batchBytes+size, true
		case len(large) < headLargeCount:
			large, taken[object] = append(large, object), true
		}
	}
	return whole, large
}

// readHeads reads count objects of git cat-file --batch's output into heads: each object's header line, then its
// content, of which it keeps the first code.GeneratedHeadBytes. An object git doesn't find has no head.
func readHeads(r *bufio.Reader, count int, heads map[string][]byte) error {
	for range count {
		line, err := r.ReadString('\n')
		if err != nil {
			return fmt.Errorf("reading an object's header: %w", err)
		}
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == "missing" {
			continue
		}
		if len(fields) != 3 {
			return fmt.Errorf("git cat-file printed %q", strings.TrimSpace(line))
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil {
			return fmt.Errorf("git cat-file printed %q", strings.TrimSpace(line))
		}
		head := make([]byte, min(size, code.GeneratedHeadBytes))
		if _, err := io.ReadFull(r, head); err != nil {
			return fmt.Errorf("reading object %s: %w", fields[0], err)
		}
		if _, err := io.CopyN(io.Discard, r, size-int64(len(head))+1); err != nil { // the rest, and its newline
			return fmt.Errorf("reading object %s: %w", fields[0], err)
		}
		heads[fields[0]] = head
	}
	return nil
}
