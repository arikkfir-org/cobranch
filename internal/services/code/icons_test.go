package code_test

import (
	"context"
	"crypto/sha1" //nolint:gosec // the fake objects name blobs as Git does
	"encoding/hex"
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
)

// keys is a fake SecretOpener: it opens the secrets it holds, and fails with fail when set.
type keys struct {
	values map[uuid.UUID][]byte
	fail   error
}

func (k *keys) Open(_ context.Context, id uuid.UUID) ([]byte, error) {
	if k.fail != nil {
		return nil, k.fail
	}
	v, ok := k.values[id]
	if !ok {
		return nil, errors.New("not found")
	}
	return v, nil
}

// asker is a fake ModelAsker: it answers answer, having read 1000 tokens and written 10, and records what it was
// asked; fail fails it.
type asker struct {
	answer string
	fail   error
	asked  []string
	key    string
}

func (a *asker) Ask(_ context.Context, provider, model string, key []byte, system, prompt string) (string, agents.Usage, error) {
	a.asked = append(a.asked, provider+"/"+model+"|"+prompt)
	a.key = string(key)
	if a.fail != nil {
		return "", agents.Usage{}, a.fail
	}
	if !strings.Contains(system, "exactly one icon name") {
		return "", agents.Usage{}, errors.New("no instructions")
	}
	return a.answer, agents.Usage{Model: model, InputTokens: 1000, OutputTokens: 10}, nil
}

// blobID is the name the fake objects give a blob of content.
func blobID(content string) string {
	sum := sha1.Sum([]byte(content)) //nolint:gosec // as the fake objects do
	return hex.EncodeToString(sum[:])
}

func TestRefreshIcons(t *testing.T) {
	secretID := uuid.New()
	tests := refreshIconsCases(secretID)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture()
			k := &keys{values: map[uuid.UUID][]byte{secretID: []byte("sk-test")}, fail: tt.keyErr}
			a := &asker{answer: tt.answer, fail: tt.askErr}
			f.service.WithIcons(f.objects, k, a)
			f.objects.Commit(sha(5), tt.files)
			orgID := f.orgs.Repos[f.repo]
			f.store.Mains = []code.IconDue{{OrgID: orgID, RepoID: f.repo, Head: sha(5)}}
			if tt.model != nil {
				f.store.IconModels = map[uuid.UUID]code.IconModel{orgID: *tt.model}
			}
			if tt.recorded != nil {
				f.store.Icons = map[uuid.UUID]code.IconFound{f.repo: *tt.recorded}
			}
			f.objects.Fail = tt.objectErr
			err := f.service.RefreshIcons(t.Context())
			if (err != nil) != tt.wantErr {
				t.Fatalf("got error %v, want one: %v", err, tt.wantErr)
			}
			if f.objects.Opened != f.objects.Closed {
				t.Errorf("opened %d readers and closed %d", f.objects.Opened, f.objects.Closed)
			}
			checkRecordedIcon(t, tt, f.store.Icons[f.repo])
			if failed := f.store.IconsFailed[f.repo]; failed != tt.wantErr {
				t.Errorf("marked failed: %v, want %v", failed, tt.wantErr)
			}
			checkAsked(t, tt, a, f.store.IconSpends, orgID, f.repo)
		})
	}
}

