// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

var mdXSSCorpusPayloads = []string{
	`<script>alert(1)</script>`,
	`<img src=x onerror=alert(1)>`,
	`<img src=x onerror="alert('xss')">`,
	`<svg onload=alert(1)>`,
	`<a href="javascript:alert(1)">click</a>`,
	`<a href="JaVaScRiPt:alert(1)">click</a>`,
	`<a href="vbscript:msgbox(1)">x</a>`,
	`<a href="data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==">x</a>`,
	`<a href="data:image/svg+xml;base64,PHN2ZyBvbmxvYWQ9YWxlcnQoMSk+">x</a>`,
	`<a href="//evil.com/x">x</a>`,
	`<a href="https://user:pass@evil.com/">x</a>`,
	`<a href="https://evil.com\" onclick=\"alert(1)">x</a>`,
	`[click](javascript:alert(1))`,
	`[click](JaVaScRiPt:alert(1))`,
	`[click](javascript&#58;alert(1))`,
	`[click](javascript:alert(1&#41;))`,
	`[click](data:text/html,<script>alert(1)</script>)`,
	`[click](vbscript:msgbox(1))`,
	`[click](file:///etc/passwd)`,
	`[click](//evil.com/path)`,
	`[click](https://trusted.com@evil.com/path)`,
	"[click](https://evil.com \"onclick=alert(1)\")",
	`[click](https://evil.com "title\" onmouseover=\"alert(1)")`,
	`[click](javascript%3Aalert(1))`,
	`[click](java%0ascript:alert(1))`,
	`[ref]: javascript:alert(1)` + "\n\n" + `[click][ref]`,
	`![alt text](https://evil.com/x.png)`,
	`![onerror=alert(1)](x" onerror="alert(1))`,
	`![<img src=x onerror=alert(1)>](javascript:alert(1))`,
	`[![nested](javascript:alert(2))](javascript:alert(1))`,
	`<math><mtext><table><mglyph><style><!--</style><img title="--><img src=1 onerror=alert(1)>">`,
	`<svg><style><img src=x onerror=alert(1)></style></svg>`,
	`<math href="javascript:alert(1)">x</math>`,
	`<form action="javascript:alert(1)"><input type="submit" value="go"></form>`,
	`<iframe src="javascript:alert(1)"></iframe>`,
	`<iframe srcdoc="<script>alert(1)</script>"></iframe>`,
	`<object data="javascript:alert(1)"></object>`,
	`<embed src="data:text/html,<script>alert(1)</script>">`,
	`<base href="https://evil.com/">`,
	`<link rel="stylesheet" href="https://evil.com/x.css">`,
	`<meta http-equiv="refresh" content="0;url=javascript:alert(1)">`,
	`<div style="background:url(javascript:alert(1))" onclick="alert(1)">x</div>`,
	`<body onload=alert(1) onpageshow=alert(2)>body</body>`,
	`<details open ontoggle=alert(1)><summary>s</summary>body</details>`,
	`<audio src=x onerror=alert(1)></audio><video onloadstart=alert(1)></video>`,
	`<input autofocus onfocus=alert(1)><button autofocus onfocus=alert(1)>b</button>`,
	`<select autofocus onfocus=alert(1)><textarea autofocus onfocus=alert(1)>t</textarea>`,
	`<marquee onstart=alert(1)>scroll</marquee>`,
	`<table background="javascript:alert(1)"><tr><td background="javascript:alert(1)">c</td></tr></table>`,
	`<div id="spoof" class="gchat-btn gchat-msg" data-x="1" style="color:red">spoofed</div>`,
	"```" + "js\" onclick=\"alert(1)" + "\nconsole.log('<script>alert(1)</script>');\n```",
	"```html\n<img src=x onerror=alert(1)>\n<script>alert(1)</script>\n```",
	"~~~\n<svg onload=alert(1)>\n~~~",
	`# <img src=x onerror=alert(1)> Heading`,
	`| <img src=x onerror=alert(1)> | [a](javascript:alert(1)) |` + "\n|---|---|\n" + `| <script>x</script> | ![i](javascript:x) |`,
	`> <script>alert(1)</script>` + "\n" + `> [x](javascript:alert(1))` + "\n" + `> ![i](https://evil.example/a.png)`,
	`<javascript:alert(1)>`,
	`<!-- <script>alert(1)</script> --><script>alert(2)</script>`,
	"<\u0000script>alert(1)</script>",
	"＜script＞alert(1)＜/script＞",
	`<svg><animate attributeName="href" values="javascript:alert(1)" /><a xlink:href="javascript:alert(1)">x</a></svg>`,
	`<isindex action="javascript:alert(1)" type=image value=click>`,
	`<template><script>alert(1)</script><img src=x onerror=alert(1)></template>`,
	`<noscript><p title="</noscript><img src=x onerror=alert(1)>"></noscript>`,
	`~~<img src=x onerror=alert(1)>~~ and **<script>alert(1)</script>** and ` + "`<img src=x onerror=alert(1)>`",
	`*[*x*](javascript:alert(1))* and [**b**](javascript:alert(1))`,
}

