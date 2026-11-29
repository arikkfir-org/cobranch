package mirrorremote

import (
	"bufio"
	"cmp"
	"context"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/mirrors"
)

// local runs git on the repository at dir, which it only reads, with the session's configuration and stdin as its
// input, and returns what it printed. Its failures are Cobranch's own, never the remote's.
func (r *Remotes) local(ctx context.Context, s *session, dir, stdin string, args ...string) (string, error) {
	cmd := r.localCommand(ctx, s, dir, stdin, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("running git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// localCommand is the git command local runs.
func (r *Remotes) localCommand(ctx context.Context, s *session, dir, stdin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, r.cfg.Git, append(append(s.args[:len(s.args):len(s.args)], "--git-dir="+dir), args...)...) //nolint:gosec // the arguments are revisions of the repository's own
	cmd.Env, cmd.Stdin = s.env, strings.NewReader(stdin)
	return cmd
}

// revisions is what git rev-list reads from its input for what a push sends: each of tips, and not what the remote
// holds already, each of held.
func revisions(tips, held []string) string {
	var b strings.Builder
	for _, sha := range tips {
		b.WriteString(sha + "\n")
	}
	for _, sha := range held {
		b.WriteString("^" + sha + "\n")
	}
	return b.String()
}

// tips are the values commands move refs to, but the step ref's, which a push of them sends with their history.
func tips(commands []mirrors.Command) []string {
	var out []string
	for _, c := range commands {
		if c.New != git.ZeroSHA && c.Ref != mirrors.StepRef {
			out = append(out, c.New)
		}
	}
	return out
}

// held are what the remote holds with their history: the values of remoteRefs, the refs it held when commands were
// planned, and the values commands find refs at, the step ref's among them; sorted, each once.
func held(commands []mirrors.Command, remoteRefs map[string]string) []string {
	out := slices.Collect(maps.Values(remoteRefs))
	for _, c := range commands {
		if c.Old != git.ZeroSHA {
			out = append(out, c.Old)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// largeFile answers the refusal of a push of commands, to a remote that holds remoteHeld, that would send a file over
// maxBytes, naming it, before anything is sent; nil while none is, or maxBytes is zero. A remote takes such a push from
// nobody, so only a history without the file mirrors there.
func (r *Remotes) largeFile(ctx context.Context, s *session, dir string, maxBytes int64, commands []mirrors.Command, remoteHeld []string) error {
	revs := revisions(tips(commands), remoteHeld)
	if maxBytes <= 0 || revs == "" {
		return nil
	}
	sha, err := r.first(ctx, s, dir, revs, func(line string) (string, bool) { return strings.CutPrefix(line, "~") },
		"rev-list", "--objects", "--no-object-names", "--filter=blob:limit="+strconv.FormatInt(maxBytes+1, 10), "--filter-print-omitted", "--ignore-missing", "--stdin")
	if err != nil || sha == "" {
		return err
	}
	path, size, err := r.blob(ctx, s, dir, revs, sha)
	if err != nil {
		return err
	}
	return &mirrors.RemoteError{Message: fmt.Sprintf(
		"The remote's host takes no file over %s, and %s is %s: rewrite the repository's history without it, or keep it in Git LFS, to mirror it there.",
		bytesText(maxBytes), path, bytesText(size))}
}

// first runs git with args on the repository at dir, with revs as its input, and answers the first line it prints that
// match picks, as match answers it, or "" when none is: it reads as git prints, and stops git there, rather than hold
// a listing of every object.
func (r *Remotes) first(ctx context.Context, s *session, dir, revs string, match func(string) (string, bool), args ...string) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := r.localCommand(ctx, s, dir, revs, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", fmt.Errorf("reading git %s: %w", args[0], err)
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("starting git %s: %w", args[0], err)
	}
	var found string
	lines := bufio.NewScanner(out)
	for lines.Scan() {
		if picked, ok := match(lines.Text()); ok {
			found = picked
			cancel()
			break
		}
	}
	waitErr := cmd.Wait()
	switch {
	case found != "":
		return found, nil
	case lines.Err() != nil:
		return "", fmt.Errorf("reading git %s: %w", args[0], lines.Err())
	case waitErr != nil:
		return "", fmt.Errorf("running git %s: %w: %s", args[0], waitErr, strings.TrimSpace(stderr.String()))
	}
	return "", nil
}

// blob is the path at which what revs send holds the blob sha, and its size.
func (r *Remotes) blob(ctx context.Context, s *session, dir, revs, sha string) (string, int64, error) {
	sizeText, err := r.local(ctx, s, dir, "", "cat-file", "-s", sha)
	if err != nil {
		return "", 0, err
	}
	size, err := strconv.ParseInt(strings.TrimSpace(sizeText), 10, 64)
	if err != nil {
		return "", 0, fmt.Errorf("reading the size of blob %s: %w", sha, err)
	}
	path, err := r.first(ctx, s, dir, revs, func(line string) (string, bool) { return strings.CutPrefix(line, sha+" ") },
		"rev-list", "--objects", "--ignore-missing", "--stdin")
	return cmp.Or(path, sha), size, err
}

// bytesText is n bytes for a person, in the binary units hosts state their limits in.
func bytesText(n int64) string {
	switch {
	case n >= 1<<30:
		return strconv.FormatFloat(float64(n)/(1<<30), 'f', -1, 64) + " GiB"
	case n >= 1<<20:
		return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MiB"
	case n >= 1<<10:
		return strconv.FormatFloat(float64(n)/(1<<10), 'f', 1, 64) + " KiB"
	}
	return strconv.FormatInt(n, 10) + " bytes"
}

// stepper sends a history to a remote whose host takes at most limit in one push, in steps that each send at most
// half of it, to mirrors.StepRef, before the push that moves the mirror's refs sends the rest.
type stepper struct {
	r     *Remotes
	s     *session
	dir   string
	limit int64
	// held is what the remote holds already, with its history: what it held when the push's commands were planned,
	// and each step sent.
	held []string
	// at is where the remote holds the step ref, "" while it holds none.
	at string
}

// inSteps sends what commands push to a remote that holds remoteHeld in steps, when it is more than half of maxBytes
// and maxBytes isn't zero, and returns the commands of the push that follows: those given, which delete the step ref
// from where the steps left it.
func (r *Remotes) inSteps(ctx context.Context, s *session, dir string, maxBytes int64, commands []mirrors.Command, remoteHeld []string) ([]mirrors.Command, error) {
	if maxBytes <= 0 {
		return commands, nil
	}
	st := &stepper{r: r, s: s, dir: dir, limit: maxBytes, held: remoteHeld}
	var out []mirrors.Command
	for _, c := range commands {
		if c.Ref == mirrors.StepRef {
			st.at = c.Old
			continue
		}
		out = append(out, c)
	}
	for _, tip := range tips(commands) {
		total, err := st.usage(ctx, tips(commands)...)
		if err != nil {
			return nil, err
		}
		if total <= st.limit/2 {
			break
		}
		if err := st.stepTo(ctx, tip); err != nil {
			return nil, err
		}
	}
	if st.at != "" && st.at != git.ZeroSHA {
		out = append(out, mirrors.Command{Ref: mirrors.StepRef, Old: st.at, New: git.ZeroSHA})
	}
	return out, nil
}

// usage is how much sending revs takes beyond what the remote holds, as the repository stores it: about what a push
// of them sends.
func (st *stepper) usage(ctx context.Context, revs ...string) (int64, error) {
	out, err := st.r.local(ctx, st.s, st.dir, revisions(revs, st.held), "rev-list", "--objects", "--disk-usage", "--ignore-missing", "--stdin")
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("reading git's disk usage %q: %w", out, err)
	}
	return n, nil
}

// stepTo sends tip's history that the remote lacks along its first parents, oldest first, each step the furthest
// commit whose history sends at most half the limit, or one commit alone when it sends more, within the limit.
func (st *stepper) stepTo(ctx context.Context, tip string) error {
	out, err := st.r.local(ctx, st.s, st.dir, revisions([]string{tip}, st.held), "rev-list", "--first-parent", "--reverse", "--ignore-missing", "--stdin")
	if err != nil {
		return err
	}
	chain := strings.Fields(out)
	for len(chain) > 0 {
		k, err := st.furthest(ctx, chain)
		if err != nil {
			return err
		}
		if k < 0 {
			alone, err := st.usage(ctx, chain[0])
			switch {
			case err != nil:
				return err
			case alone > st.limit:
				return &mirrors.RemoteError{Message: fmt.Sprintf("The remote's host takes no push over %s, and commit %s alone sends %s: it can't be mirrored there.",
					bytesText(st.limit), chain[0], bytesText(alone))}
			}
			k = 0
		}
		if err := st.send(ctx, chain[k]); err != nil {
			return err
		}
		chain = chain[k+1:]
	}
	return nil
}

// furthest is the index of the furthest commit of chain, oldest first, whose history sends at most half the limit, or
// -1 when even the first sends more: a binary search, since each commit's history holds its predecessors'.
func (st *stepper) furthest(ctx context.Context, chain []string) (int, error) {
	last := len(chain) - 1
	if n, err := st.usage(ctx, chain[last]); err != nil || n <= st.limit/2 {
		return last, err // the whole chain often fits
	}
	found, low, high := -1, 0, last-1
	for low <= high {
		mid := (low + high) / 2
		n, err := st.usage(ctx, chain[mid])
		if err != nil {
			return 0, err
		}
		if n <= st.limit/2 {
			found, low = mid, mid+1
		} else {
			high = mid - 1
		}
	}
	return found, nil
}

// send pushes commit to the step ref, under a lease at where the step ref was, and counts it held.
func (st *stepper) send(ctx context.Context, commit string) error {
	expected := st.at
	if expected == git.ZeroSHA {
		expected = ""
	}
	if _, err := st.r.run(ctx, st.s, st.r.cfg.PushTimeout, "--git-dir="+st.dir, "push", "--porcelain", "--force-with-lease="+mirrors.StepRef+":"+expected,
		"--", st.s.url, commit+":"+mirrors.StepRef); err != nil {
		return fmt.Errorf("pushing a step of the history: %w", err)
	}
	st.at, st.held = commit, append(st.held, commit)
	return nil
}
