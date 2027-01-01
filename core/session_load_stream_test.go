// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/pijalu/goa/internal/agentic"
)

type countingReader struct {
	r     io.Reader
	reads int
}

func (c *countingReader) Read(p []byte) (int, error) {
	c.reads++
	return c.r.Read(p)
}

const largeLineFixtureRows = 160

func buildLargeLineFixture(t *testing.T) ([]byte, string) {
	t.Helper()
	var raw bytes.Buffer
	for i := 0; i < largeLineFixtureRows; i++ {
		text := strings.Repeat(fmt.Sprintf("row-%03d-é\n", i%97), 2800) // > 200KB with escapes & UTF-8
		line := fmt.Sprintf(`{"Type":"content","Role":"assistant","Text":%s}`, mustJSONQuote(t, text))
		raw.WriteString(line)
		raw.WriteByte('\n')
	}
	// Append one line larger than the read buffer (5 MB) plus a final line with
	// no trailing newline, plus blank and invalid lines to verify seq/count rules.
	hugeText := strings.Repeat("h", 5*1024*1024+17)
	raw.WriteByte('\n')
	raw.WriteString("not json\n")
	raw.WriteString(`{"Type":"content","Text":` + mustJSONQuote(t, hugeText) + `}` + "\n")
	raw.WriteString(`{"Type":"content","Text":"tail"}`) // no newline at EOF
	return raw.Bytes(), hugeText
}

func assertLargeLineResults(t *testing.T, count int, gotSeqs []int, gotTexts []string, hugeText string) {
	t.Helper()
	// 160 JSON lines + 1 blank line (skipped: not counted in seq) + 1 invalid line
	// + 1 huge line + 1 tail line = 163 non-empty lines scanned.
	if count != 163 || len(gotSeqs) != 163 {
		t.Fatalf("count=%d len(gotSeqs)=%d, want 163 non-empty lines", count, len(gotSeqs))
	}
	if gotSeqs[0] != 1 || gotSeqs[len(gotSeqs)-1] != 163 {
		t.Fatalf("seq range [%d..%d], want [1..163]", gotSeqs[0], gotSeqs[len(gotSeqs)-1])
	}
	if len(gotTexts) != largeLineFixtureRows+2 {
		t.Fatalf("parsed %d events, want %d", len(gotTexts), largeLineFixtureRows+2)
	}
	if gotTexts[largeLineFixtureRows] != hugeText {
		t.Fatalf("5MB line not preserved intact: got len %d want %d", len(gotTexts[largeLineFixtureRows]), len(hugeText))
	}
	if gotTexts[len(gotTexts)-1] != "tail" {
		t.Fatalf("last non-newline line not preserved: %q", gotTexts[len(gotTexts)-1])
	}
}

func TestScanSessionJSONLLinesFewReadsAndLongLines(t *testing.T) {
	// Build ~32 MB of 200 KB JSON lines so a small shifting scanner buffer makes
	// hundreds of small tail refills. A large buffered line reader should issue
	// only a small number of underlying Read calls and preserve every line.
	data, hugeText := buildLargeLineFixture(t)
	cr := &countingReader{r: bytes.NewReader(data)}
	var gotTexts []string
	var gotSeqs []int
	count, err := scanSessionJSONLLines(cr, func(seq int, line []byte) bool {
		gotSeqs = append(gotSeqs, seq)
		var ev agentic.OutputEvent
		if err := json.Unmarshal(line, &ev); err == nil {
			gotTexts = append(gotTexts, ev.Text)
		}
		return true
	})
	if err != nil {
		t.Fatalf("scanSessionJSONLLines: %v", err)
	}
	assertLargeLineResults(t, count, gotSeqs, gotTexts, hugeText)
	// 38 MB read in multi-MB chunks should take far fewer than 80 underlying reads.
	// bufio.Scanner's shifting 512KB buffer on 200KB lines issues hundreds.
	if cr.reads > 80 {
		t.Fatalf("underlying Read calls = %d, want <= 80 for ~38MB stream", cr.reads)
	}
}

