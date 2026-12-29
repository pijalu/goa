package chat

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// UTF16CursorToByteOffset converts a JS UTF-16 code-unit cursor into a byte offset in s.
// Offsets inside a UTF-16 surrogate pair (middle of an astral rune) and offsets past
// the end of s are rejected with *ActionError{Code:"invalid_cursor", Status:400}.
func UTF16CursorToByteOffset(s string, cursorUTF16 int) (int, error) {
	if cursorUTF16 < 0 {
		return 0, &ActionError{Code: "invalid_cursor", Status: 400, Message: "cursor_utf16 out of range"}
	}
	pos, units := 0, 0
	for pos < len(s) {
		if units == cursorUTF16 {
			return pos, nil
		}
		r, w := utf8.DecodeRuneInString(s[pos:])
		step := 1
		if r > 0xFFFF {
			step = 2 // astral rune is a surrogate pair (2 UTF-16 code units)
		}
		units += step
		pos += w
	}
	if units == cursorUTF16 {
		return pos, nil
	}
	return 0, &ActionError{Code: "invalid_cursor", Status: 400, Message: "cursor_utf16 splits a surrogate pair or exceeds text length"}
}

// utf16LenString returns the number of UTF-16 code units in s, matching JS .length.
func utf16LenString(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n += 1
		}
	}
	return n
}

// utf16Len is an alias of utf16LenString used by op builders.
func utf16Len(s string) int { return utf16LenString(s) }

// cleanPlainText strips ANSI escape sequences and control runes and truncates
// to maxRunes runes (when maxRunes > 0) for safe plain-text notice/bye payloads.
func cleanPlainText(s string, maxRunes int) string {
	s = stripANSISequences(s)
	out := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	out = strings.TrimSpace(out)
	if maxRunes > 0 {
		r := []rune(out)
		if len(r) > maxRunes {
			out = string(r[:maxRunes])
		}
	}
	return out
}

func stripANSISequences(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != 0x1b {
			b.WriteByte(s[i])
			i++
			continue
		}
		i = skipEscapeSequence(s, i)
	}
	return b.String()
}

func skipEscapeSequence(s string, i int) int {
	if i+1 >= len(s) {
		return len(s)
	}
	next := s[i+1]
	switch next {
	case '[':
		return skipCSISequence(s, i+2)
	case ']':
		return skipOSCEscapeSequence(s, i+2)
	default:
		return i + 2
	}
}

func skipCSISequence(s string, j int) int {
	for j < len(s) {
		c := s[j]
		j++
		if c >= 0x40 && c <= 0x7e {
			break
		}
	}
	return j
}

func skipOSCEscapeSequence(s string, j int) int {
	for j < len(s) {
		if s[j] == 0x07 {
			return j + 1
		}
		if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
			return j + 2
		}
		j++
	}
	return len(s)
}