// refreshIconsCases are TestRefreshIcons' cases, where the provider's key is the secret secretID.
func refreshIconsCases(secretID uuid.UUID) []refreshIconsCase {
	const readme = "# Rocket launcher\n\nLaunches rockets.\n"
	flash := code.IconModel{Provider: "deepseek", Model: "flash", SecretID: secretID,
		Prices: []byte(`{"input_cost_per_token": 3e-06, "output_cost_per_token": 1.5e-05}`)}
	long := "# Big\n\n" + strings.Repeat("word ", code.MaxIconREADME)
	return []refreshIconsCase{
		{name: "the model picks one of the icons", files: map[string]string{"README.md": readme}, model: &flash, answer: "rocket",
			want: &code.IconFound{Commit: sha(5), README: blobID(readme), Icon: "rocket", PickedBy: "deepseek/flash"}, wantAsks: 1, wantCost: 3150},
		{name: "an answer in quotes, code or a sentence's end", files: map[string]string{"README.md": readme}, model: &flash, answer: " `Rocket`.\n",
			want: &code.IconFound{Commit: sha(5), README: blobID(readme), Icon: "rocket", PickedBy: "deepseek/flash"}, wantAsks: 1, wantCost: 3150},
		{name: "an answer that is no icon keeps the folder", files: map[string]string{"README.md": readme}, model: &flash, answer: "spaceship",
			want: &code.IconFound{Commit: sha(5), README: blobID(readme), PickedBy: "deepseek/flash"}, wantAsks: 1, wantCost: 3150},
		{name: "a model the catalog doesn't price costs nothing", files: map[string]string{"README.md": readme},
			model: &code.IconModel{Provider: "deepseek", Model: "flash", SecretID: secretID}, answer: "rocket",
			want: &code.IconFound{Commit: sha(5), README: blobID(readme), Icon: "rocket", PickedBy: "deepseek/flash"}, wantAsks: 1},
		{name: "a README of another name and case", files: map[string]string{"readme.txt": readme}, model: &flash, answer: "rocket",
			want: &code.IconFound{Commit: sha(5), README: blobID(readme), Icon: "rocket", PickedBy: "deepseek/flash"}, wantAsks: 1, wantCost: 3150},
		{name: "a long README is cut", files: map[string]string{"README.md": long}, model: &flash, answer: "rocket",
			want: &code.IconFound{Commit: sha(5), README: blobID(long), Icon: "rocket", PickedBy: "deepseek/flash"}, wantAsks: 1, wantCost: 3150},
		{name: "no README keeps the folder", files: map[string]string{"main.go": "package main\n"}, model: &flash,
			want: &code.IconFound{Commit: sha(5)}},
		{name: "an empty README keeps the folder", files: map[string]string{"README.md": "  \n"}, model: &flash,
			want: &code.IconFound{Commit: sha(5)}},
		{name: "a binary README keeps the folder", files: map[string]string{"README.md": "\x00\x01"}, model: &flash,
			want: &code.IconFound{Commit: sha(5)}},
		{name: "no default model keeps the folder until one is set", files: map[string]string{"README.md": readme},
			want: &code.IconFound{Commit: sha(5), README: blobID(readme)}},
		{name: "the same README picked by the same model keeps its icon as main moves", files: map[string]string{"README.md": readme}, model: &flash,
			recorded: &code.IconFound{Commit: sha(4), README: blobID(readme), Icon: "rocket", PickedBy: "deepseek/flash"}, answer: "bug",
			want: &code.IconFound{Commit: sha(5), README: blobID(readme), Icon: "rocket", PickedBy: "deepseek/flash"}},
		{name: "a new default model picks again", files: map[string]string{"README.md": readme}, model: &flash,
			recorded: &code.IconFound{Commit: sha(5), README: blobID(readme), Icon: "bug", PickedBy: "openai/gpt"}, answer: "rocket",
			want: &code.IconFound{Commit: sha(5), README: blobID(readme), Icon: "rocket", PickedBy: "deepseek/flash"}, wantAsks: 1, wantCost: 3150},
		{name: "a changed README picks again", files: map[string]string{"README.md": readme}, model: &flash,
			recorded: &code.IconFound{Commit: sha(4), README: blobID("# Old\n"), Icon: "bug", PickedBy: "deepseek/flash"}, answer: "rocket",
			want: &code.IconFound{Commit: sha(5), README: blobID(readme), Icon: "rocket", PickedBy: "deepseek/flash"}, wantAsks: 1, wantCost: 3150},
		{name: "a default model set since picks", files: map[string]string{"README.md": readme}, model: &flash,
			recorded: &code.IconFound{Commit: sha(5), README: blobID(readme)}, answer: "rocket",
			want: &code.IconFound{Commit: sha(5), README: blobID(readme), Icon: "rocket", PickedBy: "deepseek/flash"}, wantAsks: 1, wantCost: 3150},
		{name: "the model's failure waits", files: map[string]string{"README.md": readme}, model: &flash, askErr: errors.New("rate limited"),
			wantAsks: 1, wantErr: true},
		{name: "a provider without its key's secret waits", files: map[string]string{"README.md": readme},
			model: &code.IconModel{Provider: "deepseek", Model: "flash"}, wantErr: true},
		{name: "a key that doesn't open waits", files: map[string]string{"README.md": readme}, model: &flash, keyErr: errors.New("sealed"),
			wantErr: true},
		{name: "the Git server's failure waits", files: map[string]string{"README.md": readme}, model: &flash, objectErr: errors.New("down"),
			wantErr: true},
	}
}