func TestScanSessionJSONLLinesStopsEarlyAndPropagatesError(t *testing.T) {
	data := "a\nb\nc\nd\n"
	count, err := scanSessionJSONLLines(bytes.NewReader([]byte(data)), func(seq int, line []byte) bool {
		return seq < 3
	})
	if err != nil || count != 3 {
		t.Fatalf("early stop: count=%d err=%v, want 3, nil", count, err)
	}

	// Oversized line beyond the 64MB token cap returns bufio.ErrTooLong rather than hanging.
	big := bytes.Repeat([]byte("x"), 65*1024*1024)
	_, err = scanSessionJSONLLines(bytes.NewReader(big), func(int, []byte) bool { return true })
	if err == nil {
		t.Fatal("expected error for >64MB single line")
	}
}

func TestLoadSessionAvoidsPerLineEventStructHeapEscape(t *testing.T) {
	dir := t.TempDir()
	sessDir := filepath.Join(dir, "sessions")
	if err := os.MkdirAll(sessDir, 0755); err != nil {
		t.Fatal(err)
	}
	const nLines = 4000
	var b strings.Builder
	for i := 0; i < nLines; i++ {
		fmt.Fprintf(&b, `{"Type":"content","Role":"assistant","Text":%s}`+"\n", mustJSONQuote(t, fmt.Sprintf("plain event payload %d", i)))
	}
	if err := os.WriteFile(filepath.Join(sessDir, "esc.jsonl"), []byte(b.String()), 0644); err != nil {
		t.Fatal(err)
	}
	ss := NewSessionStore(dir)

	path := filepath.Join(sessDir, "esc.jsonl")
	// Reference: decode directly into preallocated slice slots (no per-line
	// struct heap allocation). Measured in the same build mode (-race or not) so
	// the ratio is mode-independent.
	refAllocs := testing.AllocsPerRun(5, func() {
		ev := make([]agentic.OutputEvent, 0, nLines)
		_, err := scanSessionJSONLLines(mustOpenFile(t, path), func(seq int, line []byte) bool {
			ev = append(ev, agentic.OutputEvent{})
			if err := json.Unmarshal(line, &ev[len(ev)-1]); err != nil {
				ev = ev[:len(ev)-1]
			}
			return true
		})
		if err != nil || len(ev) != nLines {
			t.Fatalf("reference decode failed: %v len=%d", err, len(ev))
		}
	})
	loadAllocs := testing.AllocsPerRun(5, func() {
		evs, err := ss.LoadSession("esc")
		if err != nil || len(evs) != nLines {
			t.Fatalf("LoadSession failed: %v len=%d", err, len(evs))
		}
	})
	t.Logf("LoadSession allocs=%.1f reference slice-decode allocs=%.1f", loadAllocs, refAllocs)
	// LoadSession decoding into fresh per-line `var ev` structs pays extra
	// per-event heap allocations and copies relative to contiguous slice decode.
	if loadAllocs > refAllocs*1.08+10 {
		t.Fatalf("LoadSession allocs %.1f exceed contiguous slice-decode baseline %.1f", loadAllocs, refAllocs)
	}
}

