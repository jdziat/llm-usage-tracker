package usage

import (
	"testing"
	"unicode/utf8"
)

func TestSanitizeTerminal(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "plain ascii",
			in:   "claude-sonnet-4-6",
			want: "claude-sonnet-4-6",
		},
		{
			name: "ansi csi color and cursor",
			in:   "\x1b[31mred\x1b[0m\x1b[2J\x1b[Hok",
			want: "redok",
		},
		{
			name: "osc 52 bel terminated",
			in:   "prefix\x1b]52;c;cHduZWQ=\x07suffix",
			want: "prefixsuffix",
		},
		{
			name: "osc 52 st terminated",
			in:   "prefix\x1b]52;c;cHduZWQ=\x1b\\suffix",
			want: "prefixsuffix",
		},
		{
			name: "two byte esc sequence",
			in:   "\x1bcreset\x1b(Btext",
			want: "resettext",
		},
		{
			name: "c1 unicode csi",
			in:   "\u009b31mred\u009b0m",
			want: "red",
		},
		{
			name: "c1 raw byte csi",
			in:   "\x9b31mred\x9b0m",
			want: "red",
		},
		{
			name: "c0 and c1 controls stripped",
			in:   "a\x00\x07\x08\x7f\u0085\u009fb",
			want: "ab",
		},
		{
			name: "crlf lf cr tab replaced with spaces",
			in:   "a\r\nb\nc\rd\te",
			want: "a b c d e",
		},
		{
			name: "utf8 preserved",
			in:   "日本語 café",
			want: "日本語 café",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sanitizeTerminal(tc.in); got != tc.want {
				t.Fatalf("sanitizeTerminal(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestTruncateRunes(t *testing.T) {
	cases := []struct {
		name string
		in   string
		max  int
		want string
	}{
		{name: "zero max", in: "hello", max: 0, want: ""},
		{name: "negative max", in: "hello", max: -2, want: ""},
		{name: "fits exactly", in: "hello", max: 5, want: "hello"},
		{name: "shorter than max", in: "hi", max: 5, want: "hi"},
		{name: "ascii ellipsis", in: "abcdefgh", max: 6, want: "abc..."},
		{name: "small max no ellipsis", in: "abcdef", max: 3, want: "abc"},
		{name: "multibyte utf8 ellipsis", in: "日本語テスト", max: 5, want: "日本..."},
		{name: "multibyte utf8 small max", in: "日本語テスト", max: 2, want: "日本"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := truncateRunes(tc.in, tc.max)
			if got != tc.want {
				t.Fatalf("truncateRunes(%q, %d) = %q, want %q", tc.in, tc.max, got, tc.want)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("truncateRunes(%q, %d) produced invalid UTF-8: %q", tc.in, tc.max, got)
			}
		})
	}
}