// refreshIconsCase is one case of TestRefreshIcons.
type refreshIconsCase struct {
	name      string
	files     map[string]string
	model     *code.IconModel // the organization's default model; nil for none
	recorded  *code.IconFound // what the store held before
	answer    string
	askErr    error
	keyErr    error
	objectErr error
	want      *code.IconFound // nil when nothing new was recorded
	wantAsks  int
	wantCost  agents.USD
	wantErr   bool
}

// checkRecordedIcon fails t unless the store holds what tt wants: its new icon, or what it held before.
func checkRecordedIcon(t *testing.T, tt refreshIconsCase, got code.IconFound) {
	t.Helper()
	switch {
	case tt.want == nil && tt.recorded != nil && got != *tt.recorded:
		t.Errorf("recorded %+v, want %+v kept", got, *tt.recorded)
	case tt.want == nil && tt.recorded == nil && got != (code.IconFound{}):
		t.Errorf("recorded %+v, want nothing", got)
	case tt.want != nil && got != *tt.want:
		t.Errorf("recorded %+v, want %+v", got, *tt.want)
	}
}

// checkAsked fails t unless the model was asked as tt wants, with the provider's key and the icons, and its call's
// spend was recorded against the repository.
func checkAsked(t *testing.T, tt refreshIconsCase, a *asker, spends []codetest.IconSpend, orgID, repoID uuid.UUID) {
	t.Helper()
	if len(a.asked) != tt.wantAsks {
		t.Fatalf("asked the model %d times, want %d", len(a.asked), tt.wantAsks)
	}
	if tt.wantAsks == 0 {
		return
	}
	if a.key != "sk-test" {
		t.Errorf("asked with key %q, want the provider's", a.key)
	}
	if !strings.Contains(a.asked[0], "rocket, rss, satellite") || len(a.asked[0]) > code.MaxIconREADME+4096 {
		t.Errorf("asked %d bytes, want the icons and at most %d bytes of the README", len(a.asked[0]), code.MaxIconREADME)
	}
	if tt.askErr != nil {
		return
	}
	want := codetest.IconSpend{OrgID: orgID, RepoID: repoID, Model: *tt.model, Cost: tt.wantCost,
		Usage: agents.Usage{Model: "flash", InputTokens: 1000, OutputTokens: 10}}
	if len(spends) != 1 || spends[0].Cost != want.Cost || spends[0].Usage != want.Usage || spends[0].RepoID != repoID {
		t.Errorf("recorded spend %+v, want %+v", spends, want)
	}
}

func TestRefreshIconsWithoutModels(t *testing.T) {
	f := newFixture()
	f.objects.Commit(sha(5), map[string]string{"README.md": "# Acme\n"})
	f.store.Mains = []code.IconDue{{OrgID: f.orgs.Repos[f.repo], RepoID: f.repo, Head: sha(5)}}
	if err := f.service.RefreshIcons(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(f.store.Icons) != 0 {
		t.Errorf("recorded %v, want nothing from a Service that picks no icons", f.store.Icons)
	}
}

// TestRepositoryIconsSorted holds RepositoryIcons sorted and unique, as iconAnswered's search needs, and named as
// Lucide names icons.
func TestRepositoryIconsSorted(t *testing.T) {
	for i, name := range code.RepositoryIcons {
		if i > 0 && code.RepositoryIcons[i-1] >= name {
			t.Errorf("%q comes after %q", name, code.RepositoryIcons[i-1])
		}
		if name == "" || strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
			t.Errorf("%q isn't a Lucide icon's name", name)
		}
	}
}

// TestRepositoryIconsInConsole holds RepositoryIcons to the icons the Console draws for repositories, so that every icon
// a model may pick shows.
func TestRepositoryIconsInConsole(t *testing.T) {
	src, err := os.ReadFile("../../../web/console/public/assets/lib/repository-icons.js")
	if err != nil {
		t.Fatal(err)
	}
	var drawn []string
	for _, m := range regexp.MustCompile(`(?m)^  "([a-z0-9-]+)": '`).FindAllStringSubmatch(string(src), -1) {
		drawn = append(drawn, m[1])
	}
	if !slices.Equal(drawn, code.RepositoryIcons) {
		t.Errorf("the Console draws %q, want RepositoryIcons, %q", drawn, code.RepositoryIcons)
	}
}