func mustOpenFile(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func mustJSONQuote(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func writeRawSessionFixture(t *testing.T, name string, raw []byte) (*SessionStore, string) {
	t.Helper()
	dir := t.TempDir()
	sessDir := filepath.Join(dir, "sessions")
	if err := os.MkdirAll(sessDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessDir, name+".jsonl"), raw, 0644); err != nil {
		t.Fatal(err)
	}
	return NewSessionStore(dir), filepath.Join(sessDir, name+".jsonl")
}

func referenceDecodeSessionLines(t *testing.T, raw []byte) []agentic.OutputEvent {
	t.Helper()
	var out []agentic.OutputEvent
	_, err := scanSessionJSONLLines(bytes.NewReader(raw), func(_ int, line []byte) bool {
		var ev agentic.OutputEvent
		if err := json.Unmarshal(line, &ev); err == nil {
			out = append(out, ev)
		}
		return true
	})
	if err != nil {
		t.Fatalf("reference scan failed: %v", err)
	}
	return out
}

func buildStringFormsSessionRaw() []byte {
	longEscaped := strings.Repeat("segment-é\nquote-\"-backslash-\\-end ", 400) // >4KB with escapes
	var raw bytes.Buffer
	lines := []string{
		`{"Type":"content","Role":"assistant","Text":"hello plain","ToolName":"bash"}`,
		`{"Type":"content","Role":"assistant","Text":"line1\nline2\t\"q\"\\end\/slash\u00e9\uD83D\uDE00\u0022","ToolCallID":"call-1","ToolInput":"{\"a\": \"b\\nc\"}"}`,
		`{"Type":"content","Text":"héllo 世界 🚀 \u4e16\u754c","images":["data:image/png;base64,abc==","img\n1.png"]}`,
		`{"Type":"content","Text":null,"ToolName":null,"Metadata":null}`,
		`{"Type":"tool_result","ToolResult":"out\n1","Metadata":{"k\n1":"v\"1","plain":"é"}}`,
		`{"Type":"content","Text":"first","Text":"second","Text":"third"}`,
		`{"type":"content","text":"lower keys","toolname":"Read"}`,
		`{"Type":"content","Text":"ok","UnknownField":{"nested":"str"},"Extra":[1,2,3]}`,
		`{"Type":"content","Text":"\uDEAD lone | \uD800x | \ud83d\ude00 pair | \b\f\n\r\t"}`,
		`{"Type":"content","Text":""}`,
		`{"Type":"content","Text":"ab"}`,
		`{"Type":"content","Text":"\\n literal after double backslash"}`,
		`{"Type":"content","Text":"\\\\n two backslashes then n"}`,
		`{"Type":"content","Text":"\u005cn overlap u005c then n"}`,
		`{"Type":"content","Text":"\u005c\n overlap u005c then newline"}`,
		`{"Type":"content","Text":"simple \q invalid"}`,
		`{"Type":"content","Text":"slashes \/\/\/ and \b\f\r"}`,
		`{"Type":"content","Text":"backslash at end of body \\\\ tail \\t é日🚀"}`,
		`{"Type":"content","Text":"html \u003cdiv class=\"x\"\u003e\u0026\u003c/div\u003e\nnext\n"}`,
		`{"Type":"content","Text":"\uD800\u0041 and \uD800x and \uDC00 tail \uD800"}`,
		`{"Type":"content","Text":"\uD800\uD800 and \uDC00\uDC00 and \udbff\udfff"}`,
		`{"Type":"content","Text":"\u005c\u005c double escaped backslash then u \u005cu0041"}`,
		`{"Type":"content","Text":"\u0000nul\u001fctrl\u007f del\u2028 sep\u2029 end\uFFFF max"}`,
		`{"Type":"content","Text":"` + strings.Repeat("x", 256) + `"}`,
		`{"Type":"content","Text":"` + strings.Repeat("y", 257) + `"}`,
		`{"Type":"content","Text":` + mustJSONQuoteRaw(longEscaped) + `}`,
		`{"Type":"content","Text":"small after big\n"}`,
		`{"Type":"content","Text":123,"ToolName":"skip-type-mismatch"}`,
		`{"Type":"content","Text":true}`,
		`{"Type":"content","Text":`,
		`not json`,
		`{"Type":"content","Text":"last valid\n"}`,
	}
	for _, l := range lines {
		raw.WriteString(l)
		raw.WriteByte('\n')
	}
	// Raw invalid UTF-8 bytes inside quoted strings, with and without escapes.
	raw.WriteString("{\"Type\":\"content\",\"Text\":\"bad:")
	raw.Write([]byte("\xff\xfe"))
	raw.WriteString("\\nesc\",\"ToolResult\":\"also:")
	raw.Write([]byte("\x80"))
	raw.WriteString("\"}\n")
	raw.WriteString("{\"Type\":\"content\",\"Text\":\"only:")
	raw.Write([]byte("\xff"))
	raw.WriteString("\"}\n")
	return raw.Bytes()
}

func mustJSONQuoteRaw(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func TestLoadSessionStringDecodingMatchesStdlib(t *testing.T) {
	raw := buildStringFormsSessionRaw()
	ss, _ := writeRawSessionFixture(t, "strforms", raw)
	want := referenceDecodeSessionLines(t, raw)
	if len(want) < 15 {
		t.Fatalf("fixture reference decoded %d events, want >= 15 valid lines", len(want))
	}

	got, err := ss.LoadSession("strforms")
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	assertSessionEventsEqual(t, got, want)
	assertConcurrentLoadSessionMatches(t, ss, "strforms", want)
}

func assertSessionEventsEqual(t *testing.T, got, want []agentic.OutputEvent) {
	t.Helper()
	if reflect.DeepEqual(got, want) {
		return
	}
	for i := 0; i < min(len(got), len(want)); i++ {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Fatalf("event %d mismatch:\n got: %#v\nwant: %#v", i, got[i], want[i])
		}
	}
	t.Fatalf("decoded events mismatch: got %d, want %d", len(got), len(want))
}

// assertConcurrentLoadSessionMatches checks LoadSession calls are race-free and
// never corrupt each other (scratch buffers must not be shared globally).
func assertConcurrentLoadSessionMatches(t *testing.T, ss *SessionStore, name string, want []agentic.OutputEvent) {
	t.Helper()
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			evs, err := ss.LoadSession(name)
			if err != nil {
				errs <- err
				return
			}
			if !reflect.DeepEqual(evs, want) {
				errs <- fmt.Errorf("concurrent LoadSession mismatch (len=%d want %d)", len(evs), len(want))
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
}

func buildEscapedStringsSessionRaw() []byte {
	var raw bytes.Buffer
	for i := 0; i < 1000; i++ {
		fmt.Fprintf(&raw, "{\"Type\":\"tool_result\",\"Role\":\"tool\",\"Text\":%s,\"ToolName\":\"bash\",\"ToolInput\":\"{\\\"cmd\\\":\\\"echo hi %d\\\"}\",\"ToolResult\":%s,\"Metadata\":{\"k\":\"line1\\nline2\"},\"images\":[\"a\\nb\"]}\n",
			mustJSONQuoteRaw(fmt.Sprintf("output line %d with escaped \\n\n and \"quotes\" and unicode é\n", i)),
			i,
			mustJSONQuoteRaw(fmt.Sprintf("result %d\nsecond line\n", i)))
	}
	return raw.Bytes()
}

func TestLoadSessionEscapedStringsReuseUnquoteScratch(t *testing.T) {
	if !sessionDecodeUsesArena {
		t.Skip("arena unquote optimization is only active with encoding/json/v2 (session_decode_jsonv2.go)")
	}
	raw := buildEscapedStringsSessionRaw()
	ss, path := writeRawSessionFixture(t, "escaped", raw)
	const nLines = 1000

	refAllocs := testing.AllocsPerRun(5, func() {
		f := mustOpenFile(t, path)
		ev := make([]agentic.OutputEvent, 0, nLines)
		_, err := scanSessionJSONLLines(f, func(_ int, line []byte) bool {
			ev = append(ev, agentic.OutputEvent{})
			if err := json.Unmarshal(line, &ev[len(ev)-1]); err != nil {
				ev = ev[:len(ev)-1]
			}
			return true
		})
		_ = f.Close()
		if err != nil || len(ev) != nLines {
			t.Fatalf("reference decode failed: err=%v len=%d", err, len(ev))
		}
	})
	loadAllocs := testing.AllocsPerRun(5, func() {
		evs, err := ss.LoadSession("escaped")
		if err != nil || len(evs) != nLines {
			t.Fatalf("LoadSession failed: %v len=%d", err, len(evs))
		}
	})
	t.Logf("escaped fixture LoadSession allocs=%.1f stdlib ref allocs=%.1f", loadAllocs, refAllocs)
	// Every line carries multiple escaped strings; reusing an unquote scratch
	// buffer must eliminate the per-string throwaway []byte allocations.
	if loadAllocs >= refAllocs*0.80 {
		t.Fatalf("LoadSession allocs %.1f did not drop below 80%% of stdlib %.1f", loadAllocs, refAllocs)
	}
}