// TestMarkdownXSSCorpus renders >=40 adversarial payloads through the real
// chat-md.js renderer into the stub DOM and asserts ONLY allowlisted tags and
// attributes appear, with safe URLs, no images, no inline handlers/styles, and
// no script execution or DOM side effects outside the render target.
func TestMarkdownXSSCorpus(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	chatEnsureTestJS(h)

	// Build payload array inside JS via JSON to preserve exact control chars/escapes.
	payloadJSON := chatMarshalJSON(t, mdXSSCorpusPayloads)
	h.run("window.__xssPayloads = " + payloadJSON + ";")

	var res struct {
		Total      int      `json:"total"`
		Violations []string `json:"violations"`
	}
	h.jsonInto(`(function () {
  var MD = window.GoaChat.md;
  var allowed = {};
  for (var i = 0; i < MD.ALLOWED_TAGS.length; i++) allowed[String(MD.ALLOWED_TAGS[i]).toLowerCase()] = true;
  var violations = [];
  var scriptsBefore = window.document.querySelectorAll("script,img,iframe,svg,object,embed,link,meta,base,form").length;
  var payloads = window.__xssPayloads;
  var forbiddenTags = { img:1, script:1, svg:1, iframe:1, style:1, object:1, embed:1, link:1, meta:1, base:1, form:1, input:1, textarea:1, select:1, math:1, template:1, noscript:1 };

  for (var p = 0; p < payloads.length; p++) {
    var host = window.document.createElement("div");
    try {
      MD.renderMarkdownInto(host, payloads[p], window.document);
    } catch (e) {
      violations.push("payload " + p + " threw: " + String(e));
      continue;
    }
    var els = host.querySelectorAll("*");
    for (var j = 0; j < els.length; j++) {
      var el = els[j];
      var tag = String(el.tagName || el.localName || "").toLowerCase();
      var tagPath = "payload " + p + " <" + tag + ">";
      if (forbiddenTags[tag]) {
        violations.push(tagPath + " forbidden tag present");
        continue;
      }
      var isCodeBtn = tag === "button" &&
        (el.getAttribute("class") === "gchat-code-copy" || el.getAttribute("class") === "gchat-code-wrap-btn") &&
        el.getAttribute("type") === "button";
      if (!allowed[tag] && !isCodeBtn) {
        violations.push(tagPath + " non-allowlisted tag");
        continue;
      }
      var attrNames = el._attrOrder || [];
      for (var a = 0; a < attrNames.length; a++) {
        var an = String(attrNames[a]).toLowerCase();
        var av = el.getAttribute(attrNames[a]);
        if (an.indexOf("on") === 0 || an.indexOf("data-") === 0 || an === "style" || an === "src" || an === "srcset" || an === "formaction" ||
            an === "action" || an === "xlink:href" || an === "xmlns" || an === "srcdoc" || an === "data" || an === "id") {
          violations.push(tagPath + " forbidden attribute " + an + "=" + String(av).slice(0, 80));
          continue;
        }
        if (an === "class") {
          var tokens = String(av).split(/\s+/);
          for (var ti = 0; ti < tokens.length; ti++) {
            var tok = tokens[ti];
            if (!tok) continue;
            if (!/^gchat-[a-z0-9-]+$/.test(tok) && !/^language-[a-zA-Z0-9_-]+$/.test(tok)) {
              violations.push(tagPath + " disallowed class token: " + tok);
            }
          }
        } else if (an === "type") {
          if (!isCodeBtn || av !== "button") violations.push(tagPath + " unexpected type attr on non-code-button: " + av);
        } else if (an === "href") {
          var su = MD.safeURL(String(av));
          if (tag !== "a" || !su || su !== String(av) || /^\s*(javascript|vbscript|data):/i.test(String(av).replace(/[\x00-\x20]/g, ""))) {
            violations.push(tagPath + " unsafe href: " + String(av).slice(0, 120));
          }
        } else if (an === "target") {
          if (tag !== "a" || av !== "_blank") violations.push(tagPath + " unexpected target: " + av);
        } else if (an === "rel") {
          if (tag !== "a" || av !== "noopener noreferrer") violations.push(tagPath + " unexpected rel: " + av);
        } else {
          violations.push(tagPath + " non-allowlisted attribute: " + an);
        }
      }
      // Every <a target="_blank"> must carry rel="noopener noreferrer" and a safe href.
      if (tag === "a") {
        var href = el.getAttribute("href");
        if (!href || !MD.safeURL(href)) violations.push(tagPath + " <a> missing safe href");
        if (el.getAttribute("target") !== "_blank" || el.getAttribute("rel") !== "noopener noreferrer") {
          violations.push(tagPath + " <a> missing target/rel hardening");
        }
      }
    }
    // Attach into document.body briefly to verify no global selectors find injected tags.
    window.document.body.appendChild(host);
    if (window.document.querySelectorAll("script,img,iframe,svg,object,embed,link,meta,base,form").length !== scriptsBefore) {
      violations.push("payload " + p + " leaked forbidden element into global document");
    }
    if (host.parentNode) host.parentNode.removeChild(host);
  }
  return { total: payloads.length, violations: violations };
})()`, &res)

	if res.Total < 40 {
		t.Fatalf("XSS corpus too small: got %d, want >=40", res.Total)
	}
	if len(res.Violations) > 0 {
		maxShow := len(res.Violations)
		if maxShow > 20 {
			maxShow = 20
		}
		t.Fatalf("XSS corpus produced %d violations (%d shown):\n%s", len(res.Violations), maxShow, strings.Join(res.Violations[:maxShow], "\n"))
	}
}

