# TermEmulator corrupts multi-byte UTF-8 runes split across Process chunks

**Observed.** Feeding terminal output into `tui.TermEmulator.Process` in chunks
that split a multi-byte UTF-8 rune (for example the 3-byte box-drawing `─`/`╯`/`│`
or braille spinner `⠋` across two PTY `Read` boundaries) corrupted screen cells
and shifted the rest of the row by one or more columns. Found by the real
`goa server` + real `goa attach` PTY parity gate: box-border rows ended with
stray `─`/`t` after `╯` and separator rows showed 99 `─` with an empty last
column, while replaying the exact captured raw PTY byte stream in one
`Process(string)` call produced the exact expected 100-column rows.

**Expected.** `TermEmulator.Process` is a streaming byte parser: it already
holds incomplete escape sequences (`escBuf`) across calls, and must likewise
decode any arbitrary chunking of a byte stream — down to byte-by-byte — into
the exact same screen cells, cursor position and native scrollback as a single
`Process` call with the full byte stream.

**Review.** `TermEmulator.Process` (`tui/term_emulator.go`) only retained
unterminated escape tails in `escBuf`. Non-ASCII printable bytes went straight
to `writeByte` → `writePrintable`, which slices `s[i:]` and extracts a grapheme
cluster from the bytes currently in that one call. When a 3-byte UTF-8 lead byte
(such as `0xe2` of `─`) was the last byte of a chunk, `writePrintable` processed
the incomplete byte immediately (writing `â` into one cell and advancing
`e.col` by 1), and the following chunk's two UTF-8 continuation bytes (`0x94`,
`0x80`) were treated as C1 control bytes and discarded. The net effect was one
extra cell advance with garbage text per split rune — shifting borders and
leaving stale characters at the right margin. Byte-by-byte replay of
`tui.NewTermEmulator` reproduced this deterministically, and a 2-chunk split at
byte offset 7 of a box-drawing line failed on unit test before the fix.

**Fix plan.**
- Add `u8Buf []byte` carry buffer on `TermEmulator` next to `escBuf`.
- At the start of `Process` (after oversized control-string discard handling,
  alongside `escBuf` resume), prepend `u8Buf` to the incoming string and reset
  `u8Buf` to length 0 so held bytes are consumed in stream order.
- In the printable `default` branch, call `holdPartialUTF8(s[i:])`: when the
  leading byte is non-ASCII (`>= utf8.RuneSelf`) and
  `!utf8.FullRuneInString(rem)` (a valid but incomplete UTF-8 prefix at the end
  of the chunk), copy `rem` (at most 3 bytes) into `u8Buf` and return early.
  ASCII bytes, complete UTF-8 sequences and invalid lead bytes still flow
  straight to `writeByte` without delay; `u8Buf` and `escBuf` never both hold
  data at return of one `Process` call.
- Clear `u8Buf` in `TermEmulator.Reset` (`tui/term_cells.go`) so terminal reset
  never replays stale partial bytes.

**Tests.**
- New `tui/term_emulator_utf8_chunk_test.go`:
  `TestTermEmulatorBuffersPartialUTF8AcrossProcessChunks` — 2-chunk splits at
  every byte boundary of a script mixing box-drawing runs, arrows, braille
  spinner glyphs, CJK and 4-byte emoji, plus byte-by-byte feeding and a 3-way
  split of a 4-byte emoji; asserts per-cell `CellAttrs` equality and cursor
  position against whole-string `Process`. Verified RED before the fix
  (`split at byte 7: row 0 col 29 want {Text:─ ...} got {Text: ...}`) and GREEN
  after.

**Validation.**
- `go test -count=1 -timeout 60s -run 'TestTermEmulatorBuffersPartialUTF8AcrossProcessChunks' -v ./tui`
  → `--- PASS` (after failing RED on unfixed code with the exact cell shift).
- `go test -count=1 -timeout 180s ./tui` → `ok github.com/pijalu/goa/tui 10.854s`.
- `go test -count=1 -timeout 120s ./internal/webui` →
  `ok github.com/pijalu/goa/internal/webui 13.805s`.
- `go vet ./tui` → exit 0; `gocyclo -over 12 tui/term_emulator.go tui/term_cells.go`
  → 0 warnings; `gocognit -over 15 tui/term_emulator.go tui/term_cells.go` → 0 warnings.
- Real PTY filmstrip replay check: captured a real `goa attach` process's raw
  PTY byte stream (63,294 bytes of real TUI box borders, spinners and status
  bars). Decoded with `TermEmulator` whole-stream vs chunked at step sizes
  `1`, `7`, `512` and `8192` bytes: all four chunkings produced
  `cellsIdentical=true` on every cell of all 30 rows and identical 146-row
  native scrollback (`step=1/7/512/8192 bytes=63294 cellsIdentical=true sbRows=146`).
  With this fix in place, the real `goa server` + real `goa attach` PTY gate's
  initial attach, first streaming turn and second scrolling turn all matched
  the server's cell grid and native scrollback exactly.

**Resolution.** Added a small incomplete-UTF-8 carry buffer (`u8Buf`) to
`TermEmulator` that mirrors the existing `escBuf` streaming contract for escape
sequences: a trailing valid-but-incomplete UTF-8 sequence is held back on return
from `Process` and prepended on the next call, so multi-byte runes split at
arbitrary read boundaries decode as one grapheme cell instead of corrupting the
row. `Reset` clears the carry buffer.

Tests:
- `tui/term_emulator_utf8_chunk_test.go` (`TestTermEmulatorBuffersPartialUTF8AcrossProcessChunks`, `assertSplitUTF8Parity` — new).
