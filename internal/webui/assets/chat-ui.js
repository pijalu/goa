/* Goa Native Chat — UI controller (composer, completion, stream, sidebar, theme). */
(function () {
  "use strict";

  var G = (window.GoaChat = window.GoaChat || {});

  var ctxRef = null;
  var initialized = false;

  var promptHistory = [];
  var promptHistoryIdx = -1;
  var promptHistoryStash = "";

  var pendingFilesByLocalID = Object.create(null);
  var chipTokenRetry = Object.create(null);
  var uploadsInFlight = 0;
  var lastUploadStartAt = -100000;
  var burstCount = 0;
  var uploadPumpTimer = null;

  var recentAppendPrefills = [];
  var lastRemovedSteer = null;
  var pendingRemoveSteerByActionID = Object.create(null);

  var announcedReqIDs = [];
  var lastAnnounceAt = -100000;
  var announcePendingTimer = null;
  var announcePendingText = "";

  var fullToolTextByItemID = Object.create(null);
  var loadingFullOutput = Object.create(null);
  var expiredToolOutput = Object.create(null);
  var outputLoadError = Object.create(null);

  var loadingOlder = false;
  var stickMode = true;
  var unreadCount = 0;
  var prevItemKeys = Object.create(null);
  var disclosureState = Object.create(null);
  var disclosuresExpanded = null;
  var toolDefaultOpen = null;
  var thinkingDefaultOpen = null;

  var activeMenu = null;
  var activeMenuTrigger = null;
  var sidebarCollapsed = false;
  var sidebarNarrowOpen = false;

  var themeMql = null;
  var themeMqlHandler = null;

  var compDebounceTimer = null;
  var completionRetryForSeq = -1;
  var selectedSteerTarget = "main";
  // Steering-target header control: a plain text label for the single-target
  // case, a <select> only when real orchestration targets exist.
  var steerRenderedSig = "";

  var toastTimers = Object.create(null);
  var toastActions = Object.create(null);

  var sessionRendered = false;
  var sidebarSearchInput = null;
  var sessionListEl = null;
  var branchesPanelEl = null;
  var lastBranchesSig = "";
  var topbarRefs = null;
  var composerRefs = null;
  var drawerEl = null;
  var drawerTitleEl = null;
  var drawerBodyEl = null;
  var drawerBuilt = false;
  var composerBuilt = false;

  function doc() { return window.document; }

  function el(tag, className, text) {
    var n = doc().createElement(tag);
    if (className) n.setAttribute("class", className);
    if (text !== undefined && text !== null) n.textContent = String(text);
    return n;
  }

  function btn(text, className, label) {
    var b = el("button", className || "gchat-btn", text);
    b.setAttribute("type", "button");
    if (label) b.setAttribute("aria-label", label);
    return b;
  }

  // Local inline-SVG icons: no remote assets, no inline style or event
  // attributes. Icons are decorative (aria-hidden); the button carries the
  // accessible name via aria-label/title.
  var ICON_NS = "http://www.w3.org/2000/svg";
  var ICON_PATHS = {
    menu: ["M3 5h18", "M3 12h18", "M3 19h18"],
    dots: ["M12 12h.01", "M19 12h.01", "M5 12h.01"],
    tools: ["M14.7 6.3a4 4 0 0 0-5.4 5.4L4 17l3 3 5.3-5.3a4 4 0 0 0 5.4-5.4l-2.6 2.6-2-2z"],
    info: ["M12 16v-4", "M12 8h.01", "M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0z"],
    diagnostics: ["M3 12h4l3-7 4 14 3-7h4"],
    send: ["M3 12l18-9-6 18-4-7-8-2z", "M11 14l10-11"],
    stop: ["M6 6h12v12H6z"],
    attach: ["M21.44 11.05l-9.19 9.19a6 6 0 0 1-8.49-8.49l9.19-9.19a4 4 0 0 1 5.66 5.66l-9.2 9.19a2 2 0 0 1-2.83-2.83l8.49-8.48"],
    file: ["M7 3h7l4 4v14H7z", "M14 3v5h5"],
    plus: ["M12 5v14", "M5 12h14"],
    x: ["M18 6L6 18", "M6 6l12 12"],
    check: ["M20 6L9 17l-5-5"],
    branch: ["M6 3v12", "M6 15a3 3 0 1 0 0 6 3 3 0 0 0 0-6z", "M18 6a3 3 0 1 0 0-6 3 3 0 0 0 0 6z", "M18 9a9 9 0 0 1-9 9"],
    copy: ["M9 9h13v13H9z", "M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"],
    trash: ["M3 6h18", "M8 6V4a1 1 0 0 1 1-1h6a1 1 0 0 1 1 1v2", "M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6"],
    pencil: ["M17 3a2.828 2.828 0 1 1 4 4L7.5 20.5 2 22l1.5-5.5L17 3z"],
    refresh: ["M1 4v6h6", "M3.51 15a9 9 0 1 0 2.13-9.36L1 10"],
    chevronUp: ["M18 15l-6-6-6 6"],
    chevronDown: ["M6 9l6 6 6-6"],
    expand: ["M15 3h6v6", "M9 21H3v-6", "M21 3l-7 7", "M3 21l7-7"],
    settings: ["M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z", "M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 0 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 0 1-2.83-2.83l.06-.06A1.65 1.65 0 0 0 4.68 15a1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 0 1 2.83-2.83l.06.06A1.65 1.65 0 0 0 9 4.68a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 0 1 2.83 2.83l-.06.06A1.65 1.65 0 0 0 19.4 9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"],
    collapse: ["M4 14h6v6", "M20 10h-6V4", "M14 10l7-7", "M3 21l7-7"],
    link: ["M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71", "M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"]
  };

  function svgIcon(name) {
    var svg = doc().createElementNS(ICON_NS, "svg");
    svg.setAttribute("class", "gchat-icon");
    svg.setAttribute("viewBox", "0 0 24 24");
    svg.setAttribute("aria-hidden", "true");
    svg.setAttribute("focusable", "false");
    var paths = ICON_PATHS[name] || [];
    for (var i = 0; i < paths.length; i++) {
      var p = doc().createElementNS(ICON_NS, "path");
      p.setAttribute("class", "gchat-icon-path");
      p.setAttribute("d", paths[i]);
      svg.appendChild(p);
    }
    return svg;
  }

  // iconBtn builds an icon-first control: inline SVG child, accessible name
  // (aria-label) and a matching tooltip (title), no bare text label.
  function iconBtn(iconName, className, label) {
    var b = btn("", className || "gchat-icon-btn", label);
    b.setAttribute("title", label);
    b.appendChild(svgIcon(iconName));
    return b;
  }

  function clearNode(n) {
    if (!n) return;
    if (typeof n.replaceChildren === "function") n.replaceChildren();
    else { while (n.firstChild) n.removeChild(n.firstChild); }
  }

  function cleanPlain(s, maxLen) {
    if (G.md && G.md.cleanPlain) return G.md.cleanPlain(s, maxLen);
    return String(s === null || s === undefined ? "" : s).slice(0, maxLen || 100000);
  }

  function getState() {
    return ctxRef && ctxRef.getState ? ctxRef.getState() : (G._activeState || null);
  }

  function getCtx(c) { return c || ctxRef; }

  function effectiveReadOnly(st) {
    st = st || getState();
    if (!st) return true;
    return !!(st.serverReadOnly || st.connReadOnly || st.role !== "driver" || (st.status && st.status.read_only));
  }

  function readOnlyReason(st) {
    st = st || getState();
    if (!st) return "This connection is read-only";
    if (st.serverReadOnly || (st.status && st.status.read_only)) {
      var base = "Server is read-only";
      if (sReason(st)) base += ": " + cleanPlain(st.status.read_only_reason, 200);
      return base;
    }
    if (st.role !== "driver") return "Viewer mode — a driver tab is controlling this session";
    return "This connection is read-only";
  }

  function sReason(st) {
    return st.status && typeof st.status.read_only_reason === "string" && st.status.read_only_reason.length > 0;
  }

  function apiUrl(path) {
    if (ctxRef && ctxRef.apiURL) return ctxRef.apiURL(path);
    if (G.apiURL) return G.apiURL(path);
    var st = getState();
    var sid = st && st.sessionId ? st.sessionId : "";
    return sid ? path + (path.indexOf("?") >= 0 ? "&" : "?") + "s=" + encodeURIComponent(sid) : path;
  }

  function walkElements(node, fn) {
    if (!node) return;
    var kids = node.children || [];
    for (var i = 0; i < kids.length; i++) {
      fn(kids[i]);
      walkElements(kids[i], fn);
    }
  }

  function collectByTag(node, tag, out) {
    var want = tag.toUpperCase();
    walkElements(node, function (n) {
      if ((n.tagName || "").toUpperCase() === want) out.push(n);
    });
    return out;
  }

  function containsNode(ancestor, node) {
    var cur = node;
    while (cur) {
      if (cur === ancestor) return true;
      cur = cur.parentNode || null;
    }
    return false;
  }

  function setDisabledCtrl(node, disabled, reason) {
    if (!node) return;
    node.disabled = !!disabled;
    if (disabled) {
      node.setAttribute("aria-disabled", "true");
      if (reason) node.setAttribute("title", reason);
    } else {
      node.removeAttribute("aria-disabled");
      var label = node.getAttribute("aria-label");
      if (label) node.setAttribute("title", label);
      else if (node.removeAttribute) node.removeAttribute("title");
    }
  }

  function utf8ByteLen(s) {
    var bytes = 0;
    for (var i = 0; i < s.length; i++) {
      var c = s.charCodeAt(i);
      if (c < 0x80) bytes += 1;
      else if (c < 0x800) bytes += 2;
      else if (c >= 0xd800 && c <= 0xdbff && i + 1 < s.length) {
        var c2 = s.charCodeAt(i + 1);
        if (c2 >= 0xdc00 && c2 <= 0xdfff) { bytes += 4; i++; }
        else bytes += 3;
      } else bytes += 3;
    }
    return bytes;
  }

  function formatBytes(n) {
    n = Number(n) || 0;
    if (n < 1024) return n + " B";
    if (n < 1048576) {
      var k = n / 1024;
      return (k < 10 ? k.toFixed(1) : Math.round(k)) + " KiB";
    }
    var m = n / 1048576;
    return (m < 10 ? m.toFixed(1) : Math.round(m)) + " MiB";
  }

  function padTwo(n) {
    return (n < 10 ? "0" : "") + String(n);
  }

  // formatMessageTime returns a semantic local display plus the exact UTC ISO
  // instant. Invalid or missing values are hidden (never "Invalid Date").
  function formatMessageTime(createdAtMS) {
    var invalid = { valid: false, datetime: "", display: "", title: "" };
    if (typeof createdAtMS !== "number" || !isFinite(createdAtMS) || createdAtMS <= 0) return invalid;
    var d = new Date(createdAtMS);
    if (isNaN(d.getTime())) return invalid;
    var display = padTwo(d.getHours()) + ":" + padTwo(d.getMinutes());
    var title = d.getFullYear() + "-" + padTwo(d.getMonth() + 1) + "-" + padTwo(d.getDate()) +
      " " + display + ":" + padTwo(d.getSeconds());
    return { valid: true, datetime: d.toISOString(), display: display, title: title };
  }

  function appendMessageTime(head, item) {
    if (!head || !item) return null;
    var t = formatMessageTime(item.created_at_ms);
    if (!t.valid) return null;
    var node = el("time", "gchat-msg-time", t.display);
    node.setAttribute("datetime", t.datetime);
    node.setAttribute("title", t.title);
    head.appendChild(node);
    return node;
  }

  function setSelectOptions(sel, values, current, labelsFn) {
    if (!sel) return;
    // Signature covers values AND rendered labels so a catalogue label rename
    // re-renders the options, not just a membership change.
    var sigParts = [];
    for (var s = 0; s < values.length; s++) {
      sigParts.push(String(values[s]) + "\u0000" + (labelsFn ? String(labelsFn(values[s], s)) : String(values[s])));
    }
    var sig = sigParts.join("\u0001");
    var curVal = sel.value;
    if (sel.__gchatOptSig !== sig) {
      sel.__gchatOptSig = sig;
      clearNode(sel);
      for (var i = 0; i < values.length; i++) {
        var opt = doc().createElement("option");
        opt.setAttribute("value", String(values[i]));
        opt.value = String(values[i]);
        opt.textContent = labelsFn ? labelsFn(values[i], i) : String(values[i]);
        sel.appendChild(opt);
      }
    }
    var want = current !== undefined && current !== null ? String(current) : "";
    var found = false;
    for (var j = 0; j < sel.children.length; j++) {
      if (sel.children[j].value === want) { found = true; break; }
    }
    if (found) {
      sel.value = want;
      sel.__setSelectIndex ? sel.__setSelectIndex(want) : null;
      for (var k = 0; k < sel.children.length; k++) {
        sel.children[k].selected = sel.children[k].value === want;
      }
    } else if (values.length && (!curVal || values.indexOf(curVal) < 0)) {
      sel.value = String(values[0]);
      for (var m = 0; m < sel.children.length; m++) {
        sel.children[m].selected = m === 0;
      }
    }
  }

  // ---------------------------------------------------------------------------
  // Theme vars and preference controller (§12.2 / locked CSS & Markdown rules).
  // ---------------------------------------------------------------------------

  // validThemePref accepts only the three user-selectable themes. "server" is
  // retired: a stored "server" (or any unknown value) migrates to "system".
  function validThemePref(p) {
    return p === "dark" || p === "light" || p === "system";
  }

  var DEFAULT_THEME_PREF = "system";

  function migrateStoredThemePref(stored) {
    // Rewrites a legacy/unknown stored preference to the default so the
    // migration is durable across reloads. Storage failures stay silent.
    if (G.storage) G.storage.setLocal("goa.chat.theme", DEFAULT_THEME_PREF);
    return DEFAULT_THEME_PREF;
  }

  function getThemePref() {
    var stored = G.storage ? G.storage.getLocal("goa.chat.theme") : null;
    if (stored) {
      if (validThemePref(stored)) return stored;
      return migrateStoredThemePref(stored);
    }
    var root = doc().documentElement;
    var ds = root && root.dataset ? root.dataset.themePref : "";
    if (ds && validThemePref(ds)) return ds;
    return DEFAULT_THEME_PREF;
  }

  function systemTheme() {
    try {
      if (typeof window.matchMedia === "function") {
        return window.matchMedia("(prefers-color-scheme: light)").matches ? "light" : "dark";
      }
    } catch (e) { /* ignore */ }
    return "dark";
  }

  function detachSystemListener() {
    if (themeMql && themeMqlHandler) {
      try {
        if (typeof themeMql.removeEventListener === "function") {
          themeMql.removeEventListener("change", themeMqlHandler);
        } else if (typeof themeMql.removeListener === "function") {
          themeMql.removeListener(themeMqlHandler);
        }
      } catch (e) { /* ignore */ }
    }
    themeMql = null;
    themeMqlHandler = null;
  }

  function attachSystemListener() {
    detachSystemListener();
    try {
      if (typeof window.matchMedia !== "function") return;
      var mql = window.matchMedia("(prefers-color-scheme: light)");
      themeMql = mql;
      themeMqlHandler = function (ev) {
        var root = doc().documentElement;
        if (!root || !root.dataset || root.dataset.themePref !== "system") return;
        var isLight = ev && typeof ev.matches === "boolean" ? ev.matches : systemTheme() === "light";
        root.dataset.theme = isLight ? "light" : "dark";
        root.setAttribute("data-theme", root.dataset.theme);
      };
      if (typeof mql.addEventListener === "function") mql.addEventListener("change", themeMqlHandler);
      else if (typeof mql.addListener === "function") mql.addListener(themeMqlHandler);
    } catch (e) { /* ignore */ }
  }

  function applyThemePreference(pref) {
    var p = validThemePref(pref) ? pref : DEFAULT_THEME_PREF;
    var root = doc().documentElement;
    if (!root) return;
    root.dataset.themePref = p;
    root.setAttribute("data-theme-pref", p);
    syncThemeSelect(p);

    detachSystemListener();

    if (p === "dark" || p === "light") {
      root.dataset.theme = p;
      root.setAttribute("data-theme", p);
      return;
    }
    // system: resolve from prefers-color-scheme and keep following it.
    var sys = systemTheme();
    root.dataset.theme = sys;
    root.setAttribute("data-theme", sys);
    attachSystemListener();
  }

  var THEME_VALUES = ["system", "light", "dark"];
  var THEME_LABELS = { system: "System", light: "Light", dark: "Dark" };

  function themeOptionLabel(v) {
    return THEME_LABELS[v] || String(v);
  }

  // syncThemeSelect mirrors the effective preference into the topbar select. It
  // only rewrites the control when the preference actually changed so an active
  // user interaction is never reset by an unrelated render.
  function syncThemeSelect(pref) {
    if (!topbarRefs || !topbarRefs.theme) return;
    var sel = topbarRefs.theme;
    var p = validThemePref(pref) ? pref : getThemePref();
    if (sel.__gchatThemePref === p && sel.children && sel.children.length === THEME_VALUES.length) return;
    sel.__gchatThemePref = p;
    setSelectOptions(sel, THEME_VALUES, p, themeOptionLabel);
  }

  function setThemePreference(pref) {
    var p = validThemePref(pref) ? pref : DEFAULT_THEME_PREF;
    if (G.storage) G.storage.setLocal("goa.chat.theme", p);
    applyThemePreference(p);
    return p;
  }

  // ---------------------------------------------------------------------------
  // Polite announcer (1500 ms throttle, clear-then-set, 200-char cap).
  // ---------------------------------------------------------------------------

  function announcePolite(text) {
    var cleaned = cleanPlain(text || "", 200);
    if (!cleaned) return;
    var now = G._clock.now();
    var announcer = doc().getElementById("gchat-announcer");
    function write(textToWrite) {
      var a = doc().getElementById("gchat-announcer") || announcer;
      if (!a) return;
      a.textContent = "";
      a.textContent = cleanPlain(textToWrite, 200).slice(0, 200);
    }
    if (now - lastAnnounceAt >= 1500) {
      if (announcePendingTimer !== null) {
        G._clock.clearTimeout(announcePendingTimer);
        announcePendingTimer = null;
      }
      lastAnnounceAt = now;
      announcePendingText = "";
      write(cleaned);
      return;
    }
    announcePendingText = cleaned;
    if (announcePendingTimer === null) {
      var wait = Math.max(10, 1500 - (now - lastAnnounceAt));
      announcePendingTimer = G._clock.setTimeout(function () {
        announcePendingTimer = null;
        lastAnnounceAt = G._clock.now();
        var t = announcePendingText;
        announcePendingText = "";
        if (t) write(t);
      }, wait);
    }
  }

  // ---------------------------------------------------------------------------
  // Toasts (max 4 in state.toasts, 4s/8s timers paused on hover/focus, no live role).
  // ---------------------------------------------------------------------------

  function toastDuration(level) { return level === "error" ? 8000 : 4000; }

  function clearToastTimer(tid) {
    var rec = toastTimers[tid];
    if (rec && rec.timerId !== null) G._clock.clearTimeout(rec.timerId);
    delete toastTimers[tid];
  }

  function removeToastByTid(tid) {
    var st = getState();
    if (st && Array.isArray(st.toasts)) {
      var next = [];
      for (var i = 0; i < st.toasts.length; i++) {
        if (st.toasts[i] && st.toasts[i].tid !== tid) next.push(st.toasts[i]);
      }
      st.toasts = next;
    }
    clearToastTimer(tid);
    delete toastActions[tid];
    renderToasts();
  }

  function armToastTimer(tid, ms) {
    clearToastTimer(tid);
    var duration = ms !== undefined ? ms : toastDurationFromState(tid);
    var now = G._clock.now();
    var timerId = G._clock.setTimeout(function () {
      delete toastTimers[tid];
      removeToastByTid(tid);
    }, duration);
    toastTimers[tid] = { timerId: timerId, dueAt: now + duration, remaining: duration, paused: false };
  }

  function toastDurationFromState(tid) {
    var st = getState();
    var list = st && Array.isArray(st.toasts) ? st.toasts : [];
    for (var i = 0; i < list.length; i++) {
      if (list[i] && list[i].tid === tid) return toastDuration(list[i].level);
    }
    return 4000;
  }

  function pauseToastTimer(tid) {
    var rec = toastTimers[tid];
    if (!rec || rec.paused) return;
    if (rec.timerId !== null) G._clock.clearTimeout(rec.timerId);
    rec.timerId = null;
    rec.remaining = Math.max(0, rec.dueAt - G._clock.now());
    rec.paused = true;
  }

  function resumeToastTimer(tid) {
    var rec = toastTimers[tid];
    if (!rec || !rec.paused) return;
    var ms = Math.max(50, rec.remaining || 0);
    var now = G._clock.now();
    rec.dueAt = now + ms;
    rec.remaining = ms;
    rec.paused = false;
    rec.timerId = G._clock.setTimeout(function () {
      delete toastTimers[tid];
      removeToastByTid(tid);
    }, ms);
  }

  function normalizeToastLevel(level) {
    return level === "warning" || level === "error" ? level : "info";
  }

  function trimToastsList(arr) {
    var out = arr.slice();
    while (out.length > 4) {
      var idx = -1;
      for (var i = 0; i < out.length; i++) {
        if (!out[i].sticky) { idx = i; break; }
      }
      if (idx < 0) idx = 0;
      var removed = out.splice(idx, 1)[0];
      if (removed && removed.tid !== undefined) {
        clearToastTimer(removed.tid);
        delete toastActions[removed.tid];
      }
    }
    return out;
  }

  function addLocalToast(level, text, sticky, actionLabel, actionFn) {
    var st = getState();
    if (!st) return null;
    if (!Array.isArray(st.toasts)) st.toasts = [];
    st.toastSeq = (st.toastSeq || 0) + 1;
    var lv = normalizeToastLevel(level);
    var toast = {
      level: lv,
      text: cleanPlain(text || "", 512),
      sticky: !!sticky,
      createdAtMS: G._clock.now(),
      tid: st.toastSeq
    };
    if (actionLabel) toast.actionLabel = String(actionLabel);
    st.toasts = trimToastsList(st.toasts.concat([toast]));
    if (actionFn) toastActions[toast.tid] = actionFn;
    if (!toast.sticky) armToastTimer(toast.tid, toastDuration(lv));
    renderToasts();
    return toast;
  }

  function renderToasts() {
    var body = doc().body;
    if (!body) return;
    var box = doc().getElementById("gchat-toasts");
    if (!box) {
      box = el("div", "gchat-toasts");
      box.setAttribute("id", "gchat-toasts");
      body.appendChild(box);
    }
    // Ensure no alert or live-region semantics on toasts.
    box.removeAttribute("aria-live");
    box.removeAttribute("role");

    var st = getState();
    var list = st && Array.isArray(st.toasts) ? st.toasts : [];
    var activeTids = Object.create(null);

    for (var i = 0; i < list.length; i++) {
      (function (t) {
        if (!t) return;
        var tid = t.tid !== undefined ? t.tid : i;
        activeTids[tid] = true;
        var node = null;
        for (var c = 0; c < box.children.length; c++) {
          if (box.children[c].getAttribute("data-toast-tid") === String(tid)) node = box.children[c];
        }
        if (!node) {
          node = el("div", "gchat-toast gchat-toast-" + normalizeToastLevel(t.level));
          node.setAttribute("data-toast-tid", String(tid));
          var bodySpan = el("span", "gchat-toast-body", t.text || "");
          node.appendChild(bodySpan);
          if (t.actionLabel) {
            var actB = btn(t.actionLabel, "gchat-btn gchat-toast-action");
            actB.addEventListener("click", function () {
              var fn = toastActions[tid];
              if (fn) { try { fn(); } catch (e) {} }
            });
            node.appendChild(actB);
          }
          var disB = iconBtn("x", "gchat-toast-dismiss", "Dismiss notification");
          disB.addEventListener("click", function () { removeToastByTid(tid); });
          node.appendChild(disB);

          node.addEventListener("mouseenter", function () { pauseToastTimer(tid); });
          node.addEventListener("focusin", function () { pauseToastTimer(tid); });
          node.addEventListener("mouseleave", function () { resumeToastTimer(tid); });
          node.addEventListener("focusout", function (ev) {
            if (ev && ev.relatedTarget && containsNode(node, ev.relatedTarget)) return;
            resumeToastTimer(tid);
          });
          box.appendChild(node);
          if (!t.sticky && !toastTimers[tid]) armToastTimer(tid, toastDuration(t.level));
        } else {
          var bs = node.children[0];
          if (bs && bs.textContent !== (t.text || "")) bs.textContent = t.text || "";
        }
      })(list[i]);
    }

    for (var k = box.children.length - 1; k >= 0; k--) {
      var ch = box.children[k];
      var key = ch.getAttribute("data-toast-tid");
      if (!key || !activeTids[key]) {
        if (key) clearToastTimer(key);
        box.removeChild(ch);
      }
    }
  }

  // ---------------------------------------------------------------------------
  // Sidebar drawer / narrow viewport / collapse helpers.
  // ---------------------------------------------------------------------------

  function isNarrowViewport() {
    if (typeof window.innerWidth === "number" && window.innerWidth > 0) return window.innerWidth < 960;
    try {
      if (typeof window.matchMedia === "function" && window.matchMedia("(max-width: 959px)").matches) return true;
    } catch (e) { /* ignore */ }
    return false;
  }

  function applySidebarClasses() {
    var app = doc().getElementById("gchat-app");
    var sidebar = doc().getElementById("gchat-sidebar");
    var backdrop = doc().getElementById("gchat-backdrop");
    var body = doc().body;
    var mainCol = doc().querySelector ? doc().querySelector(".gchat-main") : null;
    var narrowOpen = sidebarNarrowOpen;

    if (app && app.classList) {
      app.classList.toggle("gchat-sidebar-collapsed", !narrowOpen && sidebarCollapsed);
      app.classList.toggle("gchat-sidebar-open", narrowOpen);
    }
    if (sidebar && sidebar.classList) {
      sidebar.classList.toggle("gchat-sidebar-open", narrowOpen);
      sidebar.classList.toggle("gchat-sidebar-closed", !narrowOpen && sidebarCollapsed);
    }
    if (body && body.classList) {
      body.classList.toggle("gchat-sidebar-open", narrowOpen);
      body.classList.toggle("gchat-sidebar-collapsed", !narrowOpen && sidebarCollapsed);
    }
    if (backdrop) backdrop.hidden = !narrowOpen;
    if (mainCol) {
      if (narrowOpen) mainCol.setAttribute("inert", "");
      else mainCol.removeAttribute("inert");
    }
  }

  function closeSidebarDrawer() {
    sidebarNarrowOpen = false;
    applySidebarClasses();
    var tog = doc().getElementById("gchat-sidebar-toggle");
    if (tog && typeof tog.focus === "function") {
      try { tog.focus(); } catch (e) { /* ignore */ }
    }
  }

  function toggleSidebar() {
    if (isNarrowViewport()) {
      sidebarNarrowOpen = !sidebarNarrowOpen;
      applySidebarClasses();
      return;
    }
    sidebarCollapsed = !sidebarCollapsed;
    if (G.storage) G.storage.setLocal("goa.chat.sidebarCollapsed", sidebarCollapsed ? "1" : "0");
    applySidebarClasses();
  }

  // ---------------------------------------------------------------------------
  // Topbar rendering.
  // ---------------------------------------------------------------------------

  function buildTopbar() {
    var bar = doc().getElementById("gchat-topbar");
    if (!bar) return;
    clearNode(bar);

    var sbBtn = iconBtn("menu", "gchat-icon-btn", "Toggle sidebar");
    sbBtn.setAttribute("id", "gchat-sidebar-toggle");
    sbBtn.addEventListener("click", function () { toggleSidebar(); });
    bar.appendChild(sbBtn);

    // Brand wordmark lives in the MAIN panel topbar (not the sidebar): it
    // stays visible whichever sidebar state the user prefers (issue 9).
    var titleWrap = el("span", "gchat-topbar-title");
    titleWrap.setAttribute("id", "gchat-topbar-title");
    var logo = el("img", "gchat-topbar-logo");
    logo.setAttribute("src", "/assets/goa-icon.png" + assetVQuery());
    logo.setAttribute("alt", "");
    logo.setAttribute("aria-hidden", "true");
    logo.setAttribute("draggable", "false");
    titleWrap.appendChild(logo);
    titleWrap.appendChild(doc().createTextNode("goa"));
    bar.appendChild(titleWrap);

    var roBadge = el("span", "gchat-badge-readonly", "Read-only");
    roBadge.setAttribute("id", "gchat-readonly-badge");
    roBadge.hidden = true;
    bar.appendChild(roBadge);

    var spacer = el("span", "gchat-topbar-spacer");
    spacer.setAttribute("aria-hidden", "true");
    bar.appendChild(spacer);

    var group = el("div", "gchat-topbar-group gchat-topbar-actions");

    var toolsBtn = iconBtn("tools", "gchat-icon-btn", "Configure tools");
    toolsBtn.setAttribute("id", "gchat-tools-btn");
    var toolsCount = el("span", "gchat-tool-count");
    toolsCount.setAttribute("aria-hidden", "true");
    toolsBtn.appendChild(toolsCount);
    toolsBtn.addEventListener("click", function () {
      setConfigMenuOpen(false, false);
      setDisplayMenuOpen(false, false);
      if (G.modal) G.modal.openTools(getCtx());
    });
    group.appendChild(toolsBtn);

    var diagBtn = iconBtn("diagnostics", "gchat-icon-btn", "Open diagnostics");
    diagBtn.setAttribute("id", "gchat-diagnostics-btn");
    diagBtn.addEventListener("click", function () {
      setConfigMenuOpen(false, false);
      setDisplayMenuOpen(false, false);
      if (G.modal) G.modal.openDiagnostics(getCtx());
    });
    group.appendChild(diagBtn);

    var displayBtn = iconBtn("dots", "gchat-icon-btn gchat-display-btn", "Display options");
    displayBtn.setAttribute("id", "gchat-display-menu-btn");
    displayBtn.setAttribute("aria-haspopup", "true");
    displayBtn.setAttribute("aria-expanded", "false");
    displayBtn.setAttribute("aria-controls", "gchat-display-menu");
    group.appendChild(displayBtn);

    var configBtn = iconBtn("settings", "gchat-icon-btn gchat-config-btn", "Settings");
    configBtn.setAttribute("id", "gchat-config-btn");
    configBtn.setAttribute("aria-haspopup", "true");
    configBtn.setAttribute("aria-expanded", "false");
    configBtn.setAttribute("aria-controls", "gchat-config-menu");
    group.appendChild(configBtn);
    bar.appendChild(group);

    // Show reasoning and Theme live inside the cog menu mounted OUTSIDE
    // #gchat-topbar (a <select> must never live inside #gchat-topbar).
    var reasonWrap = el("label", "gchat-toggle");
    reasonWrap.setAttribute("for", "gchat-show-reasoning");
    var reasonChk = el("input", "gchat-toggle-input");
    reasonChk.setAttribute("id", "gchat-show-reasoning");
    reasonChk.setAttribute("type", "checkbox");
    reasonChk.setAttribute("aria-label", "Show reasoning");
    reasonChk.checked = getShowThinking();
    reasonChk.addEventListener("change", function () {
      reasonChk.checked = setShowThinking(!!reasonChk.checked);
    });
    reasonWrap.appendChild(reasonChk);
    reasonWrap.appendChild(el("span", "gchat-toggle-text", "Show reasoning"));

    var themeSel = el("select", "gchat-select");
    themeSel.setAttribute("id", "gchat-theme-select");
    themeSel.setAttribute("aria-label", "Theme");
    themeSel.addEventListener("change", function () {
      if (themeSel.value) setThemePreference(themeSel.value);
    });

    var configMenu = buildConfigMenu(reasonWrap, themeSel);
    var disp = buildDisplayMenu();
    configBtn.addEventListener("click", function () {
      setConfigMenuOpen(!isConfigMenuOpen(), false);
    });
    displayBtn.addEventListener("click", function () {
      setDisplayMenuOpen(!isDisplayMenuOpen(), false);
    });

    topbarRefs = {
      summaryLine: null, summaryProvider: null, summaryName: null,
      summaryLevel: null, summaryQuota: null, usageLine: null,
      mode: null, autonomy: null,
      steer: null, steerSlot: null, pluginSegments: null, ctxWrap: null, ctxProg: null, ctxText: null,
      spinnerFrame: null, spinnerText: null,
      roBadge: roBadge, theme: themeSel, showReasoning: reasonChk, disclosures: disp.toggle,
      tools: toolsBtn, toolsCount: toolsCount, configBtn: configBtn, configMenu: configMenu,
      displayBtn: displayBtn, displayMenu: disp.menu,
      toolStateSelect: disp.toolSelect, thinkingStateSelect: disp.thinkingSelect
    };
    syncDisclosureSelects();
  }

  // buildConfigMenu mounts the cog dropdown as a sibling of #gchat-topbar under
  // .gchat-main (position: relative), styled purely via CSS classes.
  function buildConfigMenu(reasonWrap, themeSel) {
    var bar = doc().getElementById("gchat-topbar");
    var host = doc().querySelector(".gchat-main") || (bar && bar.parentNode);
    if (!host) return null;
    var prev = doc().getElementById("gchat-config-menu");
    if (prev && prev.parentNode) prev.parentNode.removeChild(prev);

    var menu = el("div", "gchat-config-menu");
    menu.setAttribute("id", "gchat-config-menu");
    menu.setAttribute("aria-label", "Configuration");
    menu.hidden = true;

    var cmdBtn = btn("", "gchat-config-cmd", "/config");
    cmdBtn.setAttribute("id", "gchat-config-open-cmd");
    cmdBtn.setAttribute("title", "Run /config — Configuration");
    cmdBtn.appendChild(el("span", "gchat-config-cmd-name", "/config"));
    cmdBtn.appendChild(el("span", "gchat-config-cmd-hint", "Configuration"));
    cmdBtn.addEventListener("click", function () {
      setConfigMenuOpen(false, false);
      var c = getCtx();
      if (c && c.sendAction) c.sendAction("command.run", { command: "/config", args: "" }, null);
    });
    menu.appendChild(cmdBtn);

    var sep = el("div", "gchat-config-menu-sep");
    sep.setAttribute("aria-hidden", "true");
    menu.appendChild(sep);

    menu.appendChild(reasonWrap);

    var themeRow = el("div", "gchat-config-theme-row");
    var themeLbl = el("label", "gchat-config-field-label", "Theme");
    themeLbl.setAttribute("for", "gchat-theme-select");
    themeRow.appendChild(themeLbl);
    themeRow.appendChild(themeSel);
    menu.appendChild(themeRow);

    host.appendChild(menu);
    return menu;
  }

  function isConfigMenuOpen() {
    var m = topbarRefs && topbarRefs.configMenu;
    return !!(m && !m.hidden);
  }

  function setConfigMenuOpen(open, restoreFocus) {
    if (!topbarRefs || !topbarRefs.configMenu || !topbarRefs.configBtn) return;
    var menu = topbarRefs.configMenu;
    var btnEl = topbarRefs.configBtn;
    open = !!open;
    menu.hidden = !open;
    btnEl.setAttribute("aria-expanded", open ? "true" : "false");
    if (open) setDisplayMenuOpen(false, false);
    if (!open && restoreFocus && typeof btnEl.focus === "function") {
      try { btnEl.focus(); } catch (e) { /* ignore */ }
    }
  }

  function handleConfigMenuOutsidePointer(ev) {
    if (!isConfigMenuOpen()) return;
    var target = ev && ev.target;
    if (containsNode(topbarRefs.configMenu, target) || containsNode(topbarRefs.configBtn, target)) return;
    setConfigMenuOpen(false, false);
  }

  function scopeOption(value, label) {
    var opt = el("option", "", label);
    opt.setAttribute("value", value);
    return opt;
  }

  function buildScopeSelectRow(menu, labelText, id, ariaLabel, scope) {
    var row = el("div", "gchat-config-theme-row gchat-display-scope-row");
    var lbl = el("label", "gchat-config-field-label", labelText);
    lbl.setAttribute("for", id);
    var sel = el("select", "gchat-select");
    sel.setAttribute("id", id);
    sel.setAttribute("aria-label", ariaLabel);
    sel.appendChild(scopeOption("expanded", "Expanded"));
    sel.appendChild(scopeOption("collapsed", "Collapsed"));
    sel.addEventListener("change", function () {
      setDisclosureScopeOpen(scope, sel.value === "expanded");
    });
    row.appendChild(lbl);
    row.appendChild(sel);
    menu.appendChild(row);
    return sel;
  }

  // buildDisplayMenu mounts the collapse/display dropdown under .gchat-main
  // (outside #gchat-topbar so its <select> elements never enter the title bar).
  function buildDisplayMenu() {
    var result = { menu: null, toggle: null, toolSelect: null, thinkingSelect: null };
    var bar = doc().getElementById("gchat-topbar");
    var host = doc().querySelector(".gchat-main") || (bar && bar.parentNode);
    if (!host) return result;
    var prev = doc().getElementById("gchat-display-menu");
    if (prev && prev.parentNode) prev.parentNode.removeChild(prev);

    var menu = el("div", "gchat-config-menu gchat-display-menu");
    menu.setAttribute("id", "gchat-display-menu");
    menu.setAttribute("aria-label", "Display options");
    menu.hidden = true;

    var disclosureBtn = iconBtn("expand", "gchat-icon-btn gchat-disclosure-toggle", "Expand all cards and disclosures");
    disclosureBtn.setAttribute("id", "gchat-disclosure-toggle");
    disclosureBtn.addEventListener("click", function () {
      setDisclosuresExpanded(disclosuresExpanded === null || !disclosuresExpanded);
    });

    var allRow = el("div", "gchat-display-all-row");
    allRow.appendChild(el("span", "gchat-config-field-label", "All cards"));
    allRow.appendChild(disclosureBtn);
    menu.appendChild(allRow);

    var actions = el("div", "gchat-display-actions");
    var expandB = btn("Expand all", "gchat-btn gchat-display-action", "Expand all cards and disclosures");
    expandB.setAttribute("id", "gchat-expand-all-btn");
    expandB.addEventListener("click", function () { setDisclosureScopeOpen("all", true); });
    var collapseB = btn("Collapse all", "gchat-btn gchat-display-action", "Collapse all cards and disclosures");
    collapseB.setAttribute("id", "gchat-collapse-all-btn");
    collapseB.addEventListener("click", function () { setDisclosureScopeOpen("all", false); });
    actions.appendChild(expandB);
    actions.appendChild(collapseB);
    menu.appendChild(actions);

    result.toolSelect = buildScopeSelectRow(menu, "Tool calls", "gchat-tool-state-select", "Tool calls collapse state", "tool");
    result.thinkingSelect = buildScopeSelectRow(menu, "Thinking blocks", "gchat-thinking-state-select", "Thinking blocks collapse state", "thinking");
    host.appendChild(menu);

    result.menu = menu;
    result.toggle = disclosureBtn;
    return result;
  }

  function isDisplayMenuOpen() {
    return !!(topbarRefs && topbarRefs.displayMenu && !topbarRefs.displayMenu.hidden);
  }

  function setDisplayMenuOpen(open, restoreFocus) {
    if (!topbarRefs || !topbarRefs.displayMenu || !topbarRefs.displayBtn) return;
    var menu = topbarRefs.displayMenu;
    var btnEl = topbarRefs.displayBtn;
    open = !!open;
    menu.hidden = !open;
    btnEl.setAttribute("aria-expanded", open ? "true" : "false");
    if (open) setConfigMenuOpen(false, false);
    if (!open && restoreFocus && typeof btnEl.focus === "function") {
      try { btnEl.focus(); } catch (e) { /* ignore */ }
    }
  }

  function handleDisplayMenuOutsidePointer(ev) {
    if (!isDisplayMenuOpen()) return;
    var target = ev && ev.target;
    if (containsNode(topbarRefs.displayMenu, target) || containsNode(topbarRefs.displayBtn, target)) return;
    setDisplayMenuOpen(false, false);
  }

  // buildStatusBar mounts the single chat status line at the top of the
  // composer region: the TUI modeline as one row — model summary (opens the
  // model picker), persona │ autonomy selects, steering target. Previously
  // this block lived at the bottom of the sidebar; it belongs to the chat
  // view so it stays visible with the sidebar closed (issues 3+9).
  function buildStatusBar(region) {
    var statusBar = el("div", "gchat-status-bar");
    statusBar.setAttribute("id", "gchat-status-bar");
    statusBar.setAttribute("role", "status");
    statusBar.setAttribute("aria-label", "Chat status: model, persona, autonomy and usage");

    // Model summary button: the TUI status-bar model line on one nowrap row —
    // "(provider) model • level • [quota]" plus usage figures and the inline
    // context meter. Clicking it opens the model picker (search + list + effort).
    var summary = btn("", "gchat-model-summary", "Model, effort and usage — open model picker");
    summary.setAttribute("id", "gchat-model-summary");
    summary.addEventListener("click", function () {
      if (G.modal && G.modal.openModelPicker) G.modal.openModelPicker(getCtx());
    });
    var line1 = el("span", "gchat-model-line");
    line1.setAttribute("id", "gchat-model-line");
    var mProv = el("span", "gchat-model-provider");
    mProv.setAttribute("id", "gchat-model-line-provider");
    var mName = el("span", "gchat-model-name");
    mName.setAttribute("id", "gchat-model-line-name");
    var mLevel = el("span", "gchat-model-level");
    mLevel.setAttribute("id", "gchat-model-line-level");
    var mQuota = el("span", "gchat-model-quota-inline");
    mQuota.setAttribute("id", "gchat-model-line-quota");
    line1.appendChild(mProv);
    line1.appendChild(mName);
    line1.appendChild(mLevel);
    line1.appendChild(mQuota);

    var usageLine = el("span", "gchat-usage-line");
    usageLine.setAttribute("id", "gchat-usage-line");
    line1.appendChild(usageLine);

    var ctxWrap = el("span", "gchat-context-indicator");
    ctxWrap.setAttribute("id", "gchat-context-indicator");
    ctxWrap.setAttribute("aria-label", "Context usage");
    var ctxProg = el("progress", "gchat-context-meter");
    ctxProg.setAttribute("id", "gchat-context-progress");
    ctxProg.setAttribute("max", "100");
    ctxProg.setAttribute("value", "0");
    ctxProg.setAttribute("data-tone", "normal");
    ctxProg.max = 100;
    ctxProg.value = 0;
    ctxWrap.appendChild(ctxProg);
    var ctxText = el("span", "gchat-context-text");
    ctxText.setAttribute("id", "gchat-context-text");
    ctxWrap.appendChild(ctxText);
    line1.appendChild(ctxWrap);
    summary.appendChild(line1);
    statusBar.appendChild(summary);

    // Persona + autonomy mirror the TUI modeline ("coder │ YOLO"): one row,
    // the persona select offering the mode-registry majors, the autonomy
    // select the raw levels. No visible label — the values are the label.
    var modeRow = el("div", "gchat-persona-row");
    var personaSel = el("select", "gchat-select gchat-persona-select");
    personaSel.setAttribute("id", "gchat-mode-select");
    personaSel.setAttribute("aria-label", "Persona");
    personaSel.setAttribute("title", "Persona");
    personaSel.addEventListener("change", function () {
      if (effectiveReadOnly(getState())) return;
      if (ctxRef && ctxRef.sendAction) ctxRef.sendAction("mode.set", { mode: personaSel.value });
    });
    modeRow.appendChild(personaSel);

    var personaSep = el("span", "gchat-persona-sep", "│");
    personaSep.setAttribute("aria-hidden", "true");
    modeRow.appendChild(personaSep);

    var autoSel = el("select", "gchat-select gchat-autonomy-select");
    autoSel.setAttribute("id", "gchat-autonomy-select");
    autoSel.setAttribute("aria-label", "Autonomy");
    autoSel.setAttribute("title", "Autonomy");
    autoSel.addEventListener("change", function () {
      if (effectiveReadOnly(getState())) return;
      if (ctxRef && ctxRef.sendAction) ctxRef.sendAction("mode.set", { autonomy: autoSel.value });
    });
    modeRow.appendChild(autoSel);
    statusBar.appendChild(modeRow);

    var steerSlot = el("div", "gchat-steer-slot");
    steerSlot.setAttribute("id", "gchat-steer-target-slot");
    statusBar.appendChild(steerSlot);

    var pluginSegments = el("span", "gchat-plugin-segments");
    pluginSegments.setAttribute("id", "gchat-plugin-segments");
    pluginSegments.setAttribute("aria-label", "Plugin status");
    statusBar.appendChild(pluginSegments);

    region.appendChild(statusBar);
    if (!topbarRefs) topbarRefs = {};
    topbarRefs.summaryLine = line1;
    topbarRefs.summaryProvider = mProv;
    topbarRefs.summaryName = mName;
    topbarRefs.summaryLevel = mLevel;
    topbarRefs.summaryQuota = mQuota;
    topbarRefs.usageLine = usageLine;
    topbarRefs.ctxWrap = ctxWrap;
    topbarRefs.ctxProg = ctxProg;
    topbarRefs.ctxText = ctxText;
    topbarRefs.mode = personaSel;
    topbarRefs.autonomy = autoSel;
    topbarRefs.steer = null;
    topbarRefs.steerSlot = steerSlot;
    topbarRefs.pluginSegments = pluginSegments;
  }

  // buildSteerSelect creates the multi-target steering <select>.
  function buildSteerSelect(names, labels, cur) {
    var sel = el("select", "gchat-select");
    sel.setAttribute("id", "gchat-steer-target");
    sel.setAttribute("aria-label", "Steering target");
    sel.addEventListener("change", function () {
      selectedSteerTarget = sel.value || "main";
    });
    setSelectOptions(sel, names, cur, function (v) { return labels[v] || v; });
    return sel;
  }

  // renderSteerTarget renders the header steering-target control: plain text
  // when there is a single target (no <select> element at all), a <select>
  // when multiple targets exist. The node is rebuilt only when the shape or the
  // option set changes, so an open dropdown survives routine re-renders.
  // quotaStatusFragment appends the readable DOM form of a plugin segment text
  // to target: SGR RGB spans (\u001b[38;2;R;G;Bm...\u001b[0m, emitted by the
  // quota plugin through goa.segmentColor) become .gchat-quota-value spans with
  // a semantic data-quota-tone, remaining control sequences are stripped, and
  // plain text passes through as text nodes. Shared with chat-modal.js (model
  // details dialog) via G.quotaStatusFragment.
  function quotaStatusFragment(target, text) {
    var re = /\u001b\[38;2;(\d{1,3});(\d{1,3});(\d{1,3})m/g;
    var cursor = 0, match;
    var plain = function (s) { return s.replace(/\u001b\[[0-9;]*[A-Za-z]/g, ""); };
    while ((match = re.exec(text)) !== null) {
      var rgb = [Number(match[1]), Number(match[2]), Number(match[3])];
      if (match.index > cursor) target.appendChild(doc().createTextNode(plain(text.slice(cursor, match.index))));
      var end = text.indexOf("\u001b[0m", re.lastIndex);
      if (end < 0) end = text.length;
      var span = el("span", "gchat-quota-value", text.slice(re.lastIndex, end));
      if (rgb.every(function (n) { return n >= 0 && n <= 255; })) {
        span.setAttribute("data-quota-tone", quotaToneFor(rgb));
      }
      target.appendChild(span);
      cursor = end + (end < text.length ? 4 : 0);
      re.lastIndex = cursor;
    }
    if (cursor < text.length) target.appendChild(doc().createTextNode(plain(text.slice(cursor))));
  }

  // quotaToneFor maps an SGR RGB color to the semantic tone used by the
  // gchat-quota-value palette: green-dominant is ok, red-dominant is critical,
  // everything else warns.
  function quotaToneFor(rgb) {
    return rgb[1] > rgb[0] ? "ok" : (rgb[0] - rgb[1] > 100 ? "critical" : "warn");
  }

  function renderPluginSegments(segments) {
    if (!topbarRefs || !topbarRefs.pluginSegments) return;
    var list = Array.isArray(segments) ? segments : [];
    var area = topbarRefs.pluginSegments;
    clearNode(area);
    var shown = 0;
    for (var i = 0; i < list.length; i++) {
      var segment = list[i];
      if (!segment || typeof segment.text !== "string" || !segment.text.trim()) continue;
      // Quota segments render inline in the model summary line (W8) — skip
      // them here so the status area never duplicates them.
      if (/quota/i.test(String(segment.id || ""))) continue;
      if (shown > 0) area.appendChild(doc().createTextNode(" · "));
      quotaStatusFragment(area, segment.text);
      shown++;
    }
    area.hidden = shown === 0;
  }

  function renderSteerTarget(targets, ro, reason) {
    if (!topbarRefs || !topbarRefs.steerSlot) return;
    var names = [];
    var labels = {};
    for (var t = 0; t < targets.length; t++) {
      var tg = targets[t] || {};
      var name = tg.name || "main";
      names.push(name);
      labels[name] = tg.role || name;
    }
    var stVal = selectedSteerTarget && names.indexOf(selectedSteerTarget) >= 0 ? selectedSteerTarget : (names[0] || "main");
    selectedSteerTarget = stVal;
    var single = names.length <= 1;
    var sigParts = [single ? "text" : "select"];
    for (var n = 0; n < names.length; n++) sigParts.push(names[n] + "\u0000" + labels[names[n]]);
    sigParts.push(stVal);
    var sig = sigParts.join("\u0001");
    if (sig !== steerRenderedSig) {
      steerRenderedSig = sig;
      clearNode(topbarRefs.steerSlot);
      if (single) {
        var label = el("span", "gchat-steer-target", labels[names[0] || "main"] || "main");
        label.setAttribute("id", "gchat-steer-target-text");
        label.setAttribute("aria-label", "Steering target");
        topbarRefs.steerSlot.appendChild(label);
        topbarRefs.steer = null;
      } else {
        var sel = buildSteerSelect(names, labels, stVal);
        topbarRefs.steerSlot.appendChild(sel);
        topbarRefs.steer = sel;
      }
    }
    if (topbarRefs.steer) setDisabledCtrl(topbarRefs.steer, ro, ro ? reason : undefined);
  }

  function goalValues(st) {
    var cards = st && st.goalCardsByID ? st.goalCardsByID : {};
    var goals = Object.keys(cards).map(function (id) { return cards[id]; }).filter(function (g) {
      return g && (g.status === "active" || g.status === "queued" || g.status === "paused" || g.status === "blocked");
    });
    goals.sort(function (a, b) {
      var rank = function (g) { return g.status === "active" ? 0 : (g.status === "paused" ? 1 : (g.status === "blocked" ? 2 : 3)); };
      return rank(a) - rank(b) || Number(a.updated_at_ms || 0) - Number(b.updated_at_ms || 0);
    });
    return goals;
  }

  function goalMarkerCount(count) {
    if (count <= 0) return "";
    return count > 3 ? String(count) + "◈" : new Array(count + 1).join("◈");
  }

  function todoMarkerCount(count) {
    if (count <= 0) return "";
    var marks = new Array(Math.min(count, 3) + 1).join("⬩");
    return marks + (count > 3 ? "+" + (count - 3) : "");
  }

  function goalTodoCount(goal) {
    var todos = goal && Array.isArray(goal.todos) ? goal.todos : [];
    var n = 0;
    for (var i = 0; i < todos.length; i++) if (todos[i] && todos[i].status !== "done") n++;
    return n;
  }

  function renderGoalIndicator() {
    if (!composerRefs || !composerRefs.goalIndicator) return;
    var st = getState() || {};
    var goals = goalValues(st);
    var active = st.activeGoal || goals[0] || null;
    var todos = goalTodoCount(active);
    var indicator = composerRefs.goalIndicator;
    indicator.hidden = goals.length === 0;
    clearNode(indicator);
    if (!goals.length) return;
    indicator.appendChild(el("span", "gchat-goal-markers", goalMarkerCount(goals.length)));
    if (todos) indicator.appendChild(el("span", "gchat-goal-todo-markers", todoMarkerCount(todos)));
    var title = active ? (active.title || active.name || active.objective || "Active goal") : "Goals";
    indicator.setAttribute("title", title + (todos ? " — " + todos + " pending todos" : ""));
    indicator.setAttribute("aria-label", "" + goals.length + " goal" + (goals.length === 1 ? "" : "s") + (todos ? ", " + todos + " pending todos" : "") + ". " + title + ". Click for details.");
  }

  function openGoalDetails() {
    var st = getState() || {};
    var goals = goalValues(st);
    var panel = doc().getElementById("gchat-goal-details");
    if (!panel) {
      panel = el("section", "gchat-goal-details");
      panel.setAttribute("id", "gchat-goal-details");
      panel.setAttribute("role", "dialog");
      panel.setAttribute("aria-label", "Goals and todos");
      var close = btn("Close", "gchat-btn", "Close goals and todos");
      close.addEventListener("click", function () { panel.hidden = true; });
      panel.appendChild(close);
      var list = el("ol", "gchat-goal-details-list");
      list.setAttribute("id", "gchat-goal-details-list");
      panel.appendChild(list);
      var region = doc().getElementById("gchat-composer-region");
      if (region) region.appendChild(panel);
    }
    panel.hidden = false;
    var listEl = doc().getElementById("gchat-goal-details-list");
    clearNode(listEl);
    for (var i = 0; i < goals.length; i++) {
      var goal = goals[i];
      var row = el("li", "gchat-goal-details-item");
      row.appendChild(el("strong", "gchat-goal-details-title", goal.title || goal.name || goal.objective || "Goal"));
      row.appendChild(el("span", "gchat-goal-details-status", cleanPlain(goal.status || "", 30)));
      if (Array.isArray(goal.todos)) {
        var todos = el("ul", "gchat-goal-details-todos");
        for (var j = 0; j < goal.todos.length; j++) {
          var todo = goal.todos[j] || {};
          var done = todo.status === "done" || (todo.status === undefined && todo.done === true);
          var status = typeof todo.status === "string" && todo.status ? todo.status : (done ? "done" : "pending");
          var todoRow = el("li", done ? "is-done" : "", cleanPlain(todo.title || "Todo", 200));
          todoRow.setAttribute("data-status", cleanPlain(status, 30));
          todoRow.appendChild(el("span", "gchat-goal-todo-status", status));
          todos.appendChild(todoRow);
        }
        row.appendChild(todos);
      }
      listEl.appendChild(row);
    }
  }

  // Spinner animation state (issue 12). The frames come from the server's
  // internal/spinner registry via spinner.changed / the snapshot; the client
  // only advances the index on the shared clock.
  var spinnerAnim = { timerId: null, idx: 0, sig: "" };

  function stopSpinnerAnim() {
    if (spinnerAnim.timerId !== null) {
      G._clock.clearTimeout(spinnerAnim.timerId);
      spinnerAnim.timerId = null;
    }
    spinnerAnim.sig = "";
  }

  // spinnerActivityText mirrors TUI StatusMsg.Text() above the input bar:
  // "Stopping…" while stopping, command_busy_label while active/busy, and
  // "" when idle.
  function spinnerActivityText(st) {
    if (!st) return "";
    var status = st.status || {};
    var sp = st.spinner;
    var spActive = !!(sp && sp.active);
    var busy = !!(status.busy || status.command_busy || status.commandBusy);
    if (status.stopping || (st.stoppingLocal && (busy || spActive))) return "Stopping…";
    if (!spActive && !busy) return "";
    return typeof status.command_busy_label === "string" ? status.command_busy_label : "";
  }

  function syncSpinnerText(st) {
    if (!topbarRefs || !topbarRefs.spinnerText) return;
    topbarRefs.spinnerText.textContent = spinnerActivityText(st);
  }

  // syncSpinnerAnim renders the active TUI spinner frame above the composer
  // input and keeps re-arming the tick on G._clock while the op says active.
  // Any render with an inactive/absent spinner stops the tick and clears the
  // frame — exactly what the TUI does on StatusMsg.Clear.
  function syncSpinnerAnim(st) {
    syncSpinnerText(st);
    var frameEl = topbarRefs && topbarRefs.spinnerFrame;
    var sp = st && st.spinner;
    var active = !!(sp && sp.active && Array.isArray(sp.frames) && sp.frames.length > 0) && !!frameEl;
    if (!active) {
      stopSpinnerAnim();
      if (frameEl) frameEl.textContent = "";
      return;
    }
    var interval = typeof sp.interval === "number" && sp.interval >= 16 ? sp.interval : 80;
    var sig = interval + "\u0000" + sp.frames.join("\u0000");
    if (spinnerAnim.sig !== sig) {
      stopSpinnerAnim();
      spinnerAnim.sig = sig;
      spinnerAnim.idx = 0;
    }
    if (spinnerAnim.timerId !== null) return;
    var paint = function () {
      spinnerAnim.timerId = null;
      var cur = (getState() || {}).spinner;
      var frames = cur && Array.isArray(cur.frames) ? cur.frames : [];
      var elNow = topbarRefs && topbarRefs.spinnerFrame;
      if (!cur || !cur.active || !frames.length || !elNow) {
        stopSpinnerAnim();
        if (elNow) elNow.textContent = "";
        return;
      }
      elNow.textContent = frames[spinnerAnim.idx % frames.length];
      spinnerAnim.idx = (spinnerAnim.idx + 1) % frames.length;
      spinnerAnim.timerId = G._clock.setTimeout(paint, interval);
    };
    paint();
  }

  function renderTopbar() {
    var st = getState();
    if (!st || !topbarRefs) return;
    syncSpinnerAnim(st);
    var ro = effectiveReadOnly(st);
    var reason = readOnlyReason(st);
    var status = st.status || {};

    renderModelSummary(st, ro, reason);

    // Persona select: the mode-registry majors, TUI labels (spec name, the
    // raw major as fallback). The current major is always selectable even
    // before the catalogue op arrives.
    var majors = Array.isArray(st.majors) ? st.majors.slice() : [];
    var curMajor = st.major || "";
    var majorVals = [];
    for (var mi = 0; mi < majors.length; mi++) majorVals.push(String(majors[mi].major || ""));
    if (curMajor && majorVals.indexOf(curMajor) < 0) {
      majors.unshift({ major: curMajor, name: curMajor });
      majorVals.unshift(curMajor);
    }
    if (!majorVals.length) {
      majors = [{ major: "coder", name: "Coder" }];
      majorVals = ["coder"];
    }
    if (topbarRefs.mode) {
      setSelectOptions(topbarRefs.mode, majorVals, curMajor || majorVals[0], function (v, idx) {
        var m = majors[idx];
        return m && m.name ? m.name : v;
      });
      setDisabledCtrl(topbarRefs.mode, ro, ro ? reason : undefined);
    }

    // Autonomy select: the raw TUI levels (yolo/solo/confirm/review).
    var autonomyLevels = ["yolo", "solo", "confirm", "review"];
    var curAut = st.autonomyLevel || "";
    if (curAut && autonomyLevels.indexOf(curAut) < 0) autonomyLevels.unshift(curAut);
    if (topbarRefs.autonomy) {
      setSelectOptions(topbarRefs.autonomy, autonomyLevels, curAut || autonomyLevels[0]);
      setDisabledCtrl(topbarRefs.autonomy, ro, ro ? reason : undefined);
    }

    renderPluginSegments(st.pluginSegments);
    var targets = Array.isArray(st.steerTargets) && st.steerTargets.length ?
      st.steerTargets : [{ name: "main", role: "main", status: "main" }];
    renderSteerTarget(targets, ro, reason);

    updateContextMeter(status);

    topbarRefs.roBadge.hidden = !ro;
    topbarRefs.showReasoning.checked = getShowThinking();
    updateToolsButton();
    renderGoalIndicator();
    if (G.modal && G.modal.refreshModelPicker) G.modal.refreshModelPicker();
  }

  // updateContextMeter paints the inline context meter. Like TUI
  // formatContextUsage, an unknown window limit (max <= 0) renders "?" over an
  // empty bar instead of a full bar mislabelled 0%.
  function updateContextMeter(status) {
    if (!topbarRefs.ctxProg || !topbarRefs.ctxText) return;
    var maxTok = Number(status.context_max_tokens) || 0;
    var curTok = Math.max(0, Number(status.context_tokens) || 0);
    var known = maxTok > 0;
    var pMax = known ? maxTok : 100;
    var pVal = known ? Math.max(0, Math.min(pMax, curTok)) : 0;
    topbarRefs.ctxProg.max = pMax;
    topbarRefs.ctxProg.value = pVal;
    topbarRefs.ctxProg.setAttribute("max", String(pMax));
    topbarRefs.ctxProg.setAttribute("value", String(pVal));
    if (!known) {
      topbarRefs.ctxProg.setAttribute("data-tone", "normal");
      topbarRefs.ctxText.textContent = "?";
      topbarRefs.ctxText.setAttribute("title", curTok + " / auto tokens");
      topbarRefs.ctxText.setAttribute("aria-label", "Context usage unknown (auto window); " + curTok + " tokens used");
      return;
    }
    var percent = Math.round((pVal / pMax) * 100);
    var pctExact = (curTok / maxTok) * 100;
    var tone = pctExact > 90 ? "critical" : (pctExact > 70 ? "warn" : "normal");
    topbarRefs.ctxProg.setAttribute("data-tone", tone);
    topbarRefs.ctxText.textContent = percent + "%";
    topbarRefs.ctxText.setAttribute("title", curTok + " / " + maxTok + " tokens");
    topbarRefs.ctxText.setAttribute("aria-label", "Context usage " + percent + " percent; " + curTok + " of " + maxTok + " tokens");
  }

  // formatTokCount abbreviates a token count the way the TUI footer does:
  // 161900 → "161.9K", 45500 → "45.5K", 999 → "999".
  function formatTokCount(n) {
    if (!isFinite(n) || n <= 0) return "";
    if (n < 1000) return String(n);
    if (n < 1000000) return (n / 1000).toFixed(1).replace(/\.0$/, "") + "K";
    return (n / 1000000).toFixed(1).replace(/\.0$/, "") + "M";
  }

  // renderModelSummary fills the single TUI-shaped model line: model spans
  // "(provider) model • level • [quota]" plus #gchat-usage-line figures
  // "↑in ↓out N tok/s CH:avg▸last TC:n p%/max c:m-n $cost" inline beside the
  // context meter. Like TUI orchThinkingSuffix, "" and "off" omit the level.
  function renderModelSummary(st, ro, reason) {
    if (!topbarRefs.summaryName) return;
    var model = st.model || {};
    var provider = String(model.provider || "");
    var name = String(model.model || "");
    var level = String((st.status && st.status.thinking_level) || "");

    clearNode(topbarRefs.summaryProvider);
    if (provider) topbarRefs.summaryProvider.textContent = "(" + provider + ") ";
    topbarRefs.summaryProvider.hidden = !provider;

    topbarRefs.summaryName.textContent = name || "—";

    var showLevel = level !== "" && level !== "off";
    clearNode(topbarRefs.summaryLevel);
    topbarRefs.summaryLevel.hidden = !showLevel;
    if (showLevel) {
      topbarRefs.summaryLevel.textContent = " • " + level;
      topbarRefs.summaryLevel.setAttribute("data-level", level);
    } else {
      topbarRefs.summaryLevel.removeAttribute("data-level");
    }

    clearNode(topbarRefs.summaryQuota);
    topbarRefs.summaryQuota.hidden = true;
    var segments = Array.isArray(st.pluginSegments) ? st.pluginSegments : [];
    for (var i = 0; i < segments.length; i++) {
      var seg = segments[i];
      if (!seg || typeof seg.text !== "string" || !seg.text.trim()) continue;
      if (!/quota/i.test(String(seg.id || ""))) continue;
      topbarRefs.summaryQuota.hidden = false;
      topbarRefs.summaryQuota.appendChild(doc().createTextNode(" • "));
      quotaStatusFragment(topbarRefs.summaryQuota, seg.text);
    }

    var status = st.status || {};
    var parts = [];
    var up = formatTokCount(Number(status.total_input_tokens) || 0);
    var down = formatTokCount(Number(status.total_output_tokens) || 0);
    if (up) parts.push("\u2191" + up);
    if (down) parts.push("\u2193" + down);
    if (Number(status.speed_tok_per_sec) > 0) parts.push(Number(status.speed_tok_per_sec).toFixed(1) + " tok/s");
    if (status.cache_hit_seen) {
      var ch = "CH:" + Math.round(Number(status.cache_hit_avg) || 0) + "%\u25b8" + Math.round(Number(status.cache_hit_last) || 0) + "%";
      parts.push(ch);
    }
    if ((Number(status.tool_calls) || 0) > 0) parts.push("TC:" + Number(status.tool_calls));
    if (maxTokOf(status) > 0) {
      var pct = Math.round(((Number(status.context_tokens) || 0) / maxTokOf(status)) * 1000) / 10;
      parts.push(pct + "%/" + formatTokCount(maxTokOf(status)));
    }
    var micro = Number(status.micro_compacts) || 0;
    var comp = Number(status.compactions) || 0;
    if (micro > 0 || comp > 0) parts.push("c:" + micro + "m-" + comp);
    if (status.show_cost && Number(status.cost_usd) > 0) parts.push("$" + Number(status.cost_usd).toFixed(4));
    clearNode(topbarRefs.usageLine);
    topbarRefs.usageLine.textContent = parts.join(" ");
    topbarRefs.usageLine.hidden = parts.length === 0;
    topbarRefs.summaryName.setAttribute("title", (provider ? provider + " · " : "") + name + (level ? " · " + level : "") + (ro ? " — " + reason : ""));
    topbarRefs.summaryName.setAttribute("aria-label", topbarRefs.summaryName.getAttribute("title"));
  }

  function maxTokOf(status) {
    var max = Number(status && status.context_max_tokens) || 0;
    return max > 0 ? max : 0;
  }

  // The Tools button carries the enabled count as a numeric badge derived from
  // the authoritative catalogue; the count is never invented for a catalogue the
  // server did not send. The tooltip spells the number out.
  function toolsEnabledCount(tools) {
    var list = Array.isArray(tools) ? tools : [];
    var n = 0;
    for (var i = 0; i < list.length; i++) {
      if (list[i] && list[i].enabled === true) n++;
    }
    return n;
  }

  function updateToolsButton(tools) {
    if (!topbarRefs || !topbarRefs.toolsCount) return;
    var st = getState() || {};
    var list = Array.isArray(tools) ? tools : (Array.isArray(st.tools) ? st.tools : []);
    var n = list.length ? toolsEnabledCount(list) : 0;
    topbarRefs.toolsCount.textContent = list.length ? String(n) : "";
    if (topbarRefs.tools) {
      topbarRefs.tools.setAttribute("title", list.length ?
        "Configure tools — " + n + " enabled" : "Configure tools");
    }
  }

  // onToolsChanged keeps the topbar summary and an open Tools palette in step
  // with the authoritative tools.changed list.
  function onToolsChanged(tools) {
    updateToolsButton(tools);
    if (G.modal && G.modal.refreshTools) G.modal.refreshTools();
  }

  // ---------------------------------------------------------------------------
  // Sidebar: sessions + branches + preview drawer.
  // ---------------------------------------------------------------------------

  // assetVQuery returns the "?v=<asset hash>" cache-buster from the shell's
  // data-asset-v attribute (empty when absent, e.g. under the DOM test stub).
  function assetVQuery() {
    try {
      var v = doc().body && doc().body.dataset ? doc().body.dataset.assetV : "";
      return v ? "?v=" + encodeURIComponent(String(v)) : "";
    } catch (e) { return ""; }
  }

  function buildSidebar() {
    var sb = doc().getElementById("gchat-sidebar");
    if (!sb) return;
    clearNode(sb);
    // The brand wordmark moved to the main-panel topbar (always visible);
    // the sidebar header keeps only the session actions.
    var head = el("div", "gchat-sidebar-header gchat-sidebar-header-actions");
    var newB = iconBtn("plus", "gchat-icon-btn gchat-icon-btn-accent", "New session");
    newB.setAttribute("id", "gchat-new-session-btn");
    newB.addEventListener("click", function () { requestNewSession(); });
    head.appendChild(newB);
    var brB = iconBtn("branch", "gchat-icon-btn", "Show branches");
    brB.setAttribute("id", "gchat-branches-btn");
    brB.addEventListener("click", function () {
      if (!branchesPanelEl) return;
      branchesPanelEl.hidden = !branchesPanelEl.hidden;
      if (!branchesPanelEl.hidden) renderBranches();
    });
    head.appendChild(brB);
    sb.appendChild(head);

    var sessions = el("details", "gchat-sidebar-sessions");
    sessions.setAttribute("id", "gchat-sidebar-sessions");
    sessions.open = true;
    var sessionsTitle = el("summary", "gchat-sidebar-section-title", "Sessions");
    sessions.appendChild(sessionsTitle);
    var sessionContent = el("div", "gchat-sidebar-sessions-content");
    var search = el("input", "gchat-sidebar-search");
    search.setAttribute("type", "search");
    search.setAttribute("id", "gchat-session-search");
    search.setAttribute("placeholder", "Search sessions");
    search.setAttribute("aria-label", "Search sessions");
    search.setAttribute("autocomplete", "off");
    search.addEventListener("input", function () { renderSessionList(); });
    sessionContent.appendChild(search);
    sidebarSearchInput = search;

    var list = el("ul", "gchat-session-list");
    list.setAttribute("id", "gchat-session-list");
    list.setAttribute("aria-label", "Saved sessions");
    sessionContent.appendChild(list);
    sessions.appendChild(sessionContent);
    sb.appendChild(sessions);
    sessionListEl = list;

    var bp = el("div", "gchat-branches");
    bp.setAttribute("id", "gchat-branches-panel");
    bp.hidden = true;
    sb.appendChild(bp);
    branchesPanelEl = bp;
    sessionRendered = true;
  }

  function closeActiveMenu(restoreFocus) {
    if (activeMenu && activeMenu.parentNode) activeMenu.parentNode.removeChild(activeMenu);
    activeMenu = null;
    if (restoreFocus && activeMenuTrigger && typeof activeMenuTrigger.focus === "function") {
      try { activeMenuTrigger.focus(); } catch (e) { /* ignore */ }
    }
    activeMenuTrigger = null;
  }

  function openSessionMenu(triggerBtn, s) {
    closeActiveMenu(false);
    var menu = el("div", "gchat-menu");
    menu.setAttribute("role", "menu");
    menu.setAttribute("data-menu-for", s.name);

    var st = getState() || {};
    var ro = effectiveReadOnly(st);
    var reason = readOnlyReason(st);

    function item(label, disabled, fn) {
      var b = btn(label, "", label);
      b.setAttribute("role", "menuitem");
      setDisabledCtrl(b, disabled, disabled && ro ? reason : undefined);
      b.addEventListener("click", function (ev) {
        if (ev && ev.stopPropagation) ev.stopPropagation();
        if (b.disabled) return;
        closeActiveMenu(false);
        fn();
      });
      menu.appendChild(b);
      return b;
    }

    var isActive = s.name === st.sessionId;
    item("Resume into live session…", ro, function () { requestLoadSession(s.name); });
    item("Preview session", false, function () { openSessionPreview(s.name); });
    item("Delete session", ro || isActive, function () { requestDeleteSession(s.name, s.first_message); });

    triggerBtn.parentNode.appendChild(menu);
    activeMenu = menu;
    activeMenuTrigger = triggerBtn;

    var items = menu.querySelectorAll("button");
    for (var i = 0; i < items.length; i++) {
      if (!items[i].disabled) { try { items[i].focus(); } catch (e) {} break; }
    }
  }

  // sessionRowPreview is the visible row label for a saved session: a trimmed
  // conversation preview (the session's first user message) rather than the
  // session file stem, which is a timestamp id nobody can read. Falls back to
  // the stem for sessions that carry no preview text.
  function sessionRowPreview(s) {
    var txt = cleanPlain((s && s.first_message) || "", 80);
    txt = String(txt).replace(/\s+/g, " ").replace(/^\s+|\s+$/g, "");
    if (txt) return txt;
    return (s && s.name) || "";
  }

  // sessionRowTitle builds the hover tooltip for a sidebar row: the session
  // name, a longer conversation preview, and the details the row itself has no
  // room for (date, events/turns, token total, models).
  function sessionRowTitle(s) {
    if (!s) return "";
    var lines = [];
    if (s.name) lines.push(String(s.name));
    var long = String(cleanPlain(s.first_message || "", 400)).replace(/\s+/g, " ").replace(/^\s+|\s+$/g, "");
    if (long) lines.push(long);
    var when = formatMessageTime(s.date_ms);
    if (when.valid) lines.push("Date: " + when.title);
    var counts = [];
    if (typeof s.event_count === "number" && isFinite(s.event_count)) counts.push("Events: " + s.event_count);
    if (typeof s.token_total === "number" && isFinite(s.token_total)) counts.push("Tokens: " + s.token_total);
    if (counts.length) lines.push(counts.join(" \u00b7 "));
    if (Array.isArray(s.models) && s.models.length) lines.push("Models: " + s.models.join(", "));
    return lines.join("\n");
  }

  function renderSessionList() {
    if (!sessionListEl) return;
    var st = getState() || {};
    var listEl = sessionListEl;
    var savedScrollTop = listEl.scrollTop || 0;
    var ae = doc().activeElement;
    var focusedName = null;
    if (ae && containsNode(listEl, ae)) {
      var cur = ae;
      while (cur && cur !== listEl) {
        if (cur.getAttribute && cur.getAttribute("data-session-name")) {
          focusedName = cur.getAttribute("data-session-name");
          break;
        }
        cur = cur.parentNode;
      }
    }

    var q = sidebarSearchInput ? (sidebarSearchInput.value || "").toLowerCase() : "";
    var sessions = Array.isArray(st.sessions) ? st.sessions : [];

    clearNode(listEl);
    for (var i = 0; i < sessions.length; i++) {
      (function (s) {
        if (!s || typeof s.name !== "string") return;
        if (q) {
          var hay1 = s.name.toLowerCase();
          var hay2 = (s.first_message || "").toLowerCase();
          var hay3 = Array.isArray(s.models) ? s.models.join(" ").toLowerCase() : "";
          if (hay1.indexOf(q) < 0 && hay2.indexOf(q) < 0 && hay3.indexOf(q) < 0) return;
        }
        var active = s.name === st.sessionId || (s.active !== undefined ? !!s.active : false);
        var li = el("li", "gchat-session-item" + (active ? " is-active" : ""));
        li.setAttribute("data-session-name", s.name);

        var label = sessionRowPreview(s);
        var openB = btn(label, "gchat-session-open");
        openB.setAttribute("data-session-name", s.name);
        openB.setAttribute("aria-label", "Session " + label);
        openB.setAttribute("title", sessionRowTitle(s));
        openB.addEventListener("click", function () { openSessionPreview(s.name); });
        li.appendChild(openB);

        if (active) li.appendChild(el("span", "gchat-session-badge", "Active"));

        var menuB = iconBtn("dots", "gchat-icon-btn gchat-session-menu-btn", "Session actions for " + label);
        menuB.addEventListener("click", function (ev) {
          if (ev && ev.stopPropagation) ev.stopPropagation();
          if (activeMenu && activeMenuTrigger === menuB) closeActiveMenu(true);
          else openSessionMenu(menuB, s);
        });
        li.appendChild(menuB);
        listEl.appendChild(li);
      })(sessions[i]);
    }

    listEl.scrollTop = savedScrollTop;

    if (focusedName !== null) {
      var nodes = listEl.querySelectorAll("button");
      for (var n = 0; n < nodes.length; n++) {
        if (nodes[n].getAttribute("data-session-name") === focusedName) {
          try { nodes[n].focus(); } catch (e) { /* ignore */ }
          break;
        }
      }
    }
  }

  function buildBranchTree(branches) {
    var byId = Object.create(null);
    var childrenByParent = Object.create(null);
    var order = [];
    var i, b, id, pid;
    var list = Array.isArray(branches) ? branches : [];

    for (i = 0; i < list.length; i++) {
      b = list[i];
      if (!b || typeof b !== "object" || typeof b.id !== "string" || !b.id) continue;
      if (Object.prototype.hasOwnProperty.call(byId, b.id)) continue;
      byId[b.id] = b;
      pid = (typeof b.parent_id === "string" && b.parent_id) ? b.parent_id : "";
      if (!childrenByParent[pid]) childrenByParent[pid] = [];
      childrenByParent[pid].push(b);
      order.push(b.id);
    }

    var visited = Object.create(null);
    function makeNode(bn, depth) {
      if (visited[bn.id]) return null;
      visited[bn.id] = true;
      var kidsRaw = childrenByParent[bn.id] || [];
      var kids = [];
      for (var k = 0; k < kidsRaw.length; k++) {
        var kn = makeNode(kidsRaw[k], depth + 1);
        if (kn) kids.push(kn);
      }
      return { node: bn, id: bn.id, depth: depth, children: kids };
    }

    var roots = [];
    for (i = 0; i < order.length; i++) {
      var cur = byId[order[i]];
      var p = (typeof cur.parent_id === "string" && cur.parent_id) ? cur.parent_id : "";
      // Missing non-empty parent_id nodes are placed at root level.
      if (!p || !Object.prototype.hasOwnProperty.call(byId, p)) {
        var rn = makeNode(cur, 0);
        if (rn) roots.push(rn);
      }
    }
    // Any nodes still unvisited belong to cycles: place them at root level with visited guard.
    for (i = 0; i < order.length; i++) {
      if (!visited[order[i]]) {
        var cn = makeNode(byId[order[i]], 0);
        if (cn) roots.push(cn);
      }
    }
    return roots;
  }

  function renderBranchNodes(parentEl, nodes) {
    for (var i = 0; i < nodes.length; i++) {
      (function (n) {
        var depth = Math.max(0, Math.min(5, n.depth));
        var row = el("div", "gchat-branch-item gchat-branch-depth-" + depth);
        row.setAttribute("data-branch-id", n.id);
        row.setAttribute("data-depth", String(depth));
        row.appendChild(el("span", "gchat-branch-label", n.node.label || n.id));
        if (n.node.active) row.appendChild(el("span", "gchat-session-badge", "Active"));
        var fb = iconBtn("branch", "gchat-icon-btn", "Branch from " + (n.node.label || n.id));
        var ro = effectiveReadOnly(getState());
        setDisabledCtrl(fb, ro);
        fb.addEventListener("click", function () {
          var st = getState();
          if (effectiveReadOnly(st) || !ctxRef) return;
          ctxRef.sendAction("command.run", { command: "/fork:" + n.id, args: "" });
        });
        row.appendChild(fb);
        parentEl.appendChild(row);
        if (n.children.length) renderBranchNodes(parentEl, n.children);
      })(nodes[i]);
    }
  }

  function renderBranches(force) {
    if (!branchesPanelEl) return;
    var st = getState() || {};
    var br = Array.isArray(st.branches) ? st.branches : [];
    var sig = JSON.stringify(br) + "|" + (effectiveReadOnly(st) ? "1" : "0");
    if (!force && sig === lastBranchesSig) return;
    lastBranchesSig = sig;
    clearNode(branchesPanelEl);
    if (!br.length) {
      branchesPanelEl.appendChild(el("p", "gchat-composer-hint", "No branches yet"));
      return;
    }
    var tree = buildBranchTree(br);
    renderBranchNodes(branchesPanelEl, tree);
  }

  function requestNewSession(c) {
    c = getCtx(c);
    var st = getState() || {};
    if (effectiveReadOnly(st)) {
      addLocalToast("info", readOnlyReason(st), false);
      return null;
    }
    var sendNew = function () {
      if (effectiveReadOnly(getState()) || !c) return;
      c.sendAction("session.new", {
        confirm: true,
        expected_session_id: (getState() || {}).sessionId || ""
      });
    };
    var status = st.status || {};
    if (status.busy || status.command_busy || status.commandBusy) {
      return G.modal.openLocalConfirm(c, {
        title: "Start a new session?",
        body: "A turn is running. Starting a new session will cancel it.",
        confirmLabel: "Start new session",
        onConfirm: sendNew
      });
    }
    sendNew();
    return null;
  }

  function requestLoadSession(name, c) {
    c = getCtx(c);
    var st = getState() || {};
    if (effectiveReadOnly(st)) {
      addLocalToast("info", readOnlyReason(st), false);
      return null;
    }
    if (!name || typeof name !== "string") return null;
    var msg = "Resume '" + cleanPlain(name, 120) + "' into this server's live session? " +
      "This replaces the current live conversation (saved on disk first per existing session rules). " +
      "This server runs one live session at a time.";
    var status = st.status || {};
    if (status.busy || status.command_busy || status.commandBusy) {
      msg += " A turn is currently running and will be stopped.";
    }
    return G.modal.openLocalConfirm(c, {
      title: "Resume into live session?",
      body: msg,
      confirmLabel: "Resume into live session",
      onConfirm: function () {
        if (effectiveReadOnly(getState())) return;
        c.sendAction("session.load", {
          name: name,
          expected_session_id: (getState() || {}).sessionId || "",
          confirm: true
        });
      }
    });
  }

  function requestDeleteSession(name, firstMessage, c) {
    c = getCtx(c);
    var st = getState() || {};
    if (effectiveReadOnly(st)) {
      addLocalToast("info", readOnlyReason(st), false);
      return null;
    }
    if (!name || name === st.sessionId) {
      addLocalToast("info", "Start a new session before deleting the active session file", false);
      return null;
    }
    var bodyText = "Delete saved session '" + cleanPlain(name, 120) + "'?";
    if (firstMessage) bodyText += "\n" + cleanPlain(firstMessage, 120);
    return G.modal.openLocalConfirm(c, {
      title: "Delete session file?",
      body: bodyText,
      confirmLabel: "Delete session",
      onConfirm: function () {
        if (effectiveReadOnly(getState())) return;
        c.sendAction("session.delete", { name: name });
      }
    });
  }

  // Right-side non-modal drawer (#gchat-drawer) for file/session previews.
  function ensureDrawer() {
    if (drawerBuilt && drawerEl) return drawerEl;
    drawerEl = doc().getElementById("gchat-drawer");
    if (!drawerEl) {
      var bar = doc().getElementById("gchat-topbar");
      var mainCol = (bar && bar.parentNode) || (doc().querySelector ? doc().querySelector(".gchat-main") : null) || doc().body;
      drawerEl = el("aside", "gchat-drawer");
      drawerEl.setAttribute("id", "gchat-drawer");
      drawerEl.setAttribute("role", "complementary");
      drawerEl.setAttribute("aria-label", "Details");
      drawerEl.hidden = true;

      var head = el("div", "gchat-modal-head");
      drawerTitleEl = el("span", "gchat-modal-title");
      drawerTitleEl.setAttribute("id", "gchat-drawer-title");
      head.appendChild(drawerTitleEl);
      var closeB = iconBtn("x", "gchat-icon-btn", "Close preview drawer");
      closeB.setAttribute("id", "gchat-drawer-close");
      closeB.addEventListener("click", function () { closeDrawer(); });
      head.appendChild(closeB);

      drawerBodyEl = el("div", "gchat-drawer-body");
      drawerBodyEl.setAttribute("id", "gchat-drawer-body");

      drawerEl.appendChild(head);
      drawerEl.appendChild(drawerBodyEl);
      mainCol.appendChild(drawerEl);
    } else {
      drawerTitleEl = doc().getElementById("gchat-drawer-title");
      drawerBodyEl = doc().getElementById("gchat-drawer-body");
    }
    drawerBuilt = true;
    return drawerEl;
  }

  function closeDrawer() {
    var d = ensureDrawer();
    d.hidden = true;
  }

  function drawerIsOpen() {
    var d = doc().getElementById("gchat-drawer");
    return !!(d && !d.hidden);
  }

  function copyPlainText(text, c) {
    c = getCtx(c);
    function okCb() { announcePolite("Copied to clipboard"); }
    function errCb() { addLocalToast("warning", "Clipboard unavailable — select text to copy", false); }
    var nav = window.navigator;
    if (nav && nav.clipboard && typeof nav.clipboard.writeText === "function") {
      try {
        var r = nav.clipboard.writeText(String(text || ""));
        if (r && typeof r.then === "function") {
          r.then(function () { okCb(); }, function () { errCb(); });
        } else {
          okCb();
        }
        return;
      } catch (e) {
        errCb();
        return;
      }
    }
    errCb();
  }

  function openSessionPreview(name) {
    ensureDrawer();
    var st = getState() || {};
    var sidAtReq = st.sessionId || "";
    drawerEl.hidden = false;
    drawerEl.setAttribute("aria-label", "Session preview");
    drawerTitleEl.textContent = "Session preview · " + cleanPlain(name, 120);
    clearNode(drawerBodyEl);
    drawerBodyEl.appendChild(el("p", "", "Loading session preview…"));

    var body = JSON.stringify({ name: name, limit: 50 });
    G._requestJSON(apiUrl("/chat/session-preview"), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: body
    }).then(function (res) {
      if (!drawerEl || drawerEl.hidden) return;
      if (((getState() || {}).sessionId || "") !== sidAtReq) return;
      clearNode(drawerBodyEl);
      if (!res || !res.ok || !res.data || typeof res.data !== "object") {
        var code = res && res.data && res.data.error ? res.data.error.code : "";
        drawerBodyEl.appendChild(el("p", "gchat-modal-error",
          (res && res.status === 404 || code === "session_not_found") ? "Session not found" : "Could not preview session"));
        return;
      }
      var d = res.data;
      var title = cleanPlain(d.title || d.name || name, 160);
      drawerTitleEl.textContent = title;
      drawerBodyEl.appendChild(el("p", "gchat-session-meta",
        "Events: " + (d.event_count || 0) + " · Tokens: " + (d.token_total || 0) + (d.date_ms ? " · " + d.date_ms : "")));

      var stNow = getState() || {};
      var ro = effectiveReadOnly(stNow);
      var resumeB = btn("Resume into live session…", "gchat-btn gchat-btn-primary", "Resume into live session");
      resumeB.setAttribute("id", "gchat-preview-resume");
      setDisabledCtrl(resumeB, ro, ro ? readOnlyReason(stNow) : undefined);
      resumeB.addEventListener("click", function () {
        requestLoadSession(typeof d.name === "string" && d.name ? d.name : name);
      });
      drawerBodyEl.appendChild(resumeB);

      var items = Array.isArray(d.items) ? d.items : [];
      var wrap = el("div", "gchat-preview-items");
      for (var i = 0; i < items.length; i++) {
        var it = items[i];
        if (!it || typeof it !== "object") continue;
        var card = el("div", "gchat-msg gchat-msg-" + safeKindClass(it.kind));
        fillItemBody(card, it);
        wrap.appendChild(card);
      }
      drawerBodyEl.appendChild(wrap);
      // Never switch state.sessionId or state.items here.
    }, function () {
      clearNode(drawerBodyEl);
      drawerBodyEl.appendChild(el("p", "gchat-modal-error", "Could not preview session"));
    });
  }

  function openFilePreview(path, line) {
    ensureDrawer();
    var st = getState() || {};
    var sidAtReq = st.sessionId || "";
    drawerEl.hidden = false;
    drawerEl.setAttribute("aria-label", "File preview");
    drawerTitleEl.textContent = "File preview";
    clearNode(drawerBodyEl);
    drawerBodyEl.appendChild(el("p", "", "Loading file preview…"));

    var qs = "/chat/file-preview?path=" + encodeURIComponent(String(path || ""));
    if (typeof line === "number" && isFinite(line) && line >= 1) qs += "&line=" + Math.floor(line);
    G._requestJSON(apiUrl(qs), { method: "GET" }).then(function (res) {
      if (!drawerEl || drawerEl.hidden) return;
      if (((getState() || {}).sessionId || "") !== sidAtReq) return;
      clearNode(drawerBodyEl);
      if (!res || !res.ok || !res.data || typeof res.data.content !== "string") {
        var code = res && res.data && res.data.error ? res.data.error.code : "";
        var msg = "File preview unavailable";
        if (code === "binary_file" || (res && res.status === 415)) msg = "Binary or non-UTF-8 file cannot be previewed";
        else if (code === "path_outside_workspace" || (res && res.status === 403)) msg = "File preview unavailable outside workspace";
        else if (code === "not_found" || (res && res.status === 404)) msg = "File not found";
        // Static message only — never interpolate target path into security error text.
        drawerBodyEl.appendChild(el("p", "gchat-modal-error", msg));
        addLocalToast("info", msg, false);
        return;
      }
      var d = res.data;
      var relPath = typeof d.path === "string" ? d.path : String(path || "");
      drawerTitleEl.textContent = "File preview · " + cleanPlain(relPath, 200);
      drawerEl.setAttribute("aria-label", "File preview");

      var infoBar = el("div", "gchat-drawer-info");
      infoBar.appendChild(el("span", "gchat-drawer-range",
        relPath + ":" + (d.start_line || 1) + "-" + (d.end_line || 0) + " / " + (d.total_lines || 0) + " lines"));
      var copyPathB = iconBtn("copy", "gchat-icon-btn", "Copy path");
      copyPathB.addEventListener("click", function () { copyPlainText(relPath); });
      infoBar.appendChild(copyPathB);
      drawerBodyEl.appendChild(infoBar);

      var pre = el("pre", "gchat-pre");
      var codeEl = el("code");
      codeEl.textContent = d.content; // plain textContent only — never HTML-parsed
      pre.appendChild(codeEl);
      drawerBodyEl.appendChild(pre);

      if (d.truncated) drawerBodyEl.appendChild(el("p", "gchat-modal-hint", "Preview truncated at 512 KiB"));
      drawerBodyEl.appendChild(el("p", "gchat-modal-hint", "Confined to project root · read-only preview"));
    }, function () {
      clearNode(drawerBodyEl);
      drawerBodyEl.appendChild(el("p", "gchat-modal-error", "File preview unavailable"));
    });
  }

  // ---------------------------------------------------------------------------
  // Composer: DOM build, auto-grow buckets, attachments, Send/Stop, steering.
  // ---------------------------------------------------------------------------

  // buildSpinnerLine mounts the TUI StatusMsg line directly above the input
  // box: spinner frame + activity text on a fixed-height reserved row so the
  // composer never jumps when a turn starts or finishes.
  function buildSpinnerLine(region) {
    var line = el("div", "gchat-spinner-line");
    line.setAttribute("id", "gchat-spinner-line");
    line.setAttribute("aria-live", "off");
    var spinnerFrame = el("span", "gchat-status-spinner");
    spinnerFrame.setAttribute("id", "gchat-status-spinner");
    spinnerFrame.setAttribute("aria-hidden", "true");
    var spinnerText = el("span", "gchat-spinner-text");
    spinnerText.setAttribute("id", "gchat-spinner-text");
    line.appendChild(spinnerFrame);
    line.appendChild(spinnerText);
    region.appendChild(line);
    if (!topbarRefs) topbarRefs = {};
    topbarRefs.spinnerFrame = spinnerFrame;
    topbarRefs.spinnerText = spinnerText;
  }

  function buildComposer() {
    if (composerBuilt) return;
    var region = doc().getElementById("gchat-composer-region");
    if (!region) return;
    clearNode(region);

    // Single chat status line first (model/persona/autonomy/usage), then the
    // stable spinner line immediately above the input box. The inline banner
    // for composer_prompt is created/managed by chat-modal.js above statusBar.
    buildStatusBar(region);
    buildSpinnerLine(region);

    // Inline banner for composer_prompt is created/managed by chat-modal.js above wrapper.
    var wrap = el("div", "gchat-composer gchat-composer-wrap");
    wrap.setAttribute("id", "gchat-composer");
    region.appendChild(wrap);

    var popup = el("div", "gchat-complete-popup");
    popup.setAttribute("id", "gchat-complete-popup");
    popup.hidden = true;
    var compList = el("ul", "gchat-complete-list");
    compList.setAttribute("id", "gchat-complete-list");
    compList.setAttribute("role", "listbox");
    compList.setAttribute("aria-label", "Completions");
    popup.appendChild(compList);
    wrap.appendChild(popup);

    var roBanner = el("div", "gchat-readonly-banner");
    roBanner.setAttribute("id", "gchat-readonly-banner");
    roBanner.hidden = true;
    var roText = el("span", "gchat-banner-sub");
    roText.setAttribute("id", "gchat-readonly-reason");
    roBanner.appendChild(roText);
    var reconnectB = btn("Reconnect stream", "gchat-btn", "Reconnect stream");
    reconnectB.setAttribute("id", "gchat-reconnect-btn");
    reconnectB.addEventListener("click", function () {
      if (ctxRef && ctxRef.reconnectTransport) ctxRef.reconnectTransport();
    });
    roBanner.appendChild(reconnectB);
    wrap.appendChild(roBanner);

    var steerStrip = el("div", "gchat-queue-strip");
    steerStrip.setAttribute("id", "gchat-steering-strip");
    steerStrip.hidden = true;
    region.appendChild(steerStrip);

    var followStrip = el("div", "gchat-queue-strip");
    followStrip.setAttribute("id", "gchat-followups-strip");
    followStrip.hidden = true;
    wrap.appendChild(followStrip);

    var chips = el("div", "gchat-attachments");
    chips.setAttribute("id", "gchat-attachments");
    chips.setAttribute("role", "list");
    chips.setAttribute("aria-label", "Attached images");
    wrap.appendChild(chips);

    var goalsIndicator = el("button", "gchat-goal-indicator");
    goalsIndicator.setAttribute("id", "gchat-goal-indicator");
    goalsIndicator.setAttribute("type", "button");
    goalsIndicator.setAttribute("aria-label", "Goals and todos");
    goalsIndicator.hidden = true;
    goalsIndicator.addEventListener("click", function () { openGoalDetails(); });
    wrap.appendChild(goalsIndicator);

    var input = el("textarea", "gchat-composer-input gchat-rows-1");
    input.setAttribute("id", "gchat-input");
    input.setAttribute("rows", "1");
    input.setAttribute("placeholder", "Ask Goa anything — / for commands, @ for files");
    input.setAttribute("aria-label", "Message Goa");
    input.setAttribute("role", "combobox");
    input.setAttribute("aria-autocomplete", "list");
    input.setAttribute("aria-controls", "gchat-complete-list");
    input.setAttribute("aria-expanded", "false");
    input.setAttribute("autocomplete", "off");
    input.setAttribute("spellcheck", "true");
    input.setAttribute("enterkeyhint", "enter");
    input.rows = 1;
    wrap.appendChild(input);

    var byteCount = el("span", "gchat-composer-hint");
    byteCount.setAttribute("id", "gchat-byte-count");
    byteCount.hidden = true;
    wrap.appendChild(byteCount);

    var fileInput = el("input", "gchat-sr-only");
    fileInput.setAttribute("type", "file");
    fileInput.setAttribute("id", "gchat-file-input");
    fileInput.setAttribute("accept", "image/png,image/jpeg,image/gif,image/webp");
    fileInput.setAttribute("multiple", "");
    fileInput.multiple = true;
    wrap.appendChild(fileInput);

    var toolbar = el("div", "gchat-composer-toolbar");
    var left = el("div", "gchat-topbar-group");
    var plusB = iconBtn("attach", "gchat-btn gchat-icon-btn", "Attach image");
    plusB.setAttribute("id", "gchat-attach-btn");
    plusB.addEventListener("click", function () {
      if (effectiveReadOnly(getState())) return;
      fileInput.click();
    });
    left.appendChild(plusB);

    var atB = iconBtn("file", "gchat-btn gchat-icon-btn", "Insert file reference");
    atB.setAttribute("id", "gchat-at-btn");
    atB.addEventListener("click", function () {
      if (effectiveReadOnly(getState())) return;
      insertTextAtCaret(input, "@");
      syncComposerMetrics();
      openCompletionImmediate(false);
    });
    left.appendChild(atB);

    toolbar.appendChild(left);

    var right = el("div", "gchat-topbar-group");

    var sendB = iconBtn("send", "gchat-btn gchat-btn-primary gchat-send", "Send message");
    sendB.setAttribute("id", "gchat-send");
    sendB.addEventListener("click", function () { submitComposer(); });
    right.appendChild(sendB);

    var stopB = iconBtn("stop", "gchat-btn gchat-stop", "Stop generation");
    stopB.setAttribute("id", "gchat-stop");
    stopB.hidden = true;
    stopB.addEventListener("click", function () { requestStopTurn(); });
    right.appendChild(stopB);

    toolbar.appendChild(right);
    // Persona/autonomy/usage live in the chat status bar above the composer
    // (TUI modeline parity); the composer toolbar carries only send/stop.
    wrap.appendChild(toolbar);

    // Jump latest button is in shell (#gchat-jump-latest); bind click.
    var jump = doc().getElementById("gchat-jump-latest");
    if (jump) {
      jump.addEventListener("click", function () {
        stickMode = true;
        unreadCount = 0;
        scrollToBottomNow();
        jump.hidden = true;
        var uc = doc().getElementById("gchat-unread-count");
        if (uc) uc.textContent = "";
      });
    }

    var scroller = doc().getElementById("gchat-scroll");
    if (scroller) {
      scroller.addEventListener("scroll", function () {
        stickMode = distanceFromBottom(scroller) < 80;
        if (stickMode) {
          unreadCount = 0;
          if (jump) jump.hidden = true;
          var uc = doc().getElementById("gchat-unread-count");
          if (uc) uc.textContent = "";
        }
      });
    }

    // Insert Load older button as first child of #gchat-scroll before #gchat-stream.
    if (scroller) {
      var olderB = doc().getElementById("gchat-load-older");
      if (!olderB) {
        olderB = btn("Load older messages", "gchat-btn gchat-load-older-btn", "Load older messages");
        olderB.setAttribute("id", "gchat-load-older");
        olderB.addEventListener("click", function () { loadOlderHistory(); });
      }
      var streamEl = doc().getElementById("gchat-stream");
      if (olderB.parentNode !== scroller) scroller.insertBefore(olderB, streamEl || null);

      var goalSlot = doc().getElementById("gchat-goal-slot");
      if (!goalSlot) {
        goalSlot = el("div", "gchat-goal-slot");
        goalSlot.setAttribute("id", "gchat-goal-slot");
        scroller.insertBefore(goalSlot, streamEl || null);
      }
    }

    input.addEventListener("input", function (ev) {
      onComposerInput(ev);
    });
    input.addEventListener("keydown", function (ev) {
      onComposerKeydown(ev);
    });
    input.addEventListener("paste", function (ev) {
      onComposerPaste(ev);
    });

    fileInput.addEventListener("change", function () {
      addAttachmentFiles(fileInput.files || []);
      fileInput.value = "";
    });

    wrap.addEventListener("dragover", function (ev) {
      if (ev && ev.preventDefault) ev.preventDefault();
      wrap.classList.add("gchat-drag-over");
      wrap.classList.add("gchat-drop-active");
    });
    wrap.addEventListener("dragenter", function (ev) {
      if (ev && ev.preventDefault) ev.preventDefault();
      wrap.classList.add("gchat-drag-over");
      wrap.classList.add("gchat-drop-active");
    });
    wrap.addEventListener("dragleave", function () {
      wrap.classList.remove("gchat-drag-over");
      wrap.classList.remove("gchat-drop-active");
    });
    wrap.addEventListener("drop", function (ev) {
      if (ev && ev.preventDefault) ev.preventDefault();
      wrap.classList.remove("gchat-drag-over");
      wrap.classList.remove("gchat-drop-active");
      if (!effectiveReadOnly(getState()) && ev && ev.dataTransfer) {
        addAttachmentFiles(ev.dataTransfer.files || []);
      }
    });

    composerRefs = {
      wrap: wrap, input: input, chips: chips, sendBtn: sendB,
      stopBtn: stopB, fileInput: fileInput, popup: popup, compList: compList,
      byteCount: byteCount, roBanner: roBanner, roText: roText, steerStrip: steerStrip, goalIndicator: goalsIndicator,
      followStrip: followStrip, plusBtn: plusB, atBtn: atB,
      olderBtn: olderB
    };
    composerBuilt = true;
  }

  function insertTextAtCaret(input, text) {
    if (!input) return;
    var cur = input.value || "";
    var s = typeof input.selectionStart === "number" ? input.selectionStart : cur.length;
    var e = typeof input.selectionEnd === "number" ? input.selectionEnd : cur.length;
    if (s < 0 || s > cur.length) s = cur.length;
    if (e < s || e > cur.length) e = s;
    var next = cur.slice(0, s) + text + cur.slice(e);
    input.value = next;
    var caret = s + text.length;
    if (typeof input.setSelectionRange === "function") input.setSelectionRange(caret, caret);
  }

  function syncComposerMetrics(c, inputEl) {
    var input = inputEl || (composerRefs && composerRefs.input) || doc().getElementById("gchat-input");
    if (!input) return;
    var val = input.value || "";
    var lineCount = val.split("\n").length;
    var wrapEstimate = Math.floor(val.length / 80);
    var rows = Math.max(1, Math.min(12, lineCount + wrapEstimate));
    if (input.classList) {
      for (var r = 1; r <= 12; r++) input.classList.remove("gchat-rows-" + r);
      input.classList.add("gchat-rows-" + rows);
    }
    input.__gchatRows = rows;
    var bc = doc().getElementById("gchat-byte-count");
    var bytes = utf8ByteLen(val);
    if (bc) {
      if (bytes > 200 * 1024) {
        bc.hidden = false;
        bc.textContent = bytes + " bytes (limit 262144)";
      } else {
        bc.hidden = true;
        bc.textContent = "";
      }
    }
    syncSendButtonState();
  }

  function onComposerInput(ev) {
    syncComposerMetrics();
    var input = composerRefs ? composerRefs.input : doc().getElementById("gchat-input");
    if (!input) return;
    if (compDebounceTimer !== null) {
      G._clock.clearTimeout(compDebounceTimer);
      compDebounceTimer = null;
    }
    var st = getState();
    if (effectiveReadOnly(st)) {
      closeCompletion();
      return;
    }
    if (typeof ev.inputType === "string" && ev.inputType.indexOf("insert") !== 0) return;
    if (input.selectionStart !== input.selectionEnd) return;

    var span = completionSpanAtCursor(input.value || "", input.selectionStart);
    if (span.trigger === "none") {
      if (st && st.completionOpen) closeCompletion();
      return;
    }
    var delay = span.trigger === "at" ? 120 : 40;
    compDebounceTimer = G._clock.setTimeout(function () {
      compDebounceTimer = null;
      var stNow = getState();
      if (effectiveReadOnly(stNow)) return;
      if (doc().activeElement !== input) return;
      if (input.selectionStart !== input.selectionEnd) return;
      sendCompletionRequest(false);
    }, delay);
  }

  function onComposerKeydown(ev) {
    var st = getState();
    if (ev.isComposing || ev.keyCode === 229) return;

    // Popup keys while popup is open.
    if (st && st.completionOpen) {
      var consumed = false;
      if (ev.key === "ArrowDown") {
        ev.preventDefault(); ev.stopPropagation();
        moveCompletionHighlight(1);
        consumed = true;
      } else if (ev.key === "ArrowUp") {
        ev.preventDefault(); ev.stopPropagation();
        moveCompletionHighlight(-1);
        consumed = true;
      } else if (ev.key === "Enter" && !ev.shiftKey) {
        ev.preventDefault(); ev.stopPropagation();
        acceptCompletionItem(st.completionItems[st.completionIndex]);
        consumed = true;
      } else if (ev.key === "Tab") {
        ev.preventDefault(); ev.stopPropagation();
        acceptCompletionItem(st.completionItems[st.completionIndex]);
        consumed = true;
      } else if (ev.key === "Escape") {
        ev.preventDefault(); ev.stopPropagation();
        closeCompletion();
        consumed = true;
      }
      if (consumed) { ev.__gchatModalHandled = true; return; }
    }

    // Manual completion Ctrl+. or Ctrl+Space.
    if (isManualCompKey(ev)) {
      ev.preventDefault();
      ev.stopPropagation();
      ev.__gchatModalHandled = true;
      openCompletionManual();
      return;
    }

    // Plain Enter submits composer; Shift+Enter newline untouched.
    if (ev.key === "Enter" && !ev.shiftKey && !ev.ctrlKey && !ev.altKey && !ev.metaKey) {
      ev.preventDefault();
      ev.stopPropagation();
      ev.__gchatModalHandled = true;
      submitComposer();
    }
  }

  function isManualCompKey(ev) {
    if (!ev.ctrlKey || ev.altKey || ev.metaKey) return false;
    if (ev.key === ".") return true;
    return ev.key === " " || ev.code === "Space";
  }

  function onComposerPaste(ev) {
    if (effectiveReadOnly(getState())) return;
    var cd = ev && ev.clipboardData;
    var items = cd && cd.items;
    if (!items || typeof items.length !== "number") return;
    var files = [];
    for (var i = 0; i < items.length; i++) {
      var it = items[i];
      if (it && it.kind === "file" && typeof it.type === "string" && it.type.indexOf("image/") === 0 &&
          typeof it.getAsFile === "function") {
        var f = it.getAsFile();
        if (f) files.push(f);
      }
    }
    if (files.length > 0) {
      ev.preventDefault();
      addAttachmentFiles(files);
    }
  }

  // Attachment chips & upload scheduler.
  var localIdSeq = 0;

  function makeLocalId() {
    localIdSeq++;
    return "att_" + G._randHex(4) + localIdSeq.toString(16);
  }

  function addAttachmentFiles(files) {
    var st = getState();
    if (!st) return;
    if (effectiveReadOnly(st)) {
      addLocalToast("info", readOnlyReason(st), false);
      return;
    }
    if (!st.pendingAttachments) st.pendingAttachments = [];
    var list = st.pendingAttachments;
    var filesArr = [];
    if (files && typeof files.length === "number") {
      for (var i = 0; i < files.length; i++) filesArr.push(files[i]);
    }
    var capWarned = false;
    for (var j = 0; j < filesArr.length; j++) {
      var f = filesArr[j];
      if (list.length >= 10) {
        if (!capWarned) {
          addLocalToast("warning", "At most 10 images per message", false);
          capWarned = true;
        }
        break;
      }
      var size = f && typeof f.size === "number" ? f.size : -1;
      if (!f || size <= 0 || size > (16 * 1024 * 1024) - 65536) {
        addLocalToast("warning", "Image must be between 1 byte and 16 MiB", false);
        continue;
      }
      var localId = makeLocalId();
      var name = (typeof f.name === "string" && f.name) ? cleanPlain(f.name, 120) : "image";
      list.push({
        localId: localId,
        name: name,
        sizeBytes: size,
        status: "queued",
        ref: null,
        error: "",
        retryCount: 0
      });
      pendingFilesByLocalID[localId] = f;
    }
    renderAttachmentChips();
    syncSendButtonState();
    pumpUploads();
  }

  function removeAttachmentChip(localId) {
    var st = getState();
    if (!st || !Array.isArray(st.pendingAttachments)) return;
    var next = [];
    for (var i = 0; i < st.pendingAttachments.length; i++) {
      if (st.pendingAttachments[i].localId !== localId) next.push(st.pendingAttachments[i]);
    }
    st.pendingAttachments = next;
    delete pendingFilesByLocalID[localId];
    delete chipTokenRetry[localId];
    renderAttachmentChips();
    syncSendButtonState();
    pumpUploads();
  }

  function hasPendingUnfinishedUploads() {
    var st = getState();
    var list = st && Array.isArray(st.pendingAttachments) ? st.pendingAttachments : [];
    for (var i = 0; i < list.length; i++) {
      if (list[i] && (list[i].status === "queued" || list[i].status === "uploading")) return true;
    }
    return false;
  }

  function readyChips() {
    var st = getState();
    var list = st && Array.isArray(st.pendingAttachments) ? st.pendingAttachments : [];
    var out = [];
    for (var i = 0; i < list.length; i++) {
      var c = list[i];
      if (c && c.status === "ready" && c.ref && /^[0-9a-f]{32}$/.test(c.ref.attachment_id || "")) out.push(c);
    }
    return out;
  }

  function readyChipCount() { return readyChips().length; }

  function validAttachmentRef(ref) {
    return !!(ref && typeof ref === "object" &&
      typeof ref.attachment_id === "string" && /^[0-9a-f]{32}$/.test(ref.attachment_id) &&
      typeof ref.url === "string" && /^\/chat\/attachments\/[0-9a-f]{32}\?s=/.test(ref.url));
  }

  function schedulePumpAfter(ms) {
    if (uploadPumpTimer !== null) return;
    uploadPumpTimer = G._clock.setTimeout(function () {
      uploadPumpTimer = null;
      pumpUploads();
    }, Math.max(1, ms));
  }

  function pumpUploads() {
    if (uploadPumpTimer !== null) {
      // Called from timer fire clears handle before calling; direct call while timer pending leaves timer.
    }
    var st = getState();
    if (!st || !Array.isArray(st.pendingAttachments)) return;
    if (!st.clientToken || st.clientToken.length === 0) {
      renderAttachmentChips();
      return;
    }
    var chips = st.pendingAttachments;
    var now = G._clock.now();

    // Reset burst window once idle gap elapsed.
    if (uploadsInFlight === 0 && now - lastUploadStartAt >= 2100) burstCount = 0;

    for (var i = 0; i < chips.length; i++) {
      var chip = chips[i];
      if (!chip || chip.status !== "queued") continue;

      if (uploadsInFlight >= 4) {
        var waitCap = Math.max(50, 2100 - (now - lastUploadStartAt));
        schedulePumpAfter(waitCap);
        return;
      }
      if (burstCount >= 4 && now - lastUploadStartAt < 2100) {
        schedulePumpAfter(2100 - (now - lastUploadStartAt));
        return;
      }

      var fileObj = pendingFilesByLocalID[chip.localId];
      if (!fileObj) {
        chip.status = "error";
        chip.error = "Upload failed";
        continue;
      }

      chip.status = "uploading";
      uploadsInFlight++;
      lastUploadStartAt = now;
      burstCount++;
      startUploadChip(chip.localId, chip.name, fileObj);
    }
    renderAttachmentChips();
    syncSendButtonState();
  }

  function startUploadChip(localId, name, fileObj) {
    var st = getState() || {};
    var fd = typeof G._createFormData === "function" ? G._createFormData() : new window.FormData();
    fd.append("file", fileObj, name || "image");
    var url = apiUrl("/chat/attachments");
    var tokenAtSend = st.clientToken || "";
    G._requestJSON(url, {
      method: "POST",
      credentials: "same-origin",
      headers: { "X-Goa-Client-Token": tokenAtSend },
      body: fd,
      rawBody: true
    }).then(function (res) {
      settleUploadChip(localId, res);
    }, function () {
      settleUploadChip(localId, { ok: false, status: 0, data: null });
    });
  }

  function settleUploadChip(localId, res) {
    uploadsInFlight = Math.max(0, uploadsInFlight - 1);
    var st = getState() || {};
    var chips = Array.isArray(st.pendingAttachments) ? st.pendingAttachments : [];
    var chip = null;
    for (var i = 0; i < chips.length; i++) {
      if (chips[i] && chips[i].localId === localId) { chip = chips[i]; break; }
    }
    if (!chip) {
      // Removed by user mid-flight: do nothing else, continue pump.
      pumpUploads();
      return;
    }

    var code = res && res.data && res.data.error ? res.data.error.code : "";
    var status = res ? res.status : 0;

    if (res && res.ok && validAttachmentRef(res.data)) {
      chip.status = "ready";
      chip.ref = res.data;
      chip.error = "";
      renderAttachmentChips();
      syncSendButtonState();
      pumpUploads();
      return;
    }

    if ((status === 429 || code === "rate_limited") && chip.retryCount < 1) {
      chip.retryCount += 1;
      chip.status = "queued";
      renderAttachmentChips();
      syncSendButtonState();
      schedulePumpAfter(Math.max((res && res.retryAfterMS) || 1000, 1000));
      return;
    }

    if (status === 401 || code === "client_token_invalid" || code === "client_token_required") {
      if (ctxRef && ctxRef.sendResync) ctxRef.sendResync({});
      if (!chipTokenRetry[localId]) {
        chipTokenRetry[localId] = true;
        chip.status = "queued";
        renderAttachmentChips();
        schedulePumpAfter(500);
        syncSendButtonState();
        return;
      }
    }

    chip.status = "error";
    if (status === 415 || code === "unsupported_media_type") {
      chip.error = "Unsupported image format";
      addLocalToast("warning", "Only PNG, JPEG, GIF, and WebP images are supported", false);
    } else if (status === 413 || code === "attachment_too_large") {
      chip.error = "Image too large (max 16 MiB)";
    } else if (status === 403 || code === "read_only") {
      chip.error = "Session is read-only";
    } else {
      chip.error = "Upload failed";
    }
    renderAttachmentChips();
    syncSendButtonState();
    pumpUploads();
  }

  function renderAttachmentChips() {
    var host = doc().getElementById("gchat-attachments");
    if (!host) return;
    clearNode(host);
    var st = getState() || {};
    var list = Array.isArray(st.pendingAttachments) ? st.pendingAttachments : [];
    var hasToken = !!(st.clientToken && st.clientToken.length);

    for (var i = 0; i < list.length; i++) {
      (function (chip) {
        if (!chip) return;
        var item = el("div", "gchat-attachment-chip");
        item.setAttribute("role", "listitem");
        item.setAttribute("data-local-id", chip.localId);

        if (chip.status === "ready" && validAttachmentRef(chip.ref)) {
          var img = el("img", "gchat-attachment-thumb");
          img.setAttribute("src", chip.ref.url);
          img.src = chip.ref.url;
          img.setAttribute("alt", chip.ref.name || chip.name);
          img.alt = chip.ref.name || chip.name;
          img.setAttribute("loading", "lazy");
          img.addEventListener("error", function () {
            var fallback = el("span", "gchat-file-chip", "Image unavailable: " + chip.name);
            if (img.parentNode) img.parentNode.replaceChild(fallback, img);
            else if (typeof img.replaceWith === "function") img.replaceWith(fallback);
          });
          item.appendChild(img);
          item.appendChild(el("span", "gchat-session-meta", cleanPlain(chip.name, 60)));
        } else if (chip.status === "queued" || chip.status === "uploading") {
          item.setAttribute("aria-busy", "true");
          var label = chip.status === "uploading" ? "Uploading…" : (hasToken ? "Queued…" : "Waiting for connection…");
          item.appendChild(el("span", "gchat-chip-status", label));
          item.appendChild(el("span", "gchat-session-meta", cleanPlain(chip.name, 60)));
        } else {
          item.appendChild(el("span", "gchat-chip-error", chip.error || "Upload failed"));
          var retryB = iconBtn("refresh", "gchat-icon-btn gchat-chip-retry", "Retry upload " + chip.name);
          retryB.disabled = effectiveReadOnly(st) || !pendingFilesByLocalID[chip.localId];
          retryB.addEventListener("click", function () {
            if (!pendingFilesByLocalID[chip.localId]) return;
            chip.status = "queued";
            chip.retryCount = 0;
            chip.error = "";
            delete chipTokenRetry[chip.localId];
            renderAttachmentChips();
            syncSendButtonState();
            pumpUploads();
          });
          item.appendChild(retryB);
        }

        var rmB = iconBtn("x", "gchat-chip-remove", "Remove attachment " + chip.name);
        rmB.setAttribute("aria-label", "Remove attachment " + chip.name);
        rmB.addEventListener("click", function () { removeAttachmentChip(chip.localId); });
        item.appendChild(rmB);
        host.appendChild(item);
      })(list[i]);
    }
  }

  function currentModeOrAuto() {
    // The busy-behavior dropdown was removed from the composer toolbar;
    // submitting while busy steers by default. Queuing remains available
    // through the "Queue after turn" retry action on turn_busy.
    return "auto";
  }

  // markStoppingLocal records stoppingLocal on the CURRENT live controller
  // state. Must run AFTER sendAction (which clones state via setState(next));
  // mutating a reference captured before sendAction writes an orphaned object.
  function markStoppingLocal() {
    var cur = getState();
    if (cur) cur.stoppingLocal = true;
  }

  function requestStopTurn() {
    var st = getState();
    if (effectiveReadOnly(st) || !ctxRef || (st && st.stoppingLocal)) return null;
    var aid = ctxRef.sendAction("turn.cancel", { reason: "user_stop" });
    if (aid) {
      markStoppingLocal();
      syncSendButtonState();
    }
    return aid;
  }

  function syncSendButtonState() {
    var st = getState() || {};
    var input = (composerRefs && composerRefs.input) || doc().getElementById("gchat-input");
    if (!input) return;
    var ro = effectiveReadOnly(st);
    var reason = readOnlyReason(st);
    var status = st.status || {};

    input.readOnly = !!ro;
    if (ro) input.setAttribute("readonly", "");
    else input.removeAttribute("readonly");
    input.setAttribute("placeholder", ro ? "Read-only session" : "Ask Goa anything — / for commands, @ for files");

    if (composerRefs) {
      setDisabledCtrl(composerRefs.plusBtn, ro, ro ? reason : undefined);
      setDisabledCtrl(composerRefs.atBtn, ro, ro ? reason : undefined);
      var busy = !!(status.busy || status.command_busy || status.commandBusy);
      if (stoppingShouldClear(st)) st.stoppingLocal = false;
      var stopping = busy && (st.stoppingLocal || status.stopping);
      composerRefs.stopBtn.hidden = !busy;
      var stopLabel = stopping ? "Stopping generation" : "Stop generation";
      composerRefs.stopBtn.setAttribute("aria-label", stopLabel);
      composerRefs.stopBtn.setAttribute("title", stopLabel);
      setDisabledCtrl(composerRefs.stopBtn, ro || stopping, ro ? reason : undefined);
      var unfinished = hasPendingUnfinishedUploads();
      var textEmpty = (input.value || "").trim() === "";
      var sendDisabled = ro || unfinished || (textEmpty && readyChipCount() === 0);
      var sendLabel = busy ? "Steer message" : "Send message";
      composerRefs.sendBtn.setAttribute("aria-label", sendLabel);
      composerRefs.sendBtn.setAttribute("title", sendLabel);
      setDisabledCtrl(composerRefs.sendBtn, sendDisabled,
        ro ? reason : (unfinished ? "Wait for uploads to finish" : undefined));

      if (composerRefs.roBanner) {
        composerRefs.roBanner.hidden = !ro;
        if (composerRefs.roText) {
          var sub = (ro && st.role !== "driver" && !st.serverReadOnly && !(st.status && st.status.read_only)) ?
            " Waiting for a driver slot — reconnect when a driver tab closes" : "";
          composerRefs.roText.textContent = (ro ? readOnlyReason(st) : "") + sub;
        }
      }
    }
    renderSteeringStrips();
    syncSpinnerText(st);
  }

  function stoppingShouldClear(st) {
    var status = st.status || {};
    return st.stoppingLocal && !status.busy && !status.stopping && !status.command_busy;
  }

  function renderSteeringStrips() {
    var st = getState() || {};
    var ro = effectiveReadOnly(st);
    renderQueueStrip(composerRefs ? composerRefs.steerStrip : doc().getElementById("gchat-steering-strip"),
      st.steering || [], false, ro);
    renderQueueStrip(composerRefs ? composerRefs.followupsStrip || doc().getElementById("gchat-followups-strip") :
      doc().getElementById("gchat-followups-strip"), st.followups || [], true, ro);
  }

  function queueStripKey(items, ro) {
    var parts = [ro ? "1" : "0", String(items.length)];
    for (var i = 0; i < items.length; i++) {
      var it = items[i];
      parts.push(it ? (String(it.index) + ":" + String(it.text || "")) : "");
    }
    return parts.join("|");
  }

  function renderQueueStrip(host, items, isFollowup, ro) {
    if (!host) return;
    items = Array.isArray(items) ? items : [];
    host.hidden = items.length === 0;
    // Keep existing button DOM nodes when items/read-only are unchanged so
    // frequent streaming renders cannot detach buttons mid-click or drop focus.
    var key = queueStripKey(items, ro);
    if (host.__gchatStripKey === key) return;
    host.__gchatStripKey = key;
    clearNode(host);
    if (!items.length) return;
    host.appendChild(el("div", "gchat-queue-title",
      (isFollowup ? "Follow-up queue (" : "Queued steering (") + items.length + ")"));
    for (var i = 0; i < items.length; i++) {
      (function (item) {
        if (!item) return;
        var row = el("div", "gchat-queue-row");
        row.setAttribute("data-index", String(item.index));
        var txt = el("span", "gchat-queue-text", (i + 1) + ". " + cleanPlain(item.text, 300));
        row.appendChild(txt);

        var sendNowB = iconBtn("send", "gchat-icon-btn", "Send steering now");
        setDisabledCtrl(sendNowB, ro);
        sendNowB.addEventListener("click", function () {
          if (effectiveReadOnly(getState()) || !ctxRef) return;
          ctxRef.sendAction(isFollowup ? "followup.send_now" : "steering.send_now", { index: item.index });
        });
        row.appendChild(sendNowB);

        if (!isFollowup) {
          var editB = iconBtn("pencil", "gchat-icon-btn", "Edit steering item");
          setDisabledCtrl(editB, ro);
          editB.addEventListener("click", function () { sendSteerEditToComposer(item); });
          row.appendChild(editB);
        }

        var rmB = iconBtn("trash", "gchat-icon-btn", "Remove item");
        setDisabledCtrl(rmB, ro);
        rmB.addEventListener("click", function () {
          if (effectiveReadOnly(getState()) || !ctxRef) return;
          if (isFollowup) ctxRef.sendAction("followup.remove", { index: item.index, return_to_composer: false });
          else ctxRef.sendAction("steering.remove", { index: item.index, return_to_composer: false });
        });
        row.appendChild(rmB);

        host.appendChild(row);
      })(items[i]);
    }
  }

  function sendSteerEditToComposer(item) {
    var st = getState();
    if (effectiveReadOnly(st) || !ctxRef || !item) return null;
    var textForAction = String(item.text || "");
    var body = { index: item.index, return_to_composer: true };
    var actId = ctxRef.sendAction("steering.remove", body, null);
    if (actId) {
      noteSteerRemoveSent(actId, textForAction);
    }
    return actId;
  }

  // pushPromptHistory records a submitted line in the local recall ring (max
  // 100). Mirrors the terminal path, which records every submitted line —
  // commands included (internal/app/submithandler.go handleUserSubmitText).
  function pushPromptHistory(text) {
    if (text.trim() === "") return;
    if (promptHistory[promptHistory.length - 1] !== text) {
      promptHistory.push(text);
      if (promptHistory.length > 100) promptHistory.shift();
    }
  }

  // isSlashCommandLine mirrors the terminal submit rule: a trimmed line that
  // starts with "/" is a command, not a prompt — unless the submission carries
  // image attachments, where a leading slash-path belongs to the message.
  function isSlashCommandLine(text, readyAttachments) {
    return readyAttachments === 0 && text.trim().charAt(0) === "/";
  }

  // submitSlashCommand submits a composer line as a command (command.run) —
  // the chat equivalent of the terminal dispatchUserSubmit -> handleSlashCommand
  // path. Returns the action id (or null when nothing could be enqueued).
  function submitSlashCommand(c, input, text) {
    var line = text.trim();
    var aid = c.sendAction("command.run", { command: line }, null);
    if (!aid) return null;
    pushPromptHistory(text);
    promptHistoryIdx = -1;
    promptHistoryStash = "";
    input.value = "";
    syncComposerMetrics();
    closeCompletion();
    syncSendButtonState();
    if (typeof renderStream === "function") renderStream();
    return aid;
  }

  function submitComposer() {
    var c = getCtx();
    var st = getState();
    if (!st || !c) return null;
    if (effectiveReadOnly(st)) {
      addLocalToast("info", readOnlyReason(st), false);
      return null;
    }
    // When composer_prompt banner is active, composer submit answers that prompt.
    if (G.modal && G.modal.activeComposerPromptRequestID) {
      return G.modal.submitComposerPrompt(c);
    }

    var input = (composerRefs && composerRefs.input) || doc().getElementById("gchat-input");
    if (!input) return null;

    var errChips = 0;
    var pa = Array.isArray(st.pendingAttachments) ? st.pendingAttachments : [];
    for (var i = 0; i < pa.length; i++) {
      if (pa[i] && pa[i].status === "error") errChips++;
    }

    var text = input.value || "";
    var ready = readyChips();
    if (text.trim() === "" && ready.length === 0) return null;

    if (hasPendingUnfinishedUploads()) {
      addLocalToast("info", "Wait for uploads to finish", false);
      return null;
    }
    if (st.outbox && st.outbox.size >= 128) {
      addLocalToast("warning", "Too many pending actions; wait for acknowledgements", false);
      return null;
    }
    if (Array.isArray(st.optimisticItems) && st.optimisticItems.length >= 50) {
      addLocalToast("warning", "Too many unsent messages — wait for acknowledgements", false);
      return null;
    }

    if (errChips > 0) {
      addLocalToast("info", errChips + " failed upload(s) skipped — retry or remove them", false);
    }

    if (isSlashCommandLine(text, ready.length)) {
      return submitSlashCommand(c, input, text);
    }

    var attachmentIDs = [];
    var attachmentSnap = [];
    var submittedLocalIDs = [];
    for (var r = 0; r < ready.length; r++) {
      attachmentIDs.push(ready[r].ref.attachment_id);
      attachmentSnap.push({
        attachment_id: ready[r].ref.attachment_id,
        url: ready[r].ref.url,
        name: ready[r].ref.name || "",
        mime: ready[r].ref.mime || "",
        size_bytes: ready[r].ref.size_bytes || 0
      });
      submittedLocalIDs.push(ready[r].localId);
    }

    var mode = currentModeOrAuto();
    var envId = "act_" + G._randHex(16);
    var crid = "crq_" + G._randHex(16);
    var body = {
      text: text,
      mode: mode,
      attachment_ids: attachmentIDs,
      steer_target: selectedSteerTarget || "main",
      expected_session_id: st.sessionId || ""
    };

    var opt = {
      client_request_id: crid,
      action_id: envId,
      text: text,
      attachments: attachmentSnap,
      submitted_local_ids: submittedLocalIDs,
      status: "sending",
      error: "",
      error_code: "",
      mode: mode,
      created_at_ms: G._clock.now(),
      optimisticID: "opt_" + crid
    };

    var aid = c.sendAction("prompt.submit", body, {
      id: envId,
      clientRequestId: crid,
      optimistic: opt
    });
    if (!aid) return null;

    // Push prompt to local recall ring (max 100 sent prompts).
    pushPromptHistory(text);
    promptHistoryIdx = -1;
    promptHistoryStash = "";

    // Remove submitted chips and clear textarea only after successful enqueue.
    // sendAction replaces global state via setState(cloneState(...)), so read
    // fresh state instead of mutating the pre-send `st` reference.
    var liveSt = getState() || {};
    if (Array.isArray(liveSt.pendingAttachments)) {
      var submittedMap = Object.create(null);
      for (var s = 0; s < submittedLocalIDs.length; s++) {
        submittedMap[submittedLocalIDs[s]] = true;
        delete pendingFilesByLocalID[submittedLocalIDs[s]];
      }
      var keptChips = [];
      for (var k = 0; k < liveSt.pendingAttachments.length; k++) {
        var ch = liveSt.pendingAttachments[k];
        if (ch && !submittedMap[ch.localId]) keptChips.push(ch);
      }
      liveSt.pendingAttachments = keptChips;
    }

    input.value = "";
    syncComposerMetrics();
    closeCompletion();
    renderAttachmentChips();
    syncSendButtonState();
    if (typeof renderStream === "function") renderStream();
    return aid;
  }

  function resendOptimistic(opt, modeOverride) {
    var c = getCtx();
    var st = getState();
    if (!st || !c || !opt) return null;
    if (effectiveReadOnly(st)) {
      addLocalToast("info", readOnlyReason(st), false);
      return null;
    }
    if (st.outbox && st.outbox.size >= 128) {
      addLocalToast("warning", "Too many pending actions; wait for acknowledgements", false);
      return null;
    }
    var attachmentIDs = [];
    var refs = Array.isArray(opt.attachments) ? opt.attachments : [];
    for (var i = 0; i < refs.length; i++) {
      if (refs[i] && refs[i].attachment_id) attachmentIDs.push(refs[i].attachment_id);
    }
    var mode = modeOverride || opt.mode || "auto";
    var newEnvId = "act_" + G._randHex(16);
    var body = {
      text: opt.text || "",
      mode: mode,
      attachment_ids: attachmentIDs,
      steer_target: selectedSteerTarget || "main",
      expected_session_id: st.sessionId || ""
    };

    var list = Array.isArray(st.optimisticItems) ? st.optimisticItems : [];
    var idx = -1;
    for (var j = 0; j < list.length; j++) {
      if (list[j] === opt || (list[j] && list[j].client_request_id === opt.client_request_id && list[j].action_id === opt.action_id)) {
        idx = j;
        break;
      }
    }
    var updatedOpt = Object.assign({}, opt, {
      action_id: newEnvId,
      status: "sending",
      error: "",
      error_code: "",
      mode: mode,
      failed: false
    });
    if (idx >= 0) {
      var nextList = list.slice();
      nextList[idx] = updatedOpt;
      st.optimisticItems = nextList;
    } else {
      st.optimisticItems = list.concat([updatedOpt]);
    }
    renderStream();
    syncSendButtonState();

    var aid = c.sendAction("prompt.submit", body, {
      id: newEnvId,
      clientRequestId: opt.client_request_id,
      noOptimistic: true
    });
    if (!aid) {
      // Restore failed status on updated entry.
      st.optimisticItems = (st.optimisticItems || []).map(function (o) {
        return o && o.action_id === newEnvId ? opt : o;
      });
      renderStream();
      return null;
    }
    return aid;
  }

  // Prompt history recall (Alt+ArrowUp / Alt+ArrowDown).
  function recallPromptHistory(delta) {
    var input = (composerRefs && composerRefs.input) || doc().getElementById("gchat-input");
    if (!input) return;
    if (!promptHistory.length) return;
    if (promptHistoryIdx === -1) {
      if (delta > 0) return;
      promptHistoryStash = input.value || "";
      promptHistoryIdx = promptHistory.length - 1;
    } else {
      var next = promptHistoryIdx + delta;
      if (next < 0) next = 0;
      if (next >= promptHistory.length) {
        promptHistoryIdx = -1;
        input.value = promptHistoryStash;
        if (input.setSelectionRange) input.setSelectionRange(input.value.length, input.value.length);
        syncComposerMetrics();
        return;
      }
      promptHistoryIdx = next;
    }
    input.value = promptHistory[promptHistoryIdx] || "";
    if (input.setSelectionRange) input.setSelectionRange(input.value.length, input.value.length);
    syncComposerMetrics();
  }

  // ---------------------------------------------------------------------------
  // Steering Remove Undo state machine (exact 500 ms / 1500 ms / 5000 ms rules).
  // ---------------------------------------------------------------------------

  function clearSteerSlotTimers(slot) {
    var s = slot || lastRemovedSteer;
    if (!s) return;
    if (s.timerId !== null && s.timerId !== undefined) {
      G._clock.clearTimeout(s.timerId);
      s.timerId = null;
    }
    if (s.cleanupTimerId !== null && s.cleanupTimerId !== undefined) {
      G._clock.clearTimeout(s.cleanupTimerId);
      s.cleanupTimerId = null;
    }
  }

  function removeUndoToastDOM() {
    var t = doc().getElementById("gchat-undo-toast");
    if (t && t.parentNode) t.parentNode.removeChild(t);
  }

  function trimRecentPrefills(now) {
    var next = [];
    for (var i = 0; i < recentAppendPrefills.length; i++) {
      if (now - recentAppendPrefills[i].atMS <= 1500) next.push(recentAppendPrefills[i]);
    }
    while (next.length > 16) next.shift();
    recentAppendPrefills = next;
  }

  function noteSteerRemoveSent(actId, textForAction) {
    if (!actId) return;
    pendingRemoveSteerByActionID[actId] = String(textForAction || "");
    var keys = Object.keys(pendingRemoveSteerByActionID);
    while (keys.length > 128) {
      delete pendingRemoveSteerByActionID[keys.shift()];
    }
  }

  function appendMergeRow20(cur, text) {
    return cur === "" ? text : (cur.slice(-1) === "\n" ? cur + text : cur + "\n" + text);
  }

  function shouldFocusComposer() {
    var top = G.modal && G.modal.topOpenRecord ? G.modal.topOpenRecord() : null;
    return !top;
  }

  function onSteerUndoWindowExpired() {
    if (!lastRemovedSteer) return;
    lastRemovedSteer.timerId = null;
    if (effectiveReadOnly(getState())) {
      clearSteerSlotTimers(lastRemovedSteer);
      lastRemovedSteer = null;
      removeUndoToastDOM();
      return;
    }
    var notices = doc().getElementById("gchat-notices");
    if (!notices) return;
    removeUndoToastDOM();
    var box = el("div", "gchat-toast gchat-undo-toast");
    box.setAttribute("id", "gchat-undo-toast");
    box.appendChild(el("span", "gchat-toast-body", "Steering item removed from queue"));
    var undoB = btn("Undo — restore to composer", "gchat-btn gchat-btn-primary", "Undo — restore to composer");
    undoB.addEventListener("click", function () {
      var st = getState();
      if (!lastRemovedSteer || lastRemovedSteer.undoUsed || effectiveReadOnly(st)) return;
      var slot = lastRemovedSteer;
      var input = (composerRefs && composerRefs.input) || doc().getElementById("gchat-input");
      if (input) {
        input.value = appendMergeRow20(input.value || "", slot.text);
        if (input.setSelectionRange) input.setSelectionRange(input.value.length, input.value.length);
        syncComposerMetrics();
      }
      slot.undoUsed = true;
      if (slot.timerId !== null && slot.timerId !== undefined) {
        G._clock.clearTimeout(slot.timerId);
        slot.timerId = null;
      }
      slot.cleanupTimerId = G._clock.setTimeout(function () {
        if (lastRemovedSteer === slot) lastRemovedSteer = null;
      }, 5000);
      removeUndoToastDOM();
    });
    var disB = iconBtn("x", "gchat-toast-dismiss", "Dismiss undo notification");
    disB.addEventListener("click", function () {
      clearSteerSlotTimers(lastRemovedSteer);
      lastRemovedSteer = null;
      removeUndoToastDOM();
    });
    box.appendChild(undoB);
    box.appendChild(disB);
    notices.appendChild(box);
  }

  function onSteerRemoveAck(c, entry, data) {
    if (!entry || entry.kind !== "steering.remove") return;
    var actId = entry.id;
    if (!Object.prototype.hasOwnProperty.call(pendingRemoveSteerByActionID, actId)) return;
    var textForAction = pendingRemoveSteerByActionID[actId];
    delete pendingRemoveSteerByActionID[actId];

    if (!data || !data.ok || effectiveReadOnly(getState())) return;

    var now = G._clock.now();
    trimRecentPrefills(now);

    var found = false;
    for (var i = 0; i < recentAppendPrefills.length; i++) {
      if (recentAppendPrefills[i].text === textForAction && now - recentAppendPrefills[i].atMS <= 1500) {
        found = true;
        break;
      }
    }
    clearSteerSlotTimers(lastRemovedSteer);
    removeUndoToastDOM();
    if (found) {
      lastRemovedSteer = null;
      return;
    }
    lastRemovedSteer = {
      text: textForAction,
      actionId: actId,
      undoUsed: false,
      timerId: null,
      cleanupTimerId: null
    };
    lastRemovedSteer.timerId = G._clock.setTimeout(onSteerUndoWindowExpired, 500);
  }

  // Reducer intent for composer.prefill — Undo pre-merge gate runs BEFORE textarea merge.
  function applyComposerPrefillIntent(c, text, mode) {
    if (typeof text !== "string") return;
    var st = getState();
    if (effectiveReadOnly(st)) return;
    var normalizedMode = mode === "append" ? "append" : "replace";
    var input = (composerRefs && composerRefs.input) || doc().getElementById("gchat-input");
    if (!input) return;

    if (normalizedMode === "append") {
      var now = G._clock.now();
      trimRecentPrefills(now);
      recentAppendPrefills.push({ text: text, atMS: now });
      if (recentAppendPrefills.length > 16) recentAppendPrefills = recentAppendPrefills.slice(-16);

      if (lastRemovedSteer && lastRemovedSteer.undoUsed && lastRemovedSteer.text === text) {
        clearSteerSlotTimers(lastRemovedSteer);
        lastRemovedSteer = null;
        removeUndoToastDOM();
        return; // Suppress duplicate of local Undo merge.
      }

      input.value = appendMergeRow20(input.value || "", text);
      if (input.setSelectionRange) input.setSelectionRange(input.value.length, input.value.length);
      syncComposerMetrics();

      if (lastRemovedSteer && !lastRemovedSteer.undoUsed && lastRemovedSteer.text === text) {
        clearSteerSlotTimers(lastRemovedSteer);
        lastRemovedSteer = null;
        removeUndoToastDOM();
      }
    } else {
      input.value = text;
      if (input.setSelectionRange) input.setSelectionRange(input.value.length, input.value.length);
      syncComposerMetrics();
      announcePolite("Draft filled from command");
    }

    if (shouldFocusComposer() && typeof input.focus === "function") {
      try { input.focus(); } catch (e) { /* ignore */ }
    }
    if (!st.completionOpen) closeCompletion();
  }

  function applyRestoreSteeringMerge(c, text) {
    if (typeof text !== "string" || !text) return;
    if (effectiveReadOnly(getState())) return;
    var input = (composerRefs && composerRefs.input) || doc().getElementById("gchat-input");
    if (!input) return;
    var cur = input.value || "";
    var nextVal = cur === "" ? text : (text + "\n" + cur);
    input.value = nextVal;
    var caret = Math.min(text.length, input.value.length);
    if (input.setSelectionRange) input.setSelectionRange(caret, caret);
    syncComposerMetrics();
    if (typeof input.focus === "function") {
      try { input.focus(); } catch (e) { /* ignore */ }
    }
  }

  // ---------------------------------------------------------------------------
  // Slash / @file completion controller (§10.2 lines 3206–3223).
  // ---------------------------------------------------------------------------

  function completionSpanAtCursor(text, cursorUTF16) {
    text = typeof text === "string" ? text : String(text || "");
    var cursor = typeof cursorUTF16 === "number" ? cursorUTF16 : 0;
    if (cursor < 0) cursor = 0;
    if (cursor > text.length) cursor = text.length;
    var before = text.slice(0, cursor);

    if (cursor > 0 && text.charAt(0) === "/" && before.indexOf("\n") === -1) {
      var trig = before.indexOf(":") !== -1 ? "arg" : "slash";
      return { trigger: trig, replace_from: 0, replace_to: cursor, from: 0, to: cursor, start: 0, end: cursor };
    }

    var atIdx = before.lastIndexOf("@");
    if (atIdx >= 0) {
      var prevCh = atIdx === 0 ? "" : text.charAt(atIdx - 1);
      var tokenStart = atIdx === 0 || [" ", "\t", "\n", "\"", "'", "=", "(", "["].indexOf(prevCh) >= 0;
      if (tokenStart) {
        var s = before.slice(atIdx + 1);
        var valid = false;
        if (s.charAt(0) === "\"") {
          var restQ = s.slice(1);
          valid = restQ.indexOf("\"") === -1 && restQ.indexOf("\n") === -1;
        } else {
          valid = s.indexOf(" ") === -1 && s.indexOf("\t") === -1 &&
            s.indexOf("\n") === -1 && s.indexOf("\"") === -1;
        }
        if (valid) {
          return { trigger: "at", replace_from: atIdx, replace_to: cursor, from: atIdx, to: cursor, start: atIdx, end: cursor };
        }
      }
    }
    return { trigger: "none", replace_from: cursor, replace_to: cursor, from: cursor, to: cursor, start: cursor, end: cursor };
  }

  function keepOpenForValue(ins) {
    if (typeof ins !== "string" || !ins) return false;
    return ins.slice(-1) === "/" || ins.slice(-1) === ":" ||
      (ins.indexOf("@\"") === 0 && ins.slice(2).indexOf("\"") < 0);
  }

  function categoryLabel(cat) {
    switch (cat) {
      case "most_used": return "Most used";
      case "command": return "Commands";
      case "modifier": return "Modifiers";
      case "history": return "History";
      case "file": return "Files";
      default: return "Suggestions";
    }
  }

  function setCompInputAttrs(openFlag) {
    var input = (composerRefs && composerRefs.input) || doc().getElementById("gchat-input");
    if (!input) return;
    input.setAttribute("role", "combobox");
    input.setAttribute("aria-autocomplete", "list");
    input.setAttribute("aria-controls", "gchat-complete-list");
    input.setAttribute("aria-expanded", openFlag ? "true" : "false");
    if (openFlag) {
      var st = getState() || {};
      input.setAttribute("aria-activedescendant", "gchat-opt-" + (st.completionIndex || 0));
    } else {
      input.removeAttribute("aria-activedescendant");
    }
  }

  function closeCompletion() {
    if (compDebounceTimer !== null) {
      G._clock.clearTimeout(compDebounceTimer);
      compDebounceTimer = null;
    }
    var st = getState();
    if (st) {
      st.completionOpen = false;
      st.completionItems = [];
      st.completionIndex = 0;
      st.completionTrigger = "none";
    }
    var popup = doc().getElementById("gchat-complete-popup");
    if (popup) popup.hidden = true;
    var list = doc().getElementById("gchat-complete-list");
    if (list) {
      list.hidden = true;
      clearNode(list);
    }
    setCompInputAttrs(false);
  }

  function renderCompletionPopup() {
    var st = getState();
    if (!st) return;
    var popup = doc().getElementById("gchat-complete-popup");
    var list = doc().getElementById("gchat-complete-list");
    if (!popup || !list) return;

    if (!st.completionOpen || !Array.isArray(st.completionItems) || !st.completionItems.length) {
      closeCompletion();
      return;
    }

    clearNode(list);
    var items = st.completionItems;
    var prevCat = null;
    for (var i = 0; i < items.length; i++) {
      (function (item, idx) {
        var cat = item && item.category ? String(item.category) : "other";
        if (cat !== prevCat) {
          prevCat = cat;
          var header = el("li", "gchat-comp-group", categoryLabel(cat));
          header.setAttribute("role", "presentation");
          list.appendChild(header);
        }
        var li = el("li", "gchat-complete-item" + (idx === st.completionIndex ? " is-active" : ""));
        li.setAttribute("id", "gchat-opt-" + idx);
        li.id = "gchat-opt-" + idx;
        li.setAttribute("role", "option");
        li.setAttribute("aria-selected", idx === st.completionIndex ? "true" : "false");
        var valSpan = el("span", "gchat-complete-val", (item && (item.display || item.value)) || "");
        li.appendChild(valSpan);
        if (item && item.description) {
          li.appendChild(el("span", "gchat-complete-desc", item.description));
        }
        li.addEventListener("mousedown", function (ev) {
          if (ev && ev.preventDefault) ev.preventDefault();
        });
        li.addEventListener("mousemove", function () {
          if (st.completionIndex !== idx) {
            st.completionIndex = idx;
            updateCompletionSelectionDOM();
          }
        });
        li.addEventListener("click", function () {
          acceptCompletionItem(item);
        });
        list.appendChild(li);
      })(items[i], i);
    }

    list.hidden = false;
    popup.hidden = false;
    setCompInputAttrs(true);
  }

  function updateCompletionSelectionDOM() {
    var st = getState();
    var list = doc().getElementById("gchat-complete-list");
    if (!st || !list) return;
    var opts = [];
    for (var i = 0; i < list.children.length; i++) {
      var ch = list.children[i];
      if (ch.getAttribute("role") === "option") opts.push(ch);
    }
    for (var j = 0; j < opts.length; j++) {
      var sel = j === st.completionIndex;
      opts[j].setAttribute("aria-selected", sel ? "true" : "false");
      if (opts[j].classList) opts[j].classList.toggle("is-active", sel);
      if (sel && typeof opts[j].scrollIntoView === "function") {
        try { opts[j].scrollIntoView({ block: "nearest" }); } catch (e) { /* ignore */ }
      }
    }
    setCompInputAttrs(true);
  }

  function moveCompletionHighlight(delta) {
    var st = getState();
    if (!st || !st.completionOpen || !st.completionItems.length) return;
    var n = st.completionItems.length;
    st.completionIndex = ((st.completionIndex + delta) % n + n) % n;
    updateCompletionSelectionDOM();
  }

  function sendCompletionRequest(manual) {
    var st = getState();
    var input = (composerRefs && composerRefs.input) || doc().getElementById("gchat-input");
    if (!st || !input) return;
    st.completionClientSeqCounter = (st.completionClientSeqCounter || 0) + 1;
    st.lastCompletionSeqSent = st.completionClientSeqCounter;
    st.completionManual = !!manual;
    var seq = st.lastCompletionSeqSent;
    var generation = st.completionGeneration || 0;

    var payload = JSON.stringify({
      text: input.value || "",
      cursor_utf16: input.selectionStart,
      client_seq: seq,
      generation: generation
    });

    G._requestJSON(apiUrl("/chat/complete"), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: payload
    }).then(function (res) {
      handleCompletionResult(res, seq, generation, !!manual);
    }, function () {
      handleCompletionResult({ ok: false, status: 0, data: null, retryAfterMS: 0 }, seq, generation, !!manual);
    });
  }

  function handleCompletionResult(res, seq, generation, manual) {
    var st = getState();
    var input = (composerRefs && composerRefs.input) || doc().getElementById("gchat-input");
    if (!st || !input) return;

    var data = res && res.data;
    var validShape = !!(res && res.ok === true && data && typeof data === "object" && Array.isArray(data.items));

    if (!validShape) {
      handleCompletionError(res || { ok: false, status: 0 }, seq, generation, manual);
      return;
    }

    var seqMatch = data.client_seq === st.lastCompletionSeqSent && data.client_seq === seq;
    var genMatch = data.generation === st.completionGeneration && data.generation === generation;

    // Empty / none manual result announcement (when seq/gen match and still focused).
    if ((manual || st.completionManual) && seqMatch && genMatch &&
        (data.trigger === "none" || data.items.length === 0) &&
        doc().activeElement === input && input.selectionStart === input.selectionEnd) {
      closeCompletion();
      announcePolite("No completion here — type / at start or @path");
      return;
    }

    // Four-part acceptance gate — all four must hold.
    if (!seqMatch || !genMatch) return; // stale response: drop silently without touching UI.
    if (!(doc().activeElement === input && input.selectionStart === input.selectionEnd &&
          input.selectionStart === data.replace_to)) {
      return;
    }

    st.completionItems = data.items.slice();
    st.completionOpen = st.completionItems.length > 0;
    st.completionIndex = 0;
    st.completionReplaceFrom = data.replace_from;
    st.completionReplaceTo = data.replace_to;
    st.completionTrigger = data.trigger || "none";

    if (!st.completionOpen) {
      closeCompletion();
      return;
    }
    renderCompletionPopup();
  }

  function handleCompletionError(res, seq, generation, manual) {
    var st = getState();
    var input = (composerRefs && composerRefs.input) || doc().getElementById("gchat-input");
    if (!st || !input) return;

    var code = res && res.data && res.data.error && res.data.error.code ? String(res.data.error.code) :
      (res && res.data && res.data.code ? String(res.data.code) : "");
    var status = res ? res.status : 0;

    if (status === 409 || code === "stale_session") {
      closeCompletion();
      if (ctxRef && ctxRef.sendResync) ctxRef.sendResync({});
      return;
    }

    if (status === 429 || code === "rate_limited") {
      if ((st.completionOpen || st.completionManual) && completionRetryForSeq !== seq) {
        completionRetryForSeq = seq;
        var wait429 = Math.max((res && res.retryAfterMS) || 1000, 1000);
        G._clock.setTimeout(function () {
          if (doc().activeElement === input && input.selectionStart === input.selectionEnd &&
              st.completionGeneration === generation) {
            sendCompletionRequest(false);
          }
        }, wait429);
        return;
      }
      closeCompletion();
      return;
    }

    if (status === 503 || code === "command_loop_busy") {
      if (completionRetryForSeq !== seq) {
        completionRetryForSeq = seq;
        G._clock.setTimeout(function () {
          if (doc().activeElement === input && input.selectionStart === input.selectionEnd &&
              st.completionGeneration === generation) {
            sendCompletionRequest(false);
          }
        }, 250);
        return;
      }
      closeCompletion();
      return;
    }

    closeCompletion();
  }

  function acceptCompletionItem(item) {
    var st = getState();
    var input = (composerRefs && composerRefs.input) || doc().getElementById("gchat-input");
    if (!st || !input) return;
    if (!item || typeof item.value !== "string") { closeCompletion(); return; }

    var cur = input.value || "";
    var from = st.completionReplaceFrom;
    var to = st.completionReplaceTo;
    if (typeof from !== "number" || typeof to !== "number" || !(from >= 0 && from <= to && to <= cur.length)) {
      closeCompletion();
      return;
    }
    var ins = item.value;
    var before = cur.slice(0, from);
    var after = cur.slice(to);
    input.value = before + ins + after;
    var caret = before.length + ins.length; // UTF-16 units by JS string length.
    if (typeof input.setSelectionRange === "function") input.setSelectionRange(caret, caret);
    syncComposerMetrics(); // Direct call — never dispatch synthetic input event.

    closeCompletion();
    if (keepOpenForValue(ins) && !effectiveReadOnly(st)) {
      openCompletionImmediate(false); // directory drill-down or ":" prefix continuation
    } else {
      input.focus();
    }
  }

  function openCompletionImmediate(manualFlag) {
    var input = (composerRefs && composerRefs.input) || doc().getElementById("gchat-input");
    if (!input) return;
    if (compDebounceTimer !== null) {
      G._clock.clearTimeout(compDebounceTimer);
      compDebounceTimer = null;
    }
    sendCompletionRequest(manualFlag === undefined ? true : !!manualFlag);
  }

  function openCompletionManual() {
    var input = (composerRefs && composerRefs.input) || doc().getElementById("gchat-input");
    if (!input || effectiveReadOnly(getState())) return;
    if (input.selectionStart !== input.selectionEnd) {
      var end = input.selectionEnd;
      input.setSelectionRange(end, end);
    }
    openCompletionImmediate(true);
  }

  function insertCommandFromPalette(c, value) {
    var st = getState();
    if (effectiveReadOnly(st)) return;
    var input = (composerRefs && composerRefs.input) || doc().getElementById("gchat-input");
    if (!input || typeof value !== "string") return;
    var cur = input.value || "";
    var trimmed = cur.replace(/^[ \t\r\n]+|[ \t\r\n]+$/g, "");
    if (trimmed === "" || cur.indexOf("/") === 0) {
      input.value = value;
    } else {
      input.value = appendMergeRow20(cur, value);
    }
    if (input.setSelectionRange) input.setSelectionRange(input.value.length, input.value.length);
    syncComposerMetrics();
    input.focus();
    announcePolite("Review and press Enter to run");
  }

  // ---------------------------------------------------------------------------
  // Stream rendering: keyed <li data-item-id> reconciliation.
  // ---------------------------------------------------------------------------

  function safeKindClass(kind) {
    var k = String(kind || "system");
    return /^[a-z_]{1,24}$/.test(k) ? k : "system";
  }

  function addMarkdownInto(parent, text) {
    var body = el("div", "gchat-body gchat-md");
    if (G.md) body.appendChild(G.md.renderMarkdown(text || "", doc()));
    else body.textContent = cleanPlain(text || "");
    parent.appendChild(body);
    return body;
  }

  function renderAttachmentsInto(parent, attachments) {
    if (!Array.isArray(attachments) || !attachments.length) return;
    var strip = el("div", "gchat-chip-strip");
    for (var i = 0; i < attachments.length; i++) {
      var ref = attachments[i];
      if (!ref || typeof ref !== "object") continue;
      if (typeof ref.url === "string" && /^\/chat\/attachments\/[0-9a-f]{32}\?s=/.test(ref.url)) {
        var img = el("img", "gchat-attachment-thumb-small");
        img.setAttribute("src", ref.url);
        img.src = ref.url;
        img.setAttribute("alt", ref.name || "Image");
        img.alt = ref.name || "Image";
        strip.appendChild(img);
      } else {
        strip.appendChild(el("span", "gchat-file-chip", cleanPlain(ref.name || "attachment", 120)));
      }
    }
    parent.appendChild(strip);
  }

  function renderCitationsInto(parent, citations) {
    if (!Array.isArray(citations) || !citations.length) return;
    var strip = el("div", "gchat-citations");
    for (var i = 0; i < citations.length; i++) {
      var c = citations[i];
      if (!c || typeof c !== "object") continue;
      var u = G.md ? G.md.safeURL(c.url || "") : null;
      var label = "[" + (c.index || (i + 1)) + "] " + cleanPlain(c.title || c.url || "", 120);
      if (u) {
        var a = el("a", "gchat-citation-chip", label);
        a.setAttribute("href", u);
        a.setAttribute("target", "_blank");
        a.setAttribute("rel", "noopener noreferrer");
        a.setAttribute("title", u);
        strip.appendChild(a);
      } else {
        strip.appendChild(el("span", "gchat-citation-chip", label));
      }
    }
    parent.appendChild(strip);
  }

  function renderLinksInto(parent, links) {
    if (!Array.isArray(links) || !links.length) return;
    for (var i = 0; i < links.length; i++) {
      var u = G.md ? G.md.safeURL(links[i]) : null;
      if (!u) continue;
      var card = el("div", "gchat-link-card");
      var a = el("a", "gchat-btn", "Open login page ↗");
      a.setAttribute("href", u);
      a.setAttribute("target", "_blank");
      a.setAttribute("rel", "noopener noreferrer");
      card.appendChild(a);
      (function (urlVal) {
        var cp = iconBtn("link", "gchat-icon-btn", "Copy URL");
        cp.addEventListener("click", function () { copyPlainText(urlVal); });
        card.appendChild(cp);
      })(u);
      parent.appendChild(card);
    }
  }

  function renderGoalCard(parent, goal) {
    if (!goal || typeof goal !== "object") return;
    var card = el("div", "gchat-goal-card");
    card.setAttribute("data-goal-id", goal.goal_id || "");
    card.appendChild(el("div", "gchat-card-summary", cleanPlain(goal.title || "Goal", 200)));
    card.appendChild(el("span", "gchat-pill", String(goal.status || "")));
    if (goal.objective) card.appendChild(el("p", "gchat-modal-hint", cleanPlain(goal.objective, 400)));
    var todos = Array.isArray(goal.todos) ? goal.todos : [];
    if (todos.length) {
      var ul = el("ul", "gchat-goal-todos");
      for (var i = 0; i < todos.length; i++) {
        var t = todos[i] || {};
        var done = t.status === "done" || (t.status === undefined && t.done === true);
        var todoStatus = typeof t.status === "string" && t.status ? t.status : (done ? "done" : "pending");
        var todo = el("li", "gchat-goal-todo" + (done ? " is-done" : ""), (done ? "[x] " : "[ ] ") + cleanPlain(t.title || "", 200));
        todo.setAttribute("data-status", cleanPlain(todoStatus, 30));
        todo.appendChild(el("span", "gchat-goal-todo-status", todoStatus));
        ul.appendChild(todo);
      }
      card.appendChild(ul);
    }
    parent.appendChild(card);
  }

  function renderOrchestrationCard(parent, card) {
    if (!card || typeof card !== "object") return;
    var box = el("div", "gchat-orch-card");
    box.setAttribute("data-run-id", card.run_id || "");
    box.appendChild(el("div", "gchat-card-summary", cleanPlain(card.title || card.kind || "Orchestration", 200)));
    box.appendChild(el("span", "gchat-pill", String(card.status || "")));
    var agents = Array.isArray(card.agents) ? card.agents : [];
    for (var i = 0; i < agents.length; i++) {
      var a = agents[i] || {};
      var row = el("div", "gchat-card-rows");
      row.appendChild(el("strong", "", cleanPlain(a.name || a.agent_id || "agent", 80) + " (" + (a.status || "") + ") "));
      if (a.task) row.appendChild(el("span", "", cleanPlain(a.task, 200)));
      if (a.last_output) row.appendChild(el("p", "gchat-modal-hint", cleanPlain(a.last_output, 512)));
      box.appendChild(row);
    }
    if (card.status === "running" && card.run_id) {
      var cancelB = iconBtn("stop", "gchat-icon-btn gchat-icon-btn-danger", "Cancel orchestration run");
      var ro = effectiveReadOnly(getState());
      setDisabledCtrl(cancelB, ro);
      (function (rid) {
        cancelB.addEventListener("click", function () {
          if (effectiveReadOnly(getState()) || !ctxRef) return;
          ctxRef.sendAction("orchestration.cancel", { run_id: rid });
        });
      })(card.run_id);
      box.appendChild(cancelB);
    }
    parent.appendChild(box);
  }

  function loadFullToolOutput(itemID, onDone) {
    var id = String(itemID);
    if (loadingFullOutput[id]) return;
    loadingFullOutput[id] = true;
    delete outputLoadError[id];
    delete expiredToolOutput[id];
    renderStream();

    var offset = 0;
    var parts = [];
    var pages = 0;
    var c = getCtx();

    function finishErr(res) {
      delete loadingFullOutput[id];
      var status = res ? res.status : 0;
      var code = res && res.data && res.data.error && res.data.error.code ? res.data.error.code : "";
      if (status === 409 || code === "stale_session") {
        if (c && c.sendResync) c.sendResync({});
      } else if (status === 404 || code === "not_found") {
        expiredToolOutput[id] = true;
      } else {
        outputLoadError[id] = true;
      }
      renderStream();
      if (onDone) { try { onDone(false, ""); } catch (e) {} }
    }

    function step(off) {
      var url = itemOutputURL(id, off, 65536);
      G._requestJSON(url, { method: "GET" }).then(function (res) {
        var d = res && res.data;
        var epochMismatch = d && typeof d.epoch === "string" && d.epoch && d.epoch !== (getState() || {}).epoch;
        if (!res || !res.ok || !d || d.item_id !== id || typeof d.text !== "string" ||
            typeof d.next_offset !== "number" || epochMismatch) {
          finishErr(epochMismatch ? { ok: false, status: 409 } : res);
          return;
        }
        parts.push(d.text);
        if (d.eof === true) {
          var fullText = concatToolChunks(parts);
          fullToolTextByItemID[id] = fullText;
          delete loadingFullOutput[id];
          // Update matching <pre><code> in one assignment and remove button via reconcile.
          renderStream();
          if (onDone) { try { onDone(true, fullText); } catch (e) {} }
          return;
        }
        if (!(d.next_offset > off) || pages >= 4095) {
          finishErr({ ok: false, status: 500 });
          return;
        }
        pages++;
        offset = d.next_offset;
        step(offset);
      }, function () {
        finishErr({ ok: false, status: 0 });
      });
    }

    step(offset);
  }

  function concatToolChunks(pages) {
    if (!Array.isArray(pages)) return "";
    var parts = [];
    for (var i = 0; i < pages.length; i++) {
      var p = pages[i];
      if (typeof p === "string") parts.push(p);
      else if (p && typeof p.text === "string") parts.push(p.text);
    }
    return parts.join("");
  }

  function itemOutputURL(itemID, offset, limit) {
    var off = typeof offset === "number" && offset >= 0 ? Math.floor(offset) : 0;
    var lim = typeof limit === "number" && limit >= 1 ? Math.floor(limit) : 65536;
    return apiUrl("/chat/items/" + encodeURIComponent(String(itemID)) + "/output?offset=" + off + "&limit=" + lim);
  }

  // ---------------------------------------------------------------------
  // Reasoning visibility, keyed disclosures, and focus preservation.
  // ---------------------------------------------------------------------

  function getShowThinking() {
    var raw = G.storage && G.storage.getLocal ? G.storage.getLocal("goa.chat.showThinking") : null;
    if (raw === null || raw === undefined || raw === "") return true;
    return String(raw) !== "0";
  }

  function applyShowThinkingVisibility() {
    var d = doc();
    var ol = d && d.getElementById ? d.getElementById("gchat-stream") : null;
    if (!ol || !ol.querySelectorAll) return;
    var on = getShowThinking();
    if (!on) {
      var active = d.activeElement;
      if (active && ol.contains(active) && active.closest && active.closest("details.gchat-thinking")) {
        if (typeof active.blur === "function") active.blur();
      }
    }
    var list = ol.querySelectorAll("details.gchat-thinking");
    for (var i = 0; i < list.length; i++) list[i].hidden = !on;
  }

  function setShowThinking(on) {
    var v = !!on;
    if (G.storage && G.storage.setLocal) G.storage.setLocal("goa.chat.showThinking", v ? "1" : "0");
    if (topbarRefs && topbarRefs.showReasoning) topbarRefs.showReasoning.checked = v;
    applyShowThinkingVisibility();
    syncPreviewTicker();
    return v;
  }

  function setDisclosuresExpanded(expanded) {
    disclosuresExpanded = !!expanded;
    toolDefaultOpen = disclosuresExpanded;
    thinkingDefaultOpen = disclosuresExpanded;
    var d = doc();
    var root = d && d.getElementById ? d.getElementById("gchat-stream") : null;
    if (root && root.querySelectorAll) {
      var list = root.querySelectorAll("details.gchat-thinking, details.gchat-tool");
      for (var i = 0; i < list.length; i++) {
        var key = list[i].getAttribute("data-disclosure-key");
        if (key) disclosureState[key] = { open: disclosuresExpanded, streaming: list[i].getAttribute("data-streaming") === "1" };
        list[i].open = disclosuresExpanded;
      }
    }
    syncPreviewTicker();
    if (topbarRefs && topbarRefs.disclosures) {
      var name = (disclosuresExpanded ? "Collapse" : "Expand") + " all cards and disclosures";
      topbarRefs.disclosures.setAttribute("aria-label", name);
      topbarRefs.disclosures.setAttribute("title", name);
      var fresh = svgIcon(disclosuresExpanded ? "collapse" : "expand");
      var staleIcon = topbarRefs.disclosures.querySelector("svg");
      if (staleIcon) topbarRefs.disclosures.replaceChild(fresh, staleIcon);
      else topbarRefs.disclosures.appendChild(fresh);
    }
    syncDisclosureSelects();
    return disclosuresExpanded;
  }

  function normalizeScopeOpen(v) {
    if (typeof v === "string") return v === "expanded" || v === "true";
    return !!v;
  }

  function scopeDefaultOpenFor(scope) {
    if (scope === "tool") return toolDefaultOpen;
    if (scope === "thinking") return thinkingDefaultOpen;
    return null;
  }

  function disclosureKeyInScope(key, scope) {
    if (typeof key !== "string" || !key) return false;
    if (scope === "tool") return key.slice(-5) === ":tool";
    if (scope === "thinking") return key.slice(-10) === ":reasoning" || key.slice(-9) === ":activity";
    return scope === "all";
  }

  // setDisclosureScopeOpen applies all/tool/thinking state to disclosureState
  // and existing <details> nodes in place (never rebuilds stream <li> items),
  // and records the scope default for future items.
  function setDisclosureScopeOpen(scope, open) {
    if (scope !== "all" && scope !== "tool" && scope !== "thinking") return false;
    open = normalizeScopeOpen(open);
    if (scope === "all") return setDisclosuresExpanded(open);
    if (scope === "tool") toolDefaultOpen = open;
    else thinkingDefaultOpen = open;
    var keys = Object.keys(disclosureState);
    for (var i = 0; i < keys.length; i++) {
      var k = keys[i];
      if (disclosureKeyInScope(k, scope) && disclosureState[k]) disclosureState[k].open = open;
    }
    var root = doc().getElementById("gchat-stream");
    if (root && root.querySelectorAll) {
      var list = root.querySelectorAll(scope === "tool" ? "details.gchat-tool" : "details.gchat-thinking");
      for (var j = 0; j < list.length; j++) {
        var det = list[j];
        det.open = open;
        var dk = det.getAttribute("data-disclosure-key");
        if (dk) {
          var prev = disclosureState[dk];
          disclosureState[dk] = { open: open, streaming: prev ? prev.streaming : det.getAttribute("data-streaming") === "1" };
        }
      }
    }
    syncDisclosureSelects();
    syncPreviewTicker();
    return open;
  }

  function scopeSelectValue(scope, list, fallback) {
    if (list && list.length) {
      var allOpen = true, allClosed = true;
      for (var i = 0; i < list.length; i++) {
        if (list[i].open) allClosed = false;
        else allOpen = false;
      }
      if (allOpen) return "expanded";
      if (allClosed) return "collapsed";
    }
    var def = scopeDefaultOpenFor(scope);
    if (def === null) def = disclosuresExpanded !== null ? disclosuresExpanded : fallback;
    return def ? "expanded" : "collapsed";
  }

  function syncDisclosureSelects() {
    if (!topbarRefs) return;
    var root = doc().getElementById("gchat-stream");
    var canQuery = root && root.querySelectorAll;
    if (topbarRefs.toolStateSelect) {
      var tlist = canQuery ? root.querySelectorAll("details.gchat-tool") : null;
      topbarRefs.toolStateSelect.value = scopeSelectValue("tool", tlist, true);
    }
    if (topbarRefs.thinkingStateSelect) {
      var hlist = canQuery ? root.querySelectorAll("details.gchat-thinking") : null;
      topbarRefs.thinkingStateSelect.value = scopeSelectValue("thinking", hlist, false);
    }
  }

  function recordDisclosureToggle(det) {
    var key = det.getAttribute("data-disclosure-key");
    if (key) {
      disclosureState[key] = {
        open: !!det.open,
        streaming: det.getAttribute("data-streaming") === "1"
      };
    }
    if (det.open && det.__gchatPreview) {
      var sum = det.querySelector("summary");
      var pn = sum ? sum.querySelector(".gchat-preview") : null;
      if (pn) pn.textContent = det.__gchatPreview.base || "";
    }
    syncDisclosureSelects();
    syncPreviewTicker();
  }

  // Summary click is handled explicitly (preventDefault + single open flip)
  // so real browsers and the test DOM stub toggle identically once.
  function bindDisclosureDetailsEvents(det, summary) {
    det.addEventListener("toggle", function () { recordDisclosureToggle(det); });
    if (summary) {
      summary.addEventListener("click", function (ev) {
        if (ev && ev.preventDefault) ev.preventDefault();
        det.open = !det.open;
        recordDisclosureToggle(det);
      });
    }
  }

  function disclosureOpenFor(key, streaming, defaultOpen, scope) {
    var st = key ? disclosureState[key] : null;
    if (st) {
      if (disclosuresExpanded === null && scopeDefaultOpenFor(scope) === null) {
        if (st.streaming === true && !streaming) return false;
        if (st.streaming === false && streaming) return true;
      }
      return !!st.open;
    }
    var scopeDef = scopeDefaultOpenFor(scope);
    if (scopeDef !== null) return scopeDef;
    return disclosuresExpanded === null ? defaultOpen : disclosuresExpanded;
  }

  function renderThinkingRegion(container, item, role) {
    if (!container || !item) return null;
    var roleName = role === "activity" ? "activity" : "reasoning";
    var text = roleName === "activity"
      ? (typeof item.thinking === "string" && item.thinking ? item.thinking : (typeof item.markdown === "string" ? item.markdown : ""))
      : (typeof item.thinking === "string" ? item.thinking : "");
    if (text.trim() === "") return null;
    var streaming = item.streaming === true;
    var id = item.id !== undefined && item.id !== null ? String(item.id) : "";
    var key = id ? id + ":" + roleName : "";
    var dth = el("details", "gchat-thinking gchat-reasoning " +
      (streaming ? "gchat-reasoning-active" : "gchat-reasoning-settled"));
    if (key) dth.setAttribute("data-disclosure-key", key);
    dth.setAttribute("data-streaming", streaming ? "1" : "0");
    dth.open = disclosureOpenFor(key, streaming, streaming, "thinking");
    var thPreview = thinkingPreviewText(item);
    var thSummary = el("summary", "gchat-thinking-toggle");
    thSummary.appendChild(el("span", "gchat-thinking-label", streaming ? "Think…" : "Think"));
    thSummary.appendChild(el("span", "gchat-preview", thPreview));
    dth.appendChild(thSummary);
    dth.__gchatPreview = { base: thPreview, ticker: previewPlain(text, 2000), streaming: streaming };
    bindDisclosureDetailsEvents(dth, thSummary);
    if (roleName === "activity") {
      var preTh = el("pre", "gchat-pre");
      preTh.textContent = text;
      dth.appendChild(preTh);
    } else {
      var thBody = el("div", "gchat-md");
      if (G.md) thBody.appendChild(G.md.renderMarkdown(text, doc()));
      else thBody.textContent = text;
      dth.appendChild(thBody);
    }
    dth.hidden = !getShowThinking();
    if (key) disclosureState[key] = { open: !!dth.open, streaming: streaming };
    container.appendChild(dth);
    return dth;
  }

  function captureDisclosures(root) {
    if (!root || !root.querySelectorAll) return;
    var list = root.querySelectorAll("details");
    for (var i = 0; i < list.length; i++) {
      var key = list[i].getAttribute("data-disclosure-key");
      if (!key) continue;
      var st = disclosureState[key];
      if (!st) {
        st = disclosureState[key] = {
          open: !!list[i].open,
          streaming: list[i].getAttribute("data-streaming") === "1"
        };
      } else {
        st.open = !!list[i].open;
      }
    }
  }

  function pruneDisclosures(items) {
    var live = Object.create(null);
    if (Array.isArray(items)) {
      for (var i = 0; i < items.length; i++) {
        var it = items[i];
        if (it && it.id !== undefined && it.id !== null) live[String(it.id)] = true;
      }
    }
    var keys = Object.keys(disclosureState);
    for (var j = 0; j < keys.length; j++) {
      var k = keys[j];
      var cut = k.indexOf(":");
      var id = cut > 0 ? k.slice(0, cut) : "";
      if (!id || !live[id]) delete disclosureState[k];
    }
  }

  function focusIdentity(node) {
    if (!node || typeof node !== "object") return null;
    var tag = String(node.tagName || "").toUpperCase();
    if (tag === "SUMMARY") {
      var det = node.closest ? node.closest("details") : null;
      var dkey = det ? det.getAttribute("data-disclosure-key") : null;
      if (dkey) return { kind: "summary", key: dkey };
    }
    var fk = node.getAttribute ? node.getAttribute("data-focus-key") : null;
    if (fk) return { kind: "attr", key: fk };
    var id = node.getAttribute ? node.getAttribute("id") : null;
    if (id) return { kind: "id", id: id };
    if (tag === "BUTTON") return { kind: "button", text: node.textContent || "" };
    return null;
  }

  function captureFocusWithin(root) {
    var d = doc();
    var active = d && d.activeElement;
    if (!root || !active || !root.contains || !root.contains(active)) return null;
    return focusIdentity(active);
  }

  function findFocusTarget(root, desc) {
    if (!root || !desc || !root.querySelectorAll) return null;
    var list, i;
    if (desc.kind === "summary") {
      list = root.querySelectorAll("details");
      for (i = 0; i < list.length; i++) {
        if (list[i].getAttribute("data-disclosure-key") === desc.key) return list[i].querySelector("summary");
      }
      return null;
    }
    if (desc.kind === "attr") {
      list = root.querySelectorAll("[data-focus-key]");
      for (i = 0; i < list.length; i++) {
        if (list[i].getAttribute("data-focus-key") === desc.key) return list[i];
      }
      return null;
    }
    if (desc.kind === "id") {
      list = root.querySelectorAll("[id]");
      for (i = 0; i < list.length; i++) {
        if (list[i].getAttribute("id") === desc.id) return list[i];
      }
      return null;
    }
    if (desc.kind === "button") {
      list = root.querySelectorAll("button");
      for (i = 0; i < list.length; i++) {
        if ((list[i].textContent || "") === desc.text) return list[i];
      }
    }
    return null;
  }

  function restoreFocusWithin(root, desc) {
    var target = findFocusTarget(root, desc);
    if (!target) return;
    if (target.closest && target.closest("[hidden]")) return;
    if (typeof target.focus === "function") target.focus();
  }

  function parseToolArgs(tool) {
    var args = tool && tool.args;
    if (!args) return null;
    if (typeof args === "object") return args;
    try {
      var parsed = JSON.parse(String(args));
      return parsed && typeof parsed === "object" ? parsed : null;
    } catch (_) {
      return null;
    }
  }

  function previewPlain(text, maxLen) {
    var raw = text === undefined || text === null ? "" : String(text);
    var s = cleanPlain(raw, 2000).replace(/\s+/g, " ").replace(/^\s+|\s+$/g, "");
    if (s.length > maxLen) return s.slice(0, Math.max(1, maxLen - 1)) + "…";
    return s;
  }

  function toolDiffSize(tool, parsed) {
    if (tool && Array.isArray(tool.diff) && tool.diff.length) {
      var adds = 0, dels = 0;
      for (var i = 0; i < tool.diff.length; i++) {
        var k = tool.diff[i] && tool.diff[i].kind;
        if (k === "add") adds++;
        else if (k === "del") dels++;
      }
      return "+" + adds + "/-" + dels;
    }
    var content = parsed && typeof parsed.content === "string" ? parsed.content :
      (parsed && typeof parsed.new_string === "string" ? parsed.new_string : "");
    return content ? formatBytes(content.length) : "";
  }

  function editWritePreview(tool, parsed) {
    parsed = parsed || {};
    var p = parsed.path || parsed.file_path || parsed.file || parsed.filename || "";
    var label = previewPlain(p, 100);
    var size = toolDiffSize(tool, parsed);
    if (!label) return size || "";
    if (!size) return previewPlain(label, 72);
    var budget = 72 - size.length - 1;
    if (budget < 8) return size;
    var shortLabel = label.length > budget ? label.slice(0, budget - 1) + "…" : label;
    return shortLabel + " " + size;
  }

  // toolPreviewText returns the collapsed summary preview: command start for
  // bash/shell/terminal, path + +A/-D (or byte size) for edit/write, else detail.
  function toolPreviewText(tool) {
    if (!tool) return "";
    var name = String(tool.name || "").toLowerCase();
    var parsed = parseToolArgs(tool);
    var isShell = name.indexOf("bash") !== -1 || name.indexOf("shell") !== -1 || name.indexOf("terminal") !== -1;
    if (isShell || (parsed && typeof parsed.command === "string" && parsed.command.trim() !== "")) {
      var cmd = parsed && typeof parsed.command === "string" ? previewPlain(parsed.command, 72) : "";
      if (cmd) return cmd;
    }
    if (name === "edit" || name === "write" || name === "edit_file" || name === "write_file") {
      var ew = editWritePreview(tool, parsed);
      if (ew) return ew;
    }
    var detail = toolCallDetail(tool);
    if (detail) return previewPlain(detail, 72);
    return previewPlain(tool.summary || "", 72);
  }

  function thinkingPreviewText(item) {
    if (!item) return "";
    var text = typeof item.thinking === "string" && item.thinking ? item.thinking : item.markdown;
    return previewPlain(text || "", 80);
  }

  function toolTickerText(tool) {
    var parsed = parseToolArgs(tool);
    var cmd = parsed && typeof parsed.command === "string" ? previewPlain(parsed.command, 1500) : "";
    var out = tool && typeof tool.output === "string" && tool.output ? previewPlain(tool.output, 1500) : "";
    if (cmd && out) return (cmd + " " + out).slice(0, 2000);
    if (cmd || out) return cmd || out;
    return previewPlain(tool && (tool.summary || tool.args) || "", 1500);
  }

  // Streaming preview ticker: ONE 350ms G._clock timeout chain shared by all
  // collapsed streaming disclosures, keyed by their sorted disclosure keys.
  var PREVIEW_TICK_MS = 350;
  var previewTicker = { timerId: null, sig: "", offset: 0 };

  function stopPreviewTicker() {
    if (previewTicker.timerId !== null) {
      G._clock.clearTimeout(previewTicker.timerId);
      previewTicker.timerId = null;
    }
    previewTicker.sig = "";
    previewTicker.offset = 0;
  }

  function tickerWindow(text, offset, width) {
    var s = String(text || "");
    if (s.length < 2) return s;
    var span = Math.min(width, s.length - 1);
    var off = ((offset % s.length) + s.length) % s.length;
    return (s + s).slice(off, off + span);
  }

  function collectCollapsedStreamingPreviews() {
    var d = doc();
    var root = d && d.getElementById ? d.getElementById("gchat-stream") : null;
    var out = [];
    if (!root || !root.querySelectorAll) return out;
    var list = root.querySelectorAll("details.gchat-tool, details.gchat-thinking");
    for (var i = 0; i < list.length; i++) {
      var det = list[i];
      var info = det.__gchatPreview;
      if (!info || !info.streaming || det.open || det.hidden) continue;
      var sum = det.querySelector("summary");
      var node = sum ? sum.querySelector(".gchat-preview") : null;
      if (!node) continue;
      out.push({
        key: det.getAttribute("data-disclosure-key") || ("idx" + i),
        node: node,
        text: info.ticker || info.base || ""
      });
    }
    return out;
  }

  function previewTickerSig(entries) {
    var keys = [];
    for (var i = 0; i < entries.length; i++) keys.push(entries[i].key);
    keys.sort();
    return keys.join("\u0000");
  }

  function schedulePreviewTickerTick() {
    previewTicker.timerId = G._clock.setTimeout(onPreviewTickerTick, PREVIEW_TICK_MS);
  }

  function onPreviewTickerTick() {
    previewTicker.timerId = null;
    var entries = collectCollapsedStreamingPreviews();
    if (!entries.length) {
      stopPreviewTicker();
      return;
    }
    previewTicker.sig = previewTickerSig(entries);
    previewTicker.offset += 7;
    for (var i = 0; i < entries.length; i++) {
      var e = entries[i];
      var shown = tickerWindow(e.text, previewTicker.offset, 56);
      e.node.textContent = shown || e.text;
    }
    schedulePreviewTickerTick();
  }

  function syncPreviewTicker() {
    var entries = collectCollapsedStreamingPreviews();
    if (!entries.length) {
      stopPreviewTicker();
      return;
    }
    var sig = previewTickerSig(entries);
    if (previewTicker.timerId !== null && previewTicker.sig === sig) return;
    stopPreviewTicker();
    previewTicker.sig = sig;
    schedulePreviewTickerTick();
  }

  function toolCallDetail(tool) {
    var name = String(tool && tool.name || "").toLowerCase();
    var args = tool && tool.args;
    if (!args) return "";
    var parsed = null;
    try { parsed = JSON.parse(args); } catch (_) { return ""; }
    if (!parsed || typeof parsed !== "object") return "";
    var parts = [];
    function add(label, value) {
      if (value === undefined || value === null || value === "") return;
      var text = typeof value === "string" ? value : String(value);
      text = cleanPlain(text, 64).replace(/\s+/g, " ").trim();
      if (text.length >= 64) text = text.slice(0, 61) + "…";
      if (text) parts.push(label ? label + " " + text : text);
    }
    if (name === "edit" || name === "write") add("", parsed.path || parsed.file || parsed.filename);
    else if (name === "search") {
      add("", parsed.query);
      add("in", parsed.path || parsed.directory || parsed.glob);
    }
    return parts.join(" · ");
  }

  function fillToolItemContent(li, item, tool) {
    var details = el("details", "gchat-tool");
    var toolKey = item && item.id !== undefined && item.id !== null ? String(item.id) + ":tool" : "";
    if (toolKey) details.setAttribute("data-disclosure-key", toolKey);
    details.setAttribute("data-streaming", "0");
    details.open = disclosureOpenFor(toolKey, false, true, "tool");
    if (toolKey) disclosureState[toolKey] = { open: !!details.open, streaming: false };
    var summary = el("summary", "gchat-tool-summary");
    summary.appendChild(el("span", "gchat-tool-name", cleanPlain(tool.name || "tool", 120)));
    var stStr = String(tool.status || "pending");
    var stClass = /^[a-z_]{1,20}$/.test(stStr) ? stStr : "pending";
    summary.appendChild(el("span", "gchat-tool-status gchat-tool-status-" + stClass, stStr));
    var detail = toolCallDetail(tool);
    var titleDetail = detail || tool.summary;
    if (titleDetail) summary.appendChild(el("span", "gchat-tool-summary-text", " " + cleanPlain(titleDetail, 200)));
    var previewText = toolPreviewText(tool);
    summary.appendChild(el("span", "gchat-preview", previewText));
    details.__gchatPreview = {
      base: previewText,
      ticker: toolTickerText(tool),
      streaming: stStr === "running" || stStr === "pending"
    };
    details.appendChild(summary);
    bindDisclosureDetailsEvents(details, summary);

    var body = el("div", "gchat-tool-body");
    if (tool.args) {
      body.appendChild(el("div", "gchat-composer-hint", "Arguments"));
      var argsPre = el("pre", "gchat-tool-pre gchat-tool-args");
      argsPre.textContent = tool.args;
      body.appendChild(argsPre);
    }

    if (Array.isArray(tool.diff) && tool.diff.length) {
      var diffBox = el("div", "gchat-diff");
      for (var d = 0; d < tool.diff.length; d++) {
        var dl = tool.diff[d] || {};
        var kind = dl.kind === "add" || dl.kind === "del" || dl.kind === "ctx" ? dl.kind : "ctx";
        var cls = kind === "add" ? "gchat-diff-add" : (kind === "del" ? "gchat-diff-del" : "gchat-diff-ctx");
        var prefix = kind === "add" ? "+ " : (kind === "del" ? "- " : "  ");
        diffBox.appendChild(el("div", "gchat-diff-line " + cls, prefix + (dl.text || "")));
      }
      body.appendChild(diffBox);
    }

    var outPre = el("pre", "gchat-tool-pre gchat-tool-output");
    var outCode = el("code");
    var id = String(item.id);
    if (loadingFullOutput[id]) outPre.setAttribute("aria-busy", "true");
    var cached = fullToolTextByItemID[id];
    outCode.textContent = cached !== undefined ? cleanPlain(cached) : (tool.output || "");
    outPre.appendChild(outCode);
    body.appendChild(outPre);

    if (tool.output_truncated === true && cached === undefined && !expiredToolOutput[id]) {
      var loadB = btn("Load full output (" + formatBytes(tool.output_total_bytes || 0) + ")",
        "gchat-load-output", "Load full output");
      setDisabledCtrl(loadB, !!loadingFullOutput[id]);
      loadB.addEventListener("click", function () {
        loadFullToolOutput(id);
      });
      body.appendChild(loadB);
    }
    if (expiredToolOutput[id]) {
      body.appendChild(el("span", "gchat-load-output-expired", "Item expired from history"));
    }
    if (outputLoadError[id]) {
      body.appendChild(el("span", "gchat-load-output-retry", "Could not load full output — click to retry"));
    }

    details.appendChild(body);
    li.appendChild(details);
    if (tool.citations) renderCitationsInto(li, tool.citations);
  }

  function assistantContentState(item, st) {
    item = item || {};
    var body = typeof item.markdown === "string" ? item.markdown : "";
    var hasBody = body.trim() !== "";
    var hasError = typeof item.error_text === "string" && item.error_text.trim() !== "";
    if (hasError && !hasBody) return "error";
    if (item.streaming === true) return hasBody ? "content" : "streaming";
    if (hasBody) return "content";
    return "empty";
  }

  function assistantCancelled(item, st) {
    var statuses = st && st.turnStatuses;
    var tid = item && typeof item.turn_id === "string" ? item.turn_id : "";
    return !!(statuses && tid && statuses[tid] === "cancelled");
  }

  function appendAssistantPlaceholder(container, state, item, st) {
    var text = "";
    var cls = "gchat-msg-placeholder";
    if (state === "streaming") {
      text = "Waiting for response…";
      cls += " gchat-msg-placeholder-waiting";
    } else if (state === "empty") {
      if (assistantCancelled(item, st)) {
        text = "Response stopped";
        cls += " gchat-msg-placeholder-stopped";
      } else {
        text = "No text response";
        cls += " gchat-msg-placeholder-empty";
      }
    } else {
      return null;
    }
    var node = el("p", cls, text);
    container.appendChild(node);
    return node;
  }

  function fillItemBody(container, item, st) {
    st = st || getState();
    var kind = item.kind || "system";
    switch (kind) {
      case "assistant": {
        renderThinkingRegion(container, item, "reasoning");
        var aState = assistantContentState(item, st);
        if (aState === "content") addMarkdownInto(container, item.markdown || "");
        else if (aState === "streaming" || aState === "empty") appendAssistantPlaceholder(container, aState, item, st);
        break;
      }
      case "thinking": {
        renderThinkingRegion(container, item, "activity");
        break;
      }
      case "tool":
        if (item.tool) fillToolItemContent(container, item, item.tool);
        else addMarkdownInto(container, item.markdown || "");
        break;
      case "goal":
        renderGoalCard(container, item.goal);
        if (item.markdown) addMarkdownInto(container, item.markdown);
        break;
      case "orchestration":
        renderOrchestrationCard(container, item.orchestration);
        if (item.markdown) addMarkdownInto(container, item.markdown);
        break;
      case "agent":
        container.appendChild(el("p", "", item.agent ?
          cleanPlain((item.agent.name || "") + " — " + (item.agent.status || ""), 200) : cleanPlain(item.markdown || "", 200)));
        break;
      default:
        addMarkdownInto(container, item.markdown || (kind === "thinking" ? (item.thinking || "") : ""));
        break;
    }

    if (typeof item.error_text === "string" && item.error_text.trim() !== "") {
      container.appendChild(el("p", "gchat-banner gchat-banner-error", cleanPlain(item.error_text, 512)));
    }
    renderAttachmentsInto(container, item.attachments);
    renderCitationsInto(container, item.citations);
    renderLinksInto(container, item.links);

    if (kind === "assistant" || kind === "user") {
      var copyText = typeof item.markdown === "string" ? item.markdown : "";
      var copyOK = kind === "assistant" ? assistantContentState(item, st) === "content" : copyText.trim() !== "";
      if (copyOK) {
        var foot = el("div", "gchat-msg-foot");
        var copyB = btn("", "gchat-copy-btn", "Copy message");
        var copyIcon = el("span", "gchat-copy-icon");
        copyIcon.setAttribute("aria-hidden", "true");
        copyIcon.appendChild(el("span", "gchat-copy-icon-back"));
        copyIcon.appendChild(el("span", "gchat-copy-icon-front"));
        copyB.appendChild(copyIcon);
        (function (txt) {
          copyB.addEventListener("click", function () { copyPlainText(txt); });
        })(copyText);
        foot.appendChild(copyB);
        container.appendChild(foot);
      }
    }
  }

  function fillOptimisticContent(li, opt) {
    clearNode(li);
    var failed = opt.status === "failed" || opt.failed;
    li.setAttribute("class", failed ? "gchat-msg gchat-msg-user gchat-opt gchat-opt-failed" : "gchat-msg gchat-msg-user gchat-opt");
    var head = el("div", "gchat-msg-head");
    head.appendChild(el("span", "gchat-msg-kind-label", "You"));
    appendMessageTime(head, opt);
    var stLabel = opt.status === "failed" ? "Not delivered" : (opt.status === "sending" ? "Sending…" : "Sending");
    head.appendChild(el("span", "gchat-opt-status", stLabel));
    li.appendChild(head);

    var body = el("div", "gchat-body gchat-user-body");
    body.textContent = opt.text || "";
    li.appendChild(body);
    renderAttachmentsInto(li, opt.attachments);

    if (failed) {
      li.appendChild(el("p", "gchat-opt-error", "Not delivered: " + (opt.error || "Message could not be sent")));
      var actions = el("div", "gchat-opt-actions");

      if (opt.error_code !== "session_rotated") {
        var retryB = btn("Retry", "gchat-btn gchat-btn-primary", "Retry prompt");
        (function (o) {
          retryB.addEventListener("click", function () {
            resendOptimistic(o, o.error_code === "turn_busy" ? currentModeOrAuto() : (o.mode || "auto"));
          });
        })(opt);
        actions.appendChild(retryB);
      }

      if (opt.error_code === "turn_busy") {
        var queueB = btn("Queue after turn", "gchat-btn", "Queue after turn");
        (function (o) {
          queueB.addEventListener("click", function () { resendOptimistic(o, "queue"); });
        })(opt);
        actions.appendChild(queueB);
      }

      var disB = iconBtn("x", "gchat-icon-btn", "Dismiss failed prompt");
      (function (o) {
        disB.addEventListener("click", function () {
          var st = getState();
          if (!st || !Array.isArray(st.optimisticItems)) return;
          st.optimisticItems = st.optimisticItems.filter(function (x) { return x !== o; });
          renderStream();
          syncSendButtonState();
        });
      })(opt);
      actions.appendChild(disB);

      if (!effectiveReadOnly(getState())) {
        var copyCompB = iconBtn("copy", "gchat-icon-btn", "Copy to composer");
        (function (o) {
          copyCompB.addEventListener("click", function () {
            applyComposerPrefillIntent(getCtx(), o.text || "", "append");
          });
        })(opt);
        actions.appendChild(copyCompB);
      }

      li.appendChild(actions);
    }
  }

  // A kind label is the card's title. Kinds whose body already renders its own
  // title (the thinking disclosure summary) must not print a second one.
  function kindLabelSuppressed(kind) {
    return kind === "thinking" || kind === "tool";
  }

  function kindLabelFor(item) {
    switch (item.kind) {
      case "user": return "You";
      case "assistant": return (item.model || "Goa");
      case "thinking": return "Thinking";
      case "tool": return item.tool && item.tool.name ? item.tool.name : "Tool";
      case "command": return "Command";
      case "notice": return "Notice";
      case "system": return "System";
      case "compaction": return "Compaction";
      case "goal": return "Goal";
      case "orchestration": return "Orchestration";
      case "clarify": return "Clarify";
      case "agent": return "Agent";
      default: return "Message";
    }
  }

  function renderItemInto(li, item) {
    clearNode(li);
    var kind = item.kind || "system";
    var head = el("div", "gchat-msg-head");
    if (!kindLabelSuppressed(kind)) {
      head.appendChild(el("span", "gchat-msg-kind-label", cleanPlain(kindLabelFor(item), 120)));
    }
    if (item.provider) head.appendChild(el("span", "gchat-msg-meta", cleanPlain(item.provider, 60)));
    if (kind === "user" || kind === "assistant") appendMessageTime(head, item);
    if (item.streaming) head.appendChild(el("span", "gchat-pill", "streaming"));
    if (head.children.length > 0) li.appendChild(head);
    fillItemBody(li, item, getState());
  }

  function classForKind(item) {
    var k = safeKindClass(item.kind);
    var cls = "gchat-msg";
    if (k === "user") cls += " gchat-msg-user";
    else if (k === "assistant") cls += " gchat-msg-assistant";
    else if (k === "thinking") cls += " gchat-msg-thinking";
    else if (k === "system" || k === "command" || k === "compaction") cls += " gchat-msg-system";
    else if (k === "notice") cls += " gchat-msg-notice";
    return cls;
  }

  // ---------------------------------------------------------------------
  // Turn presentation order (view-only; canonical state.items is untouched).
  // ---------------------------------------------------------------------

  function isTurnActivityKind(kind) {
    return kind === "assistant" || kind === "thinking" || kind === "tool";
  }

  function turnIDOf(item) {
    return item && typeof item.turn_id === "string" ? item.turn_id : "";
  }

  function hasMarkdownContent(item) {
    return !!item && typeof item.markdown === "string" && item.markdown.trim() !== "";
  }

  // Contiguous run of same-turn assistant/thinking/tool items. Anything else
  // (user boundary, empty turn id, other kind, different turn) ends the run.
  function turnGroupEnd(items, start) {
    var tid = turnIDOf(items[start]);
    var end = start;
    while (end < items.length) {
      var it = items[end];
      if (!it || !isTurnActivityKind(it.kind)) break;
      if (turnIDOf(it) === "" || turnIDOf(it) !== tid) break;
      end++;
    }
    return end;
  }

  // Latest assistant with real markdown wins; with no content at all, the
  // latest streaming assistant stands in (response-first while still live).
  function pickPrimaryResponse(items, start, end) {
    var i;
    for (i = end - 1; i >= start; i--) {
      var it = items[i];
      if (it && it.kind === "assistant" && hasMarkdownContent(it)) return i;
    }
    for (i = end - 1; i >= start; i--) {
      var it2 = items[i];
      if (it2 && it2.kind === "assistant" && it2.streaming === true) return i;
    }
    return -1;
  }

  function isThinkingItem(it) {
    return !!it && it.kind === "thinking";
  }

  function thinkingSegmentText(it) {
    if (!it) return "";
    var raw = typeof it.thinking === "string" ? it.thinking : (typeof it.markdown === "string" ? it.markdown : "");
    return raw.trim();
  }

  // Merge kind==="thinking" items in items[start..end) into one view item (or
  // null when all segments are blank). Canonical items are never mutated.
  function mergedThinkingItem(items, start, end, tid) {
    var segs = [];
    var first = null;
    var streaming = false;
    for (var i = start; i < end; i++) {
      var it = items[i];
      if (!isThinkingItem(it)) continue;
      if (it.streaming === true) streaming = true;
      var text = thinkingSegmentText(it);
      if (text !== "") {
        segs.push(text);
        if (!first) first = it;
      }
    }
    if (!first || segs.length === 0) return null;
    return Object.assign({}, first, {
      id: first.id,
      thinking: segs.join("\n\n"),
      streaming: streaming,
      turn_id: tid
    });
  }

  function pushTurnGroupPresentation(items, start, end, out) {
    var primary = pickPrimaryResponse(items, start, end);
    if (primary >= 0) out.push({ item: items[primary], activity: false });
    var merged = mergedThinkingItem(items, start, end, turnIDOf(items[start]));
    if (merged) out.push({ item: merged, activity: true });
    for (var k = start; k < end; k++) {
      var it = items[k];
      if (k !== primary && it && it.kind !== "thinking") {
        out.push({ item: it, activity: true });
      }
    }
  }

  function pushStandaloneItem(items, i, out) {
    var it = items[i];
    if (!isThinkingItem(it)) {
      if (it) out.push({ item: it, activity: false });
      return i + 1;
    }
    var end = i;
    while (end < items.length && isThinkingItem(items[end]) && turnIDOf(items[end]) === "") end++;
    var merged = mergedThinkingItem(items, i, end, "");
    if (merged) out.push({ item: merged, activity: false });
    return end;
  }

  // Returns a new array of { item, activity } view records. Never mutates the
  // input or reorders canonical state: this is presentation only. Featured
  // primary response leads its turn group; merged thinking leads the activity
  // stack and remaining non-thinking items keep canonical relative order.
  function presentationItems(items) {
    var out = [];
    if (!Array.isArray(items)) return out;
    var i = 0;
    while (i < items.length) {
      var it = items[i];
      var tid = turnIDOf(it);
      if (it && isTurnActivityKind(it.kind) && tid !== "") {
        var end = turnGroupEnd(items, i);
        pushTurnGroupPresentation(items, i, end, out);
        i = end;
      } else {
        i = pushStandaloneItem(items, i, out);
      }
    }
    return out;
  }

  function streamItemClass(d) {
    if (d.opt) return "gchat-msg gchat-msg-user gchat-opt";
    var cls = classForKind(d.obj);
    return d.activity ? cls + " gchat-turn-activity" : cls;
  }

  function scrollToBottomNow() {
    var scroller = doc().getElementById("gchat-scroll");
    if (!scroller) return;
    var maxTop = Math.max(0, (scroller.scrollHeight || 0) - (scroller.clientHeight || 0));
    scroller.scrollTop = maxTop;
  }

  function stickToBottom(scrollerOrId) {
    var scroller = scrollerOrId || doc().getElementById("gchat-scroll");
    if (typeof scroller === "string") scroller = doc().getElementById(scroller);
    if (!scroller) return;
    var maxTop = Math.max(0, (scroller.scrollHeight || 0) - (scroller.clientHeight || 0));
    scroller.scrollTop = maxTop;
  }

  function distanceFromBottom(scroller) {
    if (!scroller) return 0;
    return (scroller.scrollHeight || 0) - (scroller.clientHeight || 0) - (scroller.scrollTop || 0);
  }

  function fullOutputStateSig(id) {
    if (!loadingFullOutput[id] && fullToolTextByItemID[id] === undefined && !expiredToolOutput[id] && !outputLoadError[id]) return "";
    return "|fo:" + (loadingFullOutput[id] ? "1" : "0") +
      (expiredToolOutput[id] ? "1" : "0") + (outputLoadError[id] ? "1" : "0") + ":" +
      (fullToolTextByItemID[id] !== undefined ? fullToolTextByItemID[id] : "");
  }

  function viewTimestampMs(obj) {
    var v = obj && obj.created_at_ms;
    return typeof v === "number" && isFinite(v) && v > 0 ? v : null;
  }

  function optimisticInsertPos(desired, optTs) {
    if (optTs === null) return desired.length;
    var pos = 0;
    for (var i = 0; i < desired.length; i++) {
      var ts = desired[i].sortTs;
      if (ts !== null && ts <= optTs) pos = i + 1;
    }
    return pos;
  }

  function sortedOptimisticEntries(optsArr) {
    var list = [];
    for (var i = 0; i < optsArr.length; i++) {
      var o = optsArr[i];
      if (o) list.push({ obj: o, ts: viewTimestampMs(o), idx: i });
    }
    list.sort(function (a, b) {
      if (a.ts === null && b.ts === null) return a.idx - b.idx;
      if (a.ts === null) return 1;
      if (b.ts === null) return -1;
      if (a.ts !== b.ts) return a.ts - b.ts;
      return a.idx - b.idx;
    });
    return list;
  }

  function buildStreamDesiredRecords(items, optsArr) {
    var desired = [];
    var view = presentationItems(items);
    var lastTs = null;
    for (var i = 0; i < view.length; i++) {
      var vrec = view[i];
      var it = vrec.item;
      if (!it || it.id === undefined || it.id === null) continue;
      var t = viewTimestampMs(it);
      if (t !== null) lastTs = t;
      desired.push({
        key: String(it.id), opt: false, obj: it, activity: !!vrec.activity,
        sortTs: t !== null ? t : (lastTs !== null ? lastTs : -1)
      });
    }
    var sorted = sortedOptimisticEntries(optsArr);
    for (var j = 0; j < sorted.length; j++) {
      var entry = sorted[j];
      var rec = {
        key: "opt_" + (entry.obj.client_request_id || ("idx" + entry.idx)),
        opt: true, obj: entry.obj, activity: false, sortTs: entry.ts
      };
      desired.splice(optimisticInsertPos(desired, entry.ts), 0, rec);
    }
    return desired;
  }

  function reconcileStream(ctxArg, opts) {
    var st = getState();
    var ol = doc().getElementById("gchat-stream");
    if (!st || !ol) return;
    ol.removeAttribute("aria-live");

    var items = Array.isArray(st.items) ? st.items : [];
    var optsArr = Array.isArray(st.optimisticItems) ? st.optimisticItems : [];
    var desired = buildStreamDesiredRecords(items, optsArr);
    var i;

    // Map existing <li> children by data-item-id.
    var existingByKey = Object.create(null);
    var nonLi = [];
    for (i = 0; i < ol.children.length; i++) {
      var ch = ol.children[i];
      if ((ch.tagName || "").toUpperCase() !== "LI") {
        nonLi.push(ch);
        continue;
      }
      var k = ch.getAttribute("data-item-id");
      if (k !== null && !Object.prototype.hasOwnProperty.call(existingByKey, k)) {
        existingByKey[k] = ch;
      }
    }
    for (i = 0; i < nonLi.length; i++) {
      if (nonLi[i].parentNode === ol) ol.removeChild(nonLi[i]);
    }

    var desiredNodes = [];
    var currentKeys = Object.create(null);
    var newItemCount = 0;

    for (i = 0; i < desired.length; i++) {
      var d = desired[i];
      var keyStr = d.key;
      currentKeys[keyStr] = true;
      if (!Object.prototype.hasOwnProperty.call(prevItemKeys, keyStr)) {
        if (!d.opt) newItemCount++;
      }
      var li = existingByKey[keyStr] || null;
      if (li) delete existingByKey[keyStr];

      var sig = (d.opt ? "O:" : "I:") + JSON.stringify(d.obj) + (d.opt ? "" : fullOutputStateSig(keyStr));
      if (!li) {
        li = el("li", streamItemClass(d));
        li.setAttribute("data-item-id", keyStr);
        if (d.opt) {
          li.setAttribute("data-client-request-id", d.obj.client_request_id || "");
          fillOptimisticContent(li, d.obj);
        } else {
          renderItemInto(li, d.obj);
        }
        li.__gchatSig = sig;
      } else if (li.__gchatSig !== sig) {
        captureDisclosures(li);
        var focusDesc = captureFocusWithin(li);
        if (d.opt) {
          fillOptimisticContent(li, d.obj);
        } else {
          renderItemInto(li, d.obj);
          li.setAttribute("class", streamItemClass(d));
        }
        restoreFocusWithin(li, focusDesc);
        li.__gchatSig = sig;
      } else if (!d.opt) {
        li.setAttribute("class", streamItemClass(d));
      }
      desiredNodes.push(li);
    }

    // Keyed insert/move so existing nodes (and details state/selection) stay intact.
    for (i = 0; i < desiredNodes.length; i++) {
      if (ol.children[i] !== desiredNodes[i]) {
        ol.insertBefore(desiredNodes[i], ol.children[i] || null);
      }
    }

    // Remove any leftovers.
    var leftoverKeys = Object.keys(existingByKey);
    for (i = 0; i < leftoverKeys.length; i++) {
      var node = existingByKey[leftoverKeys[i]];
      if (node && node.parentNode === ol) ol.removeChild(node);
    }
    while (ol.children.length > desiredNodes.length) {
      ol.removeChild(ol.lastChild);
    }

    prevItemKeys = currentKeys;
    pruneDisclosures(items);
    syncDisclosureSelects();
    syncPreviewTicker();
    var scroller = doc().getElementById("gchat-scroll");
    var noStick = !!(opts && opts.noStick);
    var jump = doc().getElementById("gchat-jump-latest");
    var uc = doc().getElementById("gchat-unread-count");

    if (!noStick) {
      if (stickMode) {
        stickToBottom(scroller);
        unreadCount = 0;
        if (jump) jump.hidden = true;
        if (uc) uc.textContent = "";
      } else {
        unreadCount += newItemCount;
        if (scroller && distanceFromBottom(scroller) < 80) {
          stickMode = true;
          unreadCount = 0;
          if (jump) jump.hidden = true;
          if (uc) uc.textContent = "";
        } else if (jump) {
          jump.hidden = false;
          if (uc) uc.textContent = unreadCount > 0 ? String(unreadCount) : "";
        }
      }
    }
  }

  function renderStream() {
    reconcileStream(ctxRef, {});
  }

  // Anchor preservation for history.reset.
  var pendingHistoryAnchor = null;

  function captureHistoryResetAnchor() {
    var scroller = doc().getElementById("gchat-scroll");
    var ol = doc().getElementById("gchat-stream");
    var topId = null;
    if (ol) {
      var top = scroller ? (scroller.scrollTop || 0) : 0;
      for (var i = 0; i < ol.children.length; i++) {
        var li = ol.children[i];
        if (typeof li.offsetTop === "number" && li.offsetTop + 40 > top) {
          topId = li.getAttribute("data-item-id");
          break;
        }
      }
      if (topId === null && ol.children.length) topId = ol.children[0].getAttribute("data-item-id");
    }
    return { topId: topId };
  }

  function applyHistoryResetAnchor(reason, anchorInfo) {
    var st = getState() || {};
    var scroller = doc().getElementById("gchat-scroll");
    if (!scroller) return;
    var topId = anchorInfo && anchorInfo.topId;
    var found = false;
    if (topId !== null && topId !== undefined && Array.isArray(st.items)) {
      for (var i = 0; i < st.items.length; i++) {
        if (st.items[i] && String(st.items[i].id) === String(topId)) { found = true; break; }
      }
    }
    if (found) {
      var ol = doc().getElementById("gchat-stream");
      if (ol) {
        for (var j = 0; j < ol.children.length; j++) {
          if (ol.children[j].getAttribute("data-item-id") === String(topId)) {
            var node = ol.children[j];
            if (typeof node.offsetTop === "number") {
              scroller.scrollTop = node.offsetTop;
            } else {
              scroller.scrollTop = j * 40;
            }
            break;
          }
        }
      }
      stickMode = distanceFromBottom(scroller) < 80;
    } else if (reason === "clear" || reason === "new_session" || reason === "restore") {
      stickMode = true;
      stickToBottom(scroller);
    } else {
      stickMode = true;
      stickToBottom(scroller);
    }
  }

  // History paging loader + prepend merge.
  function mergeHistoryItems(existingItems, incomingItems) {
    var existingIDs = Object.create(null);
    var ex = Array.isArray(existingItems) ? existingItems : [];
    var i;
    for (i = 0; i < ex.length; i++) {
      if (ex[i] && ex[i].id !== undefined && ex[i].id !== null) existingIDs["i:" + String(ex[i].id)] = true;
    }
    var incoming = Array.isArray(incomingItems) ? incomingItems : [];
    var kept = [];
    for (i = 0; i < incoming.length; i++) {
      var it = incoming[i];
      if (!it || typeof it !== "object" || typeof it.id !== "string") continue;
      var k = "i:" + it.id;
      if (Object.prototype.hasOwnProperty.call(existingIDs, k)) continue;
      existingIDs[k] = true;
      kept.push(it);
    }
    return kept;
  }

  function rebuildItemMapsOnState(st) {
    var byID = new Map();
    var byTool = new Map();
    var items = Array.isArray(st.items) ? st.items : [];
    for (var i = 0; i < items.length; i++) {
      var it = items[i];
      if (!it || it.id === undefined || it.id === null) continue;
      byID.set(String(it.id), it);
      if (it.kind === "tool" && it.tool && it.tool.tool_call_id) {
        byTool.set(it.tool.tool_call_id, String(it.id));
      }
    }
    st.itemsByID = byID;
    st.toolByCallID = byTool;
  }

  function syncLoadOlderButton() {
    var st = getState() || {};
    var btnEl = doc().getElementById("gchat-load-older");
    if (!btnEl) return;
    var hasCursor = typeof st.oldestCursor === "string" && st.oldestCursor.length > 0;
    btnEl.hidden = !hasCursor;
    btnEl.disabled = !!loadingOlder;
    if (loadingOlder) btnEl.setAttribute("aria-busy", "true");
    else btnEl.removeAttribute("aria-busy");
  }

  function loadOlderHistory() {
    var st = getState();
    if (!st || loadingOlder || !st.oldestCursor) return;
    loadingOlder = true;
    syncLoadOlderButton();
    var cursorAtRequest = st.oldestCursor;
    var epochAtRequest = st.epoch;

    G._requestJSON(apiUrl("/chat/history"), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ before_cursor: cursorAtRequest, limit: 100 })
    }).then(function (res) {
      loadingOlder = false; // Always cleared first.
      var stNow = getState() || {};
      if (!res || !res.ok) {
        var code = res && res.data && res.data.error ? res.data.error.code : "";
        if (res && (res.status === 400 || res.status === 409) || code === "invalid_cursor" || code === "stale_session") {
          if (ctxRef && ctxRef.sendResync) ctxRef.sendResync({});
        } else if (res && res.status === 429 || code === "rate_limited") {
          addLocalToast("info", "History temporarily throttled — try again shortly", false);
        } else {
          addLocalToast("warning", "Could not load older messages — retry", false);
        }
        syncLoadOlderButton();
        return;
      }

      var epochMismatch = !res.data || res.data.epoch !== stNow.epoch || epochAtRequest !== stNow.epoch;
      if (epochMismatch) {
        if (ctxRef && ctxRef.sendResync) ctxRef.sendResync({});
        syncLoadOlderButton();
        return;
      }
      prependHistoryPage(res.data);
    }, function () {
      loadingOlder = false;
      addLocalToast("warning", "Could not load older messages — retry", false);
      syncLoadOlderButton();
    });
  }

  function prependHistoryPage(pageData) {
    var st = getState();
    if (!st || !pageData || typeof pageData !== "object") return;
    var scroller = doc().getElementById("gchat-scroll");
    var prevHeight = scroller ? (scroller.scrollHeight || 0) : 0;
    var prevTop = scroller ? (scroller.scrollTop || 0) : 0;

    var incoming = Array.isArray(pageData.items) ? pageData.items : [];
    var deduped = mergeHistoryItems(st.items, incoming);
    st.items = deduped.concat(Array.isArray(st.items) ? st.items : []);
    rebuildItemMapsOnState(st);
    st.oldestCursor = typeof pageData.oldest_cursor === "string" ? pageData.oldest_cursor : "";
    // Never modify state.lastSeq, state.gapBuf, or state.snapshotLoaded here.

    var prevStick = stickMode;
    stickMode = false;
    reconcileStream(ctxRef, { noStick: true });

    if (scroller) {
      var newHeight = scroller.scrollHeight || 0;
      scroller.scrollTop = prevTop + (newHeight - prevHeight);
      stickMode = distanceFromBottom(scroller) < 80;
    } else {
      stickMode = prevStick;
    }
    syncLoadOlderButton();
  }

  function renderGoalSlot() {
    var slot = doc().getElementById("gchat-goal-slot");
    if (!slot) return;
    var st = getState() || {};
    var sig = JSON.stringify(st.activeGoal || null);
    if (slot.__gchatGoalSig === sig) return;
    slot.__gchatGoalSig = sig;
    clearNode(slot);
    if (st.activeGoal) renderGoalCard(slot, st.activeGoal);
  }

  function syncOrphanedDraftCards() {
    var notices = doc().getElementById("gchat-notices");
    if (!notices) return;
    var st = getState() || {};
    var drafts = Array.isArray(st.orphanedDrafts) ? st.orphanedDrafts : [];
    var existing = doc().getElementById("gchat-orphaned-drafts");
    if (existing && existing.parentNode) existing.parentNode.removeChild(existing);
    if (!drafts.length) return;

    var wrap = el("div", "gchat-orphaned-drafts");
    wrap.setAttribute("id", "gchat-orphaned-drafts");
    for (var i = 0; i < drafts.length; i++) {
      (function (entryDraft, idx) {
        var txt = entryDraft && typeof entryDraft === "object" ? (entryDraft.text || "") : String(entryDraft || "");
        var card = el("div", "gchat-banner gchat-banner-warning gchat-orphan-card");
        card.appendChild(el("p", "", "Unsent prompt from previous session was cancelled"));
        card.appendChild(el("p", "gchat-modal-hint", cleanPlain(txt, 80)));
        var cpB = iconBtn("copy", "gchat-icon-btn", "Copy unsent prompt to composer");
        setDisabledCtrl(cpB, effectiveReadOnly(st));
        cpB.addEventListener("click", function () {
          if (effectiveReadOnly(getState())) return;
          applyComposerPrefillIntent(getCtx(), txt, "append");
        });
        card.appendChild(cpB);
        wrap.appendChild(card);
      })(drafts[i], i);
    }
    notices.appendChild(wrap);
  }

  // ---------------------------------------------------------------------------
  // Read-only lockdown + full render.
  // ---------------------------------------------------------------------------

  function applyReadOnlyLockdown() {
    syncSendButtonState();
    var st = getState();
    if (!topbarRefs) return;
    var ro = effectiveReadOnly(st);
    var reason = readOnlyReason(st);
    setDisabledCtrl(topbarRefs.mode, ro, ro ? reason : undefined);
    setDisabledCtrl(topbarRefs.autonomy, ro, ro ? reason : undefined);
    setDisabledCtrl(topbarRefs.steer, ro, ro ? reason : undefined);
  }

  function render(c) {
    ctxRef = c || ctxRef;
    var st = getState();
    if (!st) return;
    renderConnBanner();
    applyReadOnlyLockdown();
    renderTopbar();
    renderSessionList();
    renderBranches(false);
    renderGoalSlot();
    syncComposerMetrics();
    reconcileStream(ctxRef, {});
    renderToasts();
    syncLoadOlderButton();
    syncOrphanedDraftCards();
    if (G.modal) G.modal.reconcile(ctxRef);
  }

  // renderModals reconciles only broker dialogs, dock, view modals and the
  // composer prompt banner. It never touches stream, scroll, sidebar, topbar
  // or composer input DOM.
  function renderModals(c) {
    ctxRef = c || ctxRef;
    if (!getState()) return;
    if (G.modal && typeof G.modal.reconcile === "function") G.modal.reconcile(ctxRef);
  }

  // ---------------------------------------------------------------------------
  // Global keyboard router (locked priority steps 0 → 1 → 1.5 → 2 → 3 → 4).
  // ---------------------------------------------------------------------------

  function isEditableTarget(target) {
    if (!target) return false;
    var tag = (target.tagName || "").toUpperCase();
    if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return true;
    if (target.isContentEditable) return true;
    if (target.getAttribute && target.getAttribute("contenteditable") === "true") return true;
    return false;
  }

  function findAncestorWithRole(node, role) {
    var cur = node;
    while (cur) {
      if (cur.getAttribute && cur.getAttribute("role") === role) return cur;
      cur = cur.parentNode || null;
    }
    return null;
  }

  function insertSlashAndOpenCompletion(c) {
    var input = (composerRefs && composerRefs.input) || doc().getElementById("gchat-input");
    if (!input) return;
    if (typeof input.focus === "function") input.focus();
    insertTextAtCaret(input, "/");
    syncComposerMetrics();
    openCompletionImmediate(false);
  }

  function handleGlobalKeydown(ev, c) {
    if (!ev || ev.__gchatModalHandled) return;
    c = getCtx(c);
    var st = getState() || {};

    // Step 0: IME composition.
    if (ev.isComposing || ev.keyCode === 229) return;

    // Step 1: completion popup open.
    if (st.completionOpen) {
      if (ev.key === "ArrowDown") {
        ev.preventDefault();
        if (ev.stopPropagation) ev.stopPropagation();
        moveCompletionHighlight(1);
        return;
      }
      if (ev.key === "ArrowUp") {
        ev.preventDefault();
        if (ev.stopPropagation) ev.stopPropagation();
        moveCompletionHighlight(-1);
        return;
      }
      if (ev.key === "Enter" && !ev.shiftKey) {
        ev.preventDefault();
        if (ev.stopPropagation) ev.stopPropagation();
        acceptCompletionItem(st.completionItems[st.completionIndex]);
        return;
      }
      if (ev.key === "Tab") {
        ev.preventDefault();
        if (ev.stopPropagation) ev.stopPropagation();
        acceptCompletionItem(st.completionItems[st.completionIndex]);
        return;
      }
      if (ev.key === "Escape") {
        ev.preventDefault();
        if (ev.stopPropagation) ev.stopPropagation();
        closeCompletion();
        return;
      }
    }

    var input = (composerRefs && composerRefs.input) || doc().getElementById("gchat-input");
    if (input && isManualCompKey(ev) && (ev.target === input || doc().activeElement === input)) {
      ev.preventDefault();
      if (ev.stopPropagation) ev.stopPropagation();
      openCompletionManual();
      return;
    }

    var modalOpen = !!(G.modal && G.modal.topOpenRecord && G.modal.topOpenRecord());

    // Config cog / display menu Escape closes the dropdown and returns focus to its button.
    if (ev.key === "Escape" && !modalOpen && (isConfigMenuOpen() || isDisplayMenuOpen())) {
      ev.preventDefault();
      if (ev.stopPropagation) ev.stopPropagation();
      if (isConfigMenuOpen()) setConfigMenuOpen(false, true);
      else setDisplayMenuOpen(false, true);
      return;
    }

    // Step 1.5: composer_prompt active + popup closed + no modal + Escape.
    if (ev.key === "Escape" && !modalOpen) {
      var cpId = G.modal ? G.modal.activeComposerPromptRequestID : null;
      if (!cpId && st.pendingInteractions && st.pendingInteractions.forEach) {
        st.pendingInteractions.forEach(function (iv) {
          if (!cpId && iv && iv.kind === "composer_prompt" &&
              (iv.scope === "session" || (iv.scope === "client" && iv.origin_client_id === st.clientId))) {
            cpId = iv.request_id;
          }
        });
      }
      if (cpId && G.modal && G.modal.cancelComposerPrompt) {
        ev.preventDefault();
        if (ev.stopPropagation) ev.stopPropagation();
        if (!G.modal.activeComposerPromptRequestID) G.modal.activeComposerPromptRequestID = cpId;
        G.modal.cancelComposerPrompt(c);
        return;
      }
    }

    // Step 2: modal open — Escape requestClose, Tab trap, Ctrl+Enter prompt submit.
    if (modalOpen) {
      if (ev.key === "Escape") {
        ev.preventDefault();
        if (ev.stopPropagation) ev.stopPropagation();
        G.modal.requestCloseTop(c);
        return;
      }
      if (ev.key === "Tab") {
        G.modal.trapFocusOnTop(ev);
        return;
      }
      if (ev.key === "Enter" && ev.ctrlKey) {
        if (G.modal.submitPromptForTop(c)) {
          ev.preventDefault();
          if (ev.stopPropagation) ev.stopPropagation();
        }
        return;
      }
      return; // Suppress global shortcuts while modal open.
    }

    // Step 3: role="menu" roving focus / Escape.
    var menu = activeMenu || findAncestorWithRole(ev.target, "menu");
    if (menu) {
      if (ev.key === "Escape") {
        ev.preventDefault();
        if (ev.stopPropagation) ev.stopPropagation();
        closeActiveMenu(true);
        return;
      }
      if (ev.key === "ArrowDown" || ev.key === "ArrowUp") {
        var items = [];
        var btns = menu.querySelectorAll("button");
        for (var bi = 0; bi < btns.length; bi++) {
          if (btns[bi].getAttribute("role") === "menuitem" && !btns[bi].disabled) items.push(btns[bi]);
        }
        if (items.length) {
          ev.preventDefault();
          var idx = items.indexOf(doc().activeElement);
          if (idx < 0) idx = 0;
          else idx = (idx + (ev.key === "ArrowDown" ? 1 : -1) + items.length) % items.length;
          items[idx].focus();
        }
        return;
      }
      if (ev.key === "Tab") {
        closeActiveMenu(false);
        return;
      }
    }

    // Narrow sidebar drawer open + Escape closes drawer only (never stops turn).
    if (ev.key === "Escape" && sidebarNarrowOpen) {
      ev.preventDefault();
      closeSidebarDrawer();
      return;
    }
    // Detail drawer open + Escape closes drawer only (never cancels turn).
    if (ev.key === "Escape" && drawerIsOpen()) {
      ev.preventDefault();
      closeDrawer();
      return;
    }

    // Step 4: shortcuts — no metaKey, never browser-owned chords.
    if (ev.metaKey) return;
    var key = ev.key || "";
    var kLower = key.toLowerCase();
    if (ev.ctrlKey && !ev.altKey && !ev.shiftKey &&
        (kLower === "w" || kLower === "q" || kLower === "r" || kLower === "l" || kLower === "t")) return;
    if (key === "F5" || ev.code === "F5") return;
    if (ev.ctrlKey && ev.shiftKey && (kLower === "p" || ev.code === "KeyP")) return;

    // Ctrl+Shift+O → new session.
    if (ev.ctrlKey && ev.shiftKey && !ev.altKey && (ev.code === "KeyO" || kLower === "o")) {
      ev.preventDefault();
      requestNewSession(c);
      return;
    }

    // "/" outside editable → focus composer, insert "/", open completion.
    if (key === "/" && !ev.ctrlKey && !ev.altKey && !isEditableTarget(ev.target)) {
      ev.preventDefault();
      insertSlashAndOpenCompletion(c);
      return;
    }

    // "?" outside editable → shortcuts modal (never added to dismissedModals).
    if (key === "?" && !ev.ctrlKey && !ev.altKey && !isEditableTarget(ev.target)) {
      ev.preventDefault();
      if (G.modal) G.modal.openShortcuts(c);
      return;
    }

    // Escape → turn.cancel ONLY when busy, not stopping, focused composer, not read-only.
    if (key === "Escape") {
      var status = st.status || {};
      if (status.busy && !status.stopping && !st.stoppingLocal && doc().activeElement === input && !effectiveReadOnly(st)) {
        ev.preventDefault();
        if (c) {
          var aid = c.sendAction("turn.cancel", { reason: "user_stop" });
          if (aid) { markStoppingLocal(); syncSendButtonState(); }
        }
      }
      return;
    }

    // Alt+K → command palette.
    if (ev.code === "KeyK" && ev.altKey && !ev.ctrlKey && !ev.metaKey && !ev.shiftKey) {
      ev.preventDefault();
      if (G.modal) G.modal.openCommandPalette(c);
      return;
    }

    // Ctrl+\ → toggle sidebar (persisted localStorage whitelist key).
    if (ev.ctrlKey && !ev.altKey && !ev.metaKey && (key === "\\" || ev.code === "Backslash")) {
      ev.preventDefault();
      toggleSidebar();
      return;
    }

    // Alt+C (copy last assistant markdown) / Alt+Shift+C (copy last code block).
    if (ev.code === "KeyC" && ev.altKey && !ev.ctrlKey && !ev.metaKey) {
      ev.preventDefault();
      if (ev.shiftKey) {
        var ol = doc().getElementById("gchat-stream");
        var pres = ol ? collectByTag(ol, "pre", []) : [];
        var codeText = "";
        if (pres.length) {
          var lastPre = pres[pres.length - 1];
          var codes = collectByTag(lastPre, "code", []);
          codeText = codes.length ? codes[codes.length - 1].textContent : lastPre.textContent;
        }
        copyPlainText(codeText, c);
      } else {
        var lastMd = "";
        var arr = Array.isArray(st.items) ? st.items : [];
        for (var mi = arr.length - 1; mi >= 0; mi--) {
          if (arr[mi] && arr[mi].kind === "assistant") { lastMd = arr[mi].markdown || ""; break; }
        }
        copyPlainText(lastMd, c);
      }
      return;
    }

    // Alt+D → toggle explicit light/dark theme pref.
    if (ev.code === "KeyD" && ev.altKey && !ev.ctrlKey && !ev.metaKey) {
      ev.preventDefault();
      var curTheme = doc().documentElement.dataset.theme;
      setThemePreference(curTheme === "dark" ? "light" : "dark");
      return;
    }

    // Alt+ArrowUp / Alt+ArrowDown on composer input → prompt history ring.
    if (ev.altKey && (key === "ArrowUp" || key === "ArrowDown") && doc().activeElement === input) {
      ev.preventDefault();
      recallPromptHistory(key === "ArrowUp" ? -1 : 1);
    }
  }

  // Announcer event helpers called by chat.js on state transitions.
  function onConnectionStatusChange(prevStatus, nextStatus) {
    if (prevStatus === nextStatus) return;
    if (prevStatus === "reconnecting" && nextStatus === "live") announcePolite("Connected");
    else if (prevStatus === "live" && nextStatus === "reconnecting") announcePolite("Reconnecting…");
  }

  // Issue 11: make reconnection visible. A slim banner at the top of the
  // notices area — "Reconnecting… attempt N" + Retry while the transport is
  // reconnecting, error-toned "Connection lost" + Retry while closed, and
  // removed entirely once live. A specific persistent banner (auth required,
  // session ended, viewer limit) takes precedence over the generic closed
  // banner.
  function renderConnBanner() {
    var st = getState();
    var host = doc().getElementById("gchat-notices");
    if (!host) return;
    var b = doc().getElementById("gchat-conn-banner");
    var status = st ? (st.connStatus || "") : "";
    var text = "";
    var tone = "";
    if (status === "reconnecting") {
      text = "Reconnecting… attempt " + ((st.reconnectAttempts || 0));
      tone = "warn";
    } else if (status === "closed" && !doc().getElementById("gchat-persistent-banner")) {
      text = "Connection lost";
      tone = "error";
    }
    if (!text) {
      if (b && b.parentNode) b.parentNode.removeChild(b);
      return;
    }
    if (!b) {
      b = el("div", "gchat-conn-banner");
      b.setAttribute("id", "gchat-conn-banner");
      b.setAttribute("role", "status");
      b.appendChild(el("span", "gchat-conn-banner-text"));
      var rb = btn("Retry", "gchat-btn gchat-conn-banner-retry", "Retry connection");
      rb.setAttribute("id", "gchat-conn-retry");
      rb.addEventListener("click", function () {
        if (ctxRef && ctxRef.reconnectTransport) ctxRef.reconnectTransport();
      });
      b.appendChild(rb);
      host.insertBefore(b, host.firstChild || null);
    }
    b.setAttribute("data-tone", tone);
    var txt = b.firstChild;
    if (txt) txt.textContent = text;
  }

  function onInteractionRequestedNotice(iv, visible) {
    if (!iv || !visible || !iv.request_id) return;
    if (announcedReqIDs.indexOf(iv.request_id) >= 0) return;
    announcedReqIDs.push(iv.request_id);
    if (announcedReqIDs.length > 256) announcedReqIDs = announcedReqIDs.slice(-256);
    announcePolite(iv.title || "Question from Goa");
  }

  function init(c) {
    ctxRef = c || ctxRef;
    if (initialized) return ui;
    initialized = true;
    sidebarCollapsed = G.storage ? G.storage.getLocal("goa.chat.sidebarCollapsed") === "1" : false;
    applySidebarClasses();
    buildSidebar();
    buildTopbar();
    buildComposer();
    ensureDrawer();
    applyThemePreference(getThemePref());

    var backdrop = doc().getElementById("gchat-backdrop");
    if (backdrop) backdrop.addEventListener("click", function () { closeSidebarDrawer(); });

    if (doc() && typeof doc().addEventListener === "function") {
      doc().addEventListener("keydown", function (ev) { handleGlobalKeydown(ev, getCtx()); });
      doc().addEventListener("pointerdown", function (ev) {
        if (stCompletionOpen() && composerRefs && composerRefs.wrap &&
            !containsNode(composerRefs.wrap, ev && ev.target)) {
          closeCompletion();
        }
        handleConfigMenuOutsidePointer(ev);
        handleDisplayMenuOutsidePointer(ev);
      });
    }
    render(ctxRef);
    return ui;
  }

  function stCompletionOpen() {
    var st = getState();
    return !!(st && st.completionOpen);
  }

  function resetForTest() {
    stopPreviewTicker();
    initialized = false;
    composerBuilt = false;
    drawerBuilt = false;
    sessionRendered = false;
    topbarRefs = null;
    composerRefs = null;
    drawerEl = null;
    sessionListEl = null;
    branchesPanelEl = null;
    sidebarSearchInput = null;
    lastBranchesSig = "";
    stickMode = true;
    unreadCount = 0;
    prevItemKeys = Object.create(null);
    disclosureState = Object.create(null);
    disclosuresExpanded = null;
    toolDefaultOpen = null;
    thinkingDefaultOpen = null;
    recentAppendPrefills = [];
    clearSteerSlotTimers(lastRemovedSteer);
    lastRemovedSteer = null;
    pendingRemoveSteerByActionID = Object.create(null);
    for (var tid in toastTimers) clearToastTimer(tid);
    toastActions = Object.create(null);
    fullToolTextByItemID = Object.create(null);
    loadingFullOutput = Object.create(null);
    expiredToolOutput = Object.create(null);
    outputLoadError = Object.create(null);
  }

  var ui = {
    init: init,
    render: render,
    renderModals: renderModals,
    resetForTest: resetForTest,
    cleanPlain: cleanPlain,
    formatBytes: formatBytes,
    effectiveReadOnly: function (st) { return effectiveReadOnly(st || getState()); },
    readOnlyReason: function (st) { return readOnlyReason(st || getState()); },

    // Theme.
    getThemePref: getThemePref,
    applyThemePreference: applyThemePreference,
    setThemePreference: setThemePreference,

    // Tools palette summary.
    onToolsChanged: onToolsChanged,
    syncToolsButton: function () { updateToolsButton(); },

    // Announcer & toasts.
    announcePolite: announcePolite,
    addLocalToast: addLocalToast,
    addToast: addLocalToast,
    renderToasts: renderToasts,
    onConnectionStatusChange: onConnectionStatusChange,
    onInteractionRequestedNotice: onInteractionRequestedNotice,

    // Completion.
    completionSpanAtCursor: completionSpanAtCursor,
    keepOpenForValue: keepOpenForValue,
    closeCompletion: closeCompletion,
    acceptCompletionItem: acceptCompletionItem,
    sendCompletionRequest: sendCompletionRequest,
    openCompletionImmediate: openCompletionImmediate,
    openCompletionManual: openCompletionManual,
    insertCommandFromPalette: insertCommandFromPalette,
    insertTextAtCaret: insertTextAtCaret,

    // Composer, attachments, steering.
    syncComposerMetrics: syncComposerMetrics,
    syncSendButtonState: syncSendButtonState,
    submitComposer: submitComposer,
    requestStopTurn: requestStopTurn,
    resendOptimistic: resendOptimistic,
    addAttachmentFiles: addAttachmentFiles,
    pumpUploads: pumpUploads,
    renderAttachmentChips: renderAttachmentChips,
    hasPendingUnfinishedUploads: hasPendingUnfinishedUploads,
    applyComposerPrefillIntent: applyComposerPrefillIntent,
    applyRestoreSteeringMerge: applyRestoreSteeringMerge,
    onSteerRemoveAck: onSteerRemoveAck,
    noteSteerRemoveSent: noteSteerRemoveSent,
    sendSteerEditToComposer: sendSteerEditToComposer,
    onSteerUndoWindowExpired: onSteerUndoWindowExpired,
    _getSteerUndo: function () { return lastRemovedSteer; },
    _getRecentAppendPrefills: function () { return recentAppendPrefills.slice(); },

    // Stream, history, output, drawers, sidebar.
    reconcileStream: reconcileStream,
    renderStream: renderStream,
    renderItemInto: renderItemInto,
    formatMessageTime: formatMessageTime,
    appendMessageTime: appendMessageTime,
    assistantContentState: assistantContentState,
    getShowThinking: getShowThinking,
    setShowThinking: setShowThinking,
    setDisclosuresExpanded: setDisclosuresExpanded,
    setDisclosureScopeOpen: setDisclosureScopeOpen,
    toolPreviewText: toolPreviewText,
    thinkingPreviewText: thinkingPreviewText,
    syncPreviewTicker: syncPreviewTicker,
    renderThinkingRegion: renderThinkingRegion,
    presentationItems: presentationItems,
    stickToBottom: stickToBottom,
    distanceFromBottom: distanceFromBottom,
    isStickToBottom: function () { return stickMode; },
    setStickToBottom: function (v) { stickMode = !!v; },
    captureHistoryResetAnchor: captureHistoryResetAnchor,
    applyHistoryResetAnchor: applyHistoryResetAnchor,
    mergeHistoryItems: mergeHistoryItems,
    prependHistoryPage: prependHistoryPage,
    loadOlderHistory: loadOlderHistory,
    concatToolChunks: concatToolChunks,
    itemOutputURL: itemOutputURL,
    loadFullToolOutput: loadFullToolOutput,
    openFilePreview: openFilePreview,
    openSessionPreview: openSessionPreview,
    closeDrawer: closeDrawer,
    buildBranchTree: buildBranchTree,
    renderBranches: renderBranches,
    renderSessionList: renderSessionList,
    requestNewSession: requestNewSession,
    requestLoadSession: requestLoadSession,
    requestDeleteSession: requestDeleteSession,
    quotaStatusFragment: quotaStatusFragment,
    svgIcon: svgIcon,
    iconBtn: iconBtn,
    closeSidebarDrawer: closeSidebarDrawer,
    toggleSidebar: toggleSidebar,
    handleGlobalKeydown: handleGlobalKeydown
  };

  G.ui = ui;
})();
