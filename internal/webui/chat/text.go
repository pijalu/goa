package chat

import (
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
