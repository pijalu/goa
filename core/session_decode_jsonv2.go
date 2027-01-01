// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

//go:build go1.27 && goexperiment.jsonv2

package core

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"unicode/utf8"
	"unsafe"

	"github.com/pijalu/goa/internal/agentic"
)

// sessionStringArenaChunkBytes is the backing block size for decoded session
// strings. Packing strings into a few large byte blocks instead of allocating
// tens of thousands of individual string objects avoids per-string span
// refills, MADV_FREE_REUSE madvise syscalls, and GC sweep overhead during
// LoadSession.
// sessionDecodeUsesArena reports whether newSessionLineDecoder decodes strings
// through the jsonv2 arena path. Tests asserting allocation-optimization
// invariants only apply when this is true.
const sessionDecodeUsesArena = true

const sessionStringArenaChunkBytes = 2 << 20

type sessionStringArena struct {
	buf []byte
	off int
}

// reserve guarantees at least n free contiguous bytes at off in the current
// block, allocating a fresh block when full. Previously committed ranges are
// never written again.
func (a *sessionStringArena) reserve(n int) {
	if n <= 0 {
		return
	}
	if a.off+n <= len(a.buf) {
		return
	}
	size := sessionStringArenaChunkBytes
	if n > size {
		size = n + 4096
	}
	a.buf = make([]byte, size)
	a.off = 0
}

// simpleSessionEscapes maps simple JSON escape code bytes to their decoded
// byte. Zero entries mean "not a simple escape" (\uXXXX is decoded inline by
// decodeSessionUnicodeEscape; invalid escapes trigger stdlib fallback).
var simpleSessionEscapes = [256]byte{
	'"':  '"',
	'\\': '\\',
	'/':  '/',
	'b':  '\b',
	'f':  '\f',
	'n':  '\n',
	'r':  '\r',
	't':  '\t',
}

// sessionHexNibbleTable maps ASCII hex bytes to 0..15 and 0xff for non-hex.
var sessionHexNibbleTable = func() [256]byte {
	var t [256]byte
	for i := range t {
		t[i] = 0xff
	}
	for c := byte('0'); c <= '9'; c++ {
		t[c] = c - '0'
	}
	for c := byte('a'); c <= 'f'; c++ {
		t[c] = c - 'a' + 10
	}
	for c := byte('A'); c <= 'F'; c++ {
		t[c] = c - 'A' + 10
	}
	return t
}()

// parseSessionHex16 decodes four ASCII hex bytes into a uint16.
func parseSessionHex16(b []byte) (uint16, bool) {
	v0 := sessionHexNibbleTable[b[0]]
	v1 := sessionHexNibbleTable[b[1]]
	v2 := sessionHexNibbleTable[b[2]]
	v3 := sessionHexNibbleTable[b[3]]
	if (v0 | v1 | v2 | v3) > 0x0f {
		return 0, false
	}
	return uint16(v0)<<12 | uint16(v1)<<8 | uint16(v2)<<4 | uint16(v3), true
}

// decodeSessionUnicodeEscape decodes one \uXXXX escape (plus an immediately
// paired \uXXXX low surrogate when present) at src[:0], writing UTF-8 into dst
// starting at w. Lone or unpaired surrogates become U+FFFD without consuming
// following escapes, matching encoding/json DefaultOptionsV1 semantics.
// Returns the new write offset and consumed src bytes, or ok=false on invalid
// hex. Decoded UTF-8 is always shorter than the source escape (<=3 bytes per 6
// input bytes, 4 per 12), so dst[:w] capacity never overflows into a fresh alloc.
func decodeSessionUnicodeEscape(dst []byte, w int, src []byte) (newW, consumed int, ok bool) {
	if len(src) < 6 {
		return 0, 0, false
	}
	v1, ok := parseSessionHex16(src[2:6])
	if !ok {
		return 0, 0, false
	}
	r := rune(v1)
	consumed = 6
	if v1 >= 0xd800 && v1 <= 0xdfff {
		r = utf8.RuneError
		if v1 <= 0xdbff && len(src) >= 12 && src[6] == '\\' && src[7] == 'u' {
			if v2, ok := parseSessionHex16(src[8:12]); ok && v2 >= 0xdc00 && v2 <= 0xdfff {
				r = 0x10000 + (rune(v1)-0xd800)<<10 + (rune(v2) - 0xdc00)
				consumed = 12
			}
		}
	}
	out := utf8.AppendRune(dst[:w], r)
	return len(out), consumed, true
}