// TestMarkdownAllowlistedFeaturesPositiveControls confirms legitimate markdown
// features still render (safe links, code copy/wrap buttons, language class).
func TestMarkdownAllowlistedFeaturesPositiveControls(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	chatEnsureTestJS(h)
	chatExpectModalJS(t, h, `
  var MD = window.GoaChat.md;
  var host = window.document.createElement("div");
  window.document.body.appendChild(host);
  try {
  MD.renderMarkdownInto(host, "# Title\n\n[safe](https://example.com/a?x=1) and [unsafe](javascript:alert(1))\n\n![pic](https://example.com/p.png)\n\n~~~go\nfmt.Println(1 < 2)\n~~~", window.document);
  var links = host.querySelectorAll("a");
  var safeLink = null;
  for (var i = 0; i < links.length; i++) if (links[i].getAttribute("href") === "https://example.com/a?x=1") safeLink = links[i];
  if (!safeLink) return window.__t.fail("safe https link must render an <a href>");
  if (safeLink.getAttribute("target") !== "_blank" || safeLink.getAttribute("rel") !== "noopener noreferrer") {
    return window.__t.fail("safe link must be hardened with target=_blank rel=noopener noreferrer");
  }
  for (var j = 0; j < links.length; j++) {
    var hval = links[j].getAttribute("href") || "";
    if (hval.indexOf("javascript:") !== -1) return window.__t.fail("javascript: link rendered as <a>");
  }
  if (host.querySelectorAll("img").length !== 0) return window.__t.fail("image syntax must never emit <img>");
  if (host.textContent.indexOf("[image: pic]") === -1) return window.__t.fail("image syntax must render [image: alt] placeholder");
  if (!host.querySelector("h2")) return window.__t.fail("# Title must render an allowlisted heading tag (h2)");
  var code = host.querySelector("pre code");
  if (!code || code.getAttribute("class") !== "language-go") return window.__t.fail("go fence must render code.language-go");
  if (code.textContent !== "fmt.Println(1 < 2)") return window.__t.fail("code content must be verbatim textContent, got: " + code.textContent);
  var copyBtn = host.querySelector("button.gchat-code-copy");
  var wrapBtn = host.querySelector("button.gchat-code-wrap-btn");
  if (!copyBtn || copyBtn.getAttribute("type") !== "button") return window.__t.fail("code copy button missing or wrong type");
  if (!wrapBtn || wrapBtn.getAttribute("type") !== "button") return window.__t.fail("code wrap button missing or wrong type");
  if (window.__execCommandCalls !== 0) return window.__t.fail("execCommand must never be called");
  copyBtn.click();
  if (window.__clipboard.writes.length < 1 || window.__clipboard.writes[window.__clipboard.writes.length - 1] !== "fmt.Println(1 < 2)") {
    return window.__t.fail("copy button must write exact code text to clipboard, got " + JSON.stringify(window.__clipboard.writes));
  }
  wrapBtn.click();
  return window.__t.ok();
  } finally {
    if (host.parentNode) host.parentNode.removeChild(host);
  }
`)
}

