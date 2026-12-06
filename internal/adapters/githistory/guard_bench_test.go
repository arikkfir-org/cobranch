package githistory

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os/exec"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/publication"
	"cobranch.dev/internal/services/repos"
	"cobranch.dev/internal/services/secrets"
)

// pushAdded is what a push adds to the repository at dir, as the Git server hands it to the guard.
type pushAdded struct {
	history *History
	dir     string
	updates []git.RefUpdate
}

func (a pushAdded) Walk(ctx context.Context, maxFileSize int64, visit func(publication.Object) error) error {
	return a.history.WalkAdded(ctx, a.dir, nil, a.updates, maxFileSize, visit)
}

// storedValues answers every organization's stored secrets as they are.
type storedValues []secrets.Received

func (v storedValues) Values(context.Context, uuid.UUID, int, int64) ([]secrets.Received, error) {
	return v, nil
}

// BenchmarkScanPush measures what the publication guard adds to a push to a public repository: reading what the push
// adds and searching it, for a push of one small file, of 1,000 files and of 100 MiB of text, with no stored secrets
// and with 1,000, whose scanner it builds for each push.
func BenchmarkScanPush(b *testing.B) {
	if _, err := exec.LookPath("git"); err != nil {
		b.Skip("the walk drives the git CLI, which isn't installed")
	}
	for _, push := range []struct {
		name            string
		fileCount, size int
	}{
		{name: "one small file", fileCount: 1, size: 200},
		{name: "1000 files", fileCount: 1000, size: 2 << 10},
		{name: "100 MiB of text", fileCount: 100, size: 1 << 20},
	} {
		dir, updates := unreferenced(b, push.fileCount, push.size)
		for _, secretCount := range []int{0, 1000} {
			b.Run(fmt.Sprintf("%s, %d secrets", push.name, secretCount), func(b *testing.B) {
				guard := publication.NewGuard(randomSecrets(secretCount))
				p := publication.Push{Repository: repos.Repository{ID: uuid.New(), OrgID: uuid.New(), Visibility: repos.VisibilityPublic},
					Updates: updates, Added: pushAdded{history: New("git", nil), dir: dir, updates: updates}}
				b.SetBytes(int64(push.fileCount * push.size))
				b.ReportAllocs()
				for b.Loop() {
					refusal, err := guard.Scan(b.Context(), p)
					if err != nil || refusal.Refused() {
						b.Fatalf("Scan() = %+v, %v", refusal, err)
					}
				}
			})
		}
	}
}

// unreferenced writes a repository whose main holds a README, and a commit on top of it that adds fileCount files of
// size bytes of text each, which no ref reaches, as a push's commit is while its hook runs. It returns the repository
// and the update that would create a branch at that commit.
func unreferenced(b *testing.B, fileCount, size int) (string, []git.RefUpdate) {
	b.Helper()
	dir := b.TempDir()
	run := func(stdin string, args ...string) string {
		cmd := exec.CommandContext(b.Context(), "git", args...)
		cmd.Dir = dir
		cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "HOME=" + dir}
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		if err != nil {
			b.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("", "init", "-q", "--bare", "--initial-branch=main")
	var stream strings.Builder
	stream.WriteString("commit refs/heads/main\ncommitter Olivia <olivia@example.com> 1767225600 +0000\ndata 7\nREADME\n")
	stream.WriteString("M 644 inline README.md\ndata 9\n# Website\n\n")
	stream.WriteString("commit refs/heads/feature\ncommitter Olivia <olivia@example.com> 1767225660 +0000\ndata 8\nfeature\nfrom refs/heads/main\n")
	for i := range fileCount {
		content := text(i, size)
		fmt.Fprintf(&stream, "M 644 inline src/file-%04d.txt\ndata %d\n%s\n", i, len(content), content)
	}
	run(stream.String(), "fast-import", "--quiet")
	head := run("", "rev-parse", "refs/heads/feature")
	run("", "update-ref", "-d", "refs/heads/feature")
	return dir, []git.RefUpdate{{Name: "refs/heads/feature", Old: git.ZeroSHA, New: head}}
}

// text is size bytes of lines of source-like text, different for each file.
func text(file, size int) string {
	var out strings.Builder
	for line := 0; out.Len() < size; line++ {
		fmt.Fprintf(&out, "\tvalue%d := compute(ctx, %q, %d) // line %d of file %d\n", line, "settings", line*file, line, file)
	}
	return out.String()[:size]
}

// randomSecrets is count stored secrets of 32 random letters and digits each.
func randomSecrets(count int) storedValues {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	random := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // a benchmark's fixtures, not a secret
	out := make(storedValues, count)
	for i := range out {
		value := make([]byte, 32)
		for j := range value {
			value[j] = alphabet[random.IntN(len(alphabet))]
		}
		out[i] = secrets.Received{Label: secrets.Label{ID: uuid.New(), Name: fmt.Sprintf("secret-%d", i)}, Value: value}
	}
	return out
}
