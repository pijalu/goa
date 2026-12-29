/* Goa Native Chat — modal manager, programmatic close guard, drafts (ES2018). */
(function () {
  "use strict";

  var G = (window.GoaChat = window.GoaChat || {});

  var LOCAL_KEYS = {
    "goa.chat.theme": true,
    "goa.chat.sidebarCollapsed": true,
    "goa.chat.compact": true,
    "goa.chat.showThinking": true
  };
  var SESSION_EXACT = {
    "goa.chat.clientId": true,
    "goa.chat.dismissedModals": true
  };
  var DRAFT_PREFIX = "goa.chat.draft.";
  var MODAL_ID_RE = /^[0-9a-f]{16}$/;
  var DRAFT_MAX_KEYS = 16;
  var DRAFT_MAX_CHARS = 16384;
  var DISMISSED_MAX = 64;
  var SEEN_MAX = 256;
  var QUEUE_MAX = 16;

  var memLocal = Object.create(null);
  var memSession = Object.create(null);
  var draftOrder = [];
  var memDraftOrder = [];

  function validLocalKey(k) { return Object.prototype.hasOwnProperty.call(LOCAL_KEYS, k); }
  function validSessionKey(k) {
    return Object.prototype.hasOwnProperty.call(SESSION_EXACT, k) ||
      (k.indexOf(DRAFT_PREFIX) === 0 && k.length > DRAFT_PREFIX.length);
  }

  function getStore(local) {
    try {
      return local ? window.localStorage : window.sessionStorage;
    } catch (e) {
      return null;
    }
  }

  function getItem(local, key) {
    if (!validLocalKey(key) && local) return null;
    if (!local && !validSessionKey(key)) return null;
    var store = getStore(local);
    if (store) {
      try {
        var v = store.getItem(key);
        if (v !== null && v !== undefined) {
          if (local) memLocal[key] = String(v); else memSession[key] = String(v);
          return String(v);
        }
        return null;
      } catch (e1) { /* fall back to memory mirror */ }
    }
    var m = local ? memLocal : memSession;
    return Object.prototype.hasOwnProperty.call(m, key) ? m[key] : null;
  }

  function setItem(local, key, value) {
    if (local && !validLocalKey(key)) return false;
    if (!local && !validSessionKey(key)) return false;
    var v = String(value);
    var store = getStore(local);
    if (store) {
      try {
        store.setItem(key, v);
        if (local) memLocal[key] = v; else memSession[key] = v;
        return true;
      } catch (e) { /* fall back to memory */ }
    }
    var m = local ? memLocal : memSession;
    m[key] = v;
    return false;
  }

  function removeItem(local, key) {
    if (local && !validLocalKey(key)) return;
    if (!local && !validSessionKey(key)) return;
    if (local) delete memLocal[key]; else delete memSession[key];
    var store = getStore(local);
    if (!store) return;
    try { store.removeItem(key); } catch (e) { /* ignore */ }
  }

  function sessionKeysSnapshot() {
    var keys = [];
    var store = getStore(false);
    if (store) {
      try {
        var n = store.length || 0;
        for (var i = 0; i < n; i++) {
          var k = typeof store.key === "function" ? store.key(i) : null;
          if (typeof k === "string") keys.push(k);
        }
        return keys;
      } catch (e) { /* use memory keys */ }
    }
    for (var mk in memSession) {
      if (Object.prototype.hasOwnProperty.call(memSession, mk)) keys.push(mk);
    }
    return keys;
  }

  function clearAllDrafts() {
    draftOrder = [];
    memDraftOrder = [];
    var mkeys = Object.keys(memDraftMap);
    for (var i = 0; i < mkeys.length; i++) delete memDraftMap[mkeys[i]];
    var keys = sessionKeysSnapshot();
    for (var j = 0; j < keys.length; j++) {
      if (keys[j].indexOf(DRAFT_PREFIX) === 0) {
        removeItem(false, keys[j]);
      }
    }
    // Also sweep any memory-mirror draft keys that storage enumeration missed.
    var sk = Object.keys(memSession);
    for (var s = 0; s < sk.length; s++) {
      if (sk[s].indexOf(DRAFT_PREFIX) === 0) delete memSession[sk[s]];
    }
  }

  var memDraftMap = Object.create(null);

  function removeFromOrder(arr, id) {
    var i = arr.indexOf(id);
    while (i >= 0) { arr.splice(i, 1); i = arr.indexOf(id); }
  }

  function loadDraft(requestId, sensitive) {
    if (sensitive || !requestId || typeof requestId !== "string") return null;
    var v = getItem(false, DRAFT_PREFIX + requestId);
    if (v === null && Object.prototype.hasOwnProperty.call(memDraftMap, requestId)) {
      v = memDraftMap[requestId];
    }
    if (v !== null) {
      removeFromOrder(draftOrder, requestId);
      draftOrder.push(requestId);
      if (draftOrder.length > DRAFT_MAX_KEYS) {
        var evicted = draftOrder.shift();
        if (evicted !== requestId) {
          delete memDraftMap[evicted];
          removeItem(false, DRAFT_PREFIX + evicted);
        }
      }
    }
    return v;
  }

  function saveDraft(requestId, value, sensitive) {
    if (sensitive || !requestId || typeof requestId !== "string") return false;
    if (typeof value !== "string" || value.length > DRAFT_MAX_CHARS) return false;
    removeFromOrder(draftOrder, requestId);
    draftOrder.push(requestId);
    while (draftOrder.length > DRAFT_MAX_KEYS) {
      var oldest = draftOrder.shift();
      if (oldest !== requestId) {
        delete memDraftMap[oldest];
        removeItem(false, DRAFT_PREFIX + oldest);
      }
    }
    memDraftMap[requestId] = value;
    // Bound memory fallback mirror by the same FIFO list.
    removeFromOrder(memDraftOrder, requestId);
    memDraftOrder.push(requestId);
    while (memDraftOrder.length > DRAFT_MAX_KEYS) {
      var mOld = memDraftOrder.shift();
      if (mOld !== requestId) delete memDraftMap[mOld];
    }
    return setItem(false, DRAFT_PREFIX + requestId, value);
  }

  function clearDraft(requestId, sensitive) {
    if (!requestId) return;
    removeFromOrder(draftOrder, requestId);
    removeFromOrder(memDraftOrder, requestId);
    delete memDraftMap[requestId];
    removeItem(false, DRAFT_PREFIX + requestId);
    if (sensitive) removeItem(false, DRAFT_PREFIX + requestId);
  }

  function sanitizeModalIDs(arr, cap) {
    var out = [];
    if (Array.isArray(arr)) {
      for (var i = 0; i < arr.length; i++) {
        var v = arr[i];
        if (typeof v === "string" && MODAL_ID_RE.test(v) && out.indexOf(v) < 0) out.push(v);
      }
    }
    if (out.length > cap) out = out.slice(out.length - cap);
    return out;
  }

  function loadDismissedModals() {
    var raw = getItem(false, "goa.chat.dismissedModals");
    if (!raw) return [];
    try {
      var parsed = JSON.parse(raw);
      return sanitizeModalIDs(parsed, DISMISSED_MAX);
    } catch (e) {
      return [];
    }
  }

  function persistDismissedModals(list) {
    var clean = sanitizeModalIDs(list, DISMISSED_MAX);
    setItem(false, "goa.chat.dismissedModals", JSON.stringify(clean));
    return clean;
  }

  G.storage = {
    getLocal: function (k) { return getItem(true, k); },
    setLocal: function (k, v) { return setItem(true, k, v); },
    removeLocal: function (k) { removeItem(true, k); },
    getSession: function (k) { return getItem(false, k); },
    setSession: function (k, v) { return setItem(false, k, v); },
    removeSession: function (k) { removeItem(false, k); },
    loadDraft: loadDraft,
    saveDraft: saveDraft,
    clearDraft: clearDraft,
    clearAllDrafts: clearAllDrafts,
    loadDismissedModals: loadDismissedModals,
    persistDismissedModals: persistDismissedModals,
    sanitizeModalIDs: sanitizeModalIDs
  };

  // Programmatic close guard: WeakSet by default, bounded array (<=64) fallback.
  function createProgrammaticCloseGuard(forceFallback) {
    var useWeakSet = !forceFallback && typeof WeakSet === "function";
    var ws = useWeakSet ? new WeakSet() : null;
    var arr = [];
    return {
      mode: useWeakSet ? "weakset" : "array",
      add: function (dlg) {
        if (!dlg) return;
        if (ws) { ws.add(dlg); return; }
        if (arr.indexOf(dlg) < 0) {
          arr.push(dlg);
          while (arr.length > 64) arr.shift();
        }
      },
      has: function (dlg) {
        if (!dlg) return false;
        return ws ? ws.has(dlg) : arr.indexOf(dlg) >= 0;
      },
      delete: function (dlg) {
        if (!dlg) return;
        if (ws) { ws.delete(dlg); return; }
        var i = arr.indexOf(dlg);
        if (i >= 0) arr.splice(i, 1);
      },
      remove: function (dlg) {
        if (!dlg) return;
        if (ws) { ws.delete(dlg); return; }
        var i = arr.indexOf(dlg);
        if (i >= 0) arr.splice(i, 1);
      },
      size: function () { return ws ? -1 : arr.length; }
    };
  }

  var activeGuard = createProgrammaticCloseGuard(false);

  // Module state.
  var ctxRef = null;
  var openRecords = [];
  var recSeq = 1;
  var minimizedRequests = Object.create(null);
  var pendingInteractionByActionId = Object.create(null); // actionId -> requestId
  var savedDraftBeforePrompt = Object.create(null); // request_id -> string draft
  var locallyClosedBroker = Object.create(null); // requestId -> version closed locally while awaiting server resolve
  var locallyCancelledComposer = Object.create(null); // requestId -> version cancelled locally while awaiting resolve

  var M = {
    programmaticClose: activeGuard,
    activeComposerPromptRequestID: null,
    pendingInteractionByActionId: pendingInteractionByActionId,
    createProgrammaticCloseGuard: createProgrammaticCloseGuard,
    setProgrammaticGuardForTest: function (forceFallback) {
      activeGuard = createProgrammaticCloseGuard(forceFallback);
      M.programmaticClose = activeGuard;
      return activeGuard;
    },
    isProgrammaticClose: function (dlg) { return activeGuard.has(dlg); }
  };
  G.modal = M;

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

  // iconBtn builds an icon-first ghost control using the shared icon factory
  // from chat-ui (G.ui.svgIcon) — single source of truth for the icon set.
  function iconBtn(iconName, className, label) {
    var b = btn("", className || "gchat-icon-btn", label);
    b.setAttribute("title", label);
    if (G.ui && G.ui.svgIcon) b.appendChild(G.ui.svgIcon(iconName));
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

  function isReadOnlyState(s) {
    if (!s) return true;
    return !!(s.serverReadOnly || s.connReadOnly || s.role !== "driver" || (s.status && s.status.read_only));
  }

  function readOnlyReason(s) {
    if (!s) return "This connection is read-only";
    if (s.serverReadOnly || (s.status && s.status.read_only)) {
      var base = "Server is read-only";
      if (s.status && s.status.read_only_reason) base += ": " + cleanPlain(s.status.read_only_reason, 200);
      return base;
    }
    if (s.role !== "driver") return "Viewer mode — a driver tab is controlling this session";
    return "This connection is read-only";
  }

  function scopeVisible(iv, clientId) {
    if (!iv) return false;
    if (iv.scope === "session") return true;
    if (iv.scope === "client") return !!iv.origin_client_id && iv.origin_client_id === clientId;
    return false;
  }

  function containsNode(ancestor, node) {
    var cur = node;
    while (cur) {
      if (cur === ancestor) return true;
      cur = cur.parentNode || null;
    }
    return false;
  }

  function getState() {
    return (ctxRef && ctxRef.getState) ? ctxRef.getState() : (G._activeState || null);
  }

  function getCtx(c) { return c || ctxRef; }

  function walkElements(node, fn) {
    if (!node) return;
    var kids = node.children || [];
    for (var i = 0; i < kids.length; i++) {
      fn(kids[i]);
      walkElements(kids[i], fn);
    }
  }

  function clearSensitiveInTree(rootNode) {
    walkElements(rootNode, function (n) {
      var tag = (n.tagName || "").toUpperCase();
      if (tag !== "INPUT" && tag !== "TEXTAREA") return;
      var type = n.getAttribute ? n.getAttribute("type") : "";
      var sens = (n.getAttribute && n.getAttribute("data-sensitive")) === "true";
      if (type === "password" || sens || n.__gchatSensitive) {
        n.value = "";
        if (n.type === "password") n.__gchatPrevDraft = "";
      }
    });
  }

  function focusablesIn(rootNode) {
    var out = [];
    if (!rootNode || typeof rootNode.querySelectorAll !== "function") return out;
    var list = rootNode.querySelectorAll("button,input,textarea,select,a,[tabindex]");
    for (var i = 0; i < list.length; i++) {
      var n = list[i];
      if (n.disabled) continue;
      if (n.hidden) continue;
      if (n.getAttribute && n.getAttribute("tabindex") === "-1") continue;
      out.push(n);
    }
    return out;
  }

  function trapFocus(rec, ev) {
    if (!rec || !rec.dlg) return false;
    var f = focusablesIn(rec.dlg);
    if (!f.length) {
      ev.preventDefault();
      return true;
    }
    var active = doc().activeElement;
    var first = f[0], last = f[f.length - 1];
    if (ev.shiftKey) {
      if (active === first || !containsNode(rec.dlg, active)) {
        ev.preventDefault();
        last.focus();
        return true;
      }
    } else if (active === last || !containsNode(rec.dlg, active)) {
      ev.preventDefault();
      first.focus();
      return true;
    }
    return false;
  }

  function restoreFocus(rec) {
    var target = rec && rec.opener;
    if (target && target !== doc().body && target.disabled !== true) {
      var attached = !("parentNode" in target) || target.parentNode || target === doc().activeElement;
      if (attached) {
        try { target.focus(); return; } catch (e) { /* fallback */ }
      }
    }
    var input = doc().getElementById("gchat-input");
    if (input && typeof input.focus === "function") {
      try { input.focus(); } catch (e2) { /* ignore */ }
    }
  }

  function removeRecordFromArrays(rec) {
    var i = openRecords.indexOf(rec);
    if (i >= 0) openRecords.splice(i, 1);
  }

  function setInlineError(rec, message) {
    if (!rec) return;
    if (!rec.errorEl || !rec.errorEl.parentNode) {
      // Re-create error paragraph inside body container.
      var host = rec.bodyEl || rec.dlg;
      if (host) {
        rec.errorEl = el("p", "gchat-modal-error");
        rec.errorEl.setAttribute("role", "alert");
        host.appendChild(rec.errorEl);
      }
    }
    if (rec.errorEl) rec.errorEl.textContent = message || "";
  }

  function recordDismissedForViewModal(rec) {
    if (!rec || rec.isLocal || !rec.isViewModal) return;
    if (!rec.userDismissed) return;
    var mid = rec.modalId;
    if (typeof mid !== "string" || !MODAL_ID_RE.test(mid)) return;
    var st = getState();
    var cur = st && Array.isArray(st.dismissedModals) ? st.dismissedModals : loadDismissedModals();
    var next = sanitizeModalIDs(cur.concat([mid]), DISMISSED_MAX);
    persistDismissedModals(next);
    if (ctxRef && typeof ctxRef.setDismissedModals === "function") {
      ctxRef.setDismissedModals(next);
    } else if (st) {
      st.dismissedModals = next;
    }
  }

  function handleDialogClosed(rec) {
    if (!rec || rec.closedHandled) return;
    rec.closedHandled = true;
    removeRecordFromArrays(rec);

    clearSensitiveInTree(rec.dlg);
    if (rec.entry && rec.entry.sensitive) {
      delete savedDraftBeforePrompt[rec.entry.request_id];
    }
    // Clean non-sensitive draft when prompt is resolved/closed (not minimized).
    if (rec.isBroker && rec.requestId && ctxRef && ctxRef.getState) {
      var stNow = ctxRef.getState();
      var stillPending = stNow && stNow.pendingInteractions && stNow.pendingInteractions.has(rec.requestId);
      if (!stillPending) {
        clearDraft(rec.requestId, rec.entry ? !!rec.entry.sensitive : false);
        delete minimizedRequests[rec.requestId];
      }
    }

    recordDismissedForViewModal(rec);

    if (rec.dlg && rec.dlg.parentNode) {
      rec.dlg.parentNode.removeChild(rec.dlg);
    }
    if (typeof rec.onClosed === "function") {
      var cb = rec.onClosed;
      rec.onClosed = null;
      try { cb(); } catch (e) { /* user close hook never breaks client */ }
    }
    if (!rec.suppressFocusRestore) restoreFocus(rec);
    if (ctxRef && !ctxRef.inRender) {
      if (typeof ctxRef.requestModalRender === "function") ctxRef.requestModalRender();
      else if (typeof ctxRef.requestRender === "function") ctxRef.requestRender();
    }
  }

  function wireDialog(rec) {
    var dlg = rec.dlg;
    var c = getCtx();

    dlg.addEventListener("cancel", function (ev) {
      if (ev && typeof ev.preventDefault === "function") ev.preventDefault();
      // Programmatic close never fires cancel in browsers; guard defensively anyway.
      if (activeGuard.has(dlg)) return;
      M.requestClose(c, rec, "cancel_event");
    });

    dlg.addEventListener("close", function () {
      // Consume guard synchronously inside close listener — never in a microtask.
      var wasProgrammatic = activeGuard.has(dlg);
      if (wasProgrammatic) activeGuard.delete(dlg);
      rec.lastCloseWasProgrammatic = wasProgrammatic;
      handleDialogClosed(rec);
    });

    dlg.addEventListener("keydown", function (ev) {
      if (!rec.dlg.open && rec.dlg.open !== undefined) return;
      if (ev.key === "Tab") {
        ev.__gchatModalHandled = true;
        trapFocus(rec, ev);
        return;
      }
      if (ev.key === "Enter" && ev.ctrlKey && rec.kind === "prompt") {
        ev.__gchatModalHandled = true;
        ev.preventDefault();
        if (ev.stopPropagation) ev.stopPropagation();
        submitPromptModal(c, rec);
        return;
      }
      handleModalLocalKeydown(c, rec, ev);
      if (ev.defaultPrevented) ev.__gchatModalHandled = true;
    });

    // Clicking native dialog backdrop closes through normal dismissal policy.
    // Broker modals still honor allow_cancel in M.requestClose.
    dlg.addEventListener("click", function (ev) {
      if (ev && ev.target === dlg) M.requestClose(c, rec, "backdrop");
    });
  }

  function createDialogShell(rec, titleText, showCloseX) {
    var dlg = el("dialog", "gchat-modal");
    dlg.setAttribute("aria-labelledby", "gchat-mtitle-" + rec.id);
    rec.dlg = dlg;

    var head = el("div", "gchat-modal-head");
    var h = el("h2", "gchat-modal-title", titleText || "Goa Chat");
    h.setAttribute("id", "gchat-mtitle-" + rec.id);
    head.appendChild(h);
    rec.titleEl = h;
    if (showCloseX) {
      var x = iconBtn("x", "gchat-icon-btn", "Close dialog");
      x.addEventListener("click", function () { M.requestClose(getCtx(), rec, "button"); });
      head.appendChild(x);
      rec.closeXBtn = x;
    }

    var body = el("div", "gchat-modal-body");
    var foot = el("div", "gchat-modal-foot");
    rec.bodyEl = body;
    rec.footEl = foot;

    dlg.appendChild(head);
    dlg.appendChild(body);
    dlg.appendChild(foot);

    var root = doc().getElementById("gchat-modal-root") || doc().body;
    root.appendChild(dlg);
    openRecords.push(rec);
    wireDialog(rec);
    return dlg;
  }

  function showDialog(rec, focusTarget) {
    if (rec.dlg.open) return;
    if (typeof rec.dlg.showModal === "function") rec.dlg.showModal();
    var target = focusTarget || null;
    if (!target) {
      var f = focusablesIn(rec.dlg);
      target = f.length ? f[0] : rec.dlg;
    }
    if (target && typeof target.focus === "function") {
      try { target.focus(); } catch (e) { /* ignore */ }
    }
  }

  M.closeDialogProgrammatic = function (dlgOrRec, opts) {
    var rec = dlgOrRec && dlgOrRec.dlg ? dlgOrRec : findRecByDialog(dlgOrRec);
    var dlg = rec ? rec.dlg : dlgOrRec;
    if (!dlg) return;
    var userDismissed = !!(opts && opts.userDismissed);
    if (rec) {
      rec.userDismissed = userDismissed;
    } else {
      // Standalone dialog without manager record: still guard and close cleanly.
      clearSensitiveInTree(dlg);
      activeGuard.add(dlg);
      if (dlg.open === false || typeof dlg.close !== "function") {
        activeGuard.delete(dlg);
        return;
      }
      try { dlg.close(); } catch (e) {
        activeGuard.delete(dlg);
      }
      return;
    }

    if (rec.closedHandled) return;
    clearSensitiveInTree(dlg);
    activeGuard.add(dlg);
    if (dlg.open === false || typeof dlg.close !== "function") {
      // No close event will fire: clean up directly.
      activeGuard.delete(dlg);
      handleDialogClosed(rec);
      return;
    }
    try {
      dlg.close();
    } catch (e2) {
      activeGuard.delete(dlg);
      handleDialogClosed(rec);
    }
  };
  M.closeProgrammatic = M.closeDialogProgrammatic;

  function findRecByDialog(dlg) {
    if (!dlg) return null;
    for (var i = 0; i < openRecords.length; i++) {
      if (openRecords[i].dlg === dlg) return openRecords[i];
    }
    return null;
  }

  M.topOpenRecord = function () {
    for (var i = openRecords.length - 1; i >= 0; i--) {
      var r = openRecords[i];
      if (!r.closedHandled && r.dlg && r.dlg.open !== false) return r;
    }
    return null;
  };
  M.topOpenDialog = function () {
    var r = M.topOpenRecord();
    return r ? r.dlg : null;
  };
  M.openDialogCount = function () {
    var n = 0;
    for (var i = 0; i < openRecords.length; i++) {
      if (!openRecords[i].closedHandled && openRecords[i].dlg && openRecords[i].dlg.open !== false) n++;
    }
    return n;
  };
  M._openRecords = openRecords;

  function applyControlDisabled(node, disabled, reason) {
    if (!node) return;
    node.disabled = !!disabled;
    if (disabled) {
      node.setAttribute("aria-disabled", "true");
      if (reason) node.setAttribute("title", reason);
    } else {
      node.removeAttribute("aria-disabled");
      if (reason === undefined) node.removeAttribute("title");
    }
  }

  function applyPendingLock(rec, locked) {
    if (!rec || !rec.dlg) return;
    var ro = isReadOnlyState(getState());
    var reason = ro ? readOnlyReason(getState()) : "";
    walkElements(rec.dlg, function (n) {
      var tag = (n.tagName || "").toUpperCase();
      if (tag !== "BUTTON" && tag !== "INPUT" && tag !== "TEXTAREA" && tag !== "SELECT") return;
      if (n.getAttribute && n.getAttribute("data-always-enabled") === "true") return;
      if (locked || ro) {
        applyControlDisabled(n, true, reason || (locked ? "Action in progress" : undefined));
      } else if (n.hasAttribute && n.hasAttribute("data-opt-disabled")) {
        applyControlDisabled(n, true);
      } else {
        applyControlDisabled(n, false);
        if (n.removeAttribute) n.removeAttribute("title");
      }
    });
  }

  function optionDisabledOpt(opt) { return !!(opt && opt.disabled); }

  function registerPending(rec, actionId, actionName) {
    rec.pendingAction = { actionId: actionId, requestId: rec.requestId, action: actionName };
    if (actionId) {
      pendingInteractionByActionId[actionId] = rec.requestId;
      rec.pendingActionIds = rec.pendingActionIds || [];
      rec.pendingActionIds.push(actionId);
    }
    applyPendingLock(rec, true);
  }

  function clearPendingForAction(actionId) {
    delete pendingInteractionByActionId[actionId];
  }

  function clearAllPendingOnRec(rec) {
    if (rec.pendingActionIds) {
      for (var i = 0; i < rec.pendingActionIds.length; i++) {
        clearPendingForAction(rec.pendingActionIds[i]);
      }
    }
    rec.pendingActionIds = [];
    rec.pendingAction = null;
    rec.cancelRequested = false;
  }

  M.respondToInteraction = function (c, requestId, bodyFields, opts) {
    c = getCtx(c);
    var st = getState();
    var iv = st && st.pendingInteractions ? st.pendingInteractions.get(requestId) : null;
    var rec = findRecByRequest(requestId);
    if (!iv && rec) iv = rec.entry;
    if (!iv) return null;
    if (rec && rec.pendingAction && !(opts && opts.force)) return null;
    if (isReadOnlyState(st)) {
      if (c && c.addToast) c.addToast("info", readOnlyReason(st), false);
      return null;
    }

    var body = { request_id: requestId };
    if (iv.version > 0) body.expected_version = iv.version;
    var keys = Object.keys(bodyFields || {});
    for (var i = 0; i < keys.length; i++) body[keys[i]] = bodyFields[keys[i]];

    var actionId = c && c.sendAction ? c.sendAction("interaction.respond", body, opts || {}) : null;
    if (rec) {
      if (actionId) {
        registerPending(rec, actionId, bodyFields.action);
        // Lock other open broker forms while a pending response is in flight? Only own modal.
      } else {
        rec.pendingAction = null;
        applyPendingLock(rec, false);
      }
    }
    return actionId;
  };

  function findRecByRequest(requestId) {
    for (var i = 0; i < openRecords.length; i++) {
      if (openRecords[i].requestId === requestId && !openRecords[i].closedHandled) {
        return openRecords[i];
      }
    }
    return null;
  }

  M.findRecByRequest = findRecByRequest;

  function renderBodyContent(container, iv) {
    clearNode(container);
    var fmt = iv.body_format || (iv.kind === "pager" || iv.kind === "pty" ? "pre" : "markdown");
    var text = iv.body || "";
    if (fmt === "markdown" && G.md) {
      container.appendChild(G.md.renderMarkdown(text, doc()));
    } else {
      container.appendChild(el("pre", "gchat-pre", text));
    }
  }

  function selectorMatches(opt, query) {
    var q = (query || "").toLowerCase();
    if (!q) return true;
    if (opt.search_label) return String(opt.search_label).toLowerCase().indexOf(q) >= 0;
    var label = String(opt.label || "").toLowerCase();
    var desc = String(opt.description || "").toLowerCase();
    return label.indexOf(q) >= 0 || desc.indexOf(q) >= 0;
  }

  M.selectorMatches = selectorMatches;

  function filteredOptions(rec) {
    var opts = (rec.entry && Array.isArray(rec.entry.options)) ? rec.entry.options : [];
    var out = [];
    for (var i = 0; i < opts.length; i++) {
      if (selectorMatches(opts[i], rec.filter)) out.push(opts[i]);
    }
    return out;
  }

  M.filteredOptions = filteredOptions;

  // --- Small DOM primitives for in-place modal reconciliation -------------

  function placeAfter(parent, node, prevNode) {
    if (!parent || !node) return;
    var ref = prevNode ? prevNode.nextSibling : parent.firstChild;
    if (node.parentNode !== parent || node !== ref) parent.insertBefore(node, ref || null);
  }

  function removeNode(node) {
    if (node && node.parentNode) node.parentNode.removeChild(node);
  }

  function setAttrIfChanged(node, name, value) {
    if (!node) return;
    var v = String(value);
    if (node.getAttribute(name) !== v) node.setAttribute(name, v);
  }

  function setTextIfChanged(node, text) {
    if (node && node.textContent !== text) node.textContent = text;
  }

  function setRowHighlighted(row, active) {
    if (!row) return;
    if (active) row.classList.add("is-active");
    else row.classList.remove("is-active");
    setAttrIfChanged(row, "aria-selected", active ? "true" : "false");
  }

  function captureFocusIn(container) {
    var d = doc();
    var active = d ? d.activeElement : null;
    var snap = { active: active, inContainer: !!(active && container && container.contains(active)), start: null, end: null };
    if (snap.inContainer && active && typeof active.selectionStart === "number") {
      snap.start = active.selectionStart;
      snap.end = active.selectionEnd;
    }
    return snap;
  }

  function restoreCaretIfNeeded(node, snap) {
    if (!node || !snap || snap.start === null || typeof node.setSelectionRange !== "function") return;
    try { node.setSelectionRange(snap.start, snap.end); } catch (e) { /* ignore */ }
  }

  function isUsableFocusTarget(node) {
    return !!(node && node.disabled !== true && typeof node.focus === "function");
  }

  // restoreFocusInList keeps focus on a still-connected in-list node (or restores
  // it when DOM moves dropped it to body) and never steals focus that moved to a
  // valid control elsewhere in the dialog (e.g. filter input).
  function restoreFocusInList(rec, list, snap, fallbackNode) {
    if (!snap || !snap.inContainer || !list) return;
    var d = doc();
    if (!d) return;
    var cur = d.activeElement;
    var dlg = rec && rec.dlg ? rec.dlg : list;
    if (cur && cur !== d.body && dlg.contains(cur)) {
      if (cur === snap.active) restoreCaretIfNeeded(cur, snap);
      return;
    }
    var target = isUsableFocusTarget(snap.active) && list.contains(snap.active) ? snap.active : null;
    if (!target && isUsableFocusTarget(fallbackNode)) target = fallbackNode;
    if (target) {
      try { target.focus(); } catch (e) { /* ignore */ }
      if (target === snap.active) restoreCaretIfNeeded(target, snap);
    }
  }

  // --- Selector option row pool (keyed by option value) --------------------

  function createOptionRowSlot(rec) {
    var row = el("div", "gchat-option-row");
    row.setAttribute("role", "option");
    var mainBtn = btn("", "gchat-option-main");
    // Empty button text: the label span below is the single label
    // (issue 10 — btn(label) + labelSpan used to render the label twice).
    var labelSpan = el("span", "gchat-option-label", "");
    mainBtn.appendChild(labelSpan);
    row.appendChild(mainBtn);
    var actions = el("div", "gchat-option-actions");

    var slot = {
      opt: null, row: row, mainBtn: mainBtn, labelSpan: labelSpan, descSpan: null,
      actionsEl: actions, upB: null, downB: null, editB: null, delB: null
    };
    slot.upB = makeOptionActionButton(slot, rec, "chevronUp", "gchat-icon-btn", "move_up");
    slot.downB = makeOptionActionButton(slot, rec, "chevronDown", "gchat-icon-btn", "move_down");
    slot.editB = makeOptionActionButton(slot, rec, "pencil", "gchat-icon-btn", "edit");
    slot.delB = makeOptionActionButton(slot, rec, "trash", "gchat-icon-btn gchat-icon-btn-danger", "delete");

    mainBtn.addEventListener("click", function () {
      if (slot.opt) selectOptionRow(getCtx(), rec, slot.opt);
    });
    return slot;
  }

  function makeOptionActionButton(slot, rec, iconName, cls, action) {
    var b = iconBtn(iconName, cls, action);
    b.addEventListener("click", function (ev) {
      if (ev && ev.stopPropagation) ev.stopPropagation();
      if (!slot.opt) return;
      var optValue = slot.opt.value;
      if (action === "delete") {
        // Disable immediately on click until server update/resolve (§7.2).
        b.disabled = true;
        b.setAttribute("aria-disabled", "true");
        var aid = respondWithLock(getCtx(), rec, { action: action, value: optValue });
        if (!aid) b.disabled = false;
        return;
      }
      respondWithLock(getCtx(), rec, { action: action, value: optValue });
    });
    return b;
  }

  function syncActionButton(b, label, disabled) {
    setAttrIfChanged(b, "aria-label", label);
    setAttrIfChanged(b, "title", label);
    b.disabled = !!disabled;
    if (disabled) setAttrIfChanged(b, "aria-disabled", "true");
    else b.removeAttribute("aria-disabled");
  }

  function syncOptionActions(slot, rec, opt) {
    var entry = rec.entry || {};
    var label = opt.label || opt.value;
    var actions = slot.actionsEl;
    var prev = null;
    if (entry.can_reorder) {
      syncActionButton(slot.upB, "Move up " + label, opt.disabled);
      placeAfter(actions, slot.upB, prev);
      prev = slot.upB;
      syncActionButton(slot.downB, "Move down " + label, opt.disabled);
      placeAfter(actions, slot.downB, prev);
      prev = slot.downB;
    }
    if (opt.can_edit) {
      syncActionButton(slot.editB, "Edit " + label, opt.disabled);
      placeAfter(actions, slot.editB, prev);
      prev = slot.editB;
    }
    if (opt.can_delete) {
      syncActionButton(slot.delB, "Delete " + label, opt.disabled);
      placeAfter(actions, slot.delB, prev);
      prev = slot.delB;
    }
    if (!entry.can_reorder) { removeNode(slot.upB); removeNode(slot.downB); }
    if (!opt.can_edit) removeNode(slot.editB);
    if (!opt.can_delete) removeNode(slot.delB);
    if (actions.childNodes.length) placeAfter(slot.row, actions, slot.mainBtn);
    else removeNode(actions);
  }

  function syncOptionDisabled(row, mainBtn, disabled) {
    if (disabled) {
      setAttrIfChanged(row, "aria-disabled", "true");
      setAttrIfChanged(row, "data-opt-disabled", "1");
      setAttrIfChanged(mainBtn, "data-opt-disabled", "1");
    } else {
      row.removeAttribute("aria-disabled");
      row.removeAttribute("data-opt-disabled");
      mainBtn.removeAttribute("data-opt-disabled");
    }
  }

  function syncOptionRowSlot(slot, rec, opt, idx) {
    var entry = rec.entry || {};
    slot.opt = opt;
    setAttrIfChanged(slot.row, "id", "gchat-mopt-" + idx);
    setAttrIfChanged(slot.row, "data-option-value", String(opt.value));
    setAttrIfChanged(slot.mainBtn, "data-option-value", String(opt.value));
    syncOptionDisabled(slot.row, slot.mainBtn, !!opt.disabled);
    slot.mainBtn.disabled = !!(opt.disabled || rec.pendingAction);
    if (opt.checked || opt.value === entry.current) setAttrIfChanged(slot.mainBtn, "data-checked", "true");
    else slot.mainBtn.removeAttribute("data-checked");

    setTextIfChanged(slot.labelSpan, String(opt.label || opt.value));
    var descText = opt.description || opt.compact_description || "";
    if (descText) {
      if (!slot.descSpan) slot.descSpan = el("span", "gchat-option-desc", "");
      setTextIfChanged(slot.descSpan, String(descText));
      placeAfter(slot.mainBtn, slot.descSpan, slot.labelSpan);
    } else {
      removeNode(slot.descSpan);
      slot.descSpan = null;
    }
    setRowHighlighted(slot.row, idx === rec.highlight);
    syncOptionActions(slot, rec, opt);
  }

  function syncOptionActiveDescendant(rec, optsLen) {
    var fi = rec.filterInput;
    if (!fi || !fi.getAttribute) return;
    if (optsLen > 0) setAttrIfChanged(fi, "aria-activedescendant", "gchat-mopt-" + rec.highlight);
    else fi.removeAttribute("aria-activedescendant");
  }

  function indexOptionPoolByValue(pool) {
    var byVal = new Map();
    for (var i = 0; i < (pool || []).length; i++) {
      var slot = pool[i];
      var key = slot && slot.opt ? String(slot.opt.value) : "";
      var arr = byVal.get(key);
      if (!arr) { arr = []; byVal.set(key, arr); }
      arr.push(slot);
    }
    return byVal;
  }

  function renderSelectorOptions(rec, preserveHighlight) {
    var entry = rec.entry || {};
    var opts = filteredOptions(rec);
    var list = rec.optionListEl;
    if (!list) return;
    if (preserveHighlight) {
      if (rec.highlight >= opts.length) rec.highlight = Math.max(0, opts.length - 1);
      if (rec.highlight < 0) rec.highlight = 0;
    } else {
      rec.highlight = 0;
      if (entry.current) {
        for (var k = 0; k < opts.length; k++) {
          if (opts[k].value === entry.current) { rec.highlight = k; break; }
        }
      }
    }

    var savedScrollTop = list.scrollTop || 0;
    var focusSnap = captureFocusIn(list);
    var poolByValue = indexOptionPoolByValue(rec.optionPool);
    var nextPool = [];
    var prevRow = null;
    for (var i = 0; i < opts.length; i++) {
      var key = String(opts[i].value);
      var candidates = poolByValue.get(key);
      var slot = candidates && candidates.length ? candidates.shift() : createOptionRowSlot(rec);
      syncOptionRowSlot(slot, rec, opts[i], i);
      placeAfter(list, slot.row, prevRow);
      prevRow = slot.row;
      nextPool.push(slot);
    }
    poolByValue.forEach(function (leftover) {
      for (var j = 0; j < leftover.length; j++) removeNode(leftover[j].row);
    });
    rec.optionPool = nextPool;
    syncOptionActiveDescendant(rec, opts.length);
    list.scrollTop = savedScrollTop;
    var activeSlot = nextPool[rec.highlight];
    restoreFocusInList(rec, list, focusSnap, activeSlot ? activeSlot.mainBtn : rec.filterInput);
  }

  // updateSelectorHighlightOnly moves highlight without rebuilding any row or
  // touching focus, caret or list scroll position (active row scrolled into view
  // only when outside the viewport via block:"nearest").
  function updateSelectorHighlightOnly(rec) {
    var list = rec.optionListEl;
    if (!list) return;
    var pool = rec.optionPool || [];
    var opts = filteredOptions(rec);
    if (pool.length !== opts.length) {
      renderSelectorOptions(rec, true);
      return;
    }
    if (rec.highlight >= opts.length) rec.highlight = Math.max(0, opts.length - 1);
    if (rec.highlight < 0) rec.highlight = 0;
    for (var i = 0; i < pool.length; i++) {
      setRowHighlighted(pool[i].row, i === rec.highlight);
    }
    syncOptionActiveDescendant(rec, opts.length);
    var activeRow = pool[rec.highlight] && pool[rec.highlight].row;
    if (activeRow && typeof activeRow.scrollIntoView === "function") {
      try { activeRow.scrollIntoView({ block: "nearest" }); } catch (e) { /* ignore */ }
    }
  }

  function selectOptionRow(c, rec, opt) {
    if (!opt || opt.disabled || entryLoading(rec)) return;
    var entry = rec.entry || {};
    if (entry.sticky && !opt.close_on_select) {
      respondWithLock(c, rec, { action: "toggle", value: opt.value });
    } else {
      respondWithLock(c, rec, { action: "select", value: opt.value });
    }
  }

  function entryLoading(rec) {
    return !!(rec.entry && rec.entry.loading);
  }

  function respondWithLock(c, rec, bodyFields) {
    if (!rec) return null;
    var st = getState();
    if (isReadOnlyState(st)) {
      if (c && c.addToast) c.addToast("info", readOnlyReason(st), false);
      return null;
    }
    return M.respondToInteraction(c, rec.requestId, bodyFields);
  }

  function selectorMetaText(entry) {
    var opts = entry && Array.isArray(entry.options) ? entry.options : [];
    return opts.length + " options" + (entry && entry.current ? " · current: " + entry.current : "");
  }

  function selectorHintText(entry) {
    if (!entry) return "";
    var raw = entry.description || entry.hint || entry.body || "";
    return cleanPlain(raw, 2000);
  }

  function syncSelectorToolbar(rec) {
    var tools = rec.selectorToolsEl;
    if (!tools) return;
    var entry = rec.entry || {};
    var hasDone = false;
    var opts = Array.isArray(entry.options) ? entry.options : [];
    for (var i = 0; i < opts.length; i++) {
      if (opts[i] && opts[i].value === "__done__") hasDone = true;
    }
    if (entry.can_add) {
      if (!rec.selectorAddBtn) {
        rec.selectorAddBtn = iconBtn("plus", "gchat-icon-btn", "Add item");
        rec.selectorAddBtn.addEventListener("click", function () {
          respondWithLock(getCtx(), rec, { action: "add" });
        });
      }
      rec.selectorAddBtn.disabled = entryLoading(rec);
      placeAfter(tools, rec.selectorAddBtn, null);
    } else {
      removeNode(rec.selectorAddBtn);
    }
    if (hasDone) {
      if (!rec.selectorDoneBtn) {
        rec.selectorDoneBtn = btn("Done", "gchat-btn gchat-btn-primary", "Done");
        rec.selectorDoneBtn.addEventListener("click", function () {
          respondWithLock(getCtx(), rec, { action: "done" });
        });
      }
      placeAfter(tools, rec.selectorDoneBtn, entry.can_add ? rec.selectorAddBtn : null);
    } else {
      removeNode(rec.selectorDoneBtn);
    }
  }

  function syncSelectorChrome(rec, iv) {
    var titleText = cleanPlain((iv && iv.title) || defaultTitleForKind((iv && iv.kind) || "selector"), 300);
    if (rec.titleEl) setTextIfChanged(rec.titleEl, titleText);
    if (rec.selectorMetaEl) setTextIfChanged(rec.selectorMetaEl, selectorMetaText(iv));
    if (rec.selectorHintEl) {
      var hintText = selectorHintText(iv);
      setTextIfChanged(rec.selectorHintEl, hintText);
      rec.selectorHintEl.hidden = !hintText;
    }
    syncSelectorToolbar(rec);
  }

  function buildSelectorModal(rec) {
    var entry = rec.entry;
    var meta = el("p", "gchat-modal-meta", selectorMetaText(entry));
    rec.selectorMetaEl = meta;
    rec.bodyEl.appendChild(meta);

    var hint = el("p", "gchat-modal-hint gchat-selector-hint", selectorHintText(entry));
    hint.hidden = !hint.textContent;
    rec.selectorHintEl = hint;
    rec.bodyEl.appendChild(hint);

    var filterInput = el("input", "gchat-field");
    filterInput.setAttribute("type", "search");
    filterInput.setAttribute("aria-label", "Filter options");
    filterInput.setAttribute("placeholder", "Search…");
    filterInput.setAttribute("autocomplete", "off");
    filterInput.setAttribute("role", "combobox");
    filterInput.setAttribute("aria-expanded", "true");
    filterInput.value = rec.filter || "";
    rec.filterInput = filterInput;

    var list = el("div", "gchat-option-list");
    list.setAttribute("role", "listbox");
    list.setAttribute("aria-label", "Options");
    rec.optionListEl = list;

    filterInput.addEventListener("input", function () {
      rec.filter = filterInput.value || "";
      renderSelectorOptions(rec, true);
    });

    rec.bodyEl.appendChild(filterInput);
    rec.bodyEl.appendChild(list);

    // Toolbar: Add / Done / Close.
    var tools = el("div", "gchat-modal-tools");
    rec.selectorToolsEl = tools;
    rec.bodyEl.appendChild(tools);
    syncSelectorChrome(rec, entry);

    renderSelectorOptions(rec, false);

    var minB = btn("Minimize", "gchat-btn", "Minimize to dock");
    minB.addEventListener("click", function () { M.minimizeToDock(getCtx(), rec); });
    rec.footEl.appendChild(minB);
    if (entry.allow_cancel !== false) {
      var cancelB = btn(entry.sticky ? "Close" : "Cancel", "gchat-btn", "Cancel prompt");
      cancelB.addEventListener("click", function () { M.requestClose(getCtx(), rec, "button"); });
      rec.footEl.appendChild(cancelB);
    }
    var selB = btn(entry.sticky ? "Select" : "Select highlighted", "gchat-btn gchat-btn-primary", "Select highlighted");
    selB.addEventListener("click", function () {
      var optsNow = filteredOptions(rec);
      var chosen = optsNow[rec.highlight];
      if (chosen) selectOptionRow(getCtx(), rec, chosen);
    });
    rec.footEl.appendChild(selB);
    showDialog(rec, filterInput);
  }

  function buildConfirmModal(rec) {
    var entry = rec.entry;
    var bodyWrap = el("div", "gchat-modal-content");
    renderBodyContent(bodyWrap, entry);
    rec.bodyEl.appendChild(bodyWrap);
    rec.formBodyEl = bodyWrap;

    if (!entry.allow_cancel) {
      rec.bodyEl.appendChild(el("p", "gchat-modal-hint", "This decision is required to continue."));
    }

    var opts = entry.options || [];
    for (var i = 0; i < opts.length; i++) {
      (function (opt) {
        var b = btn(opt.label || opt.value, "gchat-btn" + (i === 0 ? " gchat-btn-primary" : ""));
        b.setAttribute("data-option-id", opt.value);
        b.disabled = !!opt.disabled;
        b.addEventListener("click", function () {
          respondWithLock(getCtx(), rec, { action: "confirm", value: opt.value });
        });
        rec.footEl.appendChild(b);
      })(opts[i]);
    }
    if (entry.allow_cancel) {
      var c = btn("Cancel", "gchat-btn", "Cancel");
      c.addEventListener("click", function () { M.requestClose(getCtx(), rec, "button"); });
      rec.footEl.appendChild(c);
    }
    showDialog(rec);
  }

  function buildConfirmMultiModal(rec) {
    var entry = rec.entry;
    var bodyWrap = el("div", "gchat-modal-content");
    renderBodyContent(bodyWrap, entry);
    rec.bodyEl.appendChild(bodyWrap);

    var togglesWrap = el("div", "gchat-toggles");
    var toggles = entry.toggles || [];
    rec.toggleInputs = [];
    for (var i = 0; i < toggles.length; i++) {
      (function (opt) {
        var lbl = el("label", "gchat-toggle-row");
        var cb = el("input");
        cb.setAttribute("type", "checkbox");
        cb.checked = !!opt.checked;
        cb.value = opt.value;
        if (opt.disabled) cb.disabled = true;
        cb.setAttribute("data-toggle-value", opt.value);
        lbl.appendChild(cb);
        lbl.appendChild(el("span", "", opt.label || opt.value));
        togglesWrap.appendChild(lbl);
        rec.toggleInputs.push(cb);
      })(toggles[i]);
    }
    rec.bodyEl.appendChild(togglesWrap);

    if (!entry.allow_cancel) {
      rec.bodyEl.appendChild(el("p", "gchat-modal-hint", "This decision is required to continue."));
    }

    var actions = entry.actions || [];
    for (var j = 0; j < actions.length; j++) {
      (function (opt) {
        var b = btn(opt.label || opt.value, "gchat-btn" + (j === 0 ? " gchat-btn-primary" : ""));
        b.setAttribute("data-action-id", opt.value);
        b.addEventListener("click", function () {
          var selected = [];
          var tArr = rec.entry.toggles || [];
          // Display order comes from server toggles array.
          for (var k = 0; k < tArr.length; k++) {
            var cb = rec.toggleInputs[k];
            if (cb && cb.checked && tArr[k].value) selected.push(tArr[k].value);
          }
          respondWithLock(getCtx(), rec, {
            action: "confirm_multi",
            action_id: opt.value,
            selected_ids: selected
          });
        });
        rec.footEl.appendChild(b);
      })(actions[j]);
    }
    if (entry.allow_cancel) {
      var cancelB = btn("Cancel", "gchat-btn", "Cancel");
      cancelB.addEventListener("click", function () { M.requestClose(getCtx(), rec, "button"); });
      rec.footEl.appendChild(cancelB);
    }
    showDialog(rec);
  }

  function submitPromptModal(c, rec) {
    var entry = rec.entry;
    if (!entry || entry.kind !== "prompt") return;
    var field = rec.fieldEl;
    if (!field) return;
    var text = field.value || "";
    if (entry.required && text === "") {
      setInlineError(rec, "This field is required.");
      return;
    }
    if (text.length > 65536) {
      setInlineError(rec, "Answer exceeds the 64 KiB limit.");
      return;
    }
    setInlineError(rec, "");
    respondWithLock(c, rec, { action: "submit_text", text: text });
  }

  function buildPromptModal(rec) {
    var entry = rec.entry;
    var form = el("form", "gchat-prompt-form");
    form.setAttribute("novalidate", "");
    rec.formEl = form;

    var label = el("label", "", entry.title || "Input requested");
    label.setAttribute("for", "gchat-prompt-field");
    form.appendChild(label);

    var initial = entry.initial_text || "";
    if (!entry.sensitive) {
      var d = loadDraft(entry.request_id, false);
      if (d !== null) initial = d;
    }
    var multiline = !!entry.multiline || initial.indexOf("\n") >= 0;
    var field;
    if (multiline) {
      field = el("textarea", "gchat-field");
      field.setAttribute("rows", "6");
    } else {
      field = el("input", "gchat-field");
      field.setAttribute("type", entry.sensitive ? "password" : "text");
    }
    field.setAttribute("id", "gchat-prompt-field");
    field.setAttribute("autocomplete", "off");
    field.setAttribute("maxlength", "65536");
    if (entry.sensitive) {
      field.setAttribute("data-sensitive", "true");
      field.__gchatSensitive = true;
    }
    field.value = initial;

    field.addEventListener("input", function () {
      if (!entry.sensitive) {
        saveDraft(entry.request_id, field.value || "", false);
      }
    });
    field.addEventListener("keydown", function (ev) {
      if (ev.key === "Enter" && !multiline && !ev.isComposing && ev.keyCode !== 229) {
        ev.preventDefault();
        ev.stopPropagation();
        submitPromptModal(getCtx(), rec);
      }
    });

    form.appendChild(field);
    if (entry.sensitive) {
      var showB = btn("Show", "gchat-btn", "Show secret input");
      showB.setAttribute("data-always-enabled", "true");
      showB.addEventListener("click", function () {
        var t = field.getAttribute("type");
        field.setAttribute("type", t === "password" ? "text" : "password");
        showB.textContent = t === "password" ? "Hide" : "Show";
      });
      form.appendChild(showB);
    }

    form.addEventListener("submit", function (ev) {
      if (ev && ev.preventDefault) ev.preventDefault();
      submitPromptModal(getCtx(), rec);
    });

    rec.fieldEl = field;
    rec.bodyEl.appendChild(form);
    if (!entry.allow_cancel) {
      rec.bodyEl.appendChild(el("p", "gchat-modal-hint", "This decision is required to continue."));
    }

    var cancelB = null;
    if (entry.allow_cancel !== false) {
      cancelB = btn("Cancel", "gchat-btn", "Cancel");
      cancelB.addEventListener("click", function () { M.requestClose(getCtx(), rec, "button"); });
      rec.footEl.appendChild(cancelB);
    }
    var submitB = btn("Submit", "gchat-btn gchat-btn-primary", "Submit prompt");
    submitB.setAttribute("type", "submit");
    submitB.addEventListener("click", function (ev) {
      if (ev && ev.preventDefault) ev.preventDefault();
      submitPromptModal(getCtx(), rec);
    });
    rec.footEl.appendChild(submitB);
    rec.submitBtn = submitB;
    showDialog(rec, field);
  }

  function clarifySelectedText(rec) {
    if (rec.customInput && rec.customInput.value && trimNonEmpty(rec.customInput.value)) {
      return trimNonEmpty(rec.customInput.value);
    }
    var radios = rec.radioInputs || [];
    for (var i = 0; i < radios.length; i++) {
      if (radios[i].checked) return radios[i].value;
    }
    return "";
  }

  function trimNonEmpty(s) {
    return String(s).replace(/^[ \t\r\n]+|[ \t\r\n]+$/g, "");
  }

  function submitClarifyModal(c, rec) {
    var entry = rec.entry;
    var text = clarifySelectedText(rec);
    if (entry.required && text === "") {
      setInlineError(rec, "Please choose or enter an answer.");
      return;
    }
    setInlineError(rec, "");
    respondWithLock(c, rec, { action: "submit_text", text: text });
  }

  function buildClarifyModal(rec) {
    var entry = rec.entry;
    if (entry.total > 1) {
      rec.bodyEl.appendChild(el("p", "gchat-clarify-step", "Question " + (entry.step || 1) + " of " + entry.total));
      var prog = el("progress", "gchat-progress");
      prog.setAttribute("max", String(entry.total));
      prog.setAttribute("value", String(entry.step || 1));
      prog.max = entry.total;
      prog.value = entry.step || 1;
      rec.bodyEl.appendChild(prog);
    }
    if (entry.body) {
      var summaryWrap = el("div", "gchat-modal-content");
      renderBodyContent(summaryWrap, entry);
      rec.bodyEl.appendChild(summaryWrap);
    }
    if (entry.title && entry.body) {
      rec.bodyEl.appendChild(el("p", "gchat-clarify-question", entry.title));
    }

    var opts = entry.options || [];
    var groupName = "gchat-clarify-" + entry.request_id;
    rec.radioInputs = [];
    var optWrap = el("div", "gchat-clarify-options");
    for (var i = 0; i < opts.length; i++) {
      (function (opt, idx) {
        var lbl = el("label", "gchat-option-card");
        var r = el("input");
        r.setAttribute("type", "radio");
        r.setAttribute("name", groupName);
        r.value = opt.value;
        r.setAttribute("data-clarify-index", String(idx + 1));
        if (opt.disabled) r.disabled = true;
        r.addEventListener("change", function () {
          if (r.checked && rec.customInput) rec.customInput.value = "";
        });
        lbl.appendChild(r);
        lbl.appendChild(el("span", "gchat-option-label", (idx + 1) + ". " + (opt.label || opt.value)));
        if (opt.description) lbl.appendChild(el("span", "gchat-option-desc", opt.description));
        lbl.addEventListener("dblclick", function () {
          if (!opt.disabled && !isReadOnlyState(getState())) {
            r.checked = true;
            if (rec.customInput) rec.customInput.value = "";
            respondWithLock(getCtx(), rec, { action: "submit_text", text: opt.value });
          }
        });
        optWrap.appendChild(lbl);
        rec.radioInputs.push(r);
      })(opts[i], i);
    }
    rec.bodyEl.appendChild(optWrap);

    if (entry.allow_free_text) {
      var cl = el("label", "", "Type your own answer:");
      var cid = "gchat-clarify-custom-" + entry.request_id;
      cl.setAttribute("for", cid);
      var ci = el("input", "gchat-field");
      ci.setAttribute("type", "text");
      ci.setAttribute("id", cid);
      ci.setAttribute("aria-label", "Type your own answer");
      ci.setAttribute("autocomplete", "off");
      ci.addEventListener("input", function () {
        if (ci.value) {
          for (var k = 0; k < rec.radioInputs.length; k++) rec.radioInputs[k].checked = false;
        }
      });
      ci.addEventListener("keydown", function (ev) {
        if (ev.key === "Enter" && !ev.isComposing && ev.keyCode !== 229) {
          ev.preventDefault();
          ev.stopPropagation();
          submitClarifyModal(getCtx(), rec);
        }
      });
      rec.customInput = ci;
      rec.bodyEl.appendChild(cl);
      rec.bodyEl.appendChild(ci);
    }

    var footerBtns = [];
    if (entry.required) {
      if (entry.allow_cancel) {
        var cancelB = btn("Cancel", "gchat-btn", "Cancel question");
        cancelB.addEventListener("click", function () {
          respondWithLock(getCtx(), rec, { action: "cancel" });
        });
        rec.footEl.appendChild(cancelB);
        footerBtns.push(cancelB);
      } else {
        rec.bodyEl.appendChild(el("p", "gchat-modal-hint", "This decision is required to continue."));
      }
    } else {
      var skipB = btn("Skip", "gchat-btn", "Skip question");
      skipB.addEventListener("click", function () {
        // Canonical §9.4 non-required clarify Skip: submit_text with text "".
        respondWithLock(getCtx(), rec, { action: "submit_text", text: "" });
      });
      rec.footEl.appendChild(skipB);
      footerBtns.push(skipB);
    }
    var subB = btn("Submit answer", "gchat-btn gchat-btn-primary", "Submit answer");
    subB.addEventListener("click", function () { submitClarifyModal(getCtx(), rec); });
    rec.footEl.appendChild(subB);
    footerBtns.push(subB);

    var minB = btn("Minimize", "gchat-btn", "Minimize to dock");
    minB.addEventListener("click", function () { M.minimizeToDock(getCtx(), rec); });
    rec.footEl.appendChild(minB);

    var firstFocus = rec.filterInput || rec.radioInputs[0] || rec.customInput || subB;
    showDialog(rec, firstFocus);
  }

  function handleModalLocalKeydown(c, rec, ev) {
    if (ev.defaultPrevented) return;
    var entry = rec.entry;
    if (!entry || isReadOnlyState(getState())) return;
    if (entry.kind === "selector") {
      var opts = filteredOptions(rec);
      if (ev.key === "ArrowDown" && opts.length) {
        ev.preventDefault();
        rec.highlight = (rec.highlight + 1) % opts.length;
        updateSelectorHighlightOnly(rec);
      } else if (ev.key === "ArrowUp" && opts.length) {
        ev.preventDefault();
        rec.highlight = (rec.highlight - 1 + opts.length) % opts.length;
        updateSelectorHighlightOnly(rec);
      } else if (ev.key === "Enter" && !ev.shiftKey) {
        // Avoid double-handling clicks on buttons that natively fire click on Enter.
        var tag = ev.target && ev.target.tagName ? ev.target.tagName.toUpperCase() : "";
        if (tag !== "BUTTON") {
          ev.preventDefault();
          if (opts[rec.highlight]) selectOptionRow(c, rec, opts[rec.highlight]);
        }
      } else if ((ev.key === "+" || ev.key === "=") && !ev.ctrlKey && !ev.metaKey && !ev.altKey && entry.can_add) {
        var tag2 = ev.target && ev.target.tagName ? ev.target.tagName.toUpperCase() : "";
        if (tag2 !== "INPUT" && tag2 !== "TEXTAREA") {
          ev.preventDefault();
          respondWithLock(c, rec, { action: "add" });
        }
      }
    } else if (entry.kind === "clarify") {
      var tag3 = ev.target && ev.target.tagName ? ev.target.tagName.toUpperCase() : "";
      var inText = tag3 === "TEXTAREA" || (tag3 === "INPUT" && rec.customInput === ev.target);
      if (!inText && ev.key && ev.key.length === 1 && ev.key >= "1" && ev.key <= "6" && !ev.ctrlKey && !ev.metaKey && !ev.altKey) {
        var idx = parseInt(ev.key, 10) - 1;
        var ropts = entry.options || [];
        if (ropts[idx] && !ropts[idx].disabled && rec.radioInputs[idx]) {
          ev.preventDefault();
          rec.radioInputs[idx].checked = true;
          if (rec.customInput) rec.customInput.value = "";
          if (c && c.announcePolite) c.announcePolite("Selected " + (ropts[idx].label || ropts[idx].value));
        }
      }
    }
  }

  function buildPagerOrPtyModal(rec) {
    var entry = rec.entry;
    var pre = el("pre", "gchat-tool-pre");
    pre.textContent = entry.body || "";
    rec.bodyEl.appendChild(pre);
    rec.ptyPre = pre;

    if (entry.kind === "pager") {
      rec.pagerOffset = 0;
      loadPagerPage(rec, 0);
      var moreB = btn("Next page", "gchat-btn", "Load next pager page");
      moreB.addEventListener("click", function () {
        loadPagerPage(rec, rec.pagerOffset || 0);
      });
      rec.footEl.appendChild(moreB);
    } else {
      var copyB = btn("Copy output", "gchat-btn", "Copy output");
      copyB.addEventListener("click", function () {
        var t = pre.textContent || "";
        if (window.navigator && window.navigator.clipboard && window.navigator.clipboard.writeText) {
          try { window.navigator.clipboard.writeText(t); } catch (e) { /* ignore */ }
        }
      });
      rec.footEl.appendChild(copyB);
    }
    var closeB = btn("Close", "gchat-btn gchat-btn-primary", "Close view");
    closeB.addEventListener("click", function () {
      // pager/pty close via interaction.respond cancel when allowed (server closes scope).
      if (entry.allow_cancel && !isReadOnlyState(getState())) {
        respondWithLock(getCtx(), rec, { action: "cancel" });
      } else {
        M.closeDialogProgrammatic(rec.dlg);
      }
    });
    rec.footEl.appendChild(closeB);
    showDialog(rec, closeB);
  }

  function loadPagerPage(rec, offset) {
    var c = getCtx();
    if (!c || typeof G._requestJSON !== "function") return;
    var reqId = rec.requestId;
    var url = c.apiURL("/chat/pager/" + encodeURIComponent(reqId) + "?offset=" + offset + "&limit=200");
    G._requestJSON(url, { method: "GET" }).then(function (res) {
      if (rec.closedHandled) return;
      if (res && res.ok && res.data && Array.isArray(res.data.lines)) {
        rec.pagerOffset = typeof res.data.next_offset === "number" ? res.data.next_offset :
          ((rec.pagerOffset || 0) + (res.data.lines.length || 0));
        rec.ptyPre.textContent = res.data.lines.join("\n");
      }
    }, function () { /* leave current body */ });
  }

  function updateSelectorInPlace(rec, iv, mode) {
    rec.entry = iv;
    syncSelectorChrome(rec, iv);
    if (mode === "set") {
      rec.filter = "";
      if (rec.filterInput) rec.filterInput.value = "";
      renderSelectorOptions(rec, false);
    } else {
      renderSelectorOptions(rec, true);
    }
  }

  function updateOpenRecord(rec, iv, mode) {
    if (!rec || rec.closedHandled) return;
    rec.entry = iv;
    if (rec.kind === "selector" && iv.kind === "selector" && rec.optionListEl) {
      updateSelectorInPlace(rec, iv, mode);
      applyReadOnlyToBrokerRec(rec);
      return;
    }
    // For forms other than selector, preserve typed input values unless mode === "set".
    if (mode !== "set" && rec.kind === "prompt" && rec.fieldEl) {
      rec.entry = iv;
      applyReadOnlyToBrokerRec(rec);
      return;
    }
    if (rec.kind !== iv.kind) {
      M.closeDialogProgrammatic(rec.dlg);
      M.openInteraction(getCtx(), iv, { mode: mode });
    }
  }

  function applyReadOnlyToBrokerRec(rec) {
    if (!rec || rec.closedHandled || !rec.dlg) return;
    var st = getState();
    var ro = isReadOnlyState(st);
    if (ro) {
      if (!rec.roBanner) {
        rec.roBanner = el("p", "gchat-banner gchat-banner-warning", "Cannot answer in read-only mode");
        rec.dlg.insertBefore(rec.roBanner, rec.bodyEl || null);
      }
      applyPendingLock(rec, true);
      // Keep Close X locally usable for read-only dismissal.
      if (rec.closeXBtn) {
        rec.closeXBtn.disabled = false;
        rec.closeXBtn.removeAttribute("aria-disabled");
      }
    } else {
      if (rec.roBanner && rec.roBanner.parentNode) rec.roBanner.parentNode.removeChild(rec.roBanner);
      rec.roBanner = null;
      applyPendingLock(rec, false);
    }
  }

  M.openInteraction = function (c, iv, opts) {
    c = getCtx(c);
    if (!iv || typeof iv.request_id !== "string" || !iv.request_id) return null;
    if (iv.kind === "composer_prompt") {
      M.reconcile(c);
      return null;
    }
    var st = getState();
    if (!scopeVisible(iv, st ? st.clientId : "")) return null;

    delete locallyClosedBroker[iv.request_id];
    var existing = findRecByRequest(iv.request_id);
    if (existing) {
      updateOpenRecord(existing, iv, (opts && opts.mode) || "update");
      return existing;
    }

    // Swap any other open broker dialog to the dock before opening a different one.
    var top = M.topOpenRecord();
    if (top && top.isBroker && top.requestId !== iv.request_id) {
      top.suppressFocusRestore = true;
      minimizedRequests[top.requestId] = true; // park swapped-out prompt in dock instead of re-opening
      M.closeDialogProgrammatic(top.dlg);
    }

    var mode = (opts && opts.mode) || "update";
    var titleText = cleanPlain(iv.title || defaultTitleForKind(iv.kind), 300);
    var showCloseX = iv.allow_cancel !== false && iv.kind !== "pager" && iv.kind !== "pty";
    var rec = {
      id: recSeq++,
      kind: iv.kind,
      entry: iv,
      requestId: iv.request_id,
      isBroker: true,
      isViewModal: false,
      isLocal: false,
      modalId: "",
      opener: doc().activeElement || doc().getElementById("gchat-input"),
      pendingAction: null,
      cancelRequested: false,
      filter: "",
      highlight: 0,
      closedHandled: false,
      userDismissed: false,
      suppressFocusRestore: false
    };
    createDialogShell(rec, titleText, showCloseX);
    if (iv.variant) {
      var modalHead = rec.dlg.querySelector(".gchat-modal-head");
      if (modalHead) {
        var safeVariant = String(iv.variant).replace(/[^a-z0-9_-]/gi, "");
        modalHead.classList.add("gchat-modal-head-" + safeVariant);
      }
    }

    switch (iv.kind) {
      case "selector": buildSelectorModal(rec); break;
      case "confirm": buildConfirmModal(rec); break;
      case "confirm_multi": buildConfirmMultiModal(rec); break;
      case "prompt": buildPromptModal(rec); break;
      case "clarify": buildClarifyModal(rec); break;
      case "pager":
      case "pty": buildPagerOrPtyModal(rec); break;
      default: buildConfirmModal(rec); break;
    }
    if (iv.allow_cancel === false && rec.closeXBtn) {
      rec.closeXBtn.disabled = true;
      rec.closeXBtn.hidden = true;
    }
    applyReadOnlyToBrokerRec(rec);
    delete minimizedRequests[iv.request_id];
    return rec;
  };

  function defaultTitleForKind(kind) {
    switch (kind) {
      case "selector": return "Select an option";
      case "confirm": return "Confirm";
      case "confirm_multi": return "Confirm selection";
      case "prompt": return "Input requested";
      case "clarify": return "Clarifications needed";
      case "pager": return "Pager";
      case "pty": return "Terminal output";
      default: return "Prompt";
    }
  }

  function pruneClosedTracking(st) {
    if (!st || !st.pendingInteractions) return;
    for (var k in locallyClosedBroker) {
      if (Object.prototype.hasOwnProperty.call(locallyClosedBroker, k) && !st.pendingInteractions.has(k)) {
        delete locallyClosedBroker[k];
      }
    }
    for (var c in locallyCancelledComposer) {
      if (Object.prototype.hasOwnProperty.call(locallyCancelledComposer, c) && !st.pendingInteractions.has(c)) {
        delete locallyCancelledComposer[c];
      }
    }
  }

  function markBrokerLocallyClosed(rec) {
    if (!rec || !rec.isBroker || !rec.requestId) return;
    var st = getState();
    var iv = st && st.pendingInteractions ? st.pendingInteractions.get(rec.requestId) : null;
    locallyClosedBroker[rec.requestId] = (iv && iv.version) || (rec.entry && rec.entry.version) || 1;
    delete minimizedRequests[rec.requestId];
  }

  function isBrokerLocallyClosed(iv) {
    if (!iv || !iv.request_id) return false;
    var rid = iv.request_id;
    if (!Object.prototype.hasOwnProperty.call(locallyClosedBroker, rid)) return false;
    if ((iv.version || 1) > locallyClosedBroker[rid]) {
      delete locallyClosedBroker[rid]; // server bumped version: new content supersedes local close
      return false;
    }
    return true;
  }

  function isComposerLocallyCancelled(iv) {
    if (!iv || !iv.request_id) return false;
    var rid = iv.request_id;
    if (!Object.prototype.hasOwnProperty.call(locallyCancelledComposer, rid)) return false;
    if ((iv.version || 1) > locallyCancelledComposer[rid]) {
      delete locallyCancelledComposer[rid]; // server bumped version: prompt re-issued
      return false;
    }
    return true;
  }

  M.minimizeToDock = function (c, recOrDlg) {
    var rec = recOrDlg && recOrDlg.dlg ? recOrDlg : (recOrDlg ? findRecByDialog(recOrDlg) : M.topOpenRecord());
    if (!rec || !rec.isBroker) return;
    if (rec.requestId) minimizedRequests[rec.requestId] = true;
    rec.suppressFocusRestore = false;
    M.closeDialogProgrammatic(rec.dlg);
    if (c && typeof c.requestModalRender === "function") c.requestModalRender();
    else if (c && typeof c.requestRender === "function") c.requestRender();
  };

  M.requestClose = function (c, recOrDlg, cause) {
    c = getCtx(c);
    var rec = null;
    if (recOrDlg && recOrDlg.dlg) rec = recOrDlg;
    else if (recOrDlg) rec = findRecByDialog(recOrDlg);
    else rec = M.topOpenRecord();
    if (!rec || rec.closedHandled) return false;

    // View-only ui.modal and purely local modals close locally.
    if (!rec.isBroker) {
      M.closeDialogProgrammatic(rec.dlg, { userDismissed: true });
      return true;
    }

    var st = getState();
    var entry = (st && st.pendingInteractions && st.pendingInteractions.get(rec.requestId)) || rec.entry || {};
    if (isReadOnlyState(st)) {
      M.minimizeToDock(c, rec); // dismiss locally into dock card; never re-open automatically
      return true;
    }
    if (entry.allow_cancel === false) {
      setInlineError(rec, "This decision is required to continue.");
      return false;
    }
    if (rec.cancelRequested) return false; // single requestClose in flight
    rec.cancelRequested = true;
    var aid = respondWithLock(c, rec, { action: "cancel" });
    if (!aid) {
      rec.cancelRequested = false;
      rec.pendingAction = null;
      applyPendingLock(rec, false);
      applyReadOnlyToBrokerRec(rec);
      return false;
    }
    return true;
  };

  M.requestCloseTop = function (c) {
    var top = M.topOpenRecord();
    if (!top) return false;
    return M.requestClose(getCtx(c), top, "escape");
  };

  M.closeAllBrokerDialogs = function (opts) {
    var snapshot = openRecords.slice();
    for (var i = 0; i < snapshot.length; i++) {
      var r = snapshot[i];
      if (r.isBroker) {
        r.suppressFocusRestore = !!(opts && opts.suppressFocusRestore);
        M.closeDialogProgrammatic(r.dlg);
      }
    }
    if (opts && opts.clearSecretsOnly) clearSensitiveInTree(doc().body);
  };

  M.closeAllDialogs = function () {
    var snapshot = openRecords.slice();
    for (var i = 0; i < snapshot.length; i++) {
      M.closeDialogProgrammatic(snapshot[i].dlg);
    }
  };

  // View-only ui.modal rendering.
  M.openViewModal = function (c, m) {
    c = getCtx(c);
    if (!m || typeof m !== "object") return null;
    if (typeof m.modal_id !== "string" || !MODAL_ID_RE.test(m.modal_id)) return null;
    var st = getState();
    var dismissed = st && Array.isArray(st.dismissedModals) ? st.dismissedModals : loadDismissedModals();
    if (dismissed.indexOf(m.modal_id) >= 0) return null;

    var top = M.topOpenRecord();
    if (top) {
      // Queue behind any open modal without interrupting it.
      var q = getState() && getState().uiModalQueue;
      if (Array.isArray(q) && q.indexOf(m) < 0) {
        var already = false;
        for (var i = 0; i < q.length; i++) {
          if (q[i] && q[i].modal_id === m.modal_id) already = true;
        }
        if (!already && q.length < QUEUE_MAX) q.push(m);
      }
      return null;
    }

    var title = cleanPlain(m.title || "Output", 300);
    var rec = {
      id: recSeq++,
      kind: m.kind || "info",
      entry: null,
      requestId: "",
      isBroker: false,
      isViewModal: true,
      isLocal: false,
      modalId: m.modal_id,
      opener: doc().activeElement || doc().getElementById("gchat-input"),
      pendingAction: null,
      closedHandled: false,
      userDismissed: false,
      suppressFocusRestore: false
    };
    createDialogShell(rec, title, true);

    var contentWrap = el("div", "gchat-modal-content");
    var content = typeof m.content === "string" ? m.content : "";
    if (m.format === "markdown") {
      contentWrap.appendChild(G.md.renderMarkdown(content, doc()));
    } else {
      contentWrap.appendChild(el("pre", "gchat-pre", content));
    }
    rec.bodyEl.appendChild(contentWrap);

    var copyB = btn("Copy", "gchat-btn", "Copy modal content");
    copyB.addEventListener("click", function () {
      if (window.navigator && window.navigator.clipboard && window.navigator.clipboard.writeText) {
        try {
          var r = window.navigator.clipboard.writeText(content);
          if (r && typeof r.then === "function") {
            r.then(function () { if (c && c.announcePolite) c.announcePolite("Copied to clipboard"); }, function () {});
          } else if (c && c.announcePolite) {
            c.announcePolite("Copied to clipboard");
          }
        } catch (e) { /* ignore */ }
      }
    });
    var closeB = btn("Close", "gchat-btn gchat-btn-primary", "Close dialog");
    closeB.addEventListener("click", function () { M.requestClose(getCtx(), rec, "button"); });
    rec.footEl.appendChild(copyB);
    rec.footEl.appendChild(closeB);
    showDialog(rec, closeB);
    return rec;
  };

  M.enqueueViewModal = function (c, m) {
    var st = getState();
    if (!st) return false;
    return M.openViewModal(c, m) !== null;
  };

  // Local modals (never recorded in dismissedModals).
  M.openLocalConfirm = function (c, opts) {
    c = getCtx(c);
    opts = opts || {};
    var rec = {
      id: recSeq++,
      kind: "local_confirm",
      entry: null,
      requestId: "",
      isBroker: false,
      isViewModal: false,
      isLocal: true,
      modalId: "",
      opener: doc().activeElement || doc().getElementById("gchat-input"),
      pendingAction: null,
      closedHandled: false,
      userDismissed: false,
      suppressFocusRestore: false,
      confirmed: false,
      onClosed: opts.onCancel || null
    };
    createDialogShell(rec, cleanPlain(opts.title || "Please confirm", 300), true);
    rec.bodyEl.appendChild(el("p", "", cleanPlain(opts.body || "", 4096)));
    if (opts.hint) rec.bodyEl.appendChild(el("p", "gchat-modal-hint", cleanPlain(opts.hint, 1024)));

    var cancelB = btn(opts.cancelLabel || "Cancel", "gchat-btn", "Cancel");
    cancelB.addEventListener("click", function () {
      rec.onClosed = null;
      if (opts.onCancel) { try { opts.onCancel(); } catch (e) {} }
      M.closeDialogProgrammatic(rec.dlg);
    });
    var okB = btn(opts.confirmLabel || "Confirm", "gchat-btn gchat-btn-primary", opts.confirmLabel || "Confirm");
    okB.addEventListener("click", function () {
      if (rec.confirmed) return;
      rec.confirmed = true;
      rec.onClosed = null;
      M.closeDialogProgrammatic(rec.dlg);
      if (opts.onConfirm) {
        try { opts.onConfirm(); } catch (e) { /* ignore */ }
      }
    });
    rec.footEl.appendChild(cancelB);
    rec.footEl.appendChild(okB);
    showDialog(rec, okB);
    return rec;
  };

  function appendQuotaStatus(target, text) {
    // Rendered by the shared quota parser in chat-ui.js (G.ui) so the
    // dialog and the sidebar status area stay byte-identical.
    G.ui.quotaStatusFragment(target, text);
  }

  M.openModelDetails = function (c) {
    c = getCtx(c);
    var st = getState() || {};
    var model = st.model || {};
    var rec = {
      id: recSeq++, kind: "local_model_details", isBroker: false,
      isViewModal: false, isLocal: true, modalId: "",
      opener: doc().activeElement || doc().getElementById("gchat-model-summary"),
      closedHandled: false, userDismissed: false, suppressFocusRestore: false
    };
    createDialogShell(rec, model.label || model.model || "Model details", true);
    var status = st.status || {};
    var used = Number(status.context_tokens) || 0;
    var maximum = Number(status.context_max_tokens) || 0;
    var pct = maximum > 0 ? Math.round(Math.max(0, Math.min(used, maximum)) / maximum * 100) : 0;
    var rows = [
      ["Provider", model.provider || "Unknown"],
      ["Model", model.model || "Unknown"],
      ["Context window", Number(model.context_window) > 0 ? Number(model.context_window).toLocaleString() + " tokens" : "Not reported"],
      ["Context usage", pct + "% (" + used + " / " + (maximum > 0 ? maximum : "auto") + " tokens)"],
      ["Vision", model.vision ? "Supported" : "Not reported"]
    ];
    var list = el("dl", "gchat-model-details-list");
    for (var i = 0; i < rows.length; i++) {
      list.appendChild(el("dt", "", rows[i][0]));
      list.appendChild(el("dd", "", rows[i][1]));
    }
    rec.bodyEl.appendChild(list);
    var quotaSegments = Array.isArray(st.pluginSegments) ? st.pluginSegments.filter(function (segment) { return segment && /quota/i.test(String(segment.id || "")); }) : [];
    if (quotaSegments.length) {
      var quota = el("div", "gchat-model-quota");
      quota.setAttribute("aria-label", "Quota status");
      for (var q = 0; q < quotaSegments.length; q++) appendQuotaStatus(quota, quotaSegments[q].text || "");
      rec.bodyEl.insertBefore(quota, list);
      var head = rec.dlg.querySelector(".gchat-modal-head");
      if (head) {
        head.classList.add("gchat-modal-head-quota");
        var quotaSpan = quota.querySelector(".gchat-quota-value[data-quota-tone]");
        if (quotaSpan) head.setAttribute("data-quota-tone", quotaSpan.getAttribute("data-quota-tone"));
      }
    }
    var closeB = btn("Close", "gchat-btn gchat-btn-primary", "Close model details");
    closeB.addEventListener("click", function () { M.closeDialogProgrammatic(rec.dlg); });
    rec.footEl.appendChild(closeB);
    showDialog(rec, closeB);
    return rec;
  };

  // openModelPicker is the model/params picker behind the sidebar summary
  // button: provider header, "Models" heading with an inline search, the
  // model rows (name + capability badge + check on the selected model), and
  // an "Effort" section driving the thinking level. Selection goes through
  // the same model.select / thinking.set actions as the old dropdowns.
  M.openModelPicker = function (c) {
    c = getCtx(c);
    var top = M.topOpenRecord();
    if (top && top.isLocal && top.kind === "local_model_picker") {
      showDialog(top);
      return top;
    }
    var st = getState() || {};
    var model = st.model || {};
    var rec = {
      id: recSeq++, kind: "local_model_picker", isBroker: false,
      isViewModal: false, isLocal: true, modalId: "",
      opener: doc().activeElement || doc().getElementById("gchat-model-summary"),
      closedHandled: false, userDismissed: false, suppressFocusRestore: false,
      pickerSearch: "",
      // Staged selection: the pending model + level, applied only on confirm.
      // pickerDirty marks user-diverged staging; while clean, live model/level
      // changes from the server keep re-syncing the staged pick.
      pickerModel: { model: model.model || "", provider: model.provider || "", label: model.label || model.model || "" },
      pickerLevel: st.status && st.status.thinking_level ? String(st.status.thinking_level) : "",
      pickerConfirmed: false,
      pickerDirty: false
    };
    createDialogShell(rec, pickerTitle(rec), true);

    // Models heading + search field.
    var searchRow = el("div", "gchat-picker-searchrow");
    searchRow.appendChild(el("span", "gchat-picker-heading", "Models"));
    var searchWrap = el("div", "gchat-picker-searchwrap");
    var search = el("input", "gchat-picker-search");
    search.setAttribute("id", "gchat-picker-search");
    search.setAttribute("type", "search");
    search.setAttribute("placeholder", "Search models...");
    search.setAttribute("aria-label", "Search models");
    search.setAttribute("autocomplete", "off");
    search.addEventListener("input", function () {
      rec.pickerSearch = search.value || "";
      renderPickerList(rec);
    });
    searchWrap.appendChild(search);
    searchRow.appendChild(searchWrap);
    rec.bodyEl.appendChild(searchRow);

    var list = el("div", "gchat-picker-list");
    list.setAttribute("id", "gchat-picker-list");
    list.setAttribute("role", "listbox");
    list.setAttribute("aria-label", "Models");
    rec.bodyEl.appendChild(list);

    // Effort heading + discrete slider over the authoritative levels.
    var effort = el("div", "gchat-picker-effort");
    effort.setAttribute("id", "gchat-picker-effort");
    var effortHead = el("div", "gchat-picker-effort-head");
    effortHead.appendChild(el("span", "gchat-picker-heading", "Effort"));
    var effortVal = el("span", "gchat-picker-effort-value");
    effortVal.setAttribute("id", "gchat-picker-effort-value");
    effortHead.appendChild(effortVal);
    effort.appendChild(effortHead);
    var sliderWrap = el("div", "gchat-picker-slider");
    sliderWrap.setAttribute("id", "gchat-picker-slider");
    var slider = el("input", "gchat-picker-range");
    slider.setAttribute("id", "gchat-picker-range");
    slider.setAttribute("type", "range");
    slider.addEventListener("input", function () {
      var levels = pickerLevels(getState());
      var idx = Number(slider.value) || 0;
      var lv = levels[idx];
      if (lv) {
        rec.pickerLevel = lv;
        rec.pickerDirty = true;
        effortVal.textContent = lv;
        markPickerTicks(rec);
      }
      paintPickerSlider(rec);
    });
    slider.addEventListener("change", function () {
      var levels = pickerLevels(getState());
      var lv = levels[Number(slider.value) || 0];
      if (lv) {
        rec.pickerLevel = lv;
        rec.pickerDirty = true;
        effortVal.textContent = lv;
        markPickerTicks(rec);
      }
    });
    sliderWrap.appendChild(slider);
    var ticks = el("div", "gchat-picker-ticks");
    ticks.setAttribute("id", "gchat-picker-ticks");
    sliderWrap.appendChild(ticks);
    effort.appendChild(sliderWrap);
    rec.bodyEl.appendChild(effort);

    rec.pickerSlider = slider;
    rec.pickerEffortValue = effortVal;
    rec.renderList = function () { renderPickerList(rec); };

    // Footer: staged-selection controls — ✕ discards, ✓ applies on close.
    var cancelB = iconBtn("x", "gchat-icon-btn gchat-picker-cancel", "Discard changes and close");
    cancelB.addEventListener("click", function () { M.closeDialogProgrammatic(rec.dlg); });
    rec.footEl.appendChild(cancelB);
    var confirmB = btn("", "gchat-btn gchat-btn-primary gchat-picker-confirm", "Apply selected model and effort");
    confirmB.setAttribute("aria-label", "Apply selected model and effort");
    confirmB.setAttribute("title", "Apply selected model and effort");
    if (G.ui && G.ui.svgIcon) confirmB.appendChild(G.ui.svgIcon("check"));
    confirmB.addEventListener("click", function () {
      rec.pickerConfirmed = true;
      M.closeDialogProgrammatic(rec.dlg);
    });
    rec.footEl.appendChild(confirmB);

    // Any close path (confirm ✓, cancel ✕, Esc, backdrop) funnels through
    // onClosed: a confirmed close applies the staged selection, any other
    // close discards it.
    rec.onClosed = function () {
      if (!rec.pickerConfirmed) return;
      applyPickerSelection(rec);
    };

    renderPickerList(rec);
    renderPickerEffort(rec);
    showDialog(rec, search);
    return rec;
  };

  // pickerTitle renders the dialog title from the STAGED selection: the
  // title follows the pending provider · model pick while browsing.
  function pickerTitle(rec) {
    var m = rec.pickerModel || {};
    return (m.provider || "Provider") + " · " + (m.label || m.model || "model");
  }

  // applyPickerSelection sends the staged model and thinking level, skipping
  // actions that would not change anything.
  function applyPickerSelection(rec) {
    if (G.ui && G.ui.effectiveReadOnly && G.ui.effectiveReadOnly()) return;
    if (!ctxRef || !ctxRef.sendAction) return;
    var st = getState() || {};
    var cur = st.model || {};
    var m = rec.pickerModel || {};
    if (m.model && (m.model !== cur.model || (m.provider || "") !== (cur.provider || ""))) {
      ctxRef.sendAction("model.select", { model: m.model, provider: m.provider || "" });
    }
    var curLevel = st.status && st.status.thinking_level ? String(st.status.thinking_level) : "";
    if (rec.pickerLevel && rec.pickerLevel !== curLevel) {
      ctxRef.sendAction("thinking.set", { level: rec.pickerLevel });
    }
  }

  // markPickerTicks highlights the tick whose level matches the staged pick.
  function markPickerTicks(rec) {
    if (!rec || !rec.dlg) return;
    var ticks = rec.dlg.querySelectorAll("#gchat-picker-ticks .gchat-picker-tick");
    var levels = pickerLevels(getState());
    for (var i = 0; i < ticks.length; i++) {
      if (levels[i] === rec.pickerLevel) ticks[i].classList.add("is-active");
      else ticks[i].classList.remove("is-active");
    }
  }

  // pickerLevels is the authoritative thinking-level list for the picker: the
  // state catalogue, with the live level inserted when it is missing.
  function pickerLevels(st) {
    var cur = st && st.status && st.status.thinking_level ? String(st.status.thinking_level) : "";
    var levels = Array.isArray(st && st.thinkingLevels) ? st.thinkingLevels.slice() : [];
    if (cur && levels.indexOf(cur) < 0) levels.unshift(cur);
    if (!levels.length) levels = cur ? [cur] : ["off"];
    return levels;
  }

  // renderPickerList draws the searchable model rows: label + provider for
  // disambiguation, capability badges, and a check on the STAGED model.
  // Clicking a row only stages the pick (and retitles the dialog); the ✓
  // confirm button sends model.select.
  function renderPickerList(rec) {
    if (!rec || !rec.dlg || !rec.dlg.isConnected) return;
    var list = rec.dlg.querySelector("#gchat-picker-list");
    if (!list) return;
    while (list.firstChild) list.removeChild(list.firstChild);
    var q = String(rec.pickerSearch || "").trim().toLowerCase();
    var models = Array.isArray(getState() && getState().availableModels) ? getState().availableModels : [];
    var staged = rec.pickerModel || {};
    var shown = 0;
    for (var i = 0; i < models.length; i++) {
      var m = models[i] || {};
      var label = String(m.label || m.model || "");
      var provider = String(m.provider || "");
      if (q && (label + " " + String(m.model || "") + " " + provider).toLowerCase().indexOf(q) < 0) continue;
      (function (opt) {
        var active = opt.model === staged.model && (!staged.provider || !opt.provider || opt.provider === staged.provider);
        var row = el("button", "gchat-picker-item" + (active ? " is-active" : ""));
        row.setAttribute("type", "button");
        row.setAttribute("role", "option");
        row.setAttribute("aria-selected", active ? "true" : "false");
        row.setAttribute("data-model", opt.model || "");
        if (opt.provider) row.setAttribute("data-provider", opt.provider);
        var nameWrap = el("span", "gchat-picker-item-name");
        nameWrap.textContent = label;
        row.appendChild(nameWrap);
        if (opt.provider) row.appendChild(el("span", "gchat-picker-item-provider", opt.provider));
        if (opt.vision) row.appendChild(el("span", "gchat-picker-badge", "Vision"));
        if (opt.context_window > 0) {
          row.appendChild(el("span", "gchat-picker-ctx", Math.round(opt.context_window / 1000) + "K"));
        }
        if (active) {
          var check = el("span", "gchat-picker-check", "✓");
          check.setAttribute("aria-hidden", "true");
          row.appendChild(check);
        }
        row.addEventListener("click", function () {
          if (G.ui && G.ui.effectiveReadOnly && G.ui.effectiveReadOnly()) return;
          rec.pickerModel = { model: opt.model || "", provider: opt.provider || "", label: String(opt.label || opt.model || "") };
          rec.pickerDirty = true;
          if (rec.titleEl) rec.titleEl.textContent = pickerTitle(rec);
          renderPickerList(rec);
        });
        list.appendChild(row);
        shown++;
      })(m);
    }
    if (!shown) list.appendChild(el("div", "gchat-picker-empty", "No models match"));
  }

  // renderPickerEffort syncs the effort slider with the state's level list:
  // discrete positions, filled portion painted green→blue, current value readout.
  function renderPickerEffort(rec) {
    if (!rec || !rec.dlg || !rec.dlg.isConnected || !rec.pickerSlider) return;
    var st = getState() || {};
    var levels = pickerLevels(st);
    var cur = rec.pickerLevel || (st.status && st.status.thinking_level ? String(st.status.thinking_level) : "");
    if (cur && !rec.pickerLevel) rec.pickerLevel = cur;
    var idx = levels.indexOf(cur);
    if (idx < 0) idx = 0;
    rec.pickerSlider.min = "0";
    rec.pickerSlider.max = String(Math.max(levels.length - 1, 0));
    rec.pickerSlider.step = "1";
    rec.pickerSlider.value = String(idx);
    var ticks = rec.dlg.querySelector("#gchat-picker-ticks");
    if (ticks) {
      while (ticks.firstChild) ticks.removeChild(ticks.firstChild);
      for (var i = 0; i < levels.length; i++) {
        ticks.appendChild(el("span", "gchat-picker-tick", levels[i]));
      }
    }
    if (rec.pickerEffortValue) rec.pickerEffortValue.textContent = cur || levels[0] || "—";
    markPickerTicks(rec);
    paintPickerSlider(rec);
  }
  // refreshModelPicker repaints the open picker's list and effort slider
  // when state (catalogue, level) changes while the dialog is open. While the
  // user has not diverged (pickerDirty false), live model/level changes keep
  // re-syncing the staged pick; once the user staged their own, it stands.
  M.refreshModelPicker = function () {
    var top = M.topOpenRecord();
    if (top && top.isLocal && top.kind === "local_model_picker") {
      if (!top.pickerDirty) {
        var st = getState() || {};
        var m = st.model || {};
        top.pickerModel = { model: m.model || "", provider: m.provider || "", label: m.label || m.model || "" };
        top.pickerLevel = st.status && st.status.thinking_level ? String(st.status.thinking_level) : "";
        if (top.titleEl) top.titleEl.textContent = pickerTitle(top);
      }
      if (top.renderList) top.renderList();
      renderPickerEffort(top);
    }
  };

  // paintPickerSlider sets the filled-track gradient width from the value.
  function paintPickerSlider(rec) {
    if (!rec || !rec.dlg || !rec.dlg.isConnected || !rec.pickerSlider) return;
    var slider = rec.pickerSlider;
    var maxV = Number(slider.max) || 0;
    var pct = maxV > 0 ? (Number(slider.value) || 0) / maxV : 0;
    var wrap = rec.dlg.querySelector("#gchat-picker-slider");
    if (!wrap) return;
    var wrapStyle = wrap.style;
    if (wrapStyle && typeof wrapStyle.setProperty === "function") {
      wrapStyle.setProperty("--gchat-picker-fill", Math.round(pct * 100) + "%");
    }
  }

  M.openShortcuts = function (c) {
    c = getCtx(c);
    var top = M.topOpenRecord();
    if (top && top.isLocal && top.kind === "local_shortcuts") {
      showDialog(top);
      return top;
    }
    var rec = {
      id: recSeq++,
      kind: "local_shortcuts",
      isBroker: false,
      isViewModal: false,
      isLocal: true,
      modalId: "",
      opener: doc().activeElement || doc().getElementById("gchat-input"),
      closedHandled: false,
      userDismissed: false,
      suppressFocusRestore: false
    };
    createDialogShell(rec, "Keyboard shortcuts", true);
    var rows = [
      "Ctrl+Shift+O — New session",
      "Ctrl+. or Ctrl+Space — Complete command or file",
      "/ — Focus composer with slash completion",
      "? — Show keyboard shortcuts",
      "Esc — Close popup/dialog or cancel prompt banner; stop turn only from focused composer",
      "Alt+K — Command palette",
      "Ctrl+\\ — Toggle sidebar",
      "Alt+C — Copy last assistant message",
      "Alt+Shift+C — Copy last code block",
      "Alt+D — Toggle dark/light theme",
      "Alt+ArrowUp / Alt+ArrowDown — Recall prompt history"
    ];
    var ul = el("div", "gchat-shortcut-list");
    for (var i = 0; i < rows.length; i++) ul.appendChild(el("p", "", rows[i]));
    rec.bodyEl.appendChild(ul);
    var closeB = btn("Close", "gchat-btn gchat-btn-primary", "Close shortcuts");
    closeB.addEventListener("click", function () { M.closeDialogProgrammatic(rec.dlg); });
    rec.footEl.appendChild(closeB);
    showDialog(rec, closeB);
    return rec;
  };

  M.openDiagnostics = function (c) {
    c = getCtx(c);
    var st = getState() || {};
    var rec = {
      id: recSeq++,
      kind: "local_diagnostics",
      isBroker: false,
      isViewModal: false,
      isLocal: true,
      modalId: "",
      opener: doc().activeElement || doc().getElementById("gchat-input"),
      closedHandled: false,
      userDismissed: false,
      suppressFocusRestore: false
    };
    createDialogShell(rec, "Diagnostics", true);
    var pre = el("pre", "gchat-pre");
    function renderDiag() {
      var s = getState() || {};
      var diagRows = Array.isArray(s.diagnostics) ? s.diagnostics.slice(-20) : [];
      var summary = {
        sessionId: s.sessionId || "",
        epoch: s.epoch || "",
        lastSeq: s.lastSeq || 0,
        snapshotLoaded: !!s.snapshotLoaded,
        role: s.role || "",
        effectiveReadOnly: isReadOnlyState(s),
        hasClientToken: typeof s.clientToken === "string" && s.clientToken.length > 0,
        outboxSize: s.outbox ? s.outbox.size : 0,
        pendingInteractions: s.pendingInteractions ? s.pendingInteractions.size : 0,
        unknownOps: s.unknownOps || 0,
        unknownOpNames: s.unknownOpNames || [],
        resyncAttempts: s.resyncAttempts || 0,
        gapBuffered: s.gapBuf ? s.gapBuf.size : 0,
        fatalCode: s.fatalCode || "",
        recentDiagnostics: diagRows.map(function (d) { return { t: d.t, code: d.code, seq: d.seq }; })
      };
      pre.textContent = JSON.stringify(summary, null, 2);
    }
    renderDiag();
    rec.bodyEl.appendChild(pre);

    var pingB = btn("Ping", "gchat-btn", "Send ping");
    pingB.addEventListener("click", function () {
      if (c && c.sendAction) {
        c.sendAction("ping", { client_time_ms: G._clock.now() });
        pingB.textContent = "Ping sent";
      }
    });
    var refreshB = btn("Refresh", "gchat-btn", "Refresh diagnostics");
    refreshB.addEventListener("click", renderDiag);
    var closeB = btn("Close", "gchat-btn gchat-btn-primary", "Close diagnostics");
    closeB.addEventListener("click", function () { M.closeDialogProgrammatic(rec.dlg); });
    rec.footEl.appendChild(pingB);
    rec.footEl.appendChild(refreshB);
    rec.footEl.appendChild(closeB);
    showDialog(rec, refreshB);
    return rec;
  };

  M.openCommandPalette = function (c) {
    c = getCtx(c);
    var rec = {
      id: recSeq++,
      kind: "local_palette",
      isBroker: false,
      isViewModal: false,
      isLocal: true,
      modalId: "",
      opener: doc().activeElement || doc().getElementById("gchat-input"),
      closedHandled: false,
      userDismissed: false,
      suppressFocusRestore: false
    };
    createDialogShell(rec, "Run command", true);

    var input = el("input", "gchat-field");
    input.setAttribute("type", "search");
    input.setAttribute("aria-label", "Filter commands");
    input.setAttribute("placeholder", "Type command name…");
    input.setAttribute("autocomplete", "off");
    rec.bodyEl.appendChild(input);

    var list = el("ul", "gchat-option-list");
    list.setAttribute("role", "listbox");
    list.setAttribute("aria-label", "Matching commands");
    rec.bodyEl.appendChild(list);

    var hint = el("p", "gchat-modal-hint", "Review and press Enter to run");
    rec.bodyEl.appendChild(hint);

    var paletteSeq = 0;
    var timerId = null;
    var items = [];

    function insertChoice(value) {
      if (G.ui && typeof G.ui.insertCommandFromPalette === "function") {
        G.ui.insertCommandFromPalette(getCtx(), value);
      }
      M.closeDialogProgrammatic(rec.dlg);
    }

    function renderPaletteItems() {
      clearNode(list);
      for (var i = 0; i < items.length; i++) {
        (function (it) {
          var li = el("li", "gchat-complete-item");
          li.setAttribute("role", "option");
          li.setAttribute("aria-selected", "false");
          var disp = el("span", "gchat-option-label", it.display || it.value || "");
          li.appendChild(disp);
          if (it.description) li.appendChild(el("span", "gchat-complete-desc", it.description));
          li.addEventListener("mousedown", function (ev) { if (ev && ev.preventDefault) ev.preventDefault(); });
          li.addEventListener("click", function () { insertChoice(it.value || ""); });
          list.appendChild(li);
        })(items[i]);
      }
      // Plugin hotkeys section (explicit buttons only).
      var st = getState() || {};
      var hk = Array.isArray(st.pluginHotkeys) ? st.pluginHotkeys : [];
      if (hk.length) {
        list.appendChild(el("li", "gchat-comp-group", "Plugin hotkeys"));
        for (var j = 0; j < hk.length; j++) {
          (function (name) {
            var row = el("li", "gchat-complete-item");
            var pb = btn(name, "gchat-btn", "Plugin hotkey " + name);
            pb.disabled = isReadOnlyState(getState());
            pb.addEventListener("click", function () {
              if (c && c.sendAction && !isReadOnlyState(getState())) {
                c.sendAction("plugin.hotkey", { key_name: name });
              }
              M.closeDialogProgrammatic(rec.dlg);
            });
            row.appendChild(pb);
            list.appendChild(row);
          })(hk[j]);
        }
      }
    }

    function queryServer() {
      if (rec.closedHandled) return;
      var q = input.value || "";
      var text = "/" + q;
      var seq = ++paletteSeq;
      var st = getState() || {};
      var gen = st.completionGeneration || 0;
      var apiUrl = c && c.apiURL ? c.apiURL("/chat/complete") : "/chat/complete";
      if (typeof G._requestJSON !== "function") return;
      G._requestJSON(apiUrl, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ text: text, cursor_utf16: text.length, client_seq: seq, generation: gen })
      }).then(function (res) {
        if (rec.closedHandled) return;
        if (res && res.ok && res.data && Array.isArray(res.data.items) &&
            res.data.client_seq === seq && res.data.generation === (getState() || {}).completionGeneration) {
          items = res.data.items;
          renderPaletteItems();
        }
      }, function () {});
    }

    input.addEventListener("input", function () {
      if (timerId !== null) G._clock.clearTimeout(timerId);
      timerId = G._clock.setTimeout(function () {
        timerId = null;
        queryServer();
      }, 40);
    });
    input.addEventListener("keydown", function (ev) {
      if (ev.key === "Enter" && items.length) {
        ev.preventDefault();
        ev.stopPropagation();
        insertChoice(items[0].value || "");
      }
    });
    rec.onClosed = function () {
      if (timerId !== null) { G._clock.clearTimeout(timerId); timerId = null; }
    };
    showDialog(rec, input);
    queryServer();
    return rec;
  };

  // --- Tools palette (local modal) -----------------------------------------
  // A local, read-only-inspectable palette over the authoritative tool
  // catalogue. It never executes a tool and never flips a switch optimistically:
  // the checked state always comes from state.tools, which only an authoritative
  // tools.changed (or a snapshot) replaces.

  function openToolsRecord() {
    for (var i = openRecords.length - 1; i >= 0; i--) {
      var r = openRecords[i];
      if (!r.closedHandled && r.kind === "local_tools" && r.dlg && r.dlg.open !== false) return r;
    }
    return null;
  }

  function toolsQuery(rec) {
    var f = rec && rec.toolsEls ? rec.toolsEls.filter : null;
    return f && typeof f.value === "string" ? f.value.trim().toLowerCase() : "";
  }

  function toolMatchesQuery(tool, q) {
    if (!q) return true;
    var hay = String(tool.name || "") + " " + String(tool.label || "") + " " + String(tool.description || "");
    return hay.toLowerCase().indexOf(q) >= 0;
  }

  function toolSwitchLabel(tool) {
    var label = cleanPlain(tool.label || tool.name || "", 80);
    return label + " enabled";
  }

  function createToolRowSlot(rec, rawName, cleanName) {
    var li = el("li", "gchat-tool-row");
    li.setAttribute("data-tool-name", cleanName);
    var head = el("div", "gchat-tool-head");
    var labelSpan = el("span", "gchat-tool-label", "");
    head.appendChild(labelSpan);

    var sw = el("button", "gchat-switch");
    sw.setAttribute("type", "button");
    sw.setAttribute("role", "switch");
    sw.setAttribute("data-tool-switch", cleanName);
    sw.appendChild(el("span", "gchat-switch-knob"));
    sw.addEventListener("click", function () {
      requestToolToggle(rec, getCtx(), { name: rawName });
    });
    head.appendChild(sw);
    li.appendChild(head);

    var meta = el("div", "gchat-tool-meta");
    var availEl = el("span", "gchat-tool-avail", "");
    meta.appendChild(availEl);
    li.appendChild(meta);

    return {
      key: rawName, li: li, head: head, labelSpan: labelSpan, sw: sw,
      codeEl: null, descEl: null, metaEl: meta, availEl: availEl, gateEl: null, restartEl: null
    };
  }

  function syncSwitchDisabledState(sw, ro, st) {
    if (ro) {
      sw.disabled = true;
      setAttrIfChanged(sw, "aria-disabled", "true");
      setAttrIfChanged(sw, "title", readOnlyReason(st));
    } else {
      sw.disabled = false;
      sw.removeAttribute("aria-disabled");
      sw.removeAttribute("title");
    }
  }

  function syncToolMetaSlot(slot, tool) {
    setTextIfChanged(slot.availEl, tool.available === true ? "Available" : "Not available");
    placeAfter(slot.metaEl, slot.availEl, null);
    var prev = slot.availEl;
    if (tool.gate_reason) {
      if (!slot.gateEl) slot.gateEl = el("span", "gchat-tool-gate", "");
      setTextIfChanged(slot.gateEl, cleanPlain(tool.gate_reason, 240));
      placeAfter(slot.metaEl, slot.gateEl, prev);
      prev = slot.gateEl;
    } else {
      removeNode(slot.gateEl);
      slot.gateEl = null;
    }
    if (tool.restart_required === true) {
      if (!slot.restartEl) slot.restartEl = el("span", "gchat-tool-restart", "Restart required");
      placeAfter(slot.metaEl, slot.restartEl, prev);
    } else {
      removeNode(slot.restartEl);
      slot.restartEl = null;
    }
  }

  function syncToolRowSlot(rec, slot, tool) {
    var name = cleanPlain(tool.name, 80);
    var labelText = cleanPlain(tool.label || name, 80);
    var st = getState() || {};
    var rawKey = slot.key;
    if (rec.toolBusy[rawKey] || rec.toolBusy[name]) setAttrIfChanged(slot.li, "aria-busy", "true");
    else slot.li.removeAttribute("aria-busy");

    setTextIfChanged(slot.labelSpan, labelText);
    setAttrIfChanged(slot.sw, "aria-checked", tool.enabled === true ? "true" : "false");
    setAttrIfChanged(slot.sw, "aria-label", toolSwitchLabel(tool));
    syncSwitchDisabledState(slot.sw, isReadOnlyState(st), st);
    placeAfter(slot.li, slot.head, null);

    var prev = slot.head;
    if (name && name !== labelText) {
      if (!slot.codeEl) slot.codeEl = el("code", "gchat-tool-name", "");
      setTextIfChanged(slot.codeEl, name);
      placeAfter(slot.li, slot.codeEl, prev);
      prev = slot.codeEl;
    } else {
      removeNode(slot.codeEl);
      slot.codeEl = null;
    }
    if (tool.description) {
      if (!slot.descEl) slot.descEl = el("p", "gchat-tool-desc", "");
      setTextIfChanged(slot.descEl, cleanPlain(tool.description, 240));
      placeAfter(slot.li, slot.descEl, prev);
      prev = slot.descEl;
    } else {
      removeNode(slot.descEl);
      slot.descEl = null;
    }
    placeAfter(slot.li, slot.metaEl, prev);
    syncToolMetaSlot(slot, tool);
  }

  function renderToolRows(rec) {
    if (!rec || !rec.toolsEls) return;
    var list = rec.toolsEls.list;
    var countEl = rec.toolsEls.count;
    var savedScrollTop = list.scrollTop || 0;
    var focusSnap = captureFocusIn(list);
    var st = getState() || {};
    var tools = Array.isArray(st.tools) ? st.tools : [];
    var q = toolsQuery(rec);
    var pool = rec.toolRowPool || (rec.toolRowPool = Object.create(null));
    var catalogKeys = Object.create(null);
    for (var c = 0; c < tools.length; c++) {
      if (tools[c] && typeof tools[c].name === "string" && tools[c].name) catalogKeys[tools[c].name] = true;
    }
    var kept = Object.create(null);
    var orderedRows = [];
    var shown = 0;
    for (var i = 0; i < tools.length; i++) {
      var tool = tools[i];
      if (!tool || typeof tool.name !== "string" || !tool.name) continue;
      if (!toolMatchesQuery(tool, q) || kept[tool.name]) continue;
      kept[tool.name] = true;
      var slot = pool[tool.name];
      if (!slot) {
        slot = createToolRowSlot(rec, tool.name, cleanPlain(tool.name, 80));
        pool[tool.name] = slot;
      }
      syncToolRowSlot(rec, slot, tool);
      orderedRows.push(slot.li);
      shown++;
    }
    var prev = null;
    for (var j = 0; j < orderedRows.length; j++) {
      placeAfter(list, orderedRows[j], prev);
      prev = orderedRows[j];
    }
    for (var key in pool) {
      if (!catalogKeys[key]) {
        removeNode(pool[key].li);
        delete pool[key];
      } else if (!kept[key]) {
        // Detach non-matching filter rows from list but retain slot nodes so
        // clearing the filter reuses the same li and focused switch elements.
        removeNode(pool[key].li);
      }
    }
    if (!shown) {
      if (!rec.toolsEmptyEl) rec.toolsEmptyEl = el("li", "gchat-tool-empty", "No tools match");
      placeAfter(list, rec.toolsEmptyEl, prev);
    } else {
      removeNode(rec.toolsEmptyEl);
    }
    var total = tools.length;
    setTextIfChanged(countEl, q ? (shown + " of " + total + " tools") :
      (total === 1 ? "1 tool" : total + " tools"));
    list.scrollTop = savedScrollTop;
    restoreFocusInList(rec, list, focusSnap, rec.toolsEls.filter);
  }

  function clearInlineError(rec) {
    if (rec && rec.errorEl) rec.errorEl.textContent = "";
  }

  function requestToolToggle(rec, c, tool) {
    if (!rec || rec.closedHandled) return;
    var name = tool && typeof tool.name === "string" ? tool.name : "";
    if (!name || rec.toolBusy[name]) return;
    var st = getState();
    if (isReadOnlyState(st)) return;
    var ctx2 = c || getCtx(null);
    if (!ctx2 || typeof ctx2.sendAction !== "function") return;
    clearInlineError(rec);
    rec.toolBusy[name] = true;
    var liveTool = null;
    var tools = st && Array.isArray(st.tools) ? st.tools : [];
    for (var i = 0; i < tools.length; i++) {
      if (tools[i] && tools[i].name === name) { liveTool = tools[i]; break; }
    }
    var enabledNow = (liveTool || tool).enabled !== true;
    var id = ctx2.sendAction("tool.set", { name: name, enabled: enabledNow });
    if (!id) {
      delete rec.toolBusy[name];
      setInlineError(rec, "Could not send the change; the session is read-only");
    }
    renderToolRows(rec);
  }

  M.openTools = function (c) {
    c = getCtx(c);
    var existing = openToolsRecord();
    if (existing) {
      showDialog(existing, existing.toolsEls.filter);
      return existing;
    }
    var rec = {
      id: recSeq++,
      kind: "local_tools",
      isBroker: false,
      isViewModal: false,
      isLocal: true,
      modalId: "",
      opener: doc().activeElement || doc().getElementById("gchat-input"),
      closedHandled: false,
      userDismissed: false,
      suppressFocusRestore: false,
      ctx: c,
      toolBusy: Object.create(null),
      toolRowPool: Object.create(null),
      toolsEls: null
    };
    createDialogShell(rec, "Tools", true);

    var filter = el("input", "gchat-field");
    filter.setAttribute("type", "search");
    filter.setAttribute("id", "gchat-tools-filter");
    filter.setAttribute("aria-label", "Filter tools");
    filter.setAttribute("placeholder", "Filter tools…");
    filter.setAttribute("autocomplete", "off");
    rec.bodyEl.appendChild(filter);

    var countEl = el("p", "gchat-modal-hint gchat-tools-count");
    countEl.setAttribute("id", "gchat-tools-count");
    countEl.setAttribute("role", "status");
    countEl.setAttribute("aria-live", "polite");
    rec.bodyEl.appendChild(countEl);

    var list = el("ul", "gchat-tool-list");
    list.setAttribute("id", "gchat-tools-list");
    list.setAttribute("aria-label", "Configurable tools");
    rec.bodyEl.appendChild(list);

    rec.toolsEls = { filter: filter, count: countEl, list: list };
    filter.addEventListener("input", function () { renderToolRows(rec); });

    var closeB = btn("Close", "gchat-btn gchat-btn-primary", "Close tools");
    closeB.setAttribute("id", "gchat-tools-close");
    closeB.addEventListener("click", function () { M.requestClose(getCtx(), rec, "button"); });
    rec.footEl.appendChild(closeB);

    renderToolRows(rec);
    showDialog(rec, filter);
    return rec;
  };

  // refreshTools repaints the open Tools palette from authoritative state.
  M.refreshTools = function () {
    var rec = openToolsRecord();
    if (!rec) return false;
    renderToolRows(rec);
    return true;
  };

  // onToolSetAck resolves the per-row busy state for the tool.set action.
  // Returns true when the palette is open and therefore already surfaces
  // the failure inline (caller suppresses the duplicate toast).
  M.onToolSetAck = function (c, entry, data) {
    var rec = openToolsRecord();
    if (!rec) return false;
    var name = "";
    if (entry && entry.bodyObj && typeof entry.bodyObj.name === "string") name = entry.bodyObj.name;
    else if (entry && entry.bodyData && entry.bodyData.body && typeof entry.bodyData.body.name === "string") {
      name = entry.bodyData.body.name;
    }
    if (name) delete rec.toolBusy[name];
    if (data && data.ok === true) {
      clearInlineError(rec);
    } else {
      var msg = cleanPlain((data && data.message) || "Could not change the tool setting", 300);
      setInlineError(rec, msg || "Could not change the tool setting");
    }
    renderToolRows(rec);
    return true;
  };

  // Interaction ack handler: pendingAction lock, re-enable, error preserve, quiet close.
  M.onAck = function (c, entry, data) {
    c = getCtx(c);
    if (!entry || entry.kind !== "interaction.respond") return false;
    var requestId = null;
    var rec = null;
    if (entry.id && Object.prototype.hasOwnProperty.call(pendingInteractionByActionId, entry.id)) {
      requestId = pendingInteractionByActionId[entry.id];
      clearPendingForAction(entry.id);
      rec = findRecByRequest(requestId);
    }
    if (!rec) {
      var bodyReq = entry.bodyData && entry.bodyData.body ? entry.bodyData.body.request_id :
        (entry.env && entry.env.data && entry.env.data.body ? entry.env.data.body.request_id : "");
      if (bodyReq) {
        requestId = bodyReq;
        rec = findRecByRequest(bodyReq);
      }
    }
    if (rec && rec.pendingActionIds) {
      for (var i = 0; i < rec.pendingActionIds.length; i++) {
        if (entry.id) clearPendingForAction(rec.pendingActionIds[i]);
      }
    }

    var code = (data && data.code) ? String(data.code) : "";
    var ok = !!(data && data.ok === true);
    var result = data && data.result;

    if (ok) {
      if (rec) {
        rec.cancelRequested = false;
        rec.pendingAction = null;
        setInlineError(rec, "");
      }
      if (result && (result.open === true || result.resolved === false)) {
        if (rec) {
          applyPendingLock(rec, false);
          applyReadOnlyToBrokerRec(rec);
        }
        return true;
      }
      // Closing transition: close locally (fast path); server interaction.resolved is idempotent.
      if (rec) {
        clearAllPendingOnRec(rec);
        markBrokerLocallyClosed(rec);
        M.closeDialogProgrammatic(rec.dlg);
      }
      if (requestId) {
        clearDraft(requestId, false);
        if (M.activeComposerPromptRequestID === requestId) {
          var draftSaved = savedDraftBeforePrompt[requestId];
          // For composer_prompt, restoring draft on interaction.resolved handles it;
          // on submit ack the server restores draft via restore_draft event, not prompt input.
          if (requestId && draftSaved !== undefined) delete savedDraftBeforePrompt[requestId];
        }
      }
      return true;
    }

    // Failure acks (data.ok === false).
    if (code === "already_resolved") {
      if (rec) {
        clearAllPendingOnRec(rec);
        markBrokerLocallyClosed(rec);
        M.closeDialogProgrammatic(rec.dlg);
      }
      if (c && c.addToast) c.addToast("info", "Already answered", false);
      else if (c && c.announcePolite) c.announcePolite("Already answered");
      return true;
    }
    if (code === "interaction_expired") {
      if (rec) {
        clearAllPendingOnRec(rec);
        markBrokerLocallyClosed(rec);
        M.closeDialogProgrammatic(rec.dlg);
      }
      if (c && c.addToast) c.addToast("info", "Prompt timed out", false);
      return true;
    }
    if (code === "interaction_not_found") {
      if (rec) {
        clearAllPendingOnRec(rec);
        markBrokerLocallyClosed(rec);
        M.closeDialogProgrammatic(rec.dlg);
      }
      if (c && c.addToast) c.addToast("info", "Prompt no longer active", false);
      return true;
    }
    if (code === "forbidden_interaction") {
      if (rec) {
        clearAllPendingOnRec(rec);
        markBrokerLocallyClosed(rec);
        M.closeDialogProgrammatic(rec.dlg);
      }
      if (c && c.addToast) c.addToast("info", "Prompt belongs to another tab", false);
      return true;
    }

    // Non-closing errors: keep modal open, re-enable controls, preserve inputs.
    if (rec) {
      rec.pendingAction = null;
      rec.cancelRequested = false;
      applyPendingLock(rec, false);
      applyReadOnlyToBrokerRec(rec);
      if (code === "cancel_not_allowed") {
        setInlineError(rec, "This decision is required to continue.");
      } else if (code === "stale_version") {
        var st = getState();
        var fresh = st && st.pendingInteractions ? st.pendingInteractions.get(rec.requestId) : null;
        if (fresh && rec.kind !== "prompt") updateOpenRecord(rec, fresh, "update");
        setInlineError(rec, cleanPlain((data && data.message) || "Options changed — review and try again", 300));
      } else {
        setInlineError(rec, cleanPlain((data && data.message) || "Could not submit response", 300));
      }
    }
    return true;
  };

  M.handleInteractionResolved = function (c, data) {
    c = getCtx(c);
    if (!data || !data.request_id) return;
    var requestId = data.request_id;
    clearDraft(requestId, false);
    var existing = findRecByRequest(requestId);
    if (existing) {
      clearAllPendingOnRec(existing);
      M.closeDialogProgrammatic(existing.dlg);
    }
    delete minimizedRequests[requestId];
    delete locallyClosedBroker[requestId];
    delete locallyCancelledComposer[requestId];

    if (M.activeComposerPromptRequestID === requestId) {
      if (data.restore_draft && Object.prototype.hasOwnProperty.call(savedDraftBeforePrompt, requestId)) {
        var input = doc().getElementById("gchat-input");
        if (input) {
          input.value = savedDraftBeforePrompt[requestId];
          if (input.setSelectionRange) input.setSelectionRange(input.value.length, input.value.length);
          if (G.ui && G.ui.syncComposerMetrics) G.ui.syncComposerMetrics(c, input);
        }
      }
      delete savedDraftBeforePrompt[requestId];
      M.activeComposerPromptRequestID = null;
    } else {
      delete savedDraftBeforePrompt[requestId];
    }

    // Polite non-error status toasts per §9.3 row 19.
    var reason = data.reason || "";
    var answeredBy = typeof data.answered_by === "string" ? data.answered_by : "";
    var st = getState() || {};
    var toastText = "";
    if (reason === "resolved_elsewhere") toastText = "Answered in another tab";
    else if (answeredBy.indexOf("tui:") === 0) toastText = "Answered on console";
    else if (reason === "answered" && answeredBy && answeredBy !== st.clientId) toastText = "Answered in another tab";
    else if (reason === "timeout") toastText = "Prompt timed out";

    if (toastText && c && c.addToast) c.addToast("info", toastText, false);
  };

  // Composer prompt inline banner (kind === "composer_prompt").
  function ensureComposerBanner() {
    var region = doc().getElementById("gchat-composer-region");
    if (!region) return null;
    var banner = doc().getElementById("gchat-composer-banner");
    if (!banner) {
      banner = el("div", "gchat-banner gchat-banner-info gchat-composer-banner");
      banner.setAttribute("id", "gchat-composer-banner");
      banner.setAttribute("role", "region");
      banner.setAttribute("aria-label", "Composer prompt");
      // Insert above textarea.
      region.insertBefore(banner, region.firstChild);
    }
    return banner;
  }

  function renderComposerPromptBanner(c, iv) {
    var banner = ensureComposerBanner();
    if (!banner) return;
    var input = doc().getElementById("gchat-input");
    var isNew = M.activeComposerPromptRequestID !== iv.request_id || !banner.__gchatForRequest;
    if (isNew) {
      M.activeComposerPromptRequestID = iv.request_id;
      if (input && !Object.prototype.hasOwnProperty.call(savedDraftBeforePrompt, iv.request_id)) {
        savedDraftBeforePrompt[iv.request_id] = input.value || "";
      }
      banner.__gchatForRequest = iv.request_id;
      clearNode(banner);
      banner.__gchatLabel = el("span", "gchat-composer-banner-label", cleanPlain(iv.title || "Input requested", 300));
      banner.appendChild(banner.__gchatLabel);
      var submitB = btn("Submit", "gchat-btn gchat-btn-primary", "Submit composer prompt");
      submitB.setAttribute("id", "gchat-composer-banner-submit");
      submitB.addEventListener("click", function () { submitComposerPrompt(getCtx()); });
      banner.appendChild(submitB);
      var cancelB = btn("Cancel", "gchat-btn", "Cancel composer prompt");
      cancelB.setAttribute("id", "gchat-composer-banner-cancel");
      cancelB.disabled = iv.allow_cancel === false;
      cancelB.addEventListener("click", function () { M.cancelComposerPrompt(getCtx()); });
      banner.appendChild(cancelB);
      banner.__gchatSubmitBtn = submitB;
      banner.__gchatCancelBtn = cancelB;

      if (input && typeof input.focus === "function") {
        try {
          input.focus();
          if (input.setSelectionRange) input.setSelectionRange(input.value.length, input.value.length);
        } catch (e) { /* ignore */ }
      }
    } else if (banner.__gchatLabel) {
      banner.__gchatLabel.textContent = cleanPlain(iv.title || "Input requested", 300);
      if (banner.__gchatCancelBtn) banner.__gchatCancelBtn.disabled = iv.allow_cancel === false;
    }

    var ro = isReadOnlyState(getState());
    if (banner.__gchatSubmitBtn) banner.__gchatSubmitBtn.disabled = ro;
    if (banner.__gchatCancelBtn) banner.__gchatCancelBtn.disabled = ro || iv.allow_cancel === false;
    banner.setAttribute("data-request-id", iv.request_id);
  }

  function removeComposerPromptBanner(restoreDraftForReq) {
    var activeId = M.activeComposerPromptRequestID;
    var banner = doc().getElementById("gchat-composer-banner");
    if (banner && banner.parentNode) banner.parentNode.removeChild(banner);
    M.activeComposerPromptRequestID = null;
    if (activeId) {
      if (restoreDraftForReq === activeId && Object.prototype.hasOwnProperty.call(savedDraftBeforePrompt, activeId)) {
        var input = doc().getElementById("gchat-input");
        if (input) {
          input.value = savedDraftBeforePrompt[activeId];
          if (input.setSelectionRange) input.setSelectionRange(input.value.length, input.value.length);
          if (G.ui && G.ui.syncComposerMetrics) G.ui.syncComposerMetrics(getCtx(), input);
        }
      }
      var stNow = getState();
      var stillPending = !!(stNow && stNow.pendingInteractions && stNow.pendingInteractions.has(activeId));
      if (restoreDraftForReq === activeId || !stillPending) delete savedDraftBeforePrompt[activeId];
    }
  }

  function submitComposerPrompt(c) {
    var reqId = M.activeComposerPromptRequestID;
    if (!reqId || isReadOnlyState(getState())) return null;
    var input = doc().getElementById("gchat-input");
    var text = input ? (input.value || "") : "";
    return c && c.sendAction ? c.sendAction("interaction.respond", {
      request_id: reqId,
      action: "submit_text",
      text: text
    }) : null;
  }

  M.submitComposerPrompt = submitComposerPrompt;

  M.cancelComposerPrompt = function (c) {
    c = getCtx(c);
    var reqId = M.activeComposerPromptRequestID;
    if (!reqId) return false;
    var st = getState();
    var iv = st && st.pendingInteractions ? st.pendingInteractions.get(reqId) : null;
    if (isReadOnlyState(st)) {
      locallyCancelledComposer[reqId] = (iv && iv.version) || 1;
      removeComposerPromptBanner(reqId);
      return true;
    }
    if (iv && iv.allow_cancel === false) {
      if (c && c.announcePolite) c.announcePolite("This prompt requires an answer");
      return false;
    }
    var aid = c && c.sendAction ? c.sendAction("interaction.respond", {
      request_id: reqId,
      action: "cancel"
    }) : null;
    if (aid) {
      locallyCancelledComposer[reqId] = (iv && iv.version) || 1;
      // Restore local draft now; server's restore_draft event is idempotent.
      removeComposerPromptBanner(reqId);
      return true;
    }
    return false;
  };

  M.reconcileComposerPrompt = function (c) {
    var st = getState();
    if (!st || !st.pendingInteractions) {
      removeComposerPromptBanner();
      return;
    }
    pruneClosedTracking(st);
    var chosen = null;
    // Prefer currently active composer_prompt if still pending and visible.
    if (M.activeComposerPromptRequestID) {
      var cur = st.pendingInteractions.get(M.activeComposerPromptRequestID);
      if (cur && cur.kind === "composer_prompt" && scopeVisible(cur, st.clientId) && !isComposerLocallyCancelled(cur)) {
        chosen = cur;
      }
    }
    if (!chosen) {
      st.pendingInteractions.forEach(function (iv) {
        if (!chosen && iv && iv.kind === "composer_prompt" && scopeVisible(iv, st.clientId) && !isComposerLocallyCancelled(iv)) {
          chosen = iv;
        }
      });
    }
    if (chosen) renderComposerPromptBanner(c, chosen);
    else removeComposerPromptBanner();
  };

  function renderDock(c, items) {
    var dock = doc().getElementById("gchat-interactions-dock");
    if (!dock) return;
    clearNode(dock);
    var st = getState() || {};
    var ro = isReadOnlyState(st);
    for (var i = 0; i < items.length; i++) {
      (function (iv) {
        var card = el("div", "gchat-dock-card");
        card.setAttribute("data-request-id", iv.request_id);
        card.setAttribute("data-kind", iv.kind || "");
        card.appendChild(el("div", "gchat-card-summary", cleanPlain(iv.title || defaultTitleForKind(iv.kind), 200)));
        if (ro) {
          card.appendChild(el("div", "gchat-modal-hint", "Prompt pending (read-only)"));
        }
        var openB = btn(ro ? "View" : "Open", "gchat-btn", "Open prompt " + (iv.title || ""));
        openB.addEventListener("click", function () {
          delete locallyClosedBroker[iv.request_id];
          delete minimizedRequests[iv.request_id];
          var top = M.topOpenRecord();
          if (top) {
            top.suppressFocusRestore = true;
            if (top.isBroker && top.requestId !== iv.request_id) minimizedRequests[top.requestId] = true;
            M.closeDialogProgrammatic(top.dlg);
          }
          M.openInteraction(getCtx(), iv, { mode: "update" });
        });
        card.appendChild(openB);
        dock.appendChild(card);
      })(items[i]);
    }
  }

  M.reconcile = function (c) {
    c = getCtx(c);
    var st = getState();
    if (!st) return;
    pruneClosedTracking(st);

    // 1. Close open broker dialogs that are resolved or no longer visible to this client.
    var snapshot = openRecords.slice();
    for (var i = 0; i < snapshot.length; i++) {
      var rec = snapshot[i];
      if (!rec.isBroker || rec.closedHandled) continue;
      var liveIv = st.pendingInteractions ? st.pendingInteractions.get(rec.requestId) : null;
      if (!liveIv || !scopeVisible(liveIv, st.clientId)) {
        M.closeDialogProgrammatic(rec.dlg);
      } else {
        // Version/scope refresh.
        if (rec.entry && rec.entry.version !== liveIv.version) {
          updateOpenRecord(rec, liveIv, "update");
        } else {
          rec.entry = liveIv;
          applyReadOnlyToBrokerRec(rec);
        }
      }
    }

    // 2. Composer prompt banner (inline, not a dialog).
    M.reconcileComposerPrompt(c);

    // 3. Pick at most one non-composer_prompt broker dialog to be open.
    var currentOpen = null;
    for (var j = 0; j < openRecords.length; j++) {
      var r = openRecords[j];
      if (r.isBroker && !r.closedHandled && r.dlg && r.dlg.open !== false) currentOpen = r;
    }

    var visibleModalCandidates = [];
    var dockItems = [];
    if (st.pendingInteractions && typeof st.pendingInteractions.forEach === "function") {
      st.pendingInteractions.forEach(function (iv) {
        if (!iv || iv.kind === "composer_prompt") return;
        if (!scopeVisible(iv, st.clientId)) return; // ScopeClient for another tab: state only, no UI!
        if (isBrokerLocallyClosed(iv)) return; // Already answered/closed locally: wait for interaction.resolved
        visibleModalCandidates.push(iv);
        if (currentOpen && currentOpen.requestId === iv.request_id) return;
        if (minimizedRequests[iv.request_id]) dockItems.push(iv);
        else dockItems.push(iv);
      });
    }

    var topAny = M.topOpenRecord();
    if (!currentOpen && (!topAny || topAny.isBroker)) {
      for (var k = 0; k < visibleModalCandidates.length; k++) {
        var cand = visibleModalCandidates[k];
        if (minimizedRequests[cand.request_id]) continue;
        var opened = M.openInteraction(c, cand, { mode: "update" });
        if (opened) {
          currentOpen = opened;
          break;
        }
      }
    }

    // Recompute dock items: all visible pending non-composer_prompt not in open dialog.
    dockItems = [];
    for (var d = 0; d < visibleModalCandidates.length; d++) {
      var v = visibleModalCandidates[d];
      if (currentOpen && currentOpen.requestId === v.request_id) continue;
      dockItems.push(v);
    }
    renderDock(c, dockItems);

    // 4. Drain queued view-only ui.modal dialogs when nothing modal is open.
    if (!M.topOpenRecord() && Array.isArray(st.uiModalQueue) && st.uiModalQueue.length) {
      while (st.uiModalQueue.length && !M.topOpenRecord()) {
        var nextM = st.uiModalQueue[0];
        st.uiModalQueue = st.uiModalQueue.slice(1);
        var openedVM = M.openViewModal(c, nextM);
        if (!openedVM) break;
      }
    }
  };

  M.trapFocusOnTop = function (ev) {
    var top = M.topOpenRecord();
    return top ? trapFocus(top, ev) : false;
  };

  M.submitPromptForTop = function (c) {
    var top = M.topOpenRecord();
    if (top && top.kind === "prompt") {
      submitPromptModal(getCtx(c), top);
      return true;
    }
    return false;
  };

  M.init = function (c) {
    ctxRef = c || ctxRef;
    return M;
  };

  M.resetForTest = function () {
    M.closeAllDialogs();
    openRecords.length = 0;
    for (var k in minimizedRequests) delete minimizedRequests[k];
    for (var a in pendingInteractionByActionId) delete pendingInteractionByActionId[a];
    for (var s in savedDraftBeforePrompt) delete savedDraftBeforePrompt[s];
    for (var lc in locallyClosedBroker) delete locallyClosedBroker[lc];
    for (var cc in locallyCancelledComposer) delete locallyCancelledComposer[cc];
    M.activeComposerPromptRequestID = null;
  };
})();