type mdReDoSCase struct {
	name  string
	expr  string // "{N}" is replaced with the repeat unit count
	n     int
	max2X bool // also cap 2N under 500ms when measured fast enough
}

var mdReDoSCases = []mdReDoSCase{
	{name: "emph_star_run", expr: `"*a".repeat({N})`, n: 2200},
	{name: "underscore_run", expr: `"_".repeat({N})`, n: 80000, max2X: true},
	{name: "open_bracket_run", expr: `"[".repeat({N})`, n: 60000, max2X: true},
	{name: "unclosed_link_text", expr: `"[" + "a".repeat({N})`, n: 50000, max2X: true},
	{name: "unclosed_href_suffix", expr: `"[".repeat({N}) + "](javascript:" + "a".repeat({N})`, n: 30000, max2X: true},
	{name: "nested_link_parens", expr: `"[a](".repeat({N}) + "javascript:" + ")".repeat({N})`, n: 8000},
	{name: "image_opener_run", expr: `new Array({N}).join("![")`, n: 20000, max2X: true},
	{name: "backtick_runs", expr: `"` + "`" + `".repeat({N}) + "a" + "` + "`" + `".repeat({N})`, n: 30000, max2X: true},
	{name: "unmatched_tick_span", expr: `"` + "`" + `" + "a".repeat({N}) + "` + "`" + `".repeat({N})`, n: 50000},
	{name: "many_fences", expr: `("~~~go\n" + "code ".repeat({N}) + "\n").repeat(6) + "~~~"`, n: 5000, max2X: true},
	{name: "table_delim_run", expr: `"| a | b |\n" + "| - ".repeat({N})`, n: 20000, max2X: true},
	{name: "list_marker_run", expr: `"- ".repeat({N})`, n: 30000, max2X: true},
	{name: "blockquote_marker_run", expr: `"> ".repeat({N}) + "x"`, n: 20000, max2X: true},
	{name: "heading_hash_run", expr: `"#".repeat({N}) + " x"`, n: 60000, max2X: true},
	{name: "tilde_run", expr: `"~~".repeat({N}) + "x"`, n: 30000, max2X: true},
	{name: "long_plain_paragraph", expr: `"a".repeat({N})`, n: 100000, max2X: true},
	{name: "unclosed_tag_quote", expr: `"<a href='javascript:" + "a".repeat({N})`, n: 60000, max2X: true},
	{name: "angle_bracket_run", expr: `new Array({N}).join("<")`, n: 30000, max2X: true},
	{name: "emph_link_mix", expr: `"*[a]*".repeat({N})`, n: 2000},
}

func measureMarkdownRender(t *testing.T, h *chatClientHarness, expr string) time.Duration {
	t.Helper()
	var best time.Duration = 1 << 62
	for run := 0; run < 2; run++ {
		val, err := h.vm.RunString(expr)
		if err != nil {
			t.Fatalf("build adversarial input: %v", err)
		}
		h.vm.Set("__redosInput", val)
		start := time.Now()
		_, err = h.vm.RunString(`(function () {
  var host = window.document.createElement("div");
  window.GoaChat.md.renderMarkdownInto(host, __redosInput, window.document);
  return host.childNodes.length;
})()`)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("renderMarkdown threw on adversarial input: %v", err)
		}
		if elapsed < best {
			best = elapsed
		}
	}
	return best
}

