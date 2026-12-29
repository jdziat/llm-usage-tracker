package usage

import (
	"strings"
	"unicode/utf8"
)

func sanitizeTerminal(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c := s[i]
		if c == 0x1b {
			i = skipESCSequence(s, i)
			continue
		}
		if c == '\r' {
			if i+1 < len(s) && s[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
			b.WriteByte(' ')
			continue
		}
		if c == '\n' || c == '\t' {
			b.WriteByte(' ')
			i++
			continue
		}
		if c < 0x20 || c == 0x7f {
			i++
			continue
		}
		if c < utf8.RuneSelf {
			b.WriteByte(c)
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			if c == 0x9b {
				i = skipCSIBody(s, i+1)
				continue
			}
			if c >= 0x80 && c <= 0x9f {
				i++
				continue
			}
			b.WriteRune(r)
			i++
			continue
		}
		if r == 0x9b {
			i = skipCSIBody(s, i+size)
			continue
		}
		if r == 0x9d {
			i = skipOSCBody(s, i+size)
			continue
		}
		if r >= 0x80 && r <= 0x9f {
			i += size
			continue
		}
		b.WriteString(s[i : i+size])
		i += size
	}
	return b.String()
}

func skipESCSequence(s string, i int) int {
	if i+1 >= len(s) {
		return i + 1
	}
	switch s[i+1] {
	case '[':
		return skipCSIBody(s, i+2)
	case ']', 'P', 'X', '^', '_':
		return skipOSCBody(s, i+2)
	default:
		j := i + 1
		for j < len(s) && s[j] >= 0x20 && s[j] <= 0x2f {
			j++
		}
		if j < len(s) && s[j] != 0x1b {
			return j + 1
		}
		return j
	}
}

func skipCSIBody(s string, i int) int {
	for i < len(s) && s[i] >= 0x30 && s[i] <= 0x3f {
		i++
	}
	for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
		i++
	}
	if i < len(s) && s[i] >= 0x40 && s[i] <= 0x7e {
		return i + 1
	}
	return i
}

func skipOSCBody(s string, i int) int {
	for i < len(s) {
		if s[i] == 0x07 {
			return i + 1
		}
		if s[i] == 0x1b {
			if i+1 < len(s) && s[i+1] == '\\' {
				return i + 2
			}
			return i
		}
		if s[i] == 0xc2 && i+1 < len(s) && s[i+1] == 0x9c {
			return i + 2
		}
		if s[i] == 0x9c {
			return i + 1
		}
		i++
	}
	return i
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max > 3 {
		return string(runes[:max-3]) + "..."
	}
	return string(runes[:max])
}
