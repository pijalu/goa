// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"encoding/json"
	"sort"
	"sync"
	"testing"

	"github.com/dop251/goja"
)

var chatProgramCache struct {
	sync.Mutex
	m map[string]*goja.Program
}

func chatCompiledProgram(name, src string) *goja.Program {
	chatProgramCache.Lock()
	defer chatProgramCache.Unlock()
	if chatProgramCache.m == nil {
		chatProgramCache.m = make(map[string]*goja.Program)
	}
	if p := chatProgramCache.m[name]; p != nil {
		return p
	}
	p, err := goja.Compile(name, src, false)
	if err != nil {
		panic("compile " + name + ": " + err.Error())
	}
	chatProgramCache.m[name] = p
	return p
}

// chatScriptNames is the locked browser script load order.
var chatScriptNames = []string{"chat-md.js", "chat-modal.js", "chat-ui.js", "chat.js"}

// chatHarnessConfig configures a fresh standalone goja chat DOM/browser VM.
type chatHarnessConfig struct {
	Theme             string
	ThemeCSS          string
	SessionID         string
	ServerReadOnly    bool
	DefaultUI         string
	InnerWidth        int
	MediaLight        bool
	DeferDialogClose  bool
	AutoBoot          bool
	ReadyState        string
	LocationPath      string
	LocationSearch    string
	LocationHash      string
	LocalStorage      map[string]string
	SessionStorage    map[string]string
	PreGoaChatExtraJS string
}

// chatClientHarness wraps one isolated goja runtime with the standalone stub and
// the four real chat scripts loaded in order.
type chatClientHarness struct {
	t   *testing.T
	vm  *goja.Runtime
	cfg chatHarnessConfig
}

func defaultChatHarnessConfig() chatHarnessConfig {
	return chatHarnessConfig{
		Theme:      "dark",
		ThemeCSS:   ":root{--gchat-bg:#111111;}",
		SessionID:  "sess_live_1",
		DefaultUI:  "chat",
		InnerWidth: 1280,
		ReadyState: "complete",
	}
}

func newChatHarness(t *testing.T) *chatClientHarness {
	t.Helper()
	return newChatHarnessWith(t, defaultChatHarnessConfig())
}

func newChatHarnessWith(t *testing.T, cfg chatHarnessConfig) *chatClientHarness {
	t.Helper()
	if cfg.Theme == "" {
		cfg.Theme = "dark"
	}
	if cfg.DefaultUI == "" {
		cfg.DefaultUI = "chat"
	}
	if cfg.InnerWidth <= 0 {
		cfg.InnerWidth = 1280
	}
	if cfg.ReadyState == "" {
		cfg.ReadyState = "complete"
	}
	if cfg.ThemeCSS == "" {
		cfg.ThemeCSS = ":root{--gchat-bg:#111111;}"
	}

	vm := goja.New()
	h := &chatClientHarness{t: t, vm: vm, cfg: cfg}
	if _, err := vm.RunProgram(chatCompiledProgram("chat_dom_stub.js", chatDOMStubJS)); err != nil {
		t.Fatalf("run DOM stub program: %v", err)
	}

	cfgJSON, err := json.Marshal(chatStubInitPayload{
		Theme:          cfg.Theme,
		ThemeCSS:       cfg.ThemeCSS,
		SessionID:      cfg.SessionID,
		ServerReadOnly: cfg.ServerReadOnly,
		DefaultUI:      cfg.DefaultUI,
		InnerWidth:     cfg.InnerWidth,
		MediaLight:     cfg.MediaLight,
		DeferClose:     cfg.DeferDialogClose,
		ReadyState:     cfg.ReadyState,
		LocationPath:   cfg.LocationPath,
		LocationSearch: cfg.LocationSearch,
		LocationHash:   cfg.LocationHash,
		LocalStorage:   cfg.LocalStorage,
		SessionStorage: cfg.SessionStorage,
	})
	if err != nil {
		t.Fatalf("marshal stub init payload: %v", err)
	}
	h.run("__initStubEnv(" + string(cfgJSON) + ")")

	h.run(`
window.GoaChat = {
  _noAutoBoot: ` + chatBoolLiteral(!cfg.AutoBoot) + `,
  _clock: {
    now: function () { return window.__now(); },
    setTimeout: function (fn, ms) { return window.setTimeout(fn, ms); },
    clearTimeout: function (id) { window.clearTimeout(id); }
  },
  _random: function () { return 0.5; },
  _requestJSON: window.__stubRequestJSON,
  _createFormData: function () { return new window.FormData(); }
};
`)
	if cfg.PreGoaChatExtraJS != "" {
		h.run(cfg.PreGoaChatExtraJS)
	}

	for _, name := range chatScriptNames {
		src, err := chatStaticAssets.ReadFile("assets/" + name)
		if err != nil {
			t.Fatalf("read embedded %s: %v", name, err)
		}
		if _, err := vm.RunProgram(chatCompiledProgram(name, string(src))); err != nil {
			t.Fatalf("load %s: %v", name, err)
		}
	}

	t.Cleanup(func() {
		_, _ = vm.RunString(`(function(){ try { if (window.GoaChat && window.GoaChat._resetForTest) window.GoaChat._resetForTest(); } catch (e) {} })();`)
	})
	return h
}

type chatStubInitPayload struct {
	Theme          string            `json:"theme"`
	ThemeCSS       string            `json:"themeCSS"`
	SessionID      string            `json:"sessionId"`
	ServerReadOnly bool              `json:"serverReadOnly"`
	DefaultUI      string            `json:"defaultUI"`
	InnerWidth     int               `json:"innerWidth"`
	MediaLight     bool              `json:"mediaLight"`
	DeferClose     bool              `json:"deferClose"`
	ReadyState     string            `json:"readyState"`
	LocationPath   string            `json:"locationPath"`
	LocationSearch string            `json:"locationSearch"`
	LocationHash   string            `json:"locationHash"`
	LocalStorage   map[string]string `json:"localStorage"`
	SessionStorage map[string]string `json:"sessionStorage"`
}