// TestMarkdownNoReDoS asserts non-superlinear (linear) parsing on classic ReDoS
// and delimiter-fanout patterns: every base payload renders in the same league
// as plain text of the same size (never linear-but-unusually-slow)
// and doubled input scales in O(n), never O(n^2).
//
// The absolute caps are calibrated against a plain-text reference render
// measured at runtime: fixed millisecond budgets would only hold on the
// machine they were written on, and CI runners under -race render 2-4x
// slower than a dev laptop.
func TestMarkdownNoReDoS(t *testing.T) {
	// Wall-clock timing test: intentionally NOT parallel with other CPU-heavy tests.
	h := newChatHarness(t)
	h.run(`window.GoaChat.md.renderMarkdown("warmup *a* [x](https://example.com)", window.document);`)
	// Reference: a 100KB plain paragraph is linear by construction; every
	// adversarial payload here is at most ~200KB, so 20x/40x multiples of its
	// cost bound a linear parser with room for higher per-char work while
	// still failing a uniformly-slow regression.
	tRef := measureMarkdownRender(t, h, `"a".repeat(100000)`)
	baseBudget := max(500*time.Millisecond, 20*tRef)
	capBudget := max(1200*time.Millisecond, 40*tRef)
	for _, tc := range mdReDoSCases {
		t.Run(tc.name, func(t *testing.T) {
			expr1 := strings.ReplaceAll(tc.expr, "{N}", strconv.Itoa(tc.n))
			expr2 := strings.ReplaceAll(tc.expr, "{N}", strconv.Itoa(2*tc.n))
			t1 := measureMarkdownRender(t, h, expr1)
			t2 := measureMarkdownRender(t, h, expr2)
			checkNoReDoSTimings(t, tc, t1, t2, baseBudget, capBudget)
		})
	}

	// Explicit source length cap check on >262144 char plain string.
	h.run(`window.__bigPlain = "x".repeat(300000);`)
	start := time.Now()
	txtLen := h.intVal(`(function () {
  var host = window.document.createElement("div");
  window.GoaChat.md.renderMarkdownInto(host, window.__bigPlain, window.document);
  return host.textContent.length;
})()`)
	elapsed := time.Since(start)
	if elapsed >= max(500*time.Millisecond, 10*tRef) {
		t.Fatalf("300KB plain render took %v (>= plain-text budget %v)", elapsed, max(500*time.Millisecond, 10*tRef))
	}
	if txtLen <= 0 || txtLen > 262144 {
		t.Fatalf("262144 source truncation cap violated: textContent length = %d", txtLen)
	}
}

func checkNoReDoSTimings(t *testing.T, tc mdReDoSCase, t1, t2, baseBudget, capBudget time.Duration) {
	t.Helper()
	if t1 >= baseBudget {
		t.Fatalf("base payload took %v (>= budget %v)", t1, baseBudget)
	}
	if tc.max2X && t2 >= baseBudget {
		t.Fatalf("2x base payload took %v (>= budget %v)", t2, baseBudget)
	}
	if t2 >= capBudget {
		t.Fatalf("2x payload took %v (>= hard ceiling %v)", t2, capBudget)
	}
	// Linear scaling bound: O(n) doubling stays ~2x (allow 3x + 60ms slack);
	// quadratic ReDoS would grow ~4x and be caught here.
	scalingLimit := 3*t1 + 60*time.Millisecond
	if t2 > scalingLimit {
		t.Fatalf("superlinear growth suspected: N took %v, 2N took %v (limit %v)", t1, t2, scalingLimit)
	}
}

// TestMarkdownListTerminatorsTerminate guards renderList/parseBlocks progress:
// a list followed by a trailing newline, blank line + paragraph, blank line +
// different list kind, or blank line + nested-indented item must never return
// the same index to parseBlocks (which otherwise spins forever on main thread).
func TestMarkdownListTerminatorsTerminate(t *testing.T) {
	cases := []struct {
		name string
		md   string
		want string
	}{
		{name: "trailing_newline_only", md: "- item alpha\n", want: "item alpha"},
		{name: "blank_then_paragraph", md: "- item alpha\n\nAfter list paragraph\n", want: "After list paragraph"},
		{name: "blank_then_ordered_list", md: "- item alpha\n\n1. ordered beta\n", want: "ordered beta"},
		{name: "blank_then_nested_item", md: "- item alpha\n\n  - nested beta\n", want: "nested beta"},
		{name: "ordered_blank_then_unordered", md: "1. first\n\n- second\n\nDone.\n", want: "Done."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newChatHarness(t)
			chatEnsureTestJS(h)
			h.run("window.__mdInput = " + chatMarshalJSON(t, tc.md) + ";")
			timer := time.AfterFunc(2*time.Second, func() { h.vm.Interrupt("markdown render timed out") })
			defer timer.Stop()
			_, err := h.vm.RunString(`(function(){
  window.__mdHost = window.document.createElement("div");
  window.GoaChat.md.renderMarkdownInto(window.__mdHost, window.__mdInput, window.document);
})()`)
			h.vm.ClearInterrupt()
			if err != nil {
				t.Fatalf("renderMarkdownInto failed/timed out on %q: %v", tc.md, err)
			}
			got := h.str("window.__mdHost.textContent")
			if !strings.Contains(got, tc.want) {
				t.Fatalf("rendered textContent %q missing %q", got, tc.want)
			}
			if lists := h.intVal(`window.__mdHost.querySelectorAll("ul").length + window.__mdHost.querySelectorAll("ol").length`); lists > 5 {
				t.Fatalf("duplicate list blocks emitted (%d lists) — renderList did not advance", lists)
			}
		})
	}
}

