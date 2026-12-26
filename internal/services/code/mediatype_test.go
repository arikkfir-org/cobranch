package code

import (
	"strings"
	"testing"
)

func TestMediaTypeOf(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, content string
		truncated     bool
		want          string
	}{
		{name: "screen.png", content: "\x89PNG\x00", want: "image/png"},
		{name: "Photo.JPEG", content: "\xff\xd8\x00", want: "image/jpeg"},
		{name: "chart.svg", content: "<svg/>", want: "image/svg+xml"},
		{name: "page.html", content: "<script>", want: MediaText},
		{name: "crash.log", content: "it broke", want: MediaText},
		{name: "cut.txt", content: strings.Repeat("é", 8)[:15], truncated: true, want: MediaText},
		{name: "core", content: "\x00\x01", want: MediaBinary},
		{name: "report.pdf", content: "%PDF-1.7\x00", want: MediaBinary},
	} {
		if got := MediaTypeOf(tc.name, []byte(tc.content), tc.truncated); got != tc.want {
			t.Errorf("MediaTypeOf(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}