// decodeSessionEscape decodes one backslash escape at src (where src[0] == '\\'
// and len(src) >= 2) into dst at offset w. Returns new write offset, consumed
// source bytes and ok=false on invalid escape.
func decodeSessionEscape(dst []byte, w int, src []byte) (newW, consumed int, ok bool) {
	if src[1] == 'u' {
		return decodeSessionUnicodeEscape(dst, w, src)
	}
	esc := simpleSessionEscapes[src[1]]
	if esc == 0 {
		return 0, 0, false
	}
	dst[w] = esc
	return w + 1, 2, true
}

// unquoteString unquotes val (a complete JSON string literal whose syntax was
// already validated by jsonv2 Decoder.ReadValue) directly into free arena space
// using SIMD backslash scans and inline escape decoding. Returns ok=false
// without committing arena space only for non-string tokens, invalid escapes
// or invalid UTF-8 that need the exact stdlib fallback.
func (a *sessionStringArena) unquoteString(val []byte) (s string, ok bool) {
	n := len(val)
	if n < 2 || val[0] != '"' || val[n-1] != '"' {
		return "", false
	}
	a.reserve(n)
	start := a.off
	dst := a.buf[start : start+n : start+n]
	src := val[1 : n-1]
	w := 0
	for len(src) > 0 {
		i := bytes.IndexByte(src, '\\')
		if i < 0 {
			copy(dst[w:], src)
			w += len(src)
			break
		}
		if i+2 > len(src) {
			return "", false
		}
		copy(dst[w:w+i], src[:i])
		w += i
		nextW, used, escOK := decodeSessionEscape(dst, w, src[i:])
		if !escOK {
			return "", false
		}
		w = nextW
		src = src[i+used:]
	}
	out := dst[:w]
	if !utf8.Valid(out) {
		return "", false
	}
	a.off = start + w
	if w == 0 {
		return "", true
	}
	// GC traces string data pointers as interior pointers to the backing block.
	// off only moves forward, so committed bytes are never mutated.
	return unsafe.String(&out[0], w), true
}

// newSessionLineDecoder builds a line decoder equivalent to encoding/json.Unmarshal
// (encoding/json.Unmarshal in Go 1.27 with jsonv2 experiment IS jsonv2.Unmarshal
// with DefaultOptionsV1) except exact *string values decode into a per-load
// string arena instead of one heap string allocation per field.
//
// Named string types (EventType, Role) do NOT match UnmarshalFunc[*string]
// (castableTo requires PointerTo(t) == *string), so they keep stdlib handling. All
// arena state is local to one decoder instance, so concurrent LoadSession calls
// never share mutable buffers.
func newSessionLineDecoder() func([]byte, *agentic.OutputEvent) error {
	arena := &sessionStringArena{}
	u := jsonv2.UnmarshalFunc[*string](func(val []byte, out *string) error {
		return unmarshalSessionString(val, out, arena)
	})
	opts := []jsonv2.Options{json.DefaultOptionsV1(), jsonv2.WithUnmarshalers(u)}
	return func(line []byte, ev *agentic.OutputEvent) error {
		return jsonv2.Unmarshal(line, ev, opts...)
	}
}

func unmarshalSessionString(val []byte, out *string, arena *sessionStringArena) error {
	// MergeWithLegacySemantics (json.Unmarshal) leaves *out unchanged on null.
	if len(val) == 4 && string(val) == "null" {
		return nil
	}
	if s, ok := arena.unquoteString(val); ok {
		*out = s
		return nil
	}
	// Non-string type mismatch, invalid hex/escape, or raw invalid UTF-8: stdlib
	// handles exact U+FFFD replacement and error semantics.
	return json.Unmarshal(val, out)
}