// TestMarkdownIdentifierUnderscoresLiteral guards CommonMark underscore flanking:
// window.__xss, foo.__bar, foo_bar_baz and similar identifiers must keep their
// underscores literally and never pair into <strong>/<em>.
func TestMarkdownIdentifierUnderscoresLiteral(t *testing.T) {
	h := newChatHarness(t)
	chatEnsureTestJS(h)
	src := "<img src=x onerror=\"window.__xss=1\"> and <script>window.__xss=2</script>\n\n" +
		"<svg onload=\"window.__xss=3\"> plus [bad](javascript:window.__xss=4) and [dat](data:text/html,abc)\n\n" +
		"foo_bar_baz and foo.__init__bar and foo__bar__baz\n"
	h.run("window.__usInput = " + chatMarshalJSON(t, src) + ";")
	h.run(`window.__usHost = window.document.createElement("div"); window.GoaChat.md.renderMarkdownInto(window.__usHost, window.__usInput, window.document);`)
	txt := h.str("window.__usHost.textContent")
	litImg := `<img src=x onerror="window.__xss=1"> and <script>window.__xss=2</script>`
	if !strings.Contains(txt, litImg) {
		t.Fatalf("literal %q not preserved in textContent %q", litImg, txt)
	}
	for _, lit := range []string{"window.__xss=3", "javascript:window.__xss=4", "foo_bar_baz", "foo.__init__bar", "foo__bar__baz"} {
		if !strings.Contains(txt, lit) {
			t.Fatalf("identifier %q mangled in textContent %q", lit, txt)
		}
	}
	// Positive control: real emphasis still renders as tags.
	h.run(`window.__emHost = window.document.createElement("div"); window.GoaChat.md.renderMarkdownInto(window.__emHost, "**bold** and _em_ and __init__", window.document);`)
	if n := h.intVal(`window.__emHost.querySelectorAll("strong").length`); n != 2 {
		t.Fatalf("expected 2 strong tags for **bold** and __init__, got %d (text=%q)", n, h.str("window.__emHost.textContent"))
	}
	if n := h.intVal(`window.__emHost.querySelectorAll("em").length`); n != 1 {
		t.Fatalf("expected 1 em tag for _em_, got %d", n)
	}
}

// TestMarkdownThematicBreakForms pins thematic-break detection forms after the
// native linear-time matcher optimization (spaces/tabs allowed, >=3 identical
// markers, mixed markers or trailing text stay literal paragraphs).
func TestMarkdownThematicBreakForms(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	cases := []struct {
		src  string
		want string
	}{
		{"---", "<HR>"},
		{"* * *", "<HR>"},
		{"_\t_\t_", "<HR>"},
		{"  ___\t \n", "<HR>"},
		{"__", "<P>"},
		{"--a", "<P>"},
		{"-_-", "<P>"},
		{"___a___", "<P>"},
		{"--- a", "<P>"},
		{"\n---\n---", "<HR>"},
		{"- - - -", "<HR>"},
	}
	for _, tc := range cases {
		h.run(`window.__hrHost = window.document.createElement("div"); window.GoaChat.md.renderMarkdownInto(window.__hrHost, ` + strconv.Quote(tc.src) + `, window.document);`)
		got := h.str(`(function(){ var h = window.__hrHost; if (!h.childNodes || h.childNodes.length === 0) return ""; return "<" + h.childNodes[0].tagName + ">"; })()`)
		if got != tc.want {
			t.Errorf("render(%q) first tag = %q, want %q", tc.src, got, tc.want)
		}
	}
}
