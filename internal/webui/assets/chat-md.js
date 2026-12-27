/* Goa Native Chat — markdown fragment builder and shared hooks (ES2018, zero deps). */
(function () {
  "use strict";

  var G = (window.GoaChat = window.GoaChat || {});

  // Shared deterministic hooks. Initialized once here because chat-md.js is the
  // first script loaded in chat.html; pre-existing test injections win.
  if (!G._clock) {
    G._clock = {
      now: function () { return Date.now(); },
      setTimeout: function (fn, ms) { return setTimeout(fn, ms); },
      clearTimeout: function (id) { clearTimeout(id); }
    };
  }
  if (typeof G._random !== "function") {
    G._random = function () { return Math.random(); };
  }
  if (typeof G._randHex !== "function") {
    G._randHex = function (bytes) {
      var n = Math.max(1, Number(bytes) || 16);
      var out = [];
      var i;
      if (window.crypto && typeof window.crypto.getRandomValues === "function") {
        var buf = new Uint8Array(n);
        window.crypto.getRandomValues(buf);
        for (i = 0; i < buf.length; i++) {
          out.push((buf[i] < 16 ? "0" : "") + buf[i].toString(16));
        }
        return out.join("");
      }
      for (i = 0; i < n; i++) {
        var b = Math.floor(G._random() * 256) & 255;
        out.push((b < 16 ? "0" : "") + b.toString(16));
      }
      return out.join("");
    };
  }

  var ALLOWED_TAGS = [
    "div", "span", "p", "h2", "h3", "h4", "h5", "ul", "ol", "li",
    "blockquote", "pre", "code", "hr", "table", "thead", "tbody", "tr",
    "th", "td", "strong", "em", "del", "a", "br"
  ];

  var KEYWORD_LINK_RE = /^https?:\/\/[^/?#@\s]+([/?#][^\s]*)?$/i;

  var PLAIN_DIRTY_RE = /[\x00-\x08\x0b-\x1f\x7f-\x9f\u202a-\u202e\u2066-\u2069]/;

  function cleanPlain(input, maxLen) {
    var s = input === undefined || input === null ? "" : String(input);
    // Fast path: nothing to strip — avoid per-char string allocations entirely.
    if (!PLAIN_DIRTY_RE.test(s)) {
      if (typeof maxLen === "number" && maxLen >= 0 && s.length > maxLen) {
        return s.slice(0, maxLen);
      }
      return s;
    }
    var n = s.length;
    var parts = [];
    var i = 0;
    var runStart = 0;
    while (i < n) {
      var code = s.charCodeAt(i);
      if (code === 0x1b) {
        if (i > runStart) parts.push(s.slice(runStart, i));
        var next = i + 1 < n ? s.charCodeAt(i + 1) : -1;
        if (next === 0x5b) {
          // CSI sequence: parameters/intermediates until final byte @..~.
          var j = i + 2;
          var limit = Math.min(n, i + 256);
          while (j < limit) {
            var cc = s.charCodeAt(j);
            j++;
            if (cc >= 0x40 && cc <= 0x7e) break;
          }
          i = j;
          runStart = i;
          continue;
        }
        if (next === 0x5d) {
          // OSC sequence: terminated by BEL or ESC backslash.
          var k = i + 2;
          var olimit = Math.min(n, i + 8192);
          while (k < olimit) {
            var oc = s.charCodeAt(k);
            if (oc === 0x07) { k++; break; }
            if (oc === 0x1b && k + 1 < olimit && s.charCodeAt(k + 1) === 0x5c) {
              k += 2;
              break;
            }
            k++;
          }
          i = k;
          runStart = i;
          continue;
        }
        i += next === -1 ? 1 : 2;
        runStart = i;
        continue;
      }
      // Allow tab and LF; drop CR, other C0 controls, DEL, C1, bidi overrides.
      if (!(code === 0x09 || code === 0x0a ||
            (code >= 0x20 && code !== 0x7f && !(code >= 0x80 && code <= 0x9f) &&
             !(code >= 0x202a && code <= 0x202e) &&
             !(code >= 0x2066 && code <= 0x2069)))) {
        if (i > runStart) parts.push(s.slice(runStart, i));
        runStart = i + 1;
      }
      i++;
    }
    if (n > runStart) parts.push(s.slice(runStart, n));
    var out = parts.join("");
    if (typeof maxLen === "number" && maxLen >= 0 && out.length > maxLen) {
      out = out.slice(0, maxLen);
    }
    return out;
  }

  function trimStr(s) {
    var a = 0, b = s.length;
    while (a < b) {
      var c = s.charCodeAt(a);
      if (c === 0x20 || (c >= 0x09 && c <= 0x0d)) a++; else break;
    }
    while (b > a) {
      var d = s.charCodeAt(b - 1);
      if (d === 0x20 || (d >= 0x09 && d <= 0x0d)) b--; else break;
    }
    return s.slice(a, b);
  }

  function safeURL(raw) {
    if (typeof raw !== "string") return null;
    var u = trimStr(raw);
    if (!u || u.indexOf("//") === 0) return null;
    for (var i = 0; i < u.length; i++) {
      var c = u.charCodeAt(i);
      var ch = u.charAt(i);
      if (c < 0x20 || c === 0x7f) return null;
      if (ch === "\\" || ch === "<" || ch === ">" || ch === "\"" || ch === "'") return null;
    }
    if (!KEYWORD_LINK_RE.test(u)) return null;
    // Explicit authority @ guard (defence in depth alongside regex).
    var schemeEnd = u.indexOf("://");
    if (schemeEnd < 0) return null;
    var authStart = schemeEnd + 3;
    var authEnd = u.length;
    for (var p = authStart; p < u.length; p++) {
      var pc = u.charAt(p);
      if (pc === "/" || pc === "?" || pc === "#") { authEnd = p; break; }
    }
    if (u.slice(authStart, authEnd).indexOf("@") >= 0) return null;
    return u;
  }

  function makeEl(doc, tag, className) {
    var el = doc.createElement(tag);
    if (className) el.setAttribute("class", className);
    return el;
  }

  function appendText(doc, parent, text) {
    if (!text) return;
    if (typeof doc.createTextNode === "function") {
      parent.appendChild(doc.createTextNode(text));
    } else {
      var span = doc.createElement("span");
      span.textContent = text;
      parent.appendChild(span);
    }
  }

  function copyToClipboard(text, btn) {
    var nav = window.navigator;
    function done(ok) {
      if (G.ui && typeof G.ui.announcePolite === "function" && ok) {
        G.ui.announcePolite("Copied to clipboard");
      }
      if (btn) {
        btn.textContent = ok ? "Copied" : "Copy failed";
        G._clock.setTimeout(function () { btn.textContent = "Copy"; }, 1500);
      }
    }
    if (nav && nav.clipboard && typeof nav.clipboard.writeText === "function") {
      try {
        var r = nav.clipboard.writeText(text);
        if (r && typeof r.then === "function") {
          r.then(function () { done(true); }, function () { done(false); });
          return;
        }
        done(true);
        return;
      } catch (e) {
        done(false);
        return;
      }
    }
    done(false);
  }

  function buildCodeBlock(doc, codeText, info) {
    var wrap = makeEl(doc, "div", "gchat-code-block");
    var head = makeEl(doc, "div", "gchat-code-header");
    var lang = info ? trimStr(info).split(/\s+/)[0].slice(0, 40) : "";
    var langSpan = makeEl(doc, "span", "gchat-code-lang");
    langSpan.textContent = cleanPlain(lang);
    head.appendChild(langSpan);

    var copyBtn = makeEl(doc, "button", "gchat-code-copy");
    copyBtn.setAttribute("type", "button");
    copyBtn.textContent = "Copy";

    var wrapBtn = makeEl(doc, "button", "gchat-code-wrap-btn");
    wrapBtn.setAttribute("type", "button");
    wrapBtn.textContent = "Wrap";

    var scroll = makeEl(doc, "div", "gchat-code-scroll");
    var pre = doc.createElement("pre");
    var codeEl = doc.createElement("code");
    if (lang) codeEl.setAttribute("class", "language-" + lang.replace(/[^a-zA-Z0-9_-]/g, ""));
    codeEl.textContent = codeText;
    pre.appendChild(codeEl);
    scroll.appendChild(pre);

    copyBtn.addEventListener("click", function (ev) {
      if (ev && typeof ev.stopPropagation === "function") ev.stopPropagation();
      copyToClipboard(codeText, copyBtn);
    });
    wrapBtn.addEventListener("click", function (ev) {
      if (ev && typeof ev.stopPropagation === "function") ev.stopPropagation();
      if (pre.classList && typeof pre.classList.toggle === "function") {
        pre.classList.toggle("is-wrapped");
        pre.classList.toggle("gchat-pre-wrap");
      }
    });

    head.appendChild(copyBtn);
    head.appendChild(wrapBtn);
    wrap.appendChild(head);
    wrap.appendChild(scroll);
    return wrap;
  }

  function isSpaceTab(ch) { return ch === " " || ch === "\t"; }

  function leadingSpaces(line) {
    var n = 0;
    while (n < line.length && n < 16 && line.charAt(n) === " ") n++;
    return n;
  }

  function parseListMarker(line) {
    var ind = leadingSpaces(line);
    if (ind > 3) return null;
    var rest = line.slice(ind);
    var c0 = rest.charAt(0);
    if ((c0 === "-" || c0 === "*" || c0 === "+") && isSpaceTab(rest.charAt(1))) {
      var p = ind + 2;
      while (p < line.length && p < ind + 8 && line.charAt(p) === " ") p++;
      return { ordered: false, indent: p, markerLen: p - ind };
    }
    var d = 0;
    while (d < rest.length && d < 9) {
      var cc = rest.charCodeAt(d);
      if (cc >= 48 && cc <= 57) d++; else break;
    }
    if (d >= 1 && (rest.charAt(d) === ".") && isSpaceTab(rest.charAt(d + 1))) {
      var p2 = ind + d + 2;
      while (p2 < line.length && p2 < ind + d + 8 && line.charAt(p2) === " ") p2++;
      return { ordered: true, indent: p2, markerLen: p2 - ind };
    }
    return null;
  }

  // Linear-time native matchers: >=3 of one marker char with only spaces/tabs
  // between them. Avoids per-character JS charAt loop overhead on long lines.
  var HR_DASH_RE = /^[ \t-]*-[ \t-]*-[ \t-]*-[ \t-]*$/;
  var HR_STAR_RE = /^[ \t*]*\*[ \t*]*\*[ \t*]*\*[ \t*]*$/;
  var HR_UND_RE = /^[ \t_]*_[ \t_]*_[ \t_]*_[ \t_]*$/;

  function isThematicBreak(line) {
    var s = trimStr(line);
    if (s.length < 3) return false;
    var c = s.charAt(0);
    if (c === "-") return HR_DASH_RE.test(s);
    if (c === "*") return HR_STAR_RE.test(s);
    if (c === "_") return HR_UND_RE.test(s);
    return false;
  }

  function fenceInfo(line) {
    var ind = leadingSpaces(line);
    if (ind > 3) return null;
    var rest = line.slice(ind);
    var ch = rest.charAt(0);
    if (ch !== "`" && ch !== "~") return null;
    var n = 0;
    while (n < rest.length && rest.charAt(n) === ch) n++;
    if (n < 3) return null;
    return { ch: ch, len: n, info: rest.slice(n) };
  }

  function isFenceClose(line, fence) {
    var ind = leadingSpaces(line);
    if (ind > 3) return false;
    var rest = line.slice(ind);
    var n = 0;
    while (n < rest.length && rest.charAt(n) === fence.ch) n++;
    if (n < fence.len) return false;
    for (var i = n; i < rest.length; i++) {
      if (!isSpaceTab(rest.charAt(i))) return false;
    }
    return true;
  }

  function splitTableRow(line) {
    var s = trimStr(line);
    if (s.charAt(0) === "|") s = s.slice(1);
    // Keep trailing empty only if not a closing pipe.
    var cells = [];
    var cur = [];
    for (var i = 0; i < s.length; i++) {
      var ch = s.charAt(i);
      if (ch === "\\" && s.charAt(i + 1) === "|") {
        cur.push("|");
        i++;
      } else if (ch === "|") {
        cells.push(trimStr(cur.join("")));
        cur = [];
        if (cells.length >= 20) {
          // Consume remainder into overflow indicator without exceeding 20 cols.
          break;
        }
      } else {
        cur.push(ch);
      }
    }
    if (cells.length < 20) cells.push(trimStr(cur.join("")));
    while (cells.length > 1 && cells[cells.length - 1] === "" && s.slice(-1) === "|") {
      cells.pop();
    }
    return cells.slice(0, 20);
  }

  function isTableDelimiter(line) {
    if (line.indexOf("-") < 0) return false;
    var cells = splitTableRow(line);
    if (!cells.length) return false;
    for (var i = 0; i < cells.length; i++) {
      var c = cells[i];
      if (c.charAt(0) === ":") c = c.slice(1);
      if (c.charAt(c.length - 1) === ":") c = c.slice(0, -1);
      if (!c.length || c.length > 64) return false;
      for (var j = 0; j < c.length; j++) {
        if (c.charAt(j) !== "-") return false;
      }
    }
    return true;
  }

  function headingLevel(line) {
    var ind = leadingSpaces(line);
    if (ind > 3) return 0;
    var rest = line.slice(ind);
    var n = 0;
    while (n < rest.length && n < 7 && rest.charAt(n) === "#") n++;
    if (n < 1 || n > 6) return 0;
    if (rest.length > n && !isSpaceTab(rest.charAt(n))) return 0;
    return n;
  }

  function isBlockStart(lines, idx) {
    var line = lines[idx];
    if (trimStr(line) === "") return true;
    if (fenceInfo(line)) return true;
    if (headingLevel(line) > 0) return true;
    if (isThematicBreak(line)) return true;
    var ind = leadingSpaces(line);
    if (ind <= 3 && trimStr(line).charAt(0) === ">") return true;
    if (parseListMarker(line)) return true;
    if (line.indexOf("|") >= 0 && idx + 1 < lines.length && isTableDelimiter(lines[idx + 1])) return true;
    return false;
  }

  function isWordChar(ch) {
    if (!ch) return false;
    var c = ch.charCodeAt(0);
    return (c >= 48 && c <= 57) || (c >= 65 && c <= 90) || (c >= 97 && c <= 122);
  }

  function isPunctChar(ch) {
    if (!ch) return false;
    var c = ch.charCodeAt(0);
    return (c >= 33 && c <= 47) || (c >= 58 && c <= 64) ||
           (c >= 91 && c <= 96) || (c >= 123 && c <= 126);
  }

  function isWhitespaceOrEmpty(ch) {
    return ch === "" || ch === " " || ch === "\t" || ch === "\n" || ch === "\r" || ch === "\f" || ch === "\v";
  }

  // CommonMark left/right flanking + '_' intraword rules (O(1), no run rescanning).
  // Keeps identifiers like window.__xss, foo_bar, and snake_case__v literal.
  function canOpenEmph(ch, prev, next) {
    var prevWS = isWhitespaceOrEmpty(prev);
    var nextWS = isWhitespaceOrEmpty(next);
    var prevP = !prevWS && isPunctChar(prev);
    var nextP = !nextWS && isPunctChar(next);
    var left = !nextWS && (!nextP || prevWS || prevP);
    if (ch === "_") {
      var right = !prevWS && (!prevP || nextWS || nextP);
      return left && (!right || prevP);
    }
    return left;
  }

  function canCloseEmph(ch, prev, next) {
    var prevWS = isWhitespaceOrEmpty(prev);
    var nextWS = isWhitespaceOrEmpty(next);
    var prevP = !prevWS && isPunctChar(prev);
    var nextP = !nextWS && isPunctChar(next);
    var right = !prevWS && (!prevP || nextWS || nextP);
    if (ch === "_") {
      var left = !nextWS && (!nextP || prevWS || prevP);
      return right && (!left || nextP);
    }
    return right;
  }

  // Next index >= from of ch not immediately followed by ch (single * or _ closer).
  var INLINE_ANY_SPECIAL_RE = /[\\`*_~!\[\n]/;

  function findSingleDelim(s, chars, ch, from) {
    var idx = s.indexOf(ch, from);
    while (idx >= 0 && chars[idx + 1] === ch) {
      idx = s.indexOf(ch, idx + 1);
    }
    return idx;
  }

  // Native-search inline renderer: zero per-block O(n) lookahead arrays. Special
  // delimiters are located via native String#indexOf with bounded span lengths
  // and bounded delimiter hops so adversarial input stays linear and fast.
  function renderInline(s, parent, doc, depth) {
    if (!s) return;
    if (depth >= 8 || !INLINE_ANY_SPECIAL_RE.test(s)) {
      appendText(doc, parent, s);
      return;
    }
    var n = s.length;
    var hasLP = s.indexOf("](", 0) >= 0;
    var hasTick = s.indexOf("`", 0) >= 0;
    var hasTilde = s.indexOf("~~", 0) >= 0;
    var chars = s.split("");
    var pos = 0;
    var buf = [];

    function flush() {
      if (buf.length) {
        appendText(doc, parent, buf.join(""));
        buf = [];
      }
    }

    while (pos < n) {
      // Consume plain-text runs in one slice instead of per-character pushes.
      var scan = pos;
      while (scan < n) {
        var sc = chars[scan];
        if (sc === "\n" || sc === "\\" || sc === "*" || sc === "_") break;
        if (hasTick && sc === "`") break;
        if (hasTilde && sc === "~") break;
        if (hasLP && (sc === "[" || sc === "!")) break;
        scan++;
      }
      if (scan > pos) {
        buf[buf.length] = s.slice(pos, scan);
        pos = scan;
        if (pos >= n) break;
      }

      var ch = chars[pos];
      if (ch === "\n") {
        var joined = buf.join("");
        if (/ {2,}$/.test(joined)) {
          buf = [joined.replace(/ +$/, "")];
          flush();
          parent.appendChild(doc.createElement("br"));
        } else {
          buf[buf.length] = " ";
        }
        pos++;
        continue;
      }
      if (ch === "\\" && pos + 1 < n && isPunctChar(chars[pos + 1])) {
        buf[buf.length] = chars[pos + 1];
        pos += 2;
        continue;
      }
      if (ch === "`") {
        if (chars[pos + 1] === "`") {
          // Interior backticks of a contiguous run always see an adjacent closer
          // and emit literal "`": consume run prefix in one slice, stop at last.
          var rEnd = pos + 2;
          while (rEnd < n && chars[rEnd] === "`") rEnd++;
          buf[buf.length] = s.slice(pos, rEnd - 1);
          pos = rEnd - 1;
          continue;
        }
        var closeTick = s.indexOf("`", pos + 1);
        if (closeTick < 0) hasTick = false;
        if (closeTick > pos + 1 && closeTick - pos <= 4096) {
          flush();
          var codeText = s.slice(pos + 1, closeTick).replace(/\n/g, " ");
          var ce = makeEl(doc, "code");
          ce.textContent = codeText;
          parent.appendChild(ce);
          pos = closeTick + 1;
          continue;
        }
        buf[buf.length] = "`";
        pos++;
        continue;
      }
      if (ch === "!" && chars[pos + 1] === "[") {
        var imid = s.indexOf("](", pos + 2);
        var imend = imid >= 0 ? s.indexOf(")", imid + 2) : -1;
        if (imid < 0 || imend < 0) hasLP = false;
        if (imid >= 0 && imend >= 0 && imid - pos <= 512) {
          if (imend - imid <= 2048) {
            flush();
            var alt = cleanPlain(s.slice(pos + 2, imid), 200);
            var imgRef = makeEl(doc, "span", "gchat-image-ref");
            imgRef.textContent = "[image: " + alt + "]";
            parent.appendChild(imgRef);
            pos = imend + 1;
            continue;
          }
        }
        buf[buf.length] = "!";
        pos++;
        continue;
      }
      if (ch === "[") {
        var lmid = s.indexOf("](", pos + 1);
        var lend = lmid >= 0 ? s.indexOf(")", lmid + 2) : -1;
        if (lmid < 0 || lend < 0) hasLP = false;
        if (lmid >= 0 && lmid - pos <= 2048 && lend >= lmid + 2) {
          if (lend - lmid <= 4096) {
            var hrefRaw = s.slice(lmid + 2, lend);
            var u = safeURL(hrefRaw);
            var labelText = s.slice(pos + 1, lmid);
            flush();
            if (u) {
              var a = makeEl(doc, "a");
              a.setAttribute("href", u);
              a.setAttribute("target", "_blank");
              a.setAttribute("rel", "noopener noreferrer");
              renderInline(labelText, a, doc, depth + 1);
              parent.appendChild(a);
            } else {
              appendText(doc, parent, s.slice(pos, lend + 1));
            }
            pos = lend + 1;
            continue;
          }
        }
        buf[buf.length] = "[";
        pos++;
        continue;
      }
      // Strong ** or __
      if ((ch === "*" && chars[pos + 1] === "*") || (ch === "_" && chars[pos + 1] === "_")) {
        var pair = ch + ch;
        if (chars[pos + 2] === ch && chars[pos + 3] === ch && chars[pos + 4] === ch) {
          // When >=3 chars after this pair are still ch (pos+4 < runEnd),
          // indexOf(pair, pos+2) is always pos+2, canCloseEmph(ch,ch,ch) is
          // always true, and pos+2 > pos+2 is false — so the loop below
          // always pushes literal "__" and advances pos += 2. Batch all
          // consecutive such steps into one slice of buf (joined by flush),
          // landing on the exact pos where pos+4 < runEnd first fails.
          var runEnd = pos + 5;
          while (runEnd < n && chars[runEnd] === ch) runEnd++;
          var skipChars = runEnd - pos - 4;
          if (skipChars % 2 !== 0) skipChars += 1;
          buf[buf.length] = s.slice(pos, pos + skipChars);
          pos += skipChars;
          continue;
        }
        var prevChStrong = pos > 0 ? chars[pos - 1] : "";
        var openerNext = pos + 2 < n ? chars[pos + 2] : "";
        var canOpenStrong = canOpenEmph(ch, prevChStrong, openerNext);
        var cpos = canOpenStrong ? s.indexOf(pair, pos + 2) : -1;
        var hops = 0;
        while (cpos >= 0 && hops < 16) {
          if (cpos - pos > 4096) {
            cpos = -1;
            break;
          }
          var cPrev = cpos > 0 ? chars[cpos - 1] : "";
          var cNext = cpos + 2 < n ? chars[cpos + 2] : "";
          if (canCloseEmph(ch, cPrev, cNext)) break;
          cpos = s.indexOf(pair, cpos + 2);
          hops++;
        }
        if (cpos >= 0 && cpos - pos <= 4096 && canOpenStrong && cpos > pos + 2) {
          flush();
          var st = makeEl(doc, "strong");
          renderInline(s.slice(pos + 2, cpos), st, doc, depth + 1);
          parent.appendChild(st);
          pos = cpos + 2;
          continue;
        }
        buf[buf.length] = ch + ch;
        pos += 2;
        continue;
      }
      if (ch === "~" && chars[pos + 1] === "~") {
        var dpos = s.indexOf("~~", pos + 2);
        if (dpos > pos + 2 && dpos - pos <= 4096) {
          flush();
          var del = makeEl(doc, "del");
          renderInline(s.slice(pos + 2, dpos), del, doc, depth + 1);
          parent.appendChild(del);
          pos = dpos + 2;
          continue;
        }
        buf[buf.length] = "~~";
        pos += 2;
        continue;
      }
      if (ch === "*" || ch === "_") {
        var prevCh = pos > 0 ? chars[pos - 1] : "";
        var nextCh = pos + 1 < n ? chars[pos + 1] : "";
        if (canOpenEmph(ch, prevCh, nextCh)) {
          var spos = findSingleDelim(s, chars, ch, pos + 1);
          var shop = 0;
          while (spos >= 0 && shop < 16) {
            if (spos - pos > 4096) {
              spos = -1;
              break;
            }
            var sPrev = spos > 0 ? chars[spos - 1] : "";
            var sNext = spos + 1 < n ? chars[spos + 1] : "";
            if (canCloseEmph(ch, sPrev, sNext)) break;
            spos = findSingleDelim(s, chars, ch, spos + 1);
            shop++;
          }
          if (spos > pos + 1 && spos - pos <= 4096) {
            flush();
            var em = makeEl(doc, "em");
            renderInline(s.slice(pos + 1, spos), em, doc, depth + 1);
            parent.appendChild(em);
            pos = spos + 1;
            continue;
          }
        }
        buf[buf.length] = ch;
        pos++;
        continue;
      }
      buf[buf.length] = ch;
      pos++;
    }
    flush();
  }

  function renderList(lines, startIdx, doc, depth, out) {
    var firstMarker = parseListMarker(lines[startIdx]);
    var ordered = firstMarker.ordered;
    var tag = ordered ? "ol" : "ul";
    var listEl = makeEl(doc, tag);
    var i = startIdx;

    while (i < lines.length) {
      var m = parseListMarker(lines[i]);
      if (!m || m.ordered !== ordered) break;
      var baseIndent = leadingSpaces(lines[i]);
      var itemLines = [lines[i].slice(m.indent)];
      var j = i + 1;
      var blankPending = false;
      while (j < lines.length) {
        var ln = lines[j];
        if (trimStr(ln) === "") {
          // Blank line: continue item only if followed by sufficiently indented line.
          var k = j + 1;
          while (k < lines.length && trimStr(lines[k]) === "") k++;
          if (k < lines.length) {
            var nl = lines[k];
            var nextM = parseListMarker(nl);
            var nextInd = leadingSpaces(nl);
            if (nextInd > baseIndent || (nextInd > 0 && nextM && nextM.ordered === ordered)) {
              if (k - j <= 2) {
                itemLines.push("");
                j = k;
                continue;
              }
            }
          }
          blankPending = true;
          break;
        }
        var ind = leadingSpaces(ln);
        var lm = parseListMarker(ln);
        if (lm && ind <= baseIndent) break;
        if (ind < m.indent) {
          // Lazy continuation of plain text only (not a new block construct).
          if (!isBlockStart(lines, j) || (lm && ind > baseIndent)) {
            itemLines.push(ln.slice(Math.min(ind, m.indent)));
            j++;
            continue;
          }
          break;
        }
        itemLines.push(ln.slice(Math.min(ind, m.indent)));
        j++;
      }

      var li = makeEl(doc, "li");
      var firstText = itemLines[0];
      var taskMatch = /^\[([ xX])\](?:[ \t]+([\s\S]*))?$/.exec(firstText);
      if (taskMatch) {
        var tspan = makeEl(doc, "span", "gchat-task");
        tspan.textContent = taskMatch[1].toLowerCase() === "x" ? "[x]" : "[ ]";
        li.appendChild(tspan);
        appendText(doc, li, " ");
        firstText = taskMatch[2] || "";
        itemLines[0] = firstText;
      }
      if (itemLines.length === 1) {
        renderInline(itemLines[0], li, doc, 0);
      } else if (depth < 4) {
        appendBlocks(li, itemLines, doc, depth + 1);
      } else {
        renderInline(itemLines.join("\n"), li, doc, 0);
      }
      listEl.appendChild(li);

      if (blankPending) {
        // Skip blank lines; stop list if next line is not same-kind item at same level.
        // Always advance i past the consumed item and blank lines so parseBlocks
        // never re-processes the same list line forever.
        while (j < lines.length && trimStr(lines[j]) === "") j++;
        var nm = j < lines.length ? parseListMarker(lines[j]) : null;
        i = j;
        if (!nm || nm.ordered !== ordered || leadingSpaces(lines[j]) > baseIndent) {
          break;
        }
        continue;
      }
      i = j;
    }
    out.push(listEl);
    return i;
  }

  function appendBlocks(parent, lines, doc, depth) {
    var blocks = parseBlocks(lines, doc, depth);
    for (var i = 0; i < blocks.length; i++) parent.appendChild(blocks[i]);
  }

  function parseBlocks(lines, doc, depth) {
    var out = [];
    var i = 0;
    while (i < lines.length) {
      var line = lines[i];
      if (trimStr(line) === "") { i++; continue; }

      var fence = fenceInfo(line);
      if (fence) {
        var j = i + 1;
        var codeLines = [];
        var closed = false;
        while (j < lines.length) {
          if (isFenceClose(lines[j], fence)) { closed = true; break; }
          codeLines.push(lines[j]);
          j++;
        }
        var codeText = codeLines.join("\n");
        out.push(buildCodeBlock(doc, codeText, fence.info));
        i = closed ? j + 1 : lines.length;
        continue;
      }

      var hl = headingLevel(line);
      if (hl > 0) {
        var tagLevel = hl <= 2 ? 2 : (hl >= 5 ? 5 : hl);
        var h = makeEl(doc, "h" + tagLevel);
        var content = line.slice(leadingSpaces(line) + hl).replace(/[ \t]+#+[ \t]*$/, "");
        renderInline(trimStr(content), h, doc, 0);
        out.push(h);
        i++;
        continue;
      }

      if (isThematicBreak(line)) {
        out.push(doc.createElement("hr"));
        i++;
        continue;
      }

      if (leadingSpaces(line) <= 3 && trimStr(line).charAt(0) === ">") {
        var qlines = [];
        var qi = i;
        while (qi < lines.length) {
          var qline = lines[qi];
          if (trimStr(qline) === "") {
            var qnext = qi + 1;
            while (qnext < lines.length && trimStr(lines[qnext]) === "") qnext++;
            if (qnext < lines.length && leadingSpaces(lines[qnext]) <= 3 && trimStr(lines[qnext]).charAt(0) === ">") {
              qlines.push("");
              qi++;
              continue;
            }
            break;
          }
          if (leadingSpaces(qline) <= 3 && trimStr(qline).charAt(0) === ">") {
            var qraw = qline.slice(leadingSpaces(qline) + 1);
            if (qraw.charAt(0) === " ") qraw = qraw.slice(1);
            qlines.push(qraw);
            qi++;
            continue;
          }
          // Lazy paragraph continuation inside blockquote.
          if (qlines.length && !isBlockStart(lines, qi)) {
            qlines.push(qline);
            qi++;
            continue;
          }
          break;
        }
        var bq = makeEl(doc, "blockquote");
        if (depth < 4) appendBlocks(bq, qlines, doc, depth + 1);
        else {
          var qp = makeEl(doc, "p");
          qp.textContent = qlines.join("\n");
          bq.appendChild(qp);
        }
        out.push(bq);
        i = qi > i ? qi : i + 1;
        continue;
      }

      if (line.indexOf("|") >= 0 && i + 1 < lines.length && isTableDelimiter(lines[i + 1])) {
        var headerCells = splitTableRow(line);
        var cols = headerCells.length;
        var wrapT = makeEl(doc, "div", "gchat-table-wrap");
        var table = makeEl(doc, "table");
        var thead = makeEl(doc, "thead");
        var htr = makeEl(doc, "tr");
        for (var hc = 0; hc < cols; hc++) {
          var th = makeEl(doc, "th");
          renderInline(headerCells[hc] || "", th, doc, 0);
          htr.appendChild(th);
        }
        thead.appendChild(htr);
        table.appendChild(thead);
        var tbody = makeEl(doc, "tbody");
        var ti = i + 2;
        var rows = 0;
        while (ti < lines.length && rows < 500 && lines[ti].indexOf("|") >= 0 && trimStr(lines[ti]) !== "") {
          var rcells = splitTableRow(lines[ti]);
          var tr = makeEl(doc, "tr");
          for (var cc = 0; cc < cols && cc < 20; cc++) {
            var td = makeEl(doc, "td");
            renderInline(rcells[cc] || "", td, doc, 0);
            tr.appendChild(td);
          }
          tbody.appendChild(tr);
          rows++;
          ti++;
        }
        table.appendChild(tbody);
        wrapT.appendChild(table);
        out.push(wrapT);
        i = ti;
        continue;
      }

      if (parseListMarker(line)) {
        var nextI = renderList(lines, i, doc, depth, out);
        i = nextI > i ? nextI : i + 1;
        continue;
      }

      // Paragraph: gather until blank or a block boundary.
      var plines = [line];
      var pi = i + 1;
      while (pi < lines.length && !isBlockStart(lines, pi)) {
        plines.push(lines[pi]);
        pi++;
      }
      var p = makeEl(doc, "p");
      renderInline(plines.join("\n"), p, doc, 0);
      out.push(p);
      i = pi > i ? pi : i + 1;
    }
    return out;
  }

  function renderMarkdown(src, doc) {
    var d = doc || window.document;
    var s = src === undefined || src === null ? "" : String(src);
    if (s.length > 262144) s = s.slice(0, 262144);
    s = cleanPlain(s);
    var frag = d.createDocumentFragment();
    var lines = s.split("\n");
    var blocks = parseBlocks(lines, d, 0);
    for (var i = 0; i < blocks.length; i++) frag.appendChild(blocks[i]);
    return frag;
  }

  function renderMarkdownInto(el, src, doc) {
    if (!el) return el;
    var d = doc || el.ownerDocument || window.document;
    var frag = renderMarkdown(src, d);
    if (typeof el.replaceChildren === "function") {
      el.replaceChildren(frag);
    } else {
      while (el.firstChild) el.removeChild(el.firstChild);
      el.appendChild(frag);
    }
    return el;
  }

  G.md = {
    ALLOWED_TAGS: ALLOWED_TAGS,
    cleanPlain: cleanPlain,
    safeURL: safeURL,
    renderMarkdown: renderMarkdown,
    renderMarkdownInto: renderMarkdownInto
  };
})();