func chatBoolLiteral(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func (h *chatClientHarness) run(script string) goja.Value {
	h.t.Helper()
	v, err := h.vm.RunString(script)
	if err != nil {
		h.t.Fatalf("goja script error: %v\nscript:\n%s", err, script)
	}
	return v
}

func (h *chatClientHarness) str(expr string) string {
	h.t.Helper()
	return h.run("String(" + expr + ")").String()
}

func (h *chatClientHarness) intVal(expr string) int64 {
	h.t.Helper()
	return h.run("Number(" + expr + ")").ToInteger()
}

func (h *chatClientHarness) boolVal(expr string) bool {
	h.t.Helper()
	return h.run("Boolean(" + expr + ")").ToBoolean()
}

func (h *chatClientHarness) jsonInto(expr string, dst interface{}) {
	h.t.Helper()
	raw := h.run("JSON.stringify(" + expr + ")").String()
	if err := json.Unmarshal([]byte(raw), dst); err != nil {
		h.t.Fatalf("unmarshal JSON result failed: %v\nraw: %s\nexpr: %s", err, raw, expr)
	}
}

func (h *chatClientHarness) stateMap() map[string]any {
	h.t.Helper()
	var m map[string]any
	h.jsonInto("window.__stateObj()", &m)
	return m
}

func (h *chatClientHarness) advance(ms int64) {
	h.t.Helper()
	h.run("__advance(" + jsonNumberString(ms) + ")")
}

func assertChatExprs(t *testing.T, h *chatClientHarness, wants map[string]any) {
	t.Helper()
	keys := make([]string, 0, len(wants))
	for k := range wants {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, expr := range keys {
		switch want := wants[expr].(type) {
		case string:
			if got := h.str(expr); got != want {
				t.Errorf("%s = %q, want %q", expr, got, want)
			}
		case int:
			if got := h.intVal(expr); got != int64(want) {
				t.Errorf("%s = %d, want %d", expr, got, want)
			}
		case bool:
			if got := h.boolVal(expr); got != want {
				t.Errorf("%s = %v, want %v", expr, got, want)
			}
		default:
			t.Fatalf("assertChatExprs unsupported want type %T", want)
		}
	}
}

func jsonNumberString(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// bootDriver boots the controller (no network transport) and drives a clean
// driver-role hello_ack + initial snapshot so mutating actions are enabled.
func (h *chatClientHarness) bootDriver() {
	h.t.Helper()
	h.run(`
(function () {
  if (!window.GoaChat._booted) window.GoaChat.boot({ autoConnect: false });
  var sid = (window.document.body.dataset && window.document.body.dataset.session) || "";
  window.GoaChat.receiveEnvelope({
    v: 1, t: "chat.hello_ack", epoch: "epoch_1",
    data: {
      protocol_version: 1, session_id: sid, epoch: "epoch_1", server_seq: 0,
      client_id: "ci_" + "1".repeat(32),
      client_token: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
      role: "driver", read_only: false, resumed: false
    }
  });
  window.GoaChat.receiveEnvelope({
    v: 1, t: "chat.snapshot", epoch: "epoch_1", seq: 0,
    data: {
      session_id: sid, epoch: "epoch_1", seq: 0,
      items: [], status: {}, model: {}, available_models: [], thinking_levels: [],
      mode: "normal", autonomy: "manual", active_goal: null,
      steering: [], followups: [], steer_targets: [{ name: "main", role: "main", status: "main" }],
      pending_interactions: [], sessions: [], branches: [],
      theme: { mode: "dark", vars: {} }, plugin_hotkeys: [], recent_modals: []
    }
  });
})();
`)
}

// chatDOMStubJS is a standalone browser/DOM stub (no external dependencies).
// It intentionally implements NO innerHTML/eval/execCommand-success surface.
const chatDOMStubJS = `(function () {
  "use strict";
  var W = globalThis;
  W.window = W;
  W.self = W;

  // -------------------------------------------------------------------------
  // Fake monotonic clock and deterministic timer scheduler.
  // -------------------------------------------------------------------------
  var __nowMS = 10000;
  var __timerSeq = 1;
  var __timers = new Map();

  function nowFn() { return __nowMS; }
  W.__now = nowFn;

  function setTimerCommon(fn, ms, isInterval, extraArgs) {
    var delay = Number(ms);
    if (!isFinite(delay) || delay < 0) delay = 0;
    if (isInterval && delay < 1) delay = 1;
    var id = __timerSeq++;
    __timers.set(id, {
      id: id,
      due: __nowMS + delay,
      interval: isInterval ? delay : 0,
      fn: fn,
      args: extraArgs || []
    });
    return id;
  }

  W.setTimeout = function (fn, ms) {
    return setTimerCommon(fn, ms, false, Array.prototype.slice.call(arguments, 2));
  };
  W.clearTimeout = function (id) { __timers.delete(id); };
  W.setInterval = function (fn, ms) {
    return setTimerCommon(fn, ms, true, Array.prototype.slice.call(arguments, 2));
  };
  W.clearInterval = function (id) { __timers.delete(id); };

  W.__advance = function (ms) {
    var target = __nowMS + (Number(ms) || 0);
    var guard = 0;
    while (true) {
      var best = null;
      __timers.forEach(function (t) {
        if (t.due <= target) {
          if (!best || t.due < best.due || (t.due === best.due && t.id < best.id)) best = t;
        }
      });
      if (!best) break;
      __nowMS = best.due;
      if (best.interval > 0) {
        best.due = __nowMS + best.interval;
      } else {
        __timers.delete(best.id);
      }
      if (typeof best.fn === "function") best.fn.apply(W, best.args);
      guard++;
      if (guard > 20000) throw new Error("stub __advance timer runaway (>20000 callbacks)");
    }
    __nowMS = target;
  };

  W.__pendingTimers = function () {
    var out = [];
    __timers.forEach(function (t) { out.push({ id: t.id, due: t.due, delay: t.due - __nowMS }); });
    out.sort(function (a, b) { return a.due - b.due || a.id - b.id; });
    return out;
  };

  var __rafSeq = 1;
  var __rafQueue = new Map();
  W.requestAnimationFrame = function (cb) {
    var id = __rafSeq++;
    __rafQueue.set(id, cb);
    return id;
  };
  W.cancelAnimationFrame = function (id) { __rafQueue.delete(id); };
  W.__fireFrame = function () {
    var list = [];
    __rafQueue.forEach(function (cb, id) { list.push({ id: id, cb: cb }); });
    __rafQueue.clear();
    list.sort(function (a, b) { return a.id - b.id; });
    for (var i = 0; i < list.length; i++) list[i].cb(__nowMS);
    return list.length;
  };
  W.performance = { now: function () { return __nowMS; } };

  // -------------------------------------------------------------------------
  // Synchronous thenables (never rely on microtask timing in tests).
  // -------------------------------------------------------------------------
  function makeDeferred() {
    var settled = false;
    var isOk = true;
    var val;
    var handlers = [];
    function flush() {
      while (handlers.length) {
        var h = handlers.shift();
        runOne(h);
      }
    }
    function runOne(h) {
      try {
        var cb = isOk ? h.onOk : h.onErr;
        if (typeof cb !== "function") {
          if (isOk) h.resolve(val); else h.reject(val);
          return;
        }
        var r = cb(val);
        if (r && typeof r.then === "function") {
          r.then(h.resolve, h.reject);
        } else {
          h.resolve(r);
        }
      } catch (e) {
        h.reject(e);
      }
    }
    var thenable = {
      then: function (onOk, onErr) {
        return makeChildThenable(function (resolve, reject) {
          handlers.push({ onOk: onOk, onErr: onErr, resolve: resolve, reject: reject });
          if (settled) flush();
        });
      },
      "catch": function (onErr) { return this.then(undefined, onErr); }
    };
    function makeChildThenable(executor) {
      var child;
      var cResolve, cReject;
      var childSettled = false;
      var childVal;
      var childHandlers = [];
      var cThen = {
        then: function (okFn, errFn) {
          return makeChildThenable(function (res, rej) {
            childHandlers.push({ onOk: okFn, onErr: errFn, resolve: res, reject: rej });
            if (childSettled) drainChild();
          });
        },
        "catch": function (errFn) { return cThen.then(undefined, errFn); }
      };
      function drainChild() {
        while (childHandlers.length) {
          var ch = childHandlers.shift();
          try {
            var f = childDoneOk ? ch.onOk : ch.onErr;
            if (typeof f !== "function") {
              if (childDoneOk) ch.resolve(childVal); else ch.reject(childVal);
              continue;
            }
            var rv = f(childVal);
            if (rv && typeof rv.then === "function") rv.then(ch.resolve, ch.reject);
            else ch.resolve(rv);
          } catch (err) {
            ch.reject(err);
          }
        }
      }
      var childDoneOk = true;
      cResolve = function (v) {
        if (childSettled) return;
        if (v && typeof v.then === "function") { v.then(cResolve, cReject); return; }
        childSettled = true; childDoneOk = true; childVal = v; drainChild();
      };
      cReject = function (e) {
        if (childSettled) return;
        childSettled = true; childDoneOk = false; childVal = e; drainChild();
      };
      child = cThen;
      executor(cResolve, cReject);
      return child;
    }
    var res = function (v) {
      if (settled) return;
      settled = true; isOk = true; val = v; flush();
    };
    var rej = function (e) {
      if (settled) return;
      settled = true; isOk = false; val = e; flush();
    };
    return { thenable: thenable, resolve: res, reject: rej };
  }

  function syncResolve(value) {
    var d = makeDeferred();
    d.resolve(value);
    return d.thenable;
  }
  function syncReject(err) {
    var d = makeDeferred();
    d.reject(err);
    return d.thenable;
  }
  function neverThenable() {
    return { then: function () { return neverThenable(); }, "catch": function () { return this; } };
  }
  W.__syncThenable = syncResolve;
  W.__syncResolve = syncResolve;
  W.__syncReject = syncReject;
  W.__neverThenable = neverThenable;

  // -------------------------------------------------------------------------
  // UTF-8 TextEncoder / TextDecoder (with streaming carry support).
  // -------------------------------------------------------------------------
  function TextEncoderStub() {}
  TextEncoderStub.prototype.encode = function (str) {
    str = String(str == null ? "" : str);
    var bytes = [];
    for (var i = 0; i < str.length; i++) {
      var cp = str.charCodeAt(i);
      if (cp >= 0xd800 && cp <= 0xdbff && i + 1 < str.length) {
        var lo = str.charCodeAt(i + 1);
        if (lo >= 0xdc00 && lo <= 0xdfff) {
          cp = 0x10000 + ((cp - 0xd800) << 10) + (lo - 0xdc00);
          i++;
        }
      }
      if (cp < 0x80) bytes.push(cp);
      else if (cp < 0x800) { bytes.push(0xc0 | (cp >> 6), 0x80 | (cp & 63)); }
      else if (cp < 0x10000) { bytes.push(0xe0 | (cp >> 12), 0x80 | ((cp >> 6) & 63), 0x80 | (cp & 63)); }
      else { bytes.push(0xf0 | (cp >> 18), 0x80 | ((cp >> 12) & 63), 0x80 | ((cp >> 6) & 63), 0x80 | (cp & 63)); }
    }
    return new Uint8Array(bytes);
  };
  W.TextEncoder = TextEncoderStub;

  function TextDecoderStub(label) {
    this._label = label || "utf-8";
    this._carry = [];
  }
  TextDecoderStub.prototype.decode = function (input, opts) {
    var bytes = [];
    var i;
    for (i = 0; i < this._carry.length; i++) bytes.push(this._carry[i]);
    this._carry = [];
    if (input) {
      var arr = input instanceof Uint8Array ? input : new Uint8Array(input);
      for (i = 0; i < arr.length; i++) bytes.push(arr[i]);
    }
    if (opts && opts.stream && bytes.length) {
      // Hold back an incomplete trailing UTF-8 sequence.
      var cut = bytes.length;
      var back = 0;
      while (back < 4 && cut - 1 - back >= 0) {
        var b = bytes[cut - 1 - back];
        if ((b & 0x80) === 0) { back = 0; break; }
        if ((b & 0xc0) === 0xc0) { back = back + 1; break; }
        back++;
      }
      if (back > 0) {
        var leadIdx = cut - back;
        var lead = bytes[leadIdx];
        var need = lead < 0x80 ? 1 : (lead < 0xe0 ? 2 : (lead < 0xf0 ? 3 : (lead < 0xf8 ? 4 : 1)));
        if (lead >= 0x80 && lead < 0xc0) need = 1;
        if (back < need) {
          this._carry = bytes.slice(leadIdx);
          bytes = bytes.slice(0, leadIdx);
        }
      }
    }
    var out = "";
    i = 0;
    while (i < bytes.length) {
      var b0 = bytes[i++];
      if (b0 < 0x80) { out += String.fromCharCode(b0); continue; }
      if (b0 < 0xe0 && i < bytes.length) {
        out += String.fromCharCode(((b0 & 31) << 6) | (bytes[i++] & 63));
      } else if (b0 < 0xf0 && i + 1 < bytes.length) {
        var b1 = bytes[i++], b2 = bytes[i++];
        out += String.fromCharCode(((b0 & 15) << 12) | ((b1 & 63) << 6) | (b2 & 63));
      } else if (i + 2 < bytes.length) {
        var c1 = bytes[i++], c2 = bytes[i++], c3 = bytes[i++];
        var u = ((b0 & 7) << 18) | ((c1 & 63) << 12) | ((c2 & 63) << 6) | (c3 & 63);
        u -= 0x10000;
        out += String.fromCharCode(0xd800 + (u >> 10), 0xdc00 + (u & 1023));
      }
    }
    return out;
  };
  W.TextDecoder = TextDecoderStub;

  // -------------------------------------------------------------------------
  // Deterministic crypto randomness.
  // -------------------------------------------------------------------------
  var __randCounter = 12345;
  W.crypto = {
    getRandomValues: function (arr) {
      for (var i = 0; i < arr.length; i++) {
        __randCounter = (__randCounter * 1103515245 + 12345) % 2147483648;
        arr[i] = (__randCounter >> 8) & 255;
      }
      return arr;
    }
  };

  // -------------------------------------------------------------------------
  // Events.
  // -------------------------------------------------------------------------
  function StubEvent(type, init) {
    init = init || {};
    this.type = String(type || "");
    this.bubbles = init.bubbles !== undefined ? !!init.bubbles : false;
    this.cancelable = init.cancelable !== undefined ? !!init.cancelable : true;
    this.defaultPrevented = false;
    this.target = null;
    this.currentTarget = null;
    this.eventPhase = 0;
    this.timeStamp = __nowMS;
    this._stopProp = false;
    this._stopImmediate = false;

    var copyKeys = [
      "key", "code", "keyCode", "which", "detail", "relatedTarget",
      "clientX", "clientY", "pageX", "pageY", "button", "buttons",
      "data", "dataTransfer", "clipboardData", "inputType"
    ];
    for (var i = 0; i < copyKeys.length; i++) {
      var k = copyKeys[i];
      if (init[k] !== undefined) this[k] = init[k];
    }
    var boolKeys = ["ctrlKey", "shiftKey", "altKey", "metaKey", "isComposing", "repeat"];
    for (var j = 0; j < boolKeys.length; j++) {
      this[boolKeys[j]] = !!init[boolKeys[j]];
    }
    if (this.keyCode === undefined) {
      this.keyCode = this.key === "Escape" ? 27 : (this.key === "Enter" ? 13 : (this.key === "Tab" ? 9 : 0));
    }
    if (this.key === undefined) this.key = "";
    if (this.code === undefined) this.code = "";
  }
  StubEvent.prototype.preventDefault = function () {
    if (this.cancelable !== false) this.defaultPrevented = true;
  };
  StubEvent.prototype.stopPropagation = function () { this._stopProp = true; };
  StubEvent.prototype.stopImmediatePropagation = function () { this._stopProp = true; this._stopImmediate = true; };
  StubEvent.prototype.composedPath = function () { return this.target ? [this.target] : []; };

  W.StubEvent = StubEvent;
  W.Event = StubEvent;
  W.KeyboardEvent = StubEvent;
  W.MouseEvent = StubEvent;
  W.InputEvent = StubEvent;
  W.FocusEvent = StubEvent;
  W.CustomEvent = function (type, init) {
    var e = new StubEvent(type, init || {});
    e.detail = init && init.detail !== undefined ? init.detail : null;
    return e;
  };

  var __winListeners = Object.create(null);

  function listenerMapFor(node) {
    if (node === W) {
      return __winListeners;
    }
    if (!node._listeners) node._listeners = Object.create(null);
    return node._listeners;
  }

  function addListenerTo(node, type, fn) {
    if (typeof fn !== "function") return;
    type = String(type);
    var m = listenerMapFor(node);
    if (!m[type]) m[type] = [];
    m[type].push(fn);
  }

  function removeListenerFrom(node, type, fn) {
    type = String(type);
    var m = listenerMapFor(node);
    var arr = m[type];
    if (!arr) return;
    var idx = arr.indexOf(fn);
    if (idx >= 0) arr.splice(idx, 1);
  }

  function invokeListenersOn(node, ev) {
    var m = listenerMapFor(node);
    var arr = m[ev.type];
    if (arr && arr.length) {
      var snap = arr.slice();
      for (var i = 0; i < snap.length; i++) {
        if (ev._stopImmediate) break;
        var fn = snap[i];
        if (arr.indexOf(fn) < 0) continue; // removed during dispatch
        ev.currentTarget = node;
        fn.call(node, ev);
      }
    }
    if (!ev._stopImmediate && typeof node["on" + ev.type] === "function") {
      ev.currentTarget = node;
      node["on" + ev.type].call(node, ev);
    }
  }

  function dispatchOn(node, ev) {
    if (!ev || !ev.type) throw new Error("dispatchEvent requires an Event with a type");
    if (!ev.target) ev.target = node;
    ev._stopProp = false;
    ev._stopImmediate = false;

    var path = [];
    var cur = node;
    while (cur) {
      path.push(cur);
      cur = cur.parentNode || null;
    }
    if (path[path.length - 1] !== W) {
      if (path.indexOf(DOC) < 0 && node !== DOC) path.push(DOC);
      path.push(W);
    }

    var limit = ev.bubbles ? path.length : 1;
    for (var i = 0; i < limit; i++) {
      if (ev._stopProp) break;
      invokeListenersOn(path[i], ev);
    }
    ev.currentTarget = null;
    return !ev.defaultPrevented;
  }

  // -------------------------------------------------------------------------
  // Selector matcher: tag, #id, .cls, [attr], [attr=val], :not(...), comma unions,
  // and simple descendant combinator.
  // -------------------------------------------------------------------------
  function splitSelectorGroups(sel) {
    var s = String(sel || "").trim();
    var groups = [];
    var cur = "";
    var depth = 0;
    var quote = "";
    for (var i = 0; i < s.length; i++) {
      var ch = s.charAt(i);
      if (quote) {
        cur += ch;
        if (ch === quote) quote = "";
        continue;
      }
      if (ch === '"' || ch === "'") { quote = ch; cur += ch; continue; }
      if (ch === "[") depth++;
      else if (ch === "]") depth--;
      if (ch === "," && depth === 0) {
        if (cur.trim()) groups.push(cur.trim());
        cur = "";
      } else {
        cur += ch;
      }
    }
    if (cur.trim()) groups.push(cur.trim());
    return groups;
  }

  function splitDescendantParts(group) {
    var parts = [];
    var cur = "";
    var depth = 0;
    var quote = "";
    for (var i = 0; i < group.length; i++) {
      var ch = group.charAt(i);
      if (quote) {
        cur += ch;
        if (ch === quote) quote = "";
        continue;
      }
      if (ch === '"' || ch === "'") { quote = ch; cur += ch; continue; }
      if (ch === "[") depth++;
      else if (ch === "]") depth--;
      if (depth === 0 && (ch === " " || ch === "\t" || ch === ">")) {
        if (cur.trim()) parts.push(cur.trim());
        cur = "";
      } else {
        cur += ch;
      }
    }
    if (cur.trim()) parts.push(cur.trim());
    return parts;
  }

  function parseCompound(part) {
    var c = { tag: "", id: "", classes: [], attrs: [], pseudos: [], nots: [] };
    var i = 0;
    var n = part.length;
    if (part.charAt(0) === "*") { c.tag = "*"; i = 1; }
    else {
      var m = /^[a-zA-Z][a-zA-Z0-9_-]*/.exec(part);
      if (m) { c.tag = m[0].toUpperCase(); i = m[0].length; }
    }
    while (i < n) {
      var ch = part.charAt(i);
      if (ch === "#") {
        var j = i + 1;
        while (j < n && !/[\s.#\[:]/i.test(part.charAt(j))) j++;
        c.id = part.slice(i + 1, j);
        i = j;
      } else if (ch === ".") {
        var k = i + 1;
        while (k < n && !/[\s.#\[:]/i.test(part.charAt(k))) k++;
        c.classes.push(part.slice(i + 1, k));
        i = k;
      } else if (ch === "[") {
        var end = part.indexOf("]", i);
        if (end < 0) end = n;
        var body = part.slice(i + 1, end).trim();
        var eq = body.indexOf("=");
        if (eq < 0) {
          c.attrs.push({ name: body.toLowerCase(), val: null });
        } else {
          var an = body.slice(0, eq).trim().toLowerCase();
          var av = body.slice(eq + 1).trim();
          if ((av.charAt(0) === '"' && av.charAt(av.length - 1) === '"') ||
              (av.charAt(0) === "'" && av.charAt(av.length - 1) === "'")) {
            av = av.slice(1, -1);
          }
          c.attrs.push({ name: an, val: av });
        }
        i = end + 1;
      } else if (ch === ":") {
        var pm = /^:([a-zA-Z-]+)(?:\(([^)]*)\))?/.exec(part.slice(i));
        if (pm) {
          if (pm[1] === "not" && pm[2]) c.nots.push(parseCompound(pm[2].trim()));
          else c.pseudos.push(pm[1]);
          i += pm[0].length;
        } else {
          i++;
        }
      } else {
        i++;
      }
    }
    return c;
  }

  function matchesCompound(el, c) {
    if (!el || el.nodeType !== 1) return false;
    if (c.tag && c.tag !== "*" && el.tagName !== c.tag) return false;
    if (c.id && el.getAttribute("id") !== c.id) return false;
    for (var i = 0; i < c.classes.length; i++) {
      if (!el.classList.contains(c.classes[i])) return false;
    }
    for (var j = 0; j < c.attrs.length; j++) {
      var a = c.attrs[j];
      if (!el.hasAttribute(a.name)) return false;
      if (a.val !== null && el.getAttribute(a.name) !== a.val) return false;
    }
    for (var p = 0; p < c.pseudos.length; p++) {
      var ps = c.pseudos[p];
      if (ps === "checked" && !el.checked && !el.selected) return false;
      if (ps === "disabled" && !el.disabled) return false;
      if (ps === "enabled" && el.disabled) return false;
      if (ps === "first-child" && (!el.parentNode || el.parentNode.children[0] !== el)) return false;
    }
    for (var n = 0; n < c.nots.length; n++) {
      if (matchesCompound(el, c.nots[n])) return false;
    }
    return true;
  }

  function matchesSelectorGroup(el, group) {
    var parts = splitDescendantParts(group);
    if (!parts.length) return false;
    var compounds = [];
    for (var i = 0; i < parts.length; i++) compounds.push(parseCompound(parts[i]));
    if (!matchesCompound(el, compounds[compounds.length - 1])) return false;
    var cur = el.parentNode;
    for (var idx = compounds.length - 2; idx >= 0; idx--) {
      while (cur && cur.nodeType === 1 && !matchesCompound(cur, compounds[idx])) {
        cur = cur.parentNode;
      }
      if (!cur || cur.nodeType !== 1) return false;
      cur = cur.parentNode;
    }
    return true;
  }

  function elementMatchesSelector(el, sel) {
    var groups = splitSelectorGroups(sel);
    for (var i = 0; i < groups.length; i++) {
      if (matchesSelectorGroup(el, groups[i])) return true;
    }
    return false;
  }

  function collectDescendants(root, includeRoot, out) {
    if (includeRoot && root.nodeType === 1) out.push(root);
    var kids = root.childNodes || [];
    for (var i = 0; i < kids.length; i++) {
      if (kids[i].nodeType === 1) {
        out.push(kids[i]);
        collectDescendants(kids[i], false, out);
      } else if (kids[i].nodeType === 11) {
        collectDescendants(kids[i], false, out);
      }
    }
  }

  // -------------------------------------------------------------------------
  // Nodes & Elements.
  // -------------------------------------------------------------------------
  var DOC = null;

  function NodeBase() {}

  Object.defineProperty(NodeBase.prototype, "childNodes", {
    configurable: true,
    get: function () { return this._childNodes; }
  });
  Object.defineProperty(NodeBase.prototype, "children", {
    configurable: true,
    get: function () {
      var out = [];
      for (var i = 0; i < this._childNodes.length; i++) {
        if (this._childNodes[i].nodeType === 1) out.push(this._childNodes[i]);
      }
      return out;
    }
  });
  Object.defineProperty(NodeBase.prototype, "firstChild", {
    configurable: true,
    get: function () { return this._childNodes.length ? this._childNodes[0] : null; }
  });
  Object.defineProperty(NodeBase.prototype, "lastChild", {
    configurable: true,
    get: function () {
      return this._childNodes.length ? this._childNodes[this._childNodes.length - 1] : null;
    }
  });
  Object.defineProperty(NodeBase.prototype, "parentElement", {
    configurable: true,
    get: function () {
      return this.parentNode && this.parentNode.nodeType === 1 ? this.parentNode : null;
    }
  });
  Object.defineProperty(NodeBase.prototype, "nextSibling", {
    configurable: true,
    get: function () {
      if (!this.parentNode) return null;
      var sib = this.parentNode._childNodes;
      var idx = sib.indexOf(this);
      return idx >= 0 && idx + 1 < sib.length ? sib[idx + 1] : null;
    }
  });
  Object.defineProperty(NodeBase.prototype, "previousSibling", {
    configurable: true,
    get: function () {
      if (!this.parentNode) return null;
      var sib = this.parentNode._childNodes;
      var idx = sib.indexOf(this);
      return idx > 0 ? sib[idx - 1] : null;
    }
  });
  Object.defineProperty(NodeBase.prototype, "nextElementSibling", {
    configurable: true,
    get: function () {
      var n = this.nextSibling;
      while (n && n.nodeType !== 1) n = n.nextSibling;
      return n;
    }
  });
  Object.defineProperty(NodeBase.prototype, "isConnected", {
    configurable: true,
    get: function () {
      var cur = this;
      while (cur) {
        if (cur.nodeType === 9) return true;
        cur = cur.parentNode;
      }
      return false;
    }
  });
  Object.defineProperty(NodeBase.prototype, "textContent", {
    configurable: true,
    get: function () {
      if (this.nodeType === 3) return this.data;
      var s = "";
      for (var i = 0; i < this._childNodes.length; i++) s += this._childNodes[i].textContent;
      return s;
    },
    set: function (v) {
      var str = v == null ? "" : String(v);
      if (this.nodeType === 3) { this.data = str; return; }
      for (var i = 0; i < this._childNodes.length; i++) this._childNodes[i].parentNode = null;
      this._childNodes.length = 0;
      if (str !== "") {
        var owner = this.nodeType === 9 ? this : (this.ownerDocument || DOC);
        this.appendChild(new StubTextNode(str, owner));
      }
    }
  });

  function isAncestorOf(maybeAnc, node) {
    var cur = node ? node.parentNode : null;
    while (cur) {
      if (cur === maybeAnc) return true;
      cur = cur.parentNode;
    }
    return false;
  }

  function detachFromParent(node) {
    if (node.parentNode) {
      var arr = node.parentNode._childNodes;
      var idx = arr.indexOf(node);
      if (idx >= 0) arr.splice(idx, 1);
      node.parentNode = null;
    }
  }

  NodeBase.prototype.appendChild = function (node) {
    if (!node) throw new Error("appendChild: node required");
    if (node.nodeType === 11) {
      var fragKids = node._childNodes.slice();
      for (var i = 0; i < fragKids.length; i++) this.appendChild(fragKids[i]);
      return node;
    }
    if (node === this || isAncestorOf(node, this)) {
      throw new Error("HierarchyRequestError: cannot append ancestor into descendant");
    }
    detachFromParent(node);
    this._childNodes.push(node);
    node.parentNode = this;
    if (this.nodeType === 9) node.ownerDocument = this;
    else if (this.ownerDocument) node.ownerDocument = this.ownerDocument;
    return node;
  };

  NodeBase.prototype.insertBefore = function (node, ref) {
    if (!node) throw new Error("insertBefore: node required");
    if (node.nodeType === 11) {
      var fk = node._childNodes.slice();
      for (var i = 0; i < fk.length; i++) this.insertBefore(fk[i], ref);
      return node;
    }
    if (ref === node) return node;
    detachFromParent(node);
    var idx = ref == null ? -1 : this._childNodes.indexOf(ref);
    if (idx < 0) idx = this._childNodes.length;
    this._childNodes.splice(idx, 0, node);
    node.parentNode = this;
    if (this.nodeType === 9) node.ownerDocument = this;
    else if (this.ownerDocument) node.ownerDocument = this.ownerDocument;
    return node;
  };

  NodeBase.prototype.removeChild = function (node) {
    var idx = this._childNodes.indexOf(node);
    if (idx < 0) throw new Error("NotFoundError: removeChild node is not a child");
    this._childNodes.splice(idx, 1);
    node.parentNode = null;
    if (DOC && DOC.activeElement && isDescendantOfDetached(node, DOC.activeElement)) {
      DOC.activeElement = DOC.body;
    }
    return node;
  };

  function isDescendantOfDetached(subtreeRoot, target) {
    var cur = target;
    while (cur) {
      if (cur === subtreeRoot) return true;
      cur = cur.parentNode;
    }
    return false;
  }

  NodeBase.prototype.replaceChild = function (newNode, oldNode) {
    var idx = this._childNodes.indexOf(oldNode);
    if (idx < 0) throw new Error("NotFoundError: replaceChild oldNode missing");
    if (newNode.nodeType === 11) {
      this.removeChild(oldNode);
      var fragKids = newNode._childNodes.slice();
      var ref = this._childNodes[idx] || null;
      for (var i = 0; i < fragKids.length; i++) this.insertBefore(fragKids[i], ref);
      return oldNode;
    }
    detachFromParent(newNode);
    this._childNodes[idx] = newNode;
    oldNode.parentNode = null;
    newNode.parentNode = this;
    newNode.ownerDocument = this.ownerDocument || this;
    return oldNode;
  };

  NodeBase.prototype.replaceChildren = function () {
    for (var i = 0; i < this._childNodes.length; i++) this._childNodes[i].parentNode = null;
    this._childNodes.length = 0;
    for (var j = 0; j < arguments.length; j++) {
      var a = arguments[j];
      if (a === null || a === undefined) continue;
      var node = (typeof a === "string" || typeof a === "number") ?
        new StubTextNode(String(a), this.ownerDocument || DOC) : a;
      this.appendChild(node);
    }
  };

  NodeBase.prototype.append = function () {
    for (var i = 0; i < arguments.length; i++) {
      var a = arguments[i];
      if (a === null || a === undefined) continue;
      this.appendChild((typeof a === "string") ? new StubTextNode(a, this.ownerDocument || DOC) : a);
    }
  };

  NodeBase.prototype.remove = function () {
    detachFromParent(this);
  };

  NodeBase.prototype.replaceWith = function () {
    var parent = this.parentNode;
    if (!parent) return;
    for (var i = 0; i < arguments.length; i++) {
      parent.insertBefore(arguments[i], this);
    }
    parent.removeChild(this);
  };

  NodeBase.prototype.contains = function (other) {
    if (!other) return false;
    if (other === this) return true;
    return isDescendantOfDetached(this, other);
  };

  NodeBase.prototype.querySelectorAll = function (sel) {
    var all = [];
    collectDescendants(this, false, all);
    var out = [];
    for (var i = 0; i < all.length; i++) {
      if (elementMatchesSelector(all[i], sel)) out.push(all[i]);
    }
    return out;
  };

  NodeBase.prototype.querySelector = function (sel) {
    var res = this.querySelectorAll(sel);
    return res.length ? res[0] : null;
  };

  NodeBase.prototype.addEventListener = function (type, fn) { addListenerTo(this, type, fn); };
  NodeBase.prototype.removeEventListener = function (type, fn) { removeListenerFrom(this, type, fn); };
  NodeBase.prototype.dispatchEvent = function (ev) { return dispatchOn(this, ev); };

  function StubTextNode(text, owner) {
    this.nodeType = 3;
    this.nodeName = "#text";
    this.data = String(text == null ? "" : text);
    this.parentNode = null;
    this.ownerDocument = owner || DOC;
    this._childNodes = [];
  }
  StubTextNode.prototype = Object.create(NodeBase.prototype);
  StubTextNode.prototype.constructor = StubTextNode;
  Object.defineProperty(StubTextNode.prototype, "nodeValue", {
    get: function () { return this.data; },
    set: function (v) { this.data = String(v); }
  });

  function StubFragment(owner) {
    this.nodeType = 11;
    this.nodeName = "#document-fragment";
    this.parentNode = null;
    this.ownerDocument = owner || DOC;
    this._childNodes = [];
  }
  StubFragment.prototype = Object.create(NodeBase.prototype);
  StubFragment.prototype.constructor = StubFragment;

  function kebabFromCamel(s) {
    return s.replace(/[A-Z]/g, function (ch) { return "-" + ch.toLowerCase(); });
  }
  function camelFromKebab(s) {
    return s.replace(/-([a-z0-9])/g, function (_m, ch) { return ch.toUpperCase(); });
  }

  // Shared-prototype dataset and classList accessors: zero per-element closures
  // and zero per-element Object.defineProperty calls on the hot createElement path.
  var DATASET_PROTO = Object.create(null);
  var SHARED_DS_ATTRS = {
    session: "data-session", theme: "data-theme", themePref: "data-theme-pref",
    itemId: "data-item-id", sessionName: "data-session-name",
    modalId: "data-modal-id", requestId: "data-request-id"
  };
  (function buildDatasetProto() {
    var names = Object.keys(SHARED_DS_ATTRS);
    for (var i = 0; i < names.length; i++) {
      (function (camel, dataAttr) {
        Object.defineProperty(DATASET_PROTO, camel, {
          configurable: true,
          enumerable: true,
          get: function () {
            var el = this._dsEl;
            var v = el.getAttribute(dataAttr);
            return v === null ? undefined : v;
          },
          set: function (val) {
            var el = this._dsEl;
            if (val === undefined || val === null) el.removeAttribute(dataAttr);
            else el.setAttribute(dataAttr, String(val));
          }
        });
      })(names[i], SHARED_DS_ATTRS[names[i]]);
    }
  })();

  function defineDatasetKey(el, dataAttr) {
    var camel = camelFromKebab(dataAttr.slice(5));
    if (Object.prototype.hasOwnProperty.call(SHARED_DS_ATTRS, camel)) return; // prototype accessor already covers it
    var ds = el._dataset;
    var desc = Object.getOwnPropertyDescriptor(ds, camel);
    if (desc && desc.get) return;
    Object.defineProperty(ds, camel, {
      configurable: true,
      enumerable: true,
      get: function () {
        var v = el.getAttribute(dataAttr);
        return v === null ? undefined : v;
      },
      set: function (val) {
        if (val === undefined || val === null) el.removeAttribute(dataAttr);
        else el.setAttribute(dataAttr, String(val));
      }
    });
  }

  function makeDataset(el) {
    var ds = Object.create(DATASET_PROTO);
    ds._dsEl = el;
    return ds;
  }

  var CLASSLIST_PROTO = (function () {
    function readClasses(el) {
      var raw = el.getAttribute("class") || "";
      var parts = raw.split(/\s+/);
      var out = [];
      for (var i = 0; i < parts.length; i++) if (parts[i]) out.push(parts[i]);
      return out;
    }
    function writeClasses(el, arr) {
      if (arr.length) el.setAttribute("class", arr.join(" "));
      else el.removeAttribute("class");
    }
    return {
      add: function () {
        var el = this._clEl;
        var arr = readClasses(el);
        for (var i = 0; i < arguments.length; i++) {
          var c = String(arguments[i]);
          if (c && arr.indexOf(c) < 0) arr.push(c);
        }
        writeClasses(el, arr);
      },
      remove: function () {
        var el = this._clEl;
        var arr = readClasses(el);
        var rm = [];
        for (var i = 0; i < arguments.length; i++) rm.push(String(arguments[i]));
        writeClasses(el, arr.filter(function (c) { return rm.indexOf(c) < 0; }));
      },
      contains: function (c) { return readClasses(this._clEl).indexOf(String(c)) >= 0; },
      toggle: function (c, force) {
        var cs = String(c);
        var has = this.contains(cs);
        var want = force !== undefined ? !!force : !has;
        if (want && !has) this.add(cs);
        else if (!want && has) this.remove(cs);
        return want;
      },
      replace: function (a, b) {
        if (!this.contains(a)) return false;
        this.remove(a);
        this.add(b);
        return true;
      },
      toString: function () { return this._clEl.getAttribute("class") || ""; },
      get length() { return readClasses(this._clEl).length; }
    };
  })();

  function makeClassList(el) {
    var cl = Object.create(CLASSLIST_PROTO);
    cl._clEl = el;
    return cl;
  }

  function intrinsicHeight(node) {
    if (!node) return 0;
    if (node.nodeType === 3) {
      var txt = node.data || "";
      var lines = txt.split("\n").length;
      return lines * 18;
    }
    if (node._fixedH !== undefined && node._fixedH !== null) return node._fixedH;
    var sum = 0;
    for (var i = 0; i < node._childNodes.length; i++) {
      sum += intrinsicHeight(node._childNodes[i]);
    }
    if (node._minH && sum < node._minH) sum = node._minH;
    if (node.nodeType === 1 && node.tagName === "DIALOG" && !node.open) return 0;
    return sum;
  }

  function StubElement(tag, owner) {
    this.nodeType = 1;
    this.tagName = String(tag || "div").toUpperCase();
    this.nodeName = this.tagName;
    this.localName = String(tag || "div").toLowerCase();
    this.parentNode = null;
    this.ownerDocument = owner || DOC;
    this._childNodes = [];
    this._attrs = Object.create(null);
    this._attrOrder = [];
    this._dataset = makeDataset(this);
    this.classList = makeClassList(this);

    this._value = "";
    this._valueSet = false;
    this.checked = false;
    this.selected = false;
    this.disabled = false;
    this.readOnly = false;
    this.required = false;
    this.multiple = false;
    this.indeterminate = false;
    this.selectionStart = 0;
    this.selectionEnd = 0;
    this.rows = 2;
    this.files = null;
    this._open = false;
    this._hidden = false;
    this._scrollTop = 0;
    this._clientH = this.id === "gchat-scroll" ? 200 : undefined;
    this._clientW = undefined;
    this.returnValue = "";
  }
  StubElement.prototype = Object.create(NodeBase.prototype);
  StubElement.prototype.constructor = StubElement;

  function reflectStrProp(prop, attr) {
    Object.defineProperty(StubElement.prototype, prop, {
      configurable: true,
      get: function () {
        var v = this.getAttribute(attr);
        return v === null ? "" : v;
      },
      set: function (v) { this.setAttribute(attr, String(v)); }
    });
  }
  reflectStrProp("id", "id");
  reflectStrProp("className", "class");
  reflectStrProp("type", "type");
  reflectStrProp("name", "name");
  reflectStrProp("title", "title");
  reflectStrProp("src", "src");
  reflectStrProp("alt", "alt");
  reflectStrProp("href", "href");
  reflectStrProp("placeholder", "placeholder");
  reflectStrProp("htmlFor", "for");
  reflectStrProp("accessKey", "accesskey");

  Object.defineProperty(StubElement.prototype, "open", {
    configurable: true,
    get: function () { return this._open || this.hasAttribute("open"); },
    set: function (v) {
      this._open = !!v;
      if (v) {
        if (!this.hasAttribute("open")) this._setAttrRaw("open", "");
      } else {
        this.removeAttribute("open");
      }
    }
  });
  Object.defineProperty(StubElement.prototype, "hidden", {
    configurable: true,
    get: function () { return !!(this._hidden || this.hasAttribute("hidden")); },
    set: function (v) {
      this._hidden = !!v;
      if (v) {
        if (!this.hasAttribute("hidden")) this._setAttrRaw("hidden", "");
      } else {
        this.removeAttribute("hidden");
      }
    }
  });
  Object.defineProperty(StubElement.prototype, "value", {
    configurable: true,
    get: function () {
      if (this._valueSet) return this._value;
      if (this.tagName === "OPTION") {
        var va = this.getAttribute("value");
        if (va !== null) return va;
        return this.textContent;
      }
      return this._value;
    },
    set: function (v) {
      this._value = v == null ? "" : String(v);
      this._valueSet = true;
      this.selectionStart = this._value.length;
      this.selectionEnd = this._value.length;
      if (this.tagName === "SELECT") this._syncSelectValue();
    }
  });
  Object.defineProperty(StubElement.prototype, "selectedIndex", {
    configurable: true,
    get: function () {
      if (this.tagName !== "SELECT") return -1;
      var opts = this.options;
      for (var i = 0; i < opts.length; i++) if (opts[i].selected) return i;
      return opts.length ? 0 : -1;
    },
    set: function (idx) {
      if (this.tagName !== "SELECT") return;
      var opts = this.options;
      for (var i = 0; i < opts.length; i++) opts[i].selected = i === Number(idx);
      var sel = opts[Number(idx)];
      if (sel) { this._value = sel.value; this._valueSet = true; }
    }
  });
  Object.defineProperty(StubElement.prototype, "options", {
    configurable: true,
    get: function () { return this.tagName === "SELECT" ? this.querySelectorAll("option") : []; }
  });
  StubElement.prototype.__setSelectIndex = function (want) {
    var opts = this.options;
    for (var i = 0; i < opts.length; i++) opts[i].selected = opts[i].value === String(want);
  };
  StubElement.prototype._syncSelectValue = function () {
    var opts = this.options;
    for (var i = 0; i < opts.length; i++) opts[i].selected = opts[i].value === this._value;
  };

  Object.defineProperty(StubElement.prototype, "dataset", {
    configurable: true,
    get: function () { return this._dataset; }
  });

  Object.defineProperty(StubElement.prototype, "isContentEditable", {
    configurable: true,
    get: function () { return this.getAttribute("contenteditable") === "true"; }
  });

  Object.defineProperty(StubElement.prototype, "clientHeight", {
    configurable: true,
    get: function () {
      if (this._clientH !== undefined) return this._clientH;
      return 200;
    },
    set: function (v) { this._clientH = Number(v) || 0; }
  });
  Object.defineProperty(StubElement.prototype, "clientWidth", {
    configurable: true,
    get: function () { return this._clientW !== undefined ? this._clientW : 800; },
    set: function (v) { this._clientW = Number(v) || 0; }
  });
  Object.defineProperty(StubElement.prototype, "offsetWidth", {
    configurable: true,
    get: function () { return this.hidden ? 0 : this.clientWidth; }
  });
  Object.defineProperty(StubElement.prototype, "offsetHeight", {
    configurable: true,
    get: function () { return this.hidden ? 0 : intrinsicHeight(this); }
  });
  Object.defineProperty(StubElement.prototype, "scrollHeight", {
    configurable: true,
    get: function () {
      var content = intrinsicHeight(this);
      var minH = this._minH || 0;
      return Math.max(this.clientHeight, content, minH);
    }
  });
  Object.defineProperty(StubElement.prototype, "scrollTop", {
    configurable: true,
    get: function () { return this._scrollTop || 0; },
    set: function (v) {
      var prev = this._scrollTop || 0;
      var s = Number(v);
      if (!isFinite(s)) s = 0;
      var maxTop = Math.max(0, this.scrollHeight - this.clientHeight);
      if (s < 0) s = 0;
      if (s > maxTop) s = maxTop;
      this._scrollTop = s;
      if (s !== prev) {
        var ev = new StubEvent("scroll", { bubbles: false, cancelable: false });
        dispatchOn(this, ev);
      }
    }
  });
  Object.defineProperty(StubElement.prototype, "offsetTop", {
    configurable: true,
    get: function () {
      if (!this.parentNode) return 0;
      var sibs = this.parentNode._childNodes;
      var sum = 0;
      for (var i = 0; i < sibs.length; i++) {
        if (sibs[i] === this) break;
        sum += intrinsicHeight(sibs[i]);
      }
      if (this.parentNode.id !== "gchat-stream" && this.parentNode.id !== "gchat-scroll") {
        sum += this.parentNode.offsetTop || 0;
      }
      return sum;
    }
  });

  StubElement.prototype._setAttrRaw = function (name, val) {
    if (!Object.prototype.hasOwnProperty.call(this._attrs, name)) this._attrOrder.push(name);
    this._attrs[name] = String(val);
  };

  StubElement.prototype.setAttribute = function (name, value) {
    var k = String(name).toLowerCase();
    var v = String(value);
    this._setAttrRaw(k, v);
    if (k === "open") this._open = true;
    if (k === "hidden") this._hidden = true;
    if (k === "value" && !this._valueSet) this._value = v;
    if (k === "class") { /* classList reads attribute live */ }
    if (k.indexOf("data-") === 0) defineDatasetKey(this, k);
  };

  StubElement.prototype.getAttribute = function (name) {
    var k = String(name).toLowerCase();
    if (Object.prototype.hasOwnProperty.call(this._attrs, k)) return this._attrs[k];
    if (k.indexOf("data-") === 0) {
      var camel = camelFromKebab(k.slice(5));
      if (Object.prototype.hasOwnProperty.call(this._dataset, camel)) {
        var desc = Object.getOwnPropertyDescriptor(this._dataset, camel);
        if (desc && !desc.get && this._dataset[camel] !== undefined) return String(this._dataset[camel]);
      }
    }
    return null;
  };

  StubElement.prototype.hasAttribute = function (name) {
    return Object.prototype.hasOwnProperty.call(this._attrs, String(name).toLowerCase());
  };

  StubElement.prototype.removeAttribute = function (name) {
    var k = String(name).toLowerCase();
    if (Object.prototype.hasOwnProperty.call(this._attrs, k)) {
      delete this._attrs[k];
      var idx = this._attrOrder.indexOf(k);
      if (idx >= 0) this._attrOrder.splice(idx, 1);
    }
    if (k === "open") this._open = false;
    if (k === "hidden") this._hidden = false;
  };

  StubElement.prototype.getAttributeNames = function () {
    return this._attrOrder.slice();
  };

  StubElement.prototype.matches = function (sel) { return elementMatchesSelector(this, sel); };
  StubElement.prototype.closest = function (sel) {
    var cur = this;
    while (cur && cur.nodeType === 1) {
      if (elementMatchesSelector(cur, sel)) return cur;
      cur = cur.parentNode;
    }
    return null;
  };
  StubElement.prototype.getRootNode = function () {
    var cur = this;
    while (cur.parentNode) cur = cur.parentNode;
    return cur;
  };
  StubElement.prototype.scrollIntoView = function (opts) { this.__lastScrollIntoView = opts || true; };
  StubElement.prototype.setSelectionRange = function (s, e) {
    var len = String(this.value || "").length;
    var ss = Number(s);
    var ee = Number(e);
    if (!isFinite(ss)) ss = 0;
    if (!isFinite(ee)) ee = ss;
    ss = Math.max(0, Math.min(len, Math.floor(ss)));
    ee = Math.max(0, Math.min(len, Math.floor(ee)));
    this.selectionStart = ss;
    this.selectionEnd = ee;
  };
  StubElement.prototype.select = function () { this.setSelectionRange(0, String(this.value || "").length); };

  StubElement.prototype.focus = function () {
    if (this.disabled || !DOC) return;
    var old = DOC.activeElement;
    if (old === this) return;
    DOC.activeElement = this;
    if (old && old !== DOC.body) {
      var bEv = new StubEvent("blur", { bubbles: false, cancelable: false, relatedTarget: this });
      dispatchOn(old, bEv);
      var foEv = new StubEvent("focusout", { bubbles: true, cancelable: false, relatedTarget: this });
      dispatchOn(old, foEv);
    }
    var fEv = new StubEvent("focus", { bubbles: false, cancelable: false, relatedTarget: old });
    dispatchOn(this, fEv);
    var fiEv = new StubEvent("focusin", { bubbles: true, cancelable: false, relatedTarget: old });
    dispatchOn(this, fiEv);
  };

  StubElement.prototype.blur = function () {
    if (!DOC || DOC.activeElement !== this) return;
    var old = this;
    DOC.activeElement = DOC.body;
    dispatchOn(old, new StubEvent("blur", { bubbles: false, cancelable: false, relatedTarget: DOC.body }));
    dispatchOn(old, new StubEvent("focusout", { bubbles: true, cancelable: false, relatedTarget: DOC.body }));
  };

  StubElement.prototype.click = function () {
    if (this.disabled) return;
    var ev = new StubEvent("click", { bubbles: true, cancelable: true });
    var notPrevented = dispatchOn(this, ev);
    if (notPrevented) {
      if (this.tagName === "INPUT" && this.type === "checkbox") {
        this.checked = !this.checked;
        dispatchOn(this, new StubEvent("input", { bubbles: true }));
        dispatchOn(this, new StubEvent("change", { bubbles: true }));
      } else if (this.tagName === "INPUT" && this.type === "radio") {
        this.checked = true;
        dispatchOn(this, new StubEvent("input", { bubbles: true }));
        dispatchOn(this, new StubEvent("change", { bubbles: true }));
      }
    }
  };

  StubElement.prototype.show = function () {
    this.open = true;
  };
  StubElement.prototype.showModal = function () {
    this.open = true;
    this.setAttribute("data-modal-open", "1");
  };
  StubElement.prototype.close = function (returnVal) {
    if (returnVal !== undefined) this.returnValue = String(returnVal);
    if (!this.open) return;
    this.open = false;
    this.removeAttribute("data-modal-open");
    if (!W.__deferDialogClose) {
      this.__closeEventFired = true;
      dispatchOn(this, new StubEvent("close", { bubbles: false, cancelable: false }));
    }
  };
  StubElement.prototype.getBoundingClientRect = function () {
    var h = intrinsicHeight(this);
    return { x: 0, y: 0, top: this.offsetTop || 0, left: 0, right: this.clientWidth || 800, bottom: (this.offsetTop || 0) + h, width: this.clientWidth || 800, height: h };
  };
  StubElement.prototype.__setHeight = function (h) { this._fixedH = Number(h); };
  StubElement.prototype.cloneNode = function (deep) {
    var c = new StubElement(this.localName, this.ownerDocument);
    for (var i = 0; i < this._attrOrder.length; i++) {
      var k = this._attrOrder[i];
      c.setAttribute(k, this._attrs[k]);
    }
    c._value = this._value;
    c._valueSet = this._valueSet;
    if (deep) {
      for (var j = 0; j < this._childNodes.length; j++) {
        var ch = this._childNodes[j];
        c.appendChild(ch.nodeType === 3 ? new StubTextNode(ch.data, c.ownerDocument) : ch.cloneNode(true));
      }
    }
    return c;
  };

  // -------------------------------------------------------------------------
  // Document & Window plumbing.
  // -------------------------------------------------------------------------
  function StubDocument() {
    this.nodeType = 9;
    this.nodeName = "#document";
    this.parentNode = null;
    this._childNodes = [];
    this.cookie = "";
    this.readyState = "complete";
    this.activeElement = null;
  }
  StubDocument.prototype = Object.create(NodeBase.prototype);
  StubDocument.prototype.constructor = StubDocument;
  StubDocument.prototype.createElement = function (tag) { return new StubElement(tag, this); };
  StubDocument.prototype.createElementNS = function (_ns, tag) { return new StubElement(tag, this); };
  StubDocument.prototype.createDocumentFragment = function () { return new StubFragment(this); };
  StubDocument.prototype.createTextNode = function (text) { return new StubTextNode(text, this); };
  StubDocument.prototype.getElementById = function (id) {
    if (id === null || id === undefined) return null;
    var sid = String(id);
    if (!sid) return null;
    var all = [];
    collectDescendants(this, false, all);
    for (var i = 0; i < all.length; i++) {
      if (all[i].getAttribute("id") === sid) return all[i];
    }
    return null;
  };
  StubDocument.prototype.querySelectorAll = function (sel) {
    var all = [];
    collectDescendants(this, false, all);
    var out = [];
    for (var i = 0; i < all.length; i++) {
      if (elementMatchesSelector(all[i], sel)) out.push(all[i]);
    }
    return out;
  };
  StubDocument.prototype.querySelector = function (sel) {
    var r = this.querySelectorAll(sel);
    return r.length ? r[0] : null;
  };
  StubDocument.prototype.hasFocus = function () { return true; };
  StubDocument.prototype.execCommand = function () {
    W.__execCommandCalls++;
    throw new Error("execCommand is forbidden in chat stub");
  };

  DOC = new StubDocument();
  W.document = DOC;
  W.__execCommandCalls = 0;
  Object.defineProperty(DOC, "documentElement", {
    configurable: true,
    get: function () {
      for (var i = 0; i < this._childNodes.length; i++) {
        if (this._childNodes[i].nodeType === 1) return this._childNodes[i];
      }
      return null;
    }
  });
  Object.defineProperty(DOC, "head", {
    configurable: true,
    get: function () { return this.querySelector("head"); }
  });
  Object.defineProperty(DOC, "body", {
    configurable: true,
    get: function () { return this.querySelector("body"); }
  });

  W.addEventListener = function (type, fn) { addListenerTo(W, type, fn); };
  W.removeEventListener = function (type, fn) { removeListenerFrom(W, type, fn); };
  W.dispatchEvent = function (ev) { return dispatchOn(W, ev); };
  W.getComputedStyle = function (el) {
    return {
      display: el && el.hidden ? "none" : (el && el.tagName === "DIALOG" && !el.open ? "none" : "block"),
      visibility: "visible",
      getPropertyValue: function () { return ""; }
    };
  };

  // -------------------------------------------------------------------------
  // Storage with whitelist support and throw-injection switches.
  // -------------------------------------------------------------------------
  var __localData = Object.create(null);
  var __sessionData = Object.create(null);
  var __storageThrows = false;
  var __storageGetterThrows = false;

  function makeStorageObject(backing) {
    function check() { if (__storageThrows) throw new Error("SecurityError: storage access denied"); }
    return {
      getItem: function (k) {
        check();
        k = String(k);
        return Object.prototype.hasOwnProperty.call(backing, k) ? backing[k] : null;
      },
      setItem: function (k, v) {
        check();
        backing[String(k)] = String(v);
      },
      removeItem: function (k) {
        check();
        delete backing[String(k)];
      },
      clear: function () {
        check();
        var keys = Object.keys(backing);
        for (var i = 0; i < keys.length; i++) delete backing[keys[i]];
      },
      key: function (i) {
        check();
        var keys = Object.keys(backing);
        return i >= 0 && i < keys.length ? keys[i] : null;
      }
    };
  }

  var __localStoreObj = makeStorageObject(__localData);
  var __sessionStoreObj = makeStorageObject(__sessionData);
  Object.defineProperty(__localStoreObj, "length", {
    get: function () { if (__storageThrows) throw new Error("SecurityError"); return Object.keys(__localData).length; }
  });
  Object.defineProperty(__sessionStoreObj, "length", {
    get: function () { if (__storageThrows) throw new Error("SecurityError"); return Object.keys(__sessionData).length; }
  });

  Object.defineProperty(W, "localStorage", {
    configurable: true,
    get: function () { if (__storageGetterThrows) throw new Error("SecurityError: getter denied"); return __localStoreObj; }
  });
  Object.defineProperty(W, "sessionStorage", {
    configurable: true,
    get: function () { if (__storageGetterThrows) throw new Error("SecurityError: getter denied"); return __sessionStoreObj; }
  });

  W.__setStorageThrows = function (b) { __storageThrows = !!b; };
  W.__setStorageGetterThrows = function (b) { __storageGetterThrows = !!b; };
  W.__dumpStorage = function () {
    var l = {}, s = {};
    Object.keys(__localData).forEach(function (k) { l[k] = __localData[k]; });
    Object.keys(__sessionData).forEach(function (k) { s[k] = __sessionData[k]; });
    return { localStorage: l, sessionStorage: s };
  };
  W.__clearStorage = function () {
    Object.keys(__localData).forEach(function (k) { delete __localData[k]; });
    Object.keys(__sessionData).forEach(function (k) { delete __sessionData[k]; });
  };

  // -------------------------------------------------------------------------
  // Location & history (string-only URL handling).
  // -------------------------------------------------------------------------
  W.__reloadCount = 0;
  W.__assignCalls = [];
  W.__historyCalls = [];

  var loc = {
    protocol: "http:",
    host: "127.0.0.1:8080",
    hostname: "127.0.0.1",
    port: "8080",
    origin: "http://127.0.0.1:8080",
    pathname: "/",
    search: "",
    hash: "",
    href: "http://127.0.0.1:8080/",
    reload: function () { W.__reloadCount++; },
    assign: function (u) { W.__assignCalls.push(String(u)); },
    replace: function (u) { W.__assignCalls.push(String(u)); }
  };
  W.location = loc;

  function applyStringURL(u) {
    var s = String(u || "");
    if (s.indexOf("http://") === 0 || s.indexOf("https://") === 0) {
      var schemeEnd = s.indexOf("://") + 3;
      var slashIdx = s.indexOf("/", schemeEnd);
      if (slashIdx < 0) s = "/";
      else s = s.slice(slashIdx);
    }
    var hash = "";
    var hi = s.indexOf("#");
    if (hi >= 0) { hash = s.slice(hi); s = s.slice(0, hi); }
    var search = "";
    var qi = s.indexOf("?");
    if (qi >= 0) { search = s.slice(qi); s = s.slice(0, qi); }
    loc.pathname = s || "/";
    loc.search = search;
    loc.hash = hash;
    loc.href = loc.origin + loc.pathname + loc.search + loc.hash;
  }
  W.__applyStringURL = applyStringURL;

  W.history = {
    replaceState: function (st, title, url) {
      W.__historyCalls.push({ state: st || null, title: title || "", url: url === undefined ? "" : String(url) });
      if (url !== undefined && url !== null) applyStringURL(url);
    },
    pushState: function (st, title, url) {
      if (url !== undefined && url !== null) applyStringURL(url);
    },
    back: function () {},
    state: null
  };

  // -------------------------------------------------------------------------
  // matchMedia.
  // -------------------------------------------------------------------------
  var __mqls = Object.create(null);
  var __mediaMatches = { "(prefers-color-scheme: light)": false };

  W.matchMedia = function (q) {
    q = String(q || "");
    if (__mqls[q]) return __mqls[q];
    var m = {
      media: q,
      matches: Object.prototype.hasOwnProperty.call(__mediaMatches, q) ? !!__mediaMatches[q] : false,
      onchange: null,
      _listeners: [],
      addEventListener: function (type, fn) { if (type === "change" && this._listeners.indexOf(fn) < 0) this._listeners.push(fn); },
      removeEventListener: function (type, fn) {
        if (type !== "change") return;
        var idx = this._listeners.indexOf(fn);
        if (idx >= 0) this._listeners.splice(idx, 1);
      },
      addListener: function (fn) { if (this._listeners.indexOf(fn) < 0) this._listeners.push(fn); },
      removeListener: function (fn) {
        var idx = this._listeners.indexOf(fn);
        if (idx >= 0) this._listeners.splice(idx, 1);
      },
      dispatchEvent: function (ev) {
        var snap = this._listeners.slice();
        for (var i = 0; i < snap.length; i++) snap[i].call(this, ev);
        if (typeof this.onchange === "function") this.onchange.call(this, ev);
        return !ev.defaultPrevented;
      }
    };
    __mqls[q] = m;
    return m;
  };

  W.__setMediaMatches = function (q, matches) {
    q = String(q);
    __mediaMatches[q] = !!matches;
    var m = W.matchMedia(q);
    m.matches = !!matches;
    m.dispatchEvent({ type: "change", media: q, matches: m.matches, target: m });
  };

  // -------------------------------------------------------------------------
  // WebSocket stub.
  // -------------------------------------------------------------------------
  W.__sockets = [];
  W.__allWSSent = [];

  function wsEmit(sock, type, ev) {
    ev.type = type;
    ev.target = sock;
    ev.currentTarget = sock;
    if (typeof sock["on" + type] === "function") sock["on" + type].call(sock, ev);
    var arr = sock._listeners[type];
    if (arr) {
      var snap = arr.slice();
      for (var i = 0; i < snap.length; i++) snap[i].call(sock, ev);
    }
  }

  function StubWebSocket(url) {
    this.url = String(url || "");
    this.protocol = "";
    this.readyState = 0;
    this.sent = [];
    this.closeCalls = [];
    this._listeners = Object.create(null);
    this.onopen = null;
    this.onmessage = null;
    this.onclose = null;
    this.onerror = null;
    W.__sockets.push(this);
  }
  StubWebSocket.CONNECTING = 0;
  StubWebSocket.OPEN = 1;
  StubWebSocket.CLOSING = 2;
  StubWebSocket.CLOSED = 3;
  StubWebSocket.prototype.CONNECTING = 0;
  StubWebSocket.prototype.OPEN = 1;
  StubWebSocket.prototype.CLOSING = 2;
  StubWebSocket.prototype.CLOSED = 3;

  StubWebSocket.prototype.addEventListener = function (type, fn) {
    if (!this._listeners[type]) this._listeners[type] = [];
    this._listeners[type].push(fn);
  };
  StubWebSocket.prototype.removeEventListener = function (type, fn) {
    var arr = this._listeners[type];
    if (!arr) return;
    var idx = arr.indexOf(fn);
    if (idx >= 0) arr.splice(idx, 1);
  };
  StubWebSocket.prototype.send = function (data) {
    if (this.readyState !== 1) {
      throw new Error("InvalidStateError: WebSocket.send called while readyState=" + this.readyState);
    }
    var s = String(data);
    this.sent.push(s);
    var parsed = null;
    try { parsed = JSON.parse(s); } catch (e) { parsed = null; }
    W.__allWSSent.push({ socketUrl: this.url, raw: s, parsed: parsed });
  };
  StubWebSocket.prototype.close = function (code, reason) {
    this.closeCalls.push({ code: code === undefined ? 1000 : code, reason: reason || "" });
    if (this.readyState === 3) return;
    this.readyState = 3;
    wsEmit(this, "close", { type: "close", code: code === undefined ? 1000 : code, reason: reason || "", wasClean: true });
  };

  W.WebSocket = StubWebSocket;
  W.__lastWS = function () { return W.__sockets.length ? W.__sockets[W.__sockets.length - 1] : null; };
  W.__pickWS = function (idx) {
    if (idx === undefined || idx === null) return W.__lastWS();
    return W.__sockets[idx] || null;
  };
  W.__openWS = function (idx) {
    var s = W.__pickWS(idx);
    if (!s) throw new Error("__openWS: no WebSocket at index " + idx);
    if (s.readyState === 3) return s;
    s.readyState = 1;
    wsEmit(s, "open", { type: "open" });
    return s;
  };
  W.__messageWS = function (msg, idx) {
    var s = W.__pickWS(idx);
    if (!s) throw new Error("__messageWS: no WebSocket");
    var data = typeof msg === "string" ? msg : JSON.stringify(msg);
    wsEmit(s, "message", { type: "message", data: data });
  };
  W.__closeWS = function (code, reason, idx) {
    var s = W.__pickWS(idx);
    if (!s) return;
    s.readyState = 3;
    wsEmit(s, "close", { type: "close", code: code === undefined ? 1006 : code, reason: reason || "", wasClean: code === 1000 });
  };
  W.__failWS = function (idx) {
    var s = W.__pickWS(idx);
    if (!s) return;
    wsEmit(s, "error", { type: "error" });
    W.__closeWS(1006, "transport error", idx);
  };

  // -------------------------------------------------------------------------
  // FormData, AbortController, clipboard, fetch, and _requestJSON.
  // -------------------------------------------------------------------------
  function StubFormData() {
    this.parts = [];
    this.__isFormData = true;
  }
  StubFormData.prototype.append = function (name, value, filename) {
    this.parts.push({ name: String(name), value: value, filename: filename });
  };
  StubFormData.prototype.get = function (name) {
    for (var i = 0; i < this.parts.length; i++) if (this.parts[i].name === name) return this.parts[i].value;
    return null;
  };
  StubFormData.prototype.has = function (name) { return this.get(name) !== null; };
  StubFormData.prototype.entries = function () { return this.parts.slice(); };
  W.FormData = StubFormData;

  function StubAbortController() {
    var fns = [];
    this.signal = {
      aborted: false,
      addEventListener: function (type, fn) { if (type === "abort") fns.push(fn); },
      removeEventListener: function (type, fn) {
        if (type !== "abort") return;
        var idx = fns.indexOf(fn);
        if (idx >= 0) fns.splice(idx, 1);
      }
    };
    this.abort = function (reason) {
      if (this.signal.aborted) return;
      this.signal.aborted = true;
      this.signal.reason = reason;
      var snap = fns.slice();
      for (var i = 0; i < snap.length; i++) snap[i]({ type: "abort", target: this.signal });
    };
  }
  W.AbortController = StubAbortController;

  W.__clipboard = { text: "", writes: [], denyWrites: false, denyReads: false };
  W.navigator = {
    userAgent: "goa-chat-dom-stub",
    platform: "TestOS",
    language: "en-US",
    clipboard: {
      writeText: function (text) {
        if (W.__clipboard.denyWrites) return syncReject(new Error("clipboard write denied"));
        var s = String(text == null ? "" : text);
        W.__clipboard.text = s;
        W.__clipboard.writes.push(s);
        return syncResolve(undefined);
      },
      readText: function () {
        if (W.__clipboard.denyReads) return syncReject(new Error("clipboard read denied"));
        return syncResolve(W.__clipboard.text);
      }
    }
  };

  W.__httpCalls = [];
  W.__httpQueue = [];
  W.__httpHandler = null;

  function headersObjFrom(specHeaders, defaultCT) {
    var map = Object.create(null);
    if (specHeaders) {
      Object.keys(specHeaders).forEach(function (k) { map[k.toLowerCase()] = String(specHeaders[k]); });
    }
    if (defaultCT && !map["content-type"]) map["content-type"] = defaultCT;
    return {
      get: function (k) {
        k = String(k).toLowerCase();
        return Object.prototype.hasOwnProperty.call(map, k) ? map[k] : null;
      },
      has: function (k) { return Object.prototype.hasOwnProperty.call(map, String(k).toLowerCase()); }
    };
  }

  function utf8Bytes(s) {
    return new TextEncoderStub().encode(s);
  }

  function makeFetchResponse(spec) {
    spec = spec || {};
    var status = spec.status !== undefined ? spec.status : 200;
    var ok = spec.ok !== undefined ? !!spec.ok : (status >= 200 && status < 300);
    var bodyText = "";
    if (typeof spec.text === "string") bodyText = spec.text;
    else if (spec.json !== undefined) bodyText = JSON.stringify(spec.json);
    var defaultCT = spec.json !== undefined ? "application/json" : (spec.bodyChunks ? "text/event-stream" : "application/json");
    var hdrs = headersObjFrom(spec.headers, defaultCT);

    var chunks = [];
    if (Array.isArray(spec.byteChunks)) {
      for (var b = 0; b < spec.byteChunks.length; b++) {
        chunks.push(spec.byteChunks[b] instanceof Uint8Array ? spec.byteChunks[b] : utf8Bytes(String(spec.byteChunks[b])));
      }
    } else if (Array.isArray(spec.bodyChunks)) {
      for (var i = 0; i < spec.bodyChunks.length; i++) chunks.push(utf8Bytes(String(spec.bodyChunks[i])));
    } else if (bodyText) {
      chunks.push(utf8Bytes(bodyText));
    }

    var bodyObj = null;
    if (spec.holdBody || chunks.length || spec.bodyChunks || spec.byteChunks) {
      var idx = 0;
      bodyObj = {
        getReader: function () {
          var closed = false;
          return {
            read: function () {
              if (spec.holdBody && !closed) return neverThenable();
              if (closed || idx >= chunks.length) return syncResolve({ done: true, value: undefined });
              return syncResolve({ done: false, value: chunks[idx++] });
            },
            cancel: function () { closed = true; return syncResolve(); },
            releaseLock: function () {}
          };
        }
      };
    }

    return {
      ok: ok,
      status: status,
      statusText: spec.statusText || "",
      headers: hdrs,
      body: bodyObj,
      json: function () {
        try {
          var j = spec.json !== undefined ? spec.json : JSON.parse(bodyText);
          return syncResolve(j);
        } catch (e) {
          return syncReject(e);
        }
      },
      text: function () { return syncResolve(bodyText); }
    };
  }
  W.__makeFetchResponse = makeFetchResponse;

  // Pushable SSE stream response for live streaming tests.
  W.__makePushableSSE = function () {
    var buffered = [];
    var waiters = [];
    var ended = false;
    var closedByClient = false;
    var ctrl = {
      pushes: 0,
      push: function (text) {
        if (ended || closedByClient) return;
        ctrl.pushes++;
        var val = utf8Bytes(String(text));
        if (waiters.length) {
          var w = waiters.shift();
          w({ done: false, value: val });
        } else {
          buffered.push(val);
        }
      },
      end: function () {
        if (ended) return;
        ended = true;
        while (waiters.length) {
          var w = waiters.shift();
          w({ done: true, value: undefined });
        }
      },
      fail: function () {
        if (ended) return;
        ended = true;
        while (waiters.length) {
          var w = waiters.shift();
          w.__reject ? w.__reject(new Error("stream failed")) : w({ done: true });
        }
      }
    };
    var body = {
      getReader: function () {
        return {
          read: function () {
            return {
              then: function (onOk, onErr) {
                if (closedByClient || ended) {
                  if (buffered.length) return onOk({ done: false, value: buffered.shift() });
                  return onOk({ done: true, value: undefined });
                }
                if (buffered.length) return onOk({ done: false, value: buffered.shift() });
                waiters.push(onOk);
                return undefined;
              }
            };
          },
          cancel: function () { closedByClient = true; ctrl.end(); return syncResolve(); },
          releaseLock: function () {}
        };
      }
    };
    ctrl.response = {
      ok: true,
      status: 200,
      headers: headersObjFrom({}, "text/event-stream"),
      body: body,
      json: function () { return syncReject(new Error("SSE body is stream")); },
      text: function () { return syncReject(new Error("SSE body is stream")); }
    };
    return ctrl;
  };

  W.__fetchCalls = [];
  W.__fetchQueue = [];
  W.__fetchHandler = null;

  W.fetch = function (url, opts) {
    W.__fetchCalls.push({ url: String(url), opts: opts || {} });
    if (typeof W.__fetchHandler === "function") {
      var r = W.__fetchHandler(String(url), opts || {});
      if (r && typeof r.then === "function") return r;
      if (r && typeof r.json === "function") return syncResolve(r);
      return syncResolve(makeFetchResponse(r));
    }
    if (W.__fetchQueue.length) {
      var item = W.__fetchQueue.shift();
      if (item && item.__reject) return syncReject(new Error("fetch rejected"));
      if (item && typeof item.json === "function") return syncResolve(item);
      return syncResolve(makeFetchResponse(item));
    }
    return syncReject(new Error("no fetch response stubbed for " + String(url)));
  };

  function __stubRequestJSON(url, opts) {
    opts = opts || {};
    var callRec = {
      url: String(url),
      method: opts.method || "GET",
      headers: {},
      rawBody: !!opts.rawBody,
      bodyIsFormData: !!(opts.body && opts.body.__isFormData),
      body: null
    };
    var h = opts.headers || {};
    Object.keys(h).forEach(function (k) { callRec.headers[k] = String(h[k]); });
    if (typeof opts.body === "string") callRec.body = opts.body;
    else if (opts.body !== undefined && opts.body !== null) callRec.body = null;
    W.__httpCalls.push(callRec);

    if (typeof W.__httpHandler === "function") {
      var r = W.__httpHandler(String(url), opts || {});
      if (r && typeof r.then === "function") return r;
      return syncResolve(r);
    }
    if (W.__httpQueue.length) {
      var item = W.__httpQueue.shift();
      if (item && item.__hold) return neverThenable();
      if (item && item.__reject) return syncReject(item.err || new Error("network error"));
      var isWrapper = item && ("ok" in item || "status" in item || "data" in item || "retryAfterMS" in item);
      var norm;
      if (isWrapper) {
        var st = item.status !== undefined ? item.status : (item.ok === false ? 500 : 200);
        norm = {
          ok: item.ok !== undefined ? !!item.ok : (st >= 200 && st < 300),
          status: st,
          data: item.data !== undefined ? item.data : null,
          retryAfterMS: item.retryAfterMS || 0
        };
      } else {
        norm = { ok: true, status: 200, data: item, retryAfterMS: 0 };
      }
      return syncResolve(norm);
    }
    return neverThenable();
  }
  W.__stubRequestJSON = __stubRequestJSON;

  W.__queueHTTP = function (item) { W.__httpQueue.push(item); };
  W.__queueHTTPReject = function (msg) { W.__httpQueue.push({ __reject: true, err: new Error(msg || "network") }); };
  W.__queueHTTPHold = function () { W.__httpQueue.push({ __hold: true }); };

  // -------------------------------------------------------------------------
  // Shell builder and test inspection helpers.
  // -------------------------------------------------------------------------
  function mk(tag, attrs, parent, text) {
    var e = DOC.createElement(tag);
    if (attrs) {
      Object.keys(attrs).forEach(function (k) {
        if (attrs[k] === null || attrs[k] === undefined) return;
        e.setAttribute(k, attrs[k]);
      });
    }
    if (text !== undefined && text !== null && text !== "") e.textContent = text;
    if (parent) parent.appendChild(e);
    return e;
  }

  W.__buildChatShell = function (cfg) {
    while (DOC._childNodes.length) {
      var old = DOC._childNodes.pop();
      old.parentNode = null;
    }
    var html = mk("html", { "lang": "en", "data-theme": cfg.theme || "dark", "data-theme-pref": "system" }, null);
    DOC.appendChild(html);

    var head = mk("head", {}, html);
    mk("meta", { "charset": "utf-8" }, head);
    mk("meta", { "name": "viewport", "content": "width=device-width, initial-scale=1" }, head);
    mk("meta", { "name": "referrer", "content": "no-referrer" }, head);
    mk("title", {}, head, "Goa Chat");
    mk("link", { "rel": "stylesheet", "href": "/assets/chat.css" }, head);
    var themeStyle = mk("style", { "nonce": "testnonce", "id": "gchat-theme" }, head, cfg.themeCSS || "");
    themeStyle._minH = 0;

    var bodyAttrs = {
      "data-session": cfg.sessionId || "",
      "data-plane": "chat",
      "data-default-ui": cfg.defaultUI || "chat",
      "data-server-read-only": cfg.serverReadOnly ? "true" : "false",
      "data-asset-v": "stubv1"
    };
    var body = mk("body", bodyAttrs, html);
    mk("a", { "class": "gchat-skip", "href": "#gchat-input" }, body, "Skip to message composer");
    mk("a", { "class": "gchat-skip", "href": "#gchat-stream" }, body, "Skip to conversation");

    var app = mk("div", { "id": "gchat-app", "class": "gchat-app" }, body);
    mk("aside", { "id": "gchat-sidebar", "class": "gchat-sidebar", "aria-label": "Sessions" }, app);
    var backdrop = mk("div", { "id": "gchat-backdrop", "class": "gchat-backdrop" }, app);
    backdrop.hidden = true;
    var mainCol = mk("div", { "class": "gchat-main" }, app);
    mk("header", { "id": "gchat-topbar", "class": "gchat-topbar" }, mainCol);
    mk("div", { "id": "gchat-notices", "class": "gchat-notices", "aria-label": "Notices" }, mainCol);
    var scroller = mk("main", { "id": "gchat-scroll", "class": "gchat-scroll" }, mainCol);
    scroller._clientH = 300;
    mk("ol", { "id": "gchat-stream", "class": "gchat-stream", "aria-label": "Conversation" }, scroller);
    mk("div", { "id": "gchat-bottom-anchor", "class": "gchat-bottom-anchor" }, scroller);
    var jump = mk("button", { "id": "gchat-jump-latest", "class": "gchat-jump-latest", "type": "button" }, mainCol);
    jump.textContent = "↓ Scroll to latest ";
    jump.appendChild(mk("span", { "id": "gchat-unread-count" }, null));
    jump.hidden = true;
    mk("section", { "id": "gchat-interactions-dock", "class": "gchat-interactions-dock", "aria-label": "Pending questions" }, mainCol);
    mk("section", { "id": "gchat-composer-region", "class": "gchat-composer-region", "aria-label": "Message composer" }, mainCol);

    mk("div", { "id": "gchat-modal-root" }, body);
    mk("div", { "id": "gchat-announcer", "class": "gchat-sr-only", "role": "status", "aria-live": "polite", "aria-atomic": "true" }, body);
    mk("div", { "id": "gchat-alerts", "class": "gchat-sr-only", "role": "alert", "aria-live": "assertive" }, body);
    var ns = mk("noscript", {}, body);
    mk("div", { "class": "gchat-noscript" }, ns, "JavaScript is disabled.");

    DOC.activeElement = body;
  };

  W.__initStubEnv = function (cfg) {
    cfg = cfg || {};
    __localData = Object.create(null);
    __sessionData = Object.create(null);
    __localStoreObj = makeStorageObject(__localData);
    Object.defineProperty(__localStoreObj, "length", {
      get: function () { if (__storageThrows) throw new Error("SecurityError"); return Object.keys(__localData).length; }
    });
    __sessionStoreObj = makeStorageObject(__sessionData);
    Object.defineProperty(__sessionStoreObj, "length", {
      get: function () { if (__storageThrows) throw new Error("SecurityError"); return Object.keys(__sessionData).length; }
    });
    __rebindStorageGetters();

    if (cfg.localStorage) {
      Object.keys(cfg.localStorage).forEach(function (k) { __localData[k] = String(cfg.localStorage[k]); });
    }
    if (cfg.sessionStorage) {
      Object.keys(cfg.sessionStorage).forEach(function (k) { __sessionData[k] = String(cfg.sessionStorage[k]); });
    }

    __mediaMatches["(prefers-color-scheme: light)"] = !!cfg.mediaLight;
    W.__deferDialogClose = !!cfg.deferClose;
    W.__buildChatShell(cfg);
    DOC.readyState = cfg.readyState || "complete";
    W.innerWidth = cfg.innerWidth || 1280;
    applyStringURL(cfg.locationPath || ("/s/" + encodeURIComponent(cfg.sessionId || "sess")) + (cfg.locationSearch || "") + (cfg.locationHash || ""));
  };

  function __rebindStorageGetters() {
    Object.defineProperty(W, "localStorage", {
      configurable: true,
      get: function () { if (__storageGetterThrows) throw new Error("SecurityError: getter denied"); return __localStoreObj; }
    });
    Object.defineProperty(W, "sessionStorage", {
      configurable: true,
      get: function () { if (__storageGetterThrows) throw new Error("SecurityError: getter denied"); return __sessionStoreObj; }
    });
  }

  W.__el = function (id) { return DOC.getElementById(id); };
  W.__text = function (idOrEl) {
    var e = typeof idOrEl === "string" ? DOC.getElementById(idOrEl) : idOrEl;
    return e ? e.textContent : "";
  };
  W.__all = function (sel) { return Array.prototype.slice.call(DOC.querySelectorAll(sel)); };
  W.__fireCancel = function (dlg) {
    return dlg.dispatchEvent(new StubEvent("cancel", { bubbles: false, cancelable: true }));
  };

  // Converts current client state into a plain JSON-serializable mirror.
  W.__stateObj = function () {
    var st = (W.GoaChat && W.GoaChat.getState) ? W.GoaChat.getState() : (W.GoaChat && W.GoaChat._activeState);
    if (!st) return null;
    var out = {};
    Object.keys(st).forEach(function (k) {
      var v = st[k];
      if (typeof v === "function") return;
      if (k === "outbox") {
        var om = {};
        if (v && typeof v.forEach === "function") {
          v.forEach(function (e, key) {
            if (!e) return;
            om[String(key)] = {
              id: e.id,
              kind: e.kind,
              retries: e.retries || 0,
              retransmitted: !!e.retransmitted,
              sentAt: e.sentAt || 0,
              state: e.state || "pending",
              clientRequestId: e.clientRequestId || "",
              optimisticID: e.optimisticID || "",
              envelopeRaw: e.envelopeRaw || "",
              rawBody: e.rawBody || "",
              bodyData: e.bodyData || null
            };
          });
        }
        out[k] = om;
        return;
      }
      if (v instanceof Map) {
        var m = {};
        v.forEach(function (val, key) { m[String(key)] = val; });
        out[k] = m;
        return;
      }
      if (k === "resyncTimer" || k === "resyncThrottleTimer") {
        out[k] = v !== null && v !== undefined;
        out["has_" + k] = v !== null && v !== undefined;
        return;
      }
      out[k] = v;
    });
    return out;
  };
})();
`
