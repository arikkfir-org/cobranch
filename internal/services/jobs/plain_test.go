package jobs_test

import (
	"testing"

	"cobranch.dev/internal/services/jobs"
)

func TestPlain(t *testing.T) {
	t.Parallel()
	tests := map[string]struct{ text, want string }{
		"no escapes":       {text: "No changes.\n", want: "No changes.\n"},
		"a colour":         {text: "\x1b[31m\x1b[1mError: \x1b[0mdenied\n", want: "Error: denied\n"},
		"a reset alone":    {text: "\x1b[0m", want: ""},
		"a cursor move":    {text: "a\x1b[2Kb\x1b[1;1Hc", want: "abc"},
		"a private mode":   {text: "\x1b[?25lshown\x1b[?25h", want: "shown"},
		"a window title":   {text: "\x1b]0;plan\x07done", want: "done"},
		"a title, by ST":   {text: "\x1b]0;plan\x1b\\done", want: "done"},
		"a two-byte one":   {text: "a\x1bMb", want: "ab"},
		"box drawing kept": {text: "│ Error: x\n╵\n", want: "│ Error: x\n╵\n"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := string(jobs.Plain([]byte(tt.text))); got != tt.want {
				t.Errorf("Plain(%q) = %q, want %q", tt.text, got, tt.want)
			}
		})
	}
}
