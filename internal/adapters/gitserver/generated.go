package gitserver

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"cobranch.dev/internal/services/code"
)

// markGenerated marks the files of a diff that runs to commit to that Cobranch recognizes as generated
// (code.Generated). It reads what the .gitattributes files of to say of each path. It reads the first lines of a file
// only when they and its path say nothing: the content after, or before for a deleted file.
func (s *Server) markGenerated(ctx context.Context, dir, to string, files []code.FileDiff) error {
	if len(files) == 0 {
		return nil
	}
	attributes, err := s.generatedAttributes(ctx, dir, to, files)
	if err != nil {
		return err
	}
	var undecided []int
	var objects []string
	for i, f := range files {
		attribute := attributes[f.Path]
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
		files[i].Generated = code.GeneratedHead(heads[headObject(files[i])])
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

// generatedAttributes reads what the .gitattributes files of commit to say of each of files' paths through
// linguist-generated, with git check-attr; a path missing from the answer said nothing.
func (s *Server) generatedAttributes(ctx context.Context, dir, to string, files []code.FileDiff) (map[string]code.GeneratedAttribute, error) {
	var paths strings.Builder
	for _, f := range files {
		paths.WriteString(f.Path + "\x00")
	}
	out, err := s.read(ctx, dir, strings.NewReader(paths.String()), "check-attr", "-z", "--stdin", "--source="+to, "linguist-generated")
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

// heads reads the first code.GeneratedHeadBytes of each of objects, by its name, with git cat-file --batch. It reads
// the rest of an object only to pass over it, so a large file costs no memory.
func (s *Server) heads(ctx context.Context, dir string, objects []string) (map[string][]byte, error) {
	if len(objects) == 0 {
		return nil, nil
	}
	heads := make(map[string][]byte, len(objects))
	stdin := strings.NewReader(strings.Join(objects, "\n") + "\n")
	if err := s.stream(ctx, dir, stdin, func(r *bufio.Reader) (bool, error) {
		return false, readHeads(r, len(objects), heads)
	}, "cat-file", "--batch"); err != nil {
		return nil, err
	}
	return heads, nil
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
