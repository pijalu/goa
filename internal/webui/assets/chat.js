/* Goa Native Chat — pure protocol reducer, outbox, transport (WS/SSE), and boot controller. */
(function () {
  "use strict";

  var G = (window.GoaChat = window.GoaChat || {});

  if (!G._clock) {
    G._clock = {
      now: function () { return Date.now(); },
      setTimeout: function (fn, ms) { return setTimeout(fn, ms); },
      clearTimeout: function (h) { clearTimeout(h); }
    };
  }
  if (typeof G._random !== "function") {
    G._random = function () { return Math.random(); };
  }

  var PROTOCOL_VERSION = 1;
  var RESYNC_MIN_INTERVAL_MS = 60;
  var GAP_TIMER_MS = 300;
  var GAP_MAX_BUF = 64;
  var OUTBOX_MAX = 128;
  var OUTBOX_TIMEOUT_MS = 20000;
  var OPTIMISTIC_MAX = 50;
  var RESTORE_TOKEN_MAX = 64;
  var TOAST_MAX = 4;
  var UI_MODAL_QUEUE_MAX = 16;
  var SEEN_MODAL_MAX = 256;
  var DIAGNOSTICS_MAX = 128;

  var ACTION_KINDS = [
    "prompt.submit", "turn.cancel", "command.run", "interaction.respond",
    "model.select", "thinking.set", "mode.set", "tool.set", "session.new",
    "session.load", "session.delete", "steering.remove", "steering.send_now",
    "followup.remove", "followup.send_now", "orchestration.cancel",
    "plugin.hotkey", "ping"
  ];
  var ACTION_KIND_MAP = Object.create(null);
  for (var ak = 0; ak < ACTION_KINDS.length; ak++) ACTION_KIND_MAP[ACTION_KINDS[ak]] = true;

  var OP_NAMES = [
    "message.upsert", "message.append", "message.remove", "history.reset",
    "tool.upsert", "tool.append", "turn.started", "turn.finished",
    "goal.upsert", "orchestration.upsert", "steering.changed", "steer_targets.changed", "followups.changed",
    "model.changed", "mode.changed", "status.changed", "theme.changed", "spinner.changed",
    "interaction.requested", "interaction.updated", "interaction.resolved",
    "composer.prefill", "composer.restore_steering", "completion.invalidate",
    "sessions.changed", "tools.changed", "ui.modal", "plugin_segments.changed", "notice"
  ];

  var CTRL_OP_ALLOWLIST = {
    "status.changed": true,
    "notice": true,
    "composer.prefill": true
  };

  // Modal-scoped ops touch only modal/prompt-modal state and produce intents
  // that never require a stream, sidebar or topbar rebuild.
  var MODAL_SCOPED_OP_NAMES = {
    "interaction.requested": true,
    "interaction.updated": true,
    "interaction.resolved": true,
    "ui.modal": true,
    "tools.changed": true
  };
  var MODAL_SAFE_INTENT_TYPES = {
    render: true,
    interaction_requested: true,
    interaction_updated: true,
    interaction_resolved: true,
    ui_modal: true,
    tools_changed: true,
    clear_draft: true,
    cancel_gap_timer: true
  };

  function isModalScopedOpList(ops) {
    if (!Array.isArray(ops) || !ops.length) return false;
    for (var i = 0; i < ops.length; i++) {
      var op = ops[i];
      var name = op && typeof op.op === "string" ? op.op : "";
      if (!MODAL_SCOPED_OP_NAMES[name]) return false;
    }
    return true;
  }

  function hasOnlyModalSafeIntents(intents) {
    if (!Array.isArray(intents)) return false;
    for (var i = 0; i < intents.length; i++) {
      var it = intents[i];
      if (!it || !MODAL_SAFE_INTENT_TYPES[it.type]) return false;
    }
    return true;
  }

  function isModalOnlyEventBatch(prevState, nextState, env, res) {
    if (!env || env.t !== "chat.events" || !prevState || !nextState) return false;
    if (prevState.gapBuf.size !== 0 || nextState.gapBuf.size !== 0) return false;
    if (nextState.opErrors !== prevState.opErrors || nextState.unknownOps !== prevState.unknownOps) return false;
    if (nextState.toastSeq !== prevState.toastSeq) return false;
    if (!isModalScopedOpList(env.ops)) return false;
    return hasOnlyModalSafeIntents(res.intents);
  }

  // 55 canonical server error codes (internal/webui/chat/errors.go).
  var SERVER_ERROR_MESSAGES = {
    unsupported_version: "unsupported protocol version",
    expected_hello: "chat.hello required",
    bad_message: "malformed message",
    binary_not_supported: "binary frames are not supported",
    protocol_violation: "protocol violation",
    invalid_action_id: "missing or invalid action id",
    id_conflict: "action id already used with a different payload",
    payload_too_large: "payload too large",
    text_too_large: "text exceeds maximum size",
    invalid_command: "invalid or disallowed command",
    command_busy: "another command is still running",
    command_loop_busy: "command loop busy",
    input_required: "please answer the active prompt first",
    invalid_action: "invalid action",
    validation_error: "validation error",
    invalid_option: "invalid option",
    invalid_thinking_level: "unsupported thinking level",
    invalid_mode: "invalid mode",
    model_switch_failed: "model switch failed",
    turn_busy: "turn is busy",
    no_active_turn: "no active turn",
    queue_full: "queue is full",
    stale_session: "session changed — reconnect",
    stale_index: "item no longer at that index",
    stale_version: "interaction changed — reload options",
    session_not_found: "session not found",
    cannot_delete_active: "cannot delete the active session file",
    confirm_required: "confirmation is required",
    interaction_not_found: "interaction not found",
    interaction_expired: "interaction expired",
    already_resolved: "interaction already resolved",
    cancel_not_allowed: "cancel is not allowed for this prompt",
    forbidden_interaction: "interaction belongs to another client",
    delete_not_allowed: "this item cannot be deleted",
    edit_not_allowed: "this item cannot be edited",
    too_many_interactions: "too many pending interactions",
    read_only: "session is read-only",
    client_token_required: "X-Goa-Client-Token required",
    client_token_invalid: "client token is not attached to a live chat connection",
    rate_limited: "rate limit exceeded",
    origin_rejected: "origin rejected",
    auth_required: "authentication required",
    invalid_cursor: "invalid cursor",
    invalid_attachment: "invalid attachment",
    attachment_not_found: "attachment not found or expired",
    unsupported_media_type: "unsupported media type",
    attachment_too_large: "attachment too large",
    path_outside_workspace: "file preview unavailable outside workspace",
    binary_file: "binary or non-UTF-8 file cannot be previewed",
    not_found: "not found",
    unknown_hotkey: "unknown plugin hotkey",
    internal_error: "internal action error",
    session_ended: "session ended",
    viewer_limit_reached: "viewer limit reached",
    server_error: "server error"
  };
  var CLIENT_LOCAL_MESSAGES = {
    ack_timeout: "No acknowledgement from server after retry",
    session_rotated: "Session changed before action was acknowledged"
  };
  var SERVER_ERROR_CODES = Object.keys(SERVER_ERROR_MESSAGES);

  // ---------------------------------------------------------------------------
  // Pure plain-text / string helpers (no DOM, no storage, no clock globals).
  // ---------------------------------------------------------------------------

  function cleanPlainText(s, maxLen) {
    if (s === null || s === undefined) return "";
    var str = String(s);
    var out = [];
    var i = 0;
    var n = str.length;
    while (i < n) {
      var c = str.charCodeAt(i);
      if (c === 0x1b) {
        if (i + 1 < n && str.charCodeAt(i + 1) === 0x5b) {
          i += 2;
          while (i < n) {
            var cc = str.charCodeAt(i);
            i++;
            if (cc >= 0x40 && cc <= 0x7e) break;
          }
          continue;
        }
        if (i + 1 < n && str.charCodeAt(i + 1) === 0x5d) {
          i += 2;
          while (i < n) {
            var co = str.charCodeAt(i);
            i++;
            if (co === 7) break;
            if (co === 0x1b && i < n && str.charCodeAt(i) === 0x5c) { i++; break; }
          }
          continue;
        }
        i += 2;
        continue;
      }
      if ((c < 32 && c !== 10 && c !== 9) || c === 127) { i++; continue; }
      out.push(str.charAt(i));
      i++;
    }
    var res = out.join("").replace(/\r\n?/g, "\n");
    if (typeof maxLen === "number" && maxLen >= 0 && res.length > maxLen) {
      res = res.slice(0, maxLen);
    }
    return res;
  }

  function isPlainObj(v) {
    return !!v && typeof v === "object" && !Array.isArray(v);
  }

  function normalizeErrorCode(code) {
    if (typeof code !== "string" || !code) return "internal_error";
    if (Object.prototype.hasOwnProperty.call(SERVER_ERROR_MESSAGES, code)) return code;
    if (Object.prototype.hasOwnProperty.call(CLIENT_LOCAL_MESSAGES, code)) return code;
    return "internal_error";
  }

  function errorMessageFor(code, fallback) {
    if (typeof fallback === "string" && fallback) return fallback;
    if (Object.prototype.hasOwnProperty.call(SERVER_ERROR_MESSAGES, code)) return SERVER_ERROR_MESSAGES[code];
    if (Object.prototype.hasOwnProperty.call(CLIENT_LOCAL_MESSAGES, code)) return CLIENT_LOCAL_MESSAGES[code];
    return "Action failed";
  }

  // ---------------------------------------------------------------------------
  // Pure state factory, cloning, and shared pure helpers.
  // ---------------------------------------------------------------------------

  function defaultSteerTargets() {
    return [{ name: "main", role: "main", status: "main" }];
  }

  function initialState(opts) {
    opts = opts || {};
    var st = {
      epoch: typeof opts.epoch === "string" ? opts.epoch : "",
      sessionId: typeof opts.sessionId === "string" ? opts.sessionId : "",
      lastSeq: typeof opts.lastSeq === "number" ? opts.lastSeq : 0,
      snapshotLoaded: !!opts.snapshotLoaded,
      helloAckSeenEpoch: "",
      clientId: typeof opts.clientId === "string" ? opts.clientId : "",
      clientToken: "",
      role: typeof opts.role === "string" && opts.role ? opts.role : "viewer",
      connRole: typeof opts.role === "string" && opts.role ? opts.role : "viewer",
      connReadOnly: opts.connReadOnly !== undefined ? !!opts.connReadOnly : true,
      serverReadOnly: !!opts.serverReadOnly,
      status: isPlainObj(opts.status) ? Object.assign({}, opts.status) : {},
      turnStatuses: Object.create(null),
      items: [],
      itemsByID: new Map(),
      toolByCallID: new Map(),
      oldestCursor: typeof opts.oldestCursor === "string" ? opts.oldestCursor : "",
      pendingInteractions: new Map(),
      gapBuf: new Map(),
      outbox: new Map(),
      optimisticItems: [],
      appliedRestoreTokens: [],
      pluginHotkeys: [],
    pluginSegments: [],
      steerTargets: defaultSteerTargets(),
      steering: [],
      followups: [],
      sessions: [],
      tools: [],
      branches: [],
      goalCardsByID: Object.create(null),
      orchestrationCards: Object.create(null),
      toasts: [],
      toastSeq: 0,
      uiModalQueue: [],
      seenModalIDs: [],
      dismissedModals: Array.isArray(opts.dismissedModals) ? opts.dismissedModals.slice() : [],
      activeGoal: null,
      theme: null,
      model: null,
      availableModels: [],
      thinkingLevels: [],
      mode: typeof opts.mode === "string" && opts.mode ? opts.mode : "normal",
      autonomy: typeof opts.autonomy === "string" && opts.autonomy ? opts.autonomy : "manual",
      major: typeof opts.major === "string" && opts.major ? opts.major : "coder",
      autonomyLevel: typeof opts.autonomyLevel === "string" && opts.autonomyLevel ? opts.autonomyLevel : "confirm",
      majors: [],
      recentModals: [],
      lastResyncSentAt: 0,
      resyncTimer: null,
      resyncThrottleTimer: null,
      resyncForcePending: false,
      resyncAttempts: 0,
      needResync: false,
      unknownOps: 0,
      opErrors: 0,
      staleEpoch: 0,
      staleEpochDropped: 0,
      unknownOpNames: [],
      diagnostics: [],
      fatalCode: "",
      byeReason: "",
      stopReconnect: false,
      streamEnded: false,
      lastRotatedEpoch: "",
      orphanedDrafts: [],
      pendingAction: null,
      completionOpen: false,
      completionItems: [],
      completionIndex: 0,
      completionReplaceFrom: 0,
      completionReplaceTo: 0,
      completionTrigger: "none",
      completionManual: false,
      lastCompletionSeqSent: 0,
      completionClientSeqCounter: 0,
      completionGeneration: 0,
      pendingAttachments: [],
      stoppingLocal: false,
      connStatus: "connecting",
      reconnectAttempts: 0
    };
    if (Array.isArray(opts.items)) {
      st.items = opts.items.slice();
      rebuildItemMaps(st);
    }
    if (Array.isArray(opts.steering)) st.steering = opts.steering.slice();
    if (Array.isArray(opts.followups)) st.followups = opts.followups.slice();
    if (opts.activeGoal !== undefined) st.activeGoal = opts.activeGoal;
    if (opts.theme !== undefined) st.theme = opts.theme;
    if (opts.model !== undefined) st.model = opts.model;
    return st;
  }

  function cloneState(s) {
    s = s || initialState();
    var next = Object.assign({}, s);
    next.status = Object.assign({}, s.status || {});
    next.turnStatuses = Object.assign(Object.create(null), s.turnStatuses || {});
    next.items = Array.isArray(s.items) ? s.items.slice() : [];
    next.itemsByID = new Map(s.itemsByID || []);
    next.toolByCallID = new Map(s.toolByCallID || []);
    next.pendingInteractions = new Map(s.pendingInteractions || []);
    next.gapBuf = new Map(s.gapBuf || []);
    next.outbox = new Map(s.outbox || []);
    next.optimisticItems = Array.isArray(s.optimisticItems) ? s.optimisticItems.slice() : [];
    next.pluginSegments = Array.isArray(s.pluginSegments) ? s.pluginSegments.slice() : [];
    next.appliedRestoreTokens = Array.isArray(s.appliedRestoreTokens) ? s.appliedRestoreTokens.slice() : [];
    next.pluginHotkeys = Array.isArray(s.pluginHotkeys) ? s.pluginHotkeys.slice() : [];
    next.steerTargets = Array.isArray(s.steerTargets) ? s.steerTargets.slice() : defaultSteerTargets();
    next.steering = Array.isArray(s.steering) ? s.steering.slice() : [];
    next.followups = Array.isArray(s.followups) ? s.followups.slice() : [];
    next.sessions = Array.isArray(s.sessions) ? s.sessions.slice() : [];
    next.tools = Array.isArray(s.tools) ? s.tools.slice() : [];
    next.branches = Array.isArray(s.branches) ? s.branches.slice() : [];
    next.goalCardsByID = Object.assign(Object.create(null), s.goalCardsByID || {});
    next.orchestrationCards = Object.assign(Object.create(null), s.orchestrationCards || {});
    next.toasts = Array.isArray(s.toasts) ? s.toasts.slice() : [];
    next.uiModalQueue = Array.isArray(s.uiModalQueue) ? s.uiModalQueue.slice() : [];
    next.seenModalIDs = Array.isArray(s.seenModalIDs) ? s.seenModalIDs.slice() : [];
    next.dismissedModals = Array.isArray(s.dismissedModals) ? s.dismissedModals.slice() : [];
    next.availableModels = Array.isArray(s.availableModels) ? s.availableModels.slice() : [];
    next.thinkingLevels = Array.isArray(s.thinkingLevels) ? s.thinkingLevels.slice() : [];
    next.majors = Array.isArray(s.majors) ? s.majors.slice() : [];
    next.recentModals = Array.isArray(s.recentModals) ? s.recentModals.slice() : [];
    next.unknownOpNames = Array.isArray(s.unknownOpNames) ? s.unknownOpNames.slice() : [];
    next.diagnostics = Array.isArray(s.diagnostics) ? s.diagnostics.slice() : [];
    next.orphanedDrafts = Array.isArray(s.orphanedDrafts) ? s.orphanedDrafts.slice() : [];
    next.completionItems = Array.isArray(s.completionItems) ? s.completionItems.slice() : [];
    next.pendingAttachments = Array.isArray(s.pendingAttachments) ? s.pendingAttachments.slice() : [];
    return next;
  }

  function isReadOnlyState(s) {
    if (!s) return true;
    return !!(s.serverReadOnly || s.connReadOnly || s.role !== "driver" || (s.status && s.status.read_only));
  }

  function readOnlyReasonText(s) {
    if (!s) return "This connection is read-only";
    if (s.serverReadOnly || (s.status && s.status.read_only)) {
      var base = "Server is read-only";
      if (s.status && typeof s.status.read_only_reason === "string" && s.status.read_only_reason) {
        base += ": " + cleanPlainText(s.status.read_only_reason, 200);
      }
      return base;
    }
    if (s.role !== "driver") return "Viewer mode — a driver tab is controlling this session";
    return "This connection is read-only";
  }

  function scopeVisible(iv, clientId) {
    if (!iv) return false;
    if (iv.scope === "session") return true;
    if (iv.scope === "client") return !!clientId && iv.origin_client_id === clientId;
    // Unspecified scope defaults to session-visible for compatibility with older hosts.
    return true;
  }

  function trimToasts(arr) {
    var out = arr.slice();
    while (out.length > TOAST_MAX) {
      var idx = -1;
      for (var i = 0; i < out.length; i++) {
        if (out[i] && !out[i].sticky) { idx = i; break; }
      }
      if (idx < 0) idx = 0;
      out.splice(idx, 1);
    }
    return out;
  }

  function pushToast(draft, level, text, sticky, nowMs) {
    var lvl = (level === "error" || level === "warning" || level === "info") ? level : "info";
    draft.toastSeq = (draft.toastSeq || 0) + 1;
    var t = {
      level: lvl,
      text: cleanPlainText(text, 512),
      sticky: !!sticky,
      createdAtMS: typeof nowMs === "number" ? nowMs : 0,
      tid: draft.toastSeq
    };
    draft.toasts = trimToasts((draft.toasts || []).concat([t]));
  }

  function rebuildItemMaps(draft) {
    var byID = new Map();
    var byCall = new Map();
    var items = Array.isArray(draft.items) ? draft.items : [];
    for (var i = 0; i < items.length; i++) {
      var it = items[i];
      if (!it || it.id === undefined || it.id === null) continue;
      var key = String(it.id);
      byID.set(key, it);
      if (it.tool && typeof it.tool === "object" && it.tool.tool_call_id) {
        byCall.set(String(it.tool.tool_call_id), key);
      }
    }
    draft.itemsByID = byID;
    draft.toolByCallID = byCall;
  }

  function indexOfItemID(items, id) {
    var key = String(id);
    for (var i = 0; i < items.length; i++) {
      if (items[i] && String(items[i].id) === key) return i;
    }
    return -1;
  }

  function numericIDVal(id) {
    var n = Number(String(id));
    return isFinite(n) ? n : null;
  }

  function insertPosForNew(items, id, hint) {
    if (typeof hint === "number" && isFinite(hint) && hint >= 0) {
      return Math.min(items.length, Math.floor(hint));
    }
    var newNum = numericIDVal(id);
    if (newNum !== null) {
      for (var i = 0; i < items.length; i++) {
        var v = items[i] ? numericIDVal(items[i].id) : null;
        if (v === null || v > newNum) return i;
      }
    }
    return items.length;
  }

  function replaceItemAt(items, idx, item) {
    var next = items.slice();
    next[idx] = item;
    return next;
  }

  function canonicalTimestampMs(it) {
    var v = it && it.created_at_ms;
    return typeof v === "number" && isFinite(v) && v > 0 ? v : 0;
  }

  function canonicalUserTextTrimmed(it) {
    if (!it) return "";
    if (typeof it.markdown === "string" && it.markdown.trim() !== "") return it.markdown.trim();
    return typeof it.text === "string" ? it.text.trim() : "";
  }

  function canonicalTimeCompatibleWithOpt(it, optMs) {
    var cMs = canonicalTimestampMs(it);
    if (!cMs || !optMs) return true;
    return cMs >= optMs - 15000;
  }

  function findUnconsumedCanonicalByCrID(sourceItems, consumed, crid) {
    for (var j = 0; j < sourceItems.length; j++) {
      var c = sourceItems[j];
      if (!consumed[j] && c && c.client_request_id === crid) return j;
    }
    return -1;
  }

  function findUnconsumedCanonicalByText(sourceItems, consumed, oText, optMs) {
    for (var j = 0; j < sourceItems.length; j++) {
      var c = sourceItems[j];
      if (consumed[j] || !c || c.kind !== "user") continue;
      if (canonicalUserTextTrimmed(c) !== oText) continue;
      if (canonicalTimeCompatibleWithOpt(c, optMs)) return j;
    }
    return -1;
  }

  function consumeOptimisticByRequestID(opts, sourceItems, consumed, pruned) {
    for (var i = 0; i < opts.length; i++) {
      var o = opts[i];
      var ocr = o && o.client_request_id;
      if (pruned[i] || typeof ocr !== "string" || !ocr) continue;
      var hit = findUnconsumedCanonicalByCrID(sourceItems, consumed, ocr);
      if (hit >= 0) {
        consumed[hit] = true;
        pruned[i] = true;
      }
    }
  }

  function consumeOptimisticByText(opts, sourceItems, consumed, pruned) {
    for (var i = 0; i < opts.length; i++) {
      var o = opts[i];
      if (pruned[i] || !o || typeof o.text !== "string") continue;
      var oText = o.text.trim();
      if (!oText) continue;
      var hit = findUnconsumedCanonicalByText(sourceItems, consumed, oText, canonicalTimestampMs(o));
      if (hit >= 0) {
        consumed[hit] = true;
        pruned[i] = true;
      }
    }
  }

  // 1-to-1 multiset convergence: consume canonical client_request_id matches
  // first, then trimmed text matches against unconsumed kind==="user" items.
  function pruneOptimisticAgainstItems(draft, sourceItems, clearAll) {
    var opts = Array.isArray(draft.optimisticItems) ? draft.optimisticItems : [];
    if (clearAll) {
      draft.optimisticItems = [];
      return;
    }
    var kept = [];
    if (Array.isArray(sourceItems) && sourceItems.length && opts.length) {
      var consumed = Object.create(null);
      var pruned = Object.create(null);
      consumeOptimisticByRequestID(opts, sourceItems, consumed, pruned);
      consumeOptimisticByText(opts, sourceItems, consumed, pruned);
      for (var i = 0; i < opts.length; i++) {
        if (!pruned[i]) kept.push(opts[i]);
      }
    } else {
      kept = opts.slice();
    }
    draft.optimisticItems = kept;
  }

  function opDataError(draft, opName, intents) {
    draft.opErrors = (draft.opErrors || 0) + 1;
    var n = String(opName || "");
    if (n.indexOf("message.") === 0 || n.indexOf("tool.") === 0 || n === "history.reset") {
      draft.needResync = true;
    }
    return false;
  }

  function scopeTargetMismatch(op, clientId) {
    return !!(op && typeof op.target_client_id === "string" && op.target_client_id !== "" && op.target_client_id !== clientId);
  }

  function normalizedPrefillMode(d) {
    return d && d.mode === "append" ? "append" : "replace";
  }

  function updateGoalCards(draft, g) {
    if (!g || g.goal_id === undefined || g.goal_id === null || g.goal_id === "") return false;
    var gid = String(g.goal_id);
    var cards = Object.assign(Object.create(null), draft.goalCardsByID || {});
    cards[gid] = g;
    draft.goalCardsByID = cards;

    var curID = draft.activeGoal && draft.activeGoal.goal_id !== undefined && draft.activeGoal.goal_id !== null
      ? String(draft.activeGoal.goal_id) : "";
    if (g.status === "active" || g.status === "paused") {
      draft.activeGoal = g;
    } else if (g.status === "complete" || g.status === "completed" || g.status === "cancelled") {
      if (!curID || curID === gid) {
        var replacement = null;
        for (var k in cards) {
          if (Object.prototype.hasOwnProperty.call(cards, k)) {
            var c = cards[k];
            if (c && (c.status === "active" || c.status === "paused")) { replacement = c; break; }
          }
        }
        draft.activeGoal = replacement;
      }
    } else if (curID && curID === gid) {
      draft.activeGoal = g;
    }

    var changedItems = false;
    var nextItems = draft.items.map(function (it) {
      if (it && it.kind === "goal" && it.goal && String(it.goal.goal_id) === gid) {
        changedItems = true;
        return Object.assign({}, it, { goal: g });
      }
      return it;
    });
    if (changedItems) {
      draft.items = nextItems;
      rebuildItemMaps(draft);
    }
    return true;
  }

  function recomputeSteerTargets(cards) {
    var out = defaultSteerTargets();
    var seen = Object.create(null);
    seen.main = true;
    for (var k in cards) {
      if (!Object.prototype.hasOwnProperty.call(cards, k)) continue;
      var card = cards[k];
      if (!card || card.status !== "running") continue;
      var rows = Array.isArray(card.agents) && card.agents.length ? card.agents : (card.name ? [card] : []);
      for (var i = 0; i < rows.length; i++) {
        var row = rows[i];
        if (!row || typeof row.name !== "string" || !row.name || seen[row.name]) continue;
        seen[row.name] = true;
        out.push({ name: row.name, role: row.role || "agent", status: row.status || "running" });
      }
    }
    return out;
  }

  function updateOrchestrationCards(draft, card) {
    if (!card || typeof card.run_id !== "string" || !card.run_id) return false;
    var rid = card.run_id;
    var cards = Object.assign(Object.create(null), draft.orchestrationCards || {});
    cards[rid] = card;
    draft.orchestrationCards = cards;
    draft.steerTargets = recomputeSteerTargets(cards);

    var changedItems = false;
    var nextItems = draft.items.map(function (it) {
      if (it && it.kind === "orchestration" && it.orchestration && it.orchestration.run_id === rid) {
        changedItems = true;
        return Object.assign({}, it, { orchestration: card });
      }
      return it;
    });
    if (changedItems) {
      draft.items = nextItems;
      rebuildItemMaps(draft);
    }
    return true;
  }

  function enqueueUIModal(draft, m, intents, nowMs, quiet) {
    var mid = m && typeof m.modal_id === "string" ? m.modal_id : "";
    if (!/^[0-9a-f]{16}$/.test(mid)) return true;
    if (draft.dismissedModals && draft.dismissedModals.indexOf(mid) >= 0) return true;
    if (draft.seenModalIDs && draft.seenModalIDs.indexOf(mid) >= 0) return true;

    var seen = draft.seenModalIDs.slice();
    seen.push(mid);
    if (seen.length > SEEN_MODAL_MAX) seen = seen.slice(seen.length - SEEN_MODAL_MAX);
    draft.seenModalIDs = seen;

    if (draft.uiModalQueue.length >= UI_MODAL_QUEUE_MAX) {
      pushToast(draft, "info", "Too many open dialogs — close one to see more", false, nowMs);
      if (!quiet) intents.push({ type: "render" });
      return true;
    }
    var entry = {
      modal_id: mid,
      kind: typeof m.kind === "string" && m.kind ? m.kind : "info",
      title: typeof m.title === "string" ? m.title : "",
      content: typeof m.content === "string" ? m.content : "",
      format: typeof m.format === "string" ? m.format : "plain"
    };
    draft.uiModalQueue.push(entry);
    if (!quiet) intents.push({ type: "ui_modal", modal: entry });
    return true;
  }

  // Pure apply of one Op onto draft (which caller owns/cloned). Returns consumed bool.
  function applyOpInPlace(draft, op, ctx, intents, isCtrl) {
    ctx = ctx || {};
    intents = intents || [];
    var nowMs = typeof ctx.nowMs === "number" ? ctx.nowMs : 0;

    if (!isPlainObj(op) || typeof op.op !== "string") {
      draft.opErrors = (draft.opErrors || 0) + 1;
      return true;
    }
    if (scopeTargetMismatch(op, draft.clientId)) return true;

    var name = op.op;
    var d = isPlainObj(op.data) ? op.data : {};

    switch (name) {
      case "message.upsert": {
        var it = isPlainObj(d.item) ? d.item : null;
        if (!it || (it.id === undefined || it.id === null || it.id === "")) return opDataError(draft, name, intents);
        var copy = Object.assign({}, it);
        var key = String(copy.id);
        var pos = indexOfItemID(draft.items, key);
        if (pos >= 0) {
          draft.items = replaceItemAt(draft.items, pos, copy);
        } else {
          var nextArr = draft.items.slice();
          nextArr.splice(insertPosForNew(nextArr, copy.id, d.index_hint), 0, copy);
          draft.items = nextArr;
        }
        rebuildItemMaps(draft);
        pruneOptimisticAgainstItems(draft, [copy], false);
        return true;
      }

      case "message.append": {
        if (d.item_id === undefined || d.item_id === null || typeof d.from !== "number" || typeof d.text !== "string") {
          return opDataError(draft, name, intents);
        }
        var iid = String(d.item_id);
        var targetItem = draft.itemsByID.get(iid);
        var field = d.field === "thinking" ? "thinking" : "markdown";
        var curText = targetItem && typeof targetItem[field] === "string" ? targetItem[field] : "";
        if (!targetItem || curText.length !== d.from) {
          draft.needResync = true;
          draft.opErrors = (draft.opErrors || 0) + 1;
          intents.push({ type: "send_resync", forceSnapshot: false });
          return false;
        }
        var appended = Object.assign({}, targetItem);
        appended[field] = curText + d.text;
        var idx = indexOfItemID(draft.items, iid);
        if (idx < 0) {
          draft.needResync = true;
          intents.push({ type: "send_resync", forceSnapshot: false });
          return false;
        }
        draft.items = replaceItemAt(draft.items, idx, appended);
        draft.itemsByID.set(iid, appended);
        return true;
      }

      case "message.remove": {
        if (!Array.isArray(d.item_ids)) return opDataError(draft, name, intents);
        var rm = Object.create(null);
        for (var r = 0; r < d.item_ids.length; r++) rm[String(d.item_ids[r])] = true;
        draft.items = draft.items.filter(function (it) { return !(it && rm[String(it.id)]); });
        rebuildItemMaps(draft);
        return true;
      }

      case "history.reset": {
        if (!Array.isArray(d.items)) return opDataError(draft, name, intents);
        draft.items = d.items.slice();
        draft.oldestCursor = typeof d.oldest_cursor === "string" ? d.oldest_cursor : "";
        rebuildItemMaps(draft);
        var reason = typeof d.reason === "string" ? d.reason : "";
        var clearOpt = reason === "new_session" || reason === "restore" || reason === "clear";
        if (clearOpt) draft.turnStatuses = Object.create(null);
        pruneOptimisticAgainstItems(draft, draft.items, clearOpt);
        intents.push({ type: "history_reset", reason: reason });
        return true;
      }

      case "tool.upsert": {
        if (!isPlainObj(d.tool) || d.item_id === undefined || d.item_id === null || d.item_id === "") {
          return opDataError(draft, name, intents);
        }
        var tKey = String(d.item_id);
        var existingIdx = indexOfItemID(draft.items, tKey);
        if (existingIdx >= 0) {
          var oldIt = draft.items[existingIdx];
          var replaced = Object.assign({}, oldIt, { kind: "tool", tool: d.tool });
          draft.items = replaceItemAt(draft.items, existingIdx, replaced);
        } else {
          var newItem = {
            id: d.item_id,
            kind: "tool",
            tool: d.tool,
            created_at_ms: nowMs
          };
          var insArr = draft.items.slice();
          insArr.splice(insertPosForNew(insArr, newItem.id), 0, newItem);
          draft.items = insArr;
        }
        rebuildItemMaps(draft);
        return true;
      }

      case "tool.append": {
        if (typeof d.tool_call_id !== "string" || typeof d.from !== "number" || typeof d.text !== "string" ||
            (d.field !== "args" && d.field !== "output")) {
          return opDataError(draft, name, intents);
        }
        var tItemID = draft.toolByCallID.get(d.tool_call_id);
        var tParent = tItemID !== undefined ? draft.itemsByID.get(tItemID) : null;
        var tField = d.field;
        var tCur = tParent && tParent.tool && typeof tParent.tool[tField] === "string" ? tParent.tool[tField] : null;
        if (!tParent || !tParent.tool || tCur === null || tCur.length !== d.from) {
          draft.needResync = true;
          draft.opErrors = (draft.opErrors || 0) + 1;
          intents.push({ type: "send_resync", forceSnapshot: false });
          return false;
        }
        var newTool = Object.assign({}, tParent.tool);
        newTool[tField] = tCur + d.text;
        var newParent = Object.assign({}, tParent, { tool: newTool });
        var tIdx = indexOfItemID(draft.items, tItemID);
        if (tIdx < 0) {
          draft.needResync = true;
          intents.push({ type: "send_resync", forceSnapshot: false });
          return false;
        }
        draft.items = replaceItemAt(draft.items, tIdx, newParent);
        draft.itemsByID.set(String(tItemID), newParent);
        return true;
      }

      case "turn.started": {
        draft.status = Object.assign({}, draft.status, { busy: true, stopping: false });
        draft.stoppingLocal = false;
        intents.push({ type: "announce", text: "Turn started" });
        return true;
      }

      case "turn.finished": {
        var finStatus = typeof d.status === "string" ? d.status : "ok";
        var turnID = typeof d.turn_id === "string" ? d.turn_id : "";
        if (turnID) {
          var nextTurnStatuses = Object.assign(Object.create(null), draft.turnStatuses || {});
          nextTurnStatuses[turnID] = finStatus;
          draft.turnStatuses = nextTurnStatuses;
        }
        draft.status = Object.assign({}, draft.status, { busy: false, stopping: false });
        draft.stoppingLocal = false;
        if (finStatus === "error" && typeof d.error_text === "string" && d.error_text) {
          draft.status.notice = d.error_text;
        }
        var touched = false;
        var finItems = draft.items.map(function (it) {
          if (!it) return it;
          var inTurn = turnID ? (it.turn_id === turnID) : !!it.streaming;
          var nextIt = it;
          if (it.streaming && (inTurn || !turnID)) {
            nextIt = Object.assign({}, nextIt, { streaming: false });
            touched = true;
          }
          if (finStatus === "cancelled" && nextIt.tool &&
              (nextIt.tool.status === "running" || nextIt.tool.status === "pending")) {
            var toolTID = (nextIt.tool.turn_id || nextIt.turn_id || "");
            if (!turnID || toolTID === turnID || toolTID === "") {
              var tCopy = Object.assign({}, nextIt.tool, { status: "cancelled" });
              nextIt = Object.assign({}, nextIt, { tool: tCopy });
              touched = true;
            }
          }
          return nextIt;
        });
        if (touched) {
          draft.items = finItems;
          rebuildItemMaps(draft);
        }
        intents.push({
          type: "announce",
          text: finStatus === "cancelled" ? "Turn cancelled" : (finStatus === "error" ? "Turn finished with error" : "Turn finished")
        });
        return true;
      }

      case "goal.upsert": {
        if (!updateGoalCards(draft, d.goal)) return opDataError(draft, name, intents);
        return true;
      }

      case "orchestration.upsert": {
        if (!updateOrchestrationCards(draft, d.card)) return opDataError(draft, name, intents);
        return true;
      }

      case "steer_targets.changed": {
        // Complete replacement of the steering-target list (app truth). An
        // absent or empty list never blanks the targets: the client keeps "main".
        var targetRows = Array.isArray(d.targets) ? d.targets : [];
        var nextTargets = [];
        for (var ti = 0; ti < targetRows.length; ti++) {
          var tr = targetRows[ti];
          if (!tr || typeof tr.name !== "string" || !tr.name) continue;
          nextTargets.push({
            name: tr.name,
            role: typeof tr.role === "string" && tr.role ? tr.role : tr.name,
            status: typeof tr.status === "string" && tr.status ? tr.status : "running"
          });
        }
        if (nextTargets.length) draft.steerTargets = nextTargets;
        return true;
      }

      case "steering.changed": {
        draft.steering = Array.isArray(d.items) ? d.items.slice() : [];
        draft.followups = Array.isArray(d.followups) ? d.followups.slice() : [];
        return true;
      }

      case "followups.changed": {
        draft.followups = Array.isArray(d.items) ? d.items.slice() : [];
        return true;
      }

      case "model.changed": {
        if (d.model !== undefined) draft.model = d.model;
        if (Array.isArray(d.thinking_levels)) draft.thinkingLevels = d.thinking_levels.slice();
        if (Array.isArray(d.available_models)) draft.availableModels = d.available_models.slice();
        return true;
      }

      case "mode.changed": {
        if (typeof d.mode === "string") draft.mode = d.mode;
        if (typeof d.autonomy === "string") draft.autonomy = d.autonomy;
        if (typeof d.major === "string") draft.major = d.major;
        if (typeof d.autonomy_level === "string") draft.autonomyLevel = d.autonomy_level;
        return true;
      }

      case "status.changed": {
        var patch = Object.assign({}, draft.status || {});
        var keys = Object.keys(d);
        for (var s = 0; s < keys.length; s++) {
          var k = keys[s];
          if (d[k] !== null && d[k] !== undefined) patch[k] = d[k];
        }
        draft.status = patch;
        if (isCtrl && d.read_only === true) draft.connReadOnly = true;
        return true;
      }

      case "spinner.changed": {
        // Issue 12: server-provided spinner frames — the client animates
        // exactly these, never its own catalogue.
        if (isPlainObj(d)) {
          draft.spinner = {
            active: d.active === true,
            interval: typeof d.interval === "number" ? d.interval : 0,
            frames: Array.isArray(d.frames) ? d.frames.slice() : []
          };
        } else {
          draft.spinner = null;
        }
        return true;
      }

      case "theme.changed": {
        draft.theme = isPlainObj(d.theme) ? d.theme : (d.theme || null);
        intents.push({ type: "theme_changed" });
        return true;
      }

      case "plugin_segments.changed": {
        if (!Array.isArray(d.segments)) return opDataError(draft, name, intents);
        draft.pluginSegments = d.segments.filter(function (segment) {
          return segment && typeof segment.id === "string" && segment.id.length > 0 && typeof segment.text === "string";
        }).slice();
        intents.push({ type: "plugin_segments_changed" });
        return true;
      }

      case "interaction.requested": {
        var iv = isPlainObj(d.interaction) ? d.interaction : null;
        if (!iv || typeof iv.request_id !== "string" || !iv.request_id) return opDataError(draft, name, intents);
        var prevI = draft.pendingInteractions.get(iv.request_id);
        if (prevI && (prevI.version || 1) >= (iv.version || 1)) return true;
        draft.pendingInteractions.set(iv.request_id, iv);
        intents.push({ type: "interaction_requested", interaction: iv, visible: scopeVisible(iv, draft.clientId) });
        return true;
      }

      case "interaction.updated": {
        var uiv = isPlainObj(d.interaction) ? d.interaction : null;
        if (!uiv || typeof uiv.request_id !== "string" || !uiv.request_id) return opDataError(draft, name, intents);
        var prevU = draft.pendingInteractions.get(uiv.request_id);
        if (prevU && (uiv.version || 1) <= (prevU.version || 1)) return true;
        draft.pendingInteractions.set(uiv.request_id, uiv);
        intents.push({
          type: "interaction_updated",
          interaction: uiv,
          mode: d.mode === "set" ? "set" : "update",
          visible: scopeVisible(uiv, draft.clientId)
        });
        return true;
      }

      case "interaction.resolved": {
        if (typeof d.request_id !== "string" || !d.request_id) return opDataError(draft, name, intents);
        var prevR = draft.pendingInteractions.get(d.request_id);
        draft.pendingInteractions.delete(d.request_id);
        intents.push({ type: "interaction_resolved", request_id: d.request_id, data: d });
        if (!prevR || !prevR.sensitive) {
          intents.push({ type: "clear_draft", request_id: d.request_id });
        }
        return true;
      }

      case "composer.prefill": {
        if (isReadOnlyState(draft)) return true;
        if (typeof d.text !== "string") return opDataError(draft, name, intents);
        intents.push({ type: "composer_prefill", text: d.text, mode: normalizedPrefillMode(d) });
        return true;
      }

      case "composer.restore_steering": {
        if (isReadOnlyState(draft) || typeof d.text !== "string" || !d.text) return true;
        var token = typeof d.restore_token === "string" ? d.restore_token : "";
        var toks = (draft.appliedRestoreTokens || []).slice();
        if (token && toks.indexOf(token) >= 0) return true;
        if (token) {
          toks.push(token);
          while (toks.length > RESTORE_TOKEN_MAX) toks.shift();
          draft.appliedRestoreTokens = toks;
        }
        intents.push({ type: "composer_restore_steering", text: d.text, restore_token: token });
        return true;
      }

      case "completion.invalidate": {
        draft.completionGeneration = (draft.completionGeneration || 0) + 1;
        draft.completionOpen = false;
        draft.completionItems = [];
        draft.completionIndex = 0;
        intents.push({ type: "close_popups" });
        return true;
      }

      case "sessions.changed": {
        var list = Array.isArray(d.sessions) ? d.sessions.map(function (s) {
          var c = Object.assign({}, s || {});
          if (c.active === undefined || c.active === null) c.active = c.name === draft.sessionId;
          return c;
        }) : [];
        draft.sessions = list;
        intents.push({ type: "sessions_changed" });
        return true;
      }

      case "tools.changed": {
        // Complete catalogue replacement (never a delta): a client that missed
        // an earlier op converges from this one; an absent list means no tools.
        draft.tools = Array.isArray(d.tools) ? d.tools.slice() : [];
        intents.push({ type: "tools_changed" });
        return true;
      }

      case "ui.modal": {
        var m = isPlainObj(d.modal) ? d.modal : d;
        return enqueueUIModal(draft, m, intents, nowMs, false);
      }

      case "notice": {
        pushToast(draft, d.level, d.text, !!d.sticky, nowMs);
        return true;
      }

      default: {
        draft.unknownOps = (draft.unknownOps || 0) + 1;
        var unames = (draft.unknownOpNames || []).slice();
        if (unames.indexOf(name) < 0) {
          unames.push(name);
          while (unames.length > 16) unames.shift();
        }
        draft.unknownOpNames = unames;
        return true;
      }
    }
  }

  function applySingleOpPublic(state, op, ctx) {
    var draft = cloneState(state);
    var intents = [];
    var ok = applyOpInPlace(draft, op, ctx || {}, intents, false);
    return { state: draft, intents: dedupeResyncIntents(intents), ok: ok, applied: ok };
  }

  function dedupeResyncIntents(intents) {
    var out = [];
    var hasNormal = false;
    var hasForce = false;
    for (var i = 0; i < intents.length; i++) {
      var it = intents[i];
      if (it && it.type === "send_resync") {
        if (it.forceSnapshot) {
          if (!hasForce) {
            out.push(it);
            hasForce = true;
          }
        } else {
          if (!hasNormal && !hasForce) out.push(it);
          hasNormal = true;
        }
        continue;
      }
      out.push(it);
    }
    return out;
  }

  // Pure steer restore token dedup helper shared by controller turn.cancel ack handling.
  function applySteerRestoreTokenPure(state, token) {
    var t = typeof token === "string" ? token : "";
    if (!t) return { state: state, apply: true };
    var cur = Array.isArray(state.appliedRestoreTokens) ? state.appliedRestoreTokens : [];
    if (cur.indexOf(t) >= 0) return { state: state, apply: false };
    var next = cloneState(state);
    var arr = next.appliedRestoreTokens.slice();
    arr.push(t);
    while (arr.length > RESTORE_TOKEN_MAX) arr.shift();
    next.appliedRestoreTokens = arr;
    return { state: next, apply: true };
  }

  // Pure session rotation URL builder (string-only; no URL constructor globals).
  // `mode=` and `ui=` are dropped: the plain fallback and the surface are
  // server-side choices, not per-URL state.
  function buildRotatedURL(sessionId, search, hash) {
    var pathname = "/s/" + encodeURIComponent(String(sessionId || ""));
    var raw = typeof search === "string" ? search : "";
    if (raw.charAt(0) === "?") raw = raw.slice(1);
    var parts = raw ? raw.split("&") : [];
    var kept = [];
    for (var i = 0; i < parts.length; i++) {
      var p = parts[i];
      if (!p) continue;
      var eq = p.indexOf("=");
      var rawK = eq >= 0 ? p.slice(0, eq) : p;
      var key = rawK;
      try { key = decodeURIComponent(rawK.replace(/\+/g, " ")); } catch (e) { key = rawK; }
      if (key === "mode" || key === "ui") continue;
      kept.push(p);
    }
    var qs = kept.join("&");
    var h = "";
    if (typeof hash === "string" && hash) h = hash.charAt(0) === "#" ? hash : "#" + hash;
    var qStr = qs ? "?" + qs : "";
    return { pathname: pathname, search: qStr, hash: h, url: pathname + qStr + h };
  }

  function applySessionRotated(state, env, ctx) {
    var d = env && isPlainObj(env.data) ? env.data : {};
    if (typeof d.new_epoch !== "string" || !d.new_epoch || typeof d.new_session_id !== "string") {
      var bad = cloneState(state);
      bad.opErrors = (bad.opErrors || 0) + 1;
      return { state: bad, intents: [] };
    }
    if (d.new_epoch === state.lastRotatedEpoch || (state.epoch === d.new_epoch && state.snapshotLoaded)) {
      return { state: state, intents: [] };
    }

    var next = cloneState(state);
    var intents = [];

    var orphans = [];
    var oldOpts = Array.isArray(state.optimisticItems) ? state.optimisticItems : [];
    for (var i = 0; i < oldOpts.length; i++) {
      if (oldOpts[i] && typeof oldOpts[i].text === "string" && oldOpts[i].text) {
        orphans.push({ text: oldOpts[i].text, reason: "session_rotated", session_id: state.sessionId || "" });
      }
    }

    var pendingOutbox = [];
    if (state.outbox && typeof state.outbox.forEach === "function") {
      state.outbox.forEach(function (e) { if (e) pendingOutbox.push(e); });
    }
    for (var j = 0; j < pendingOutbox.length; j++) {
      var e = pendingOutbox[j];
      if (e.kind === "prompt.submit" && typeof e.text === "string" && e.text) {
        var dupOrphan = false;
        for (var oi = 0; oi < orphans.length; oi++) {
          if (orphans[oi].text === e.text) { dupOrphan = true; break; }
        }
        if (!dupOrphan) orphans.push({ text: e.text, reason: "session_rotated", session_id: state.sessionId || "" });
      }
      var failedEntry = Object.assign({}, e, { state: "failed", lastError: "session_rotated" });
      intents.push({
        type: "ack",
        entry: failedEntry,
        data: { ok: false, code: "session_rotated", message: CLIENT_LOCAL_MESSAGES.session_rotated }
      });
    }
    if (orphans.length) {
      var prevOrphans = Array.isArray(state.orphanedDrafts) ? state.orphanedDrafts.slice() : [];
      next.orphanedDrafts = prevOrphans.concat(orphans).slice(-32);
    }

    next.lastRotatedEpoch = d.new_epoch;
    next.epoch = d.new_epoch;
    next.sessionId = d.new_session_id;
    next.lastSeq = 0;
    next.snapshotLoaded = false;
    next.needResync = false;
    next.resyncForcePending = false;
    next.resyncAttempts = 0;
    next.resyncTimer = null;
    next.resyncThrottleTimer = null;
    next.gapBuf = new Map();
    next.items = [];
    next.itemsByID = new Map();
    next.toolByCallID = new Map();
    next.goalCardsByID = Object.create(null);
    next.orchestrationCards = Object.create(null);
    next.turnStatuses = Object.create(null);
    next.activeGoal = null;
    next.pendingInteractions = new Map();
    next.steering = [];
    next.followups = [];
    next.steerTargets = defaultSteerTargets();
    next.oldestCursor = "";
    next.optimisticItems = [];
    next.pendingAttachments = [];
    next.outbox = new Map();
    next.completionGeneration = (next.completionGeneration || 0) + 1;
    next.completionOpen = false;
    next.completionItems = [];
    // clientToken and connReadOnly intentionally unchanged (belong to connection).

    intents.push({ type: "cancel_resync_timers" });
    intents.push({ type: "close_popups" });
    intents.push({ type: "clear_session_drafts" });
    intents.push({ type: "session_rotated_dom", session_id: d.new_session_id, clearSecrets: true });

    var built = buildRotatedURL(d.new_session_id, ctx && ctx.search, ctx && ctx.hash);
    intents.push({
      type: "replace_url",
      url: built.url,
      pathname: built.pathname,
      search: built.search,
      session_id: d.new_session_id
    });
    intents.push({ type: "send_resync", forceSnapshot: true });
    intents.push({ type: "focus_composer" });
    intents.push({ type: "render" });

    return { state: next, intents: dedupeResyncIntents(intents) };
  }

  function clearStreamViewFields(next) {
    next.lastSeq = 0;
    next.gapBuf = new Map();
    next.snapshotLoaded = false;
    next.turnStatuses = Object.create(null);
    next.items = [];
    next.itemsByID = new Map();
    next.toolByCallID = new Map();
    next.pendingInteractions = new Map();
  }

  function drainGapBuffer(draft, ctx, intents) {
    while (draft.gapBuf && draft.gapBuf.has(draft.lastSeq + 1)) {
      var nextSeq = draft.lastSeq + 1;
      var buffered = draft.gapBuf.get(nextSeq);
      draft.gapBuf.delete(nextSeq);
      if (!buffered || buffered.t !== "chat.events" || buffered.epoch !== draft.epoch || !Array.isArray(buffered.ops)) {
        break;
      }
      for (var i = 0; i < buffered.ops.length; i++) {
        applyOpInPlace(draft, buffered.ops[i], ctx, intents, false);
      }
      draft.lastSeq = nextSeq;
    }
  }

  function finishGapDrainState(draft, intents) {
    if (draft.gapBuf.size === 0) {
      draft.resyncAttempts = 0;
      draft.resyncTimer = null;
      intents.push({ type: "cancel_gap_timer" });
    }
    if (draft.needResync) {
      draft.needResync = false;
      intents.push({ type: "send_resync", forceSnapshot: false });
    }
  }

  function reduceHelloAck(state, env) {
    var d = isPlainObj(env.data) ? env.data : {};
    var next = cloneState(state);
    var intents = [];

    var dataEpoch = typeof d.epoch === "string" ? d.epoch : "";
    var envEpoch = typeof env.epoch === "string" ? env.epoch : "";
    var targetEpoch = dataEpoch || envEpoch;

    if (targetEpoch && state.epoch && targetEpoch !== state.epoch) {
      clearStreamViewFields(next);
      next.epoch = targetEpoch;
      intents.push({ type: "cancel_resync_timers" });
    }
    if (targetEpoch) next.epoch = targetEpoch;
    next.helloAckSeenEpoch = targetEpoch;
    if (dataEpoch) next.epoch = dataEpoch;

    if (typeof d.client_id === "string" && d.client_id) {
      next.clientId = d.client_id;
      intents.push({ type: "persist_session_client_id", client_id: d.client_id });
    }
    if (typeof d.client_token === "string") {
      next.clientToken = d.client_token;
    }
    if (typeof d.session_id === "string" && d.session_id) next.sessionId = d.session_id;
    next.role = typeof d.role === "string" && d.role ? d.role : "viewer";
    next.connRole = next.role;
    next.connReadOnly = !!d.read_only;

    if (!d.resumed) {
      clearStreamViewFields(next);
      next.resyncTimer = null;
      next.resyncAttempts = 0;
      intents.push({ type: "cancel_resync_timers" });
    } else if (!state.snapshotLoaded || (typeof d.server_seq === "number" && d.server_seq < state.lastSeq)) {
      intents.push({ type: "send_resync", forceSnapshot: true });
    }

    next.connStatus = "live";
    intents.push({ type: "hello_ack", resumed: !!d.resumed });
    intents.push({ type: "render" });
    return { state: next, intents: intents };
  }

  function reduceChatAck(state, env) {
    var id = typeof env.id === "string" ? env.id : "";
    var entry = id && state.outbox ? state.outbox.get(id) : null;
    if (!entry) return { state: state, intents: [] };
    var next = cloneState(state);
    next.outbox.delete(id);
    return {
      state: next,
      intents: [{ type: "ack", entry: entry, data: isPlainObj(env.data) ? env.data : {} }, { type: "render" }]
    };
  }

  function reduceChatError(state, env, ctx) {
    var d = isPlainObj(env.data) ? env.data : {};
    var code = typeof d.code === "string" && d.code ? d.code : "server_error";
    var msg = typeof d.message === "string" ? d.message : "";
    var next = cloneState(state);
    var intents = [];

    pushToast(next, code === "too_many_interactions" ? "warning" : "error", msg || code, false,
      ctx && typeof ctx.nowMs === "number" ? ctx.nowMs : 0);
    var diag = (next.diagnostics || []).slice();
    diag.push({ t: "chat.error", code: code, seq: null });
    if (diag.length > DIAGNOSTICS_MAX) diag = diag.slice(diag.length - DIAGNOSTICS_MAX);
    next.diagnostics = diag;

    if (d.fatal === true) {
      next.fatalCode = code;
      intents.push({ type: "fatal_alert", code: code, text: cleanPlainText(msg || errorMessageFor(code), 512), fatal: true });
      intents.push({ type: "close_transport" });
      if (code === "unsupported_version") {
        next.stopReconnect = true;
      } else {
        intents.push({ type: "schedule_reconnect" });
      }
    }
    intents.push({ type: "render" });
    return { state: next, intents: intents };
  }

  function reduceChatCtrl(state, env, ctx) {
    var op = env.data;
    if (!isPlainObj(op) || typeof op.op !== "string") return { state: state, intents: [] };
    if (scopeTargetMismatch(op, state.clientId)) return { state: state, intents: [] };
    if (!Object.prototype.hasOwnProperty.call(CTRL_OP_ALLOWLIST, op.op)) {
      return { state: state, intents: [] };
    }
    var next = cloneState(state);
    var intents = [];
    applyOpInPlace(next, op, ctx || {}, intents, true);
    // lastSeq never touched by chat.ctrl.
    next.lastSeq = state.lastSeq;
    intents.push({ type: "render" });
    return { state: next, intents: intents };
  }

  function reduceChatBye(state, env) {
    var d = isPlainObj(env.data) ? env.data : {};
    var reason = typeof d.reason === "string" ? d.reason : "";
    var stop = reason === "session ended" || reason === "viewer limit reached";
    var next = cloneState(state);
    next.streamEnded = true;
    next.byeReason = reason;
    if (stop) next.stopReconnect = true;
    return {
      state: next,
      intents: [{ type: "bye", reason: reason, stopReconnect: stop }, { type: "render" }]
    };
  }

  function reduceChatSnapshot(state, env, ctx) {
    if (state.epoch !== "" && env.epoch !== state.epoch) {
      var stale = cloneState(state);
      stale.staleEpoch = (stale.staleEpoch || 0) + 1;
      return { state: stale, intents: [] };
    }
    if (state.snapshotLoaded && typeof env.seq === "number" && env.seq < state.lastSeq) {
      return { state: state, intents: [] };
    }
    var d = env.data;
    if (!isPlainObj(d) || !Array.isArray(d.items) || !isPlainObj(d.status) || !isPlainObj(d.model) || !isPlainObj(d.theme)) {
      return {
        state: state,
        intents: [{ type: "send_resync", forceSnapshot: false }, { type: "render" }]
      };
    }

    var nowMs = ctx && typeof ctx.nowMs === "number" ? ctx.nowMs : 0;
    var next = cloneState(state);
    var intents = [];

    next.items = d.items.slice();
    next.oldestCursor = typeof d.oldest_cursor === "string" ? d.oldest_cursor : "";
    next.status = Object.assign({}, d.status);
    next.model = d.model;
    next.availableModels = Array.isArray(d.available_models) ? d.available_models.slice() : [];
    next.thinkingLevels = Array.isArray(d.thinking_levels) ? d.thinking_levels.slice() : [];
    next.pluginSegments = Array.isArray(d.plugin_segments) ? d.plugin_segments.slice() : [];
    if (typeof d.mode === "string" && d.mode) next.mode = d.mode;
    if (typeof d.autonomy === "string" && d.autonomy) next.autonomy = d.autonomy;
    if (typeof d.major === "string" && d.major) next.major = d.major;
    if (typeof d.autonomy_level === "string" && d.autonomy_level) next.autonomyLevel = d.autonomy_level;
    next.majors = Array.isArray(d.majors) ? d.majors.slice() : [];
    next.activeGoal = d.active_goal || null;
    next.steering = Array.isArray(d.steering) ? d.steering.slice() : [];
    next.followups = Array.isArray(d.followups) ? d.followups.slice() : [];
    next.steerTargets = Array.isArray(d.steer_targets) && d.steer_targets.length ? d.steer_targets.slice() : defaultSteerTargets();
    next.sessions = Array.isArray(d.sessions) ? d.sessions.slice() : [];
    next.tools = Array.isArray(d.tools) ? d.tools.slice() : [];
    next.branches = Array.isArray(d.branches) ? d.branches.slice() : [];
    next.theme = d.theme;
    next.spinner = isPlainObj(d.spinner) ? {
      active: d.spinner.active === true,
      interval: typeof d.spinner.interval === "number" ? d.spinner.interval : 0,
      frames: Array.isArray(d.spinner.frames) ? d.spinner.frames.slice() : []
    } : null;
    next.pluginHotkeys = Array.isArray(d.plugin_hotkeys) ? d.plugin_hotkeys.slice() : [];
    next.recentModals = Array.isArray(d.recent_modals) ? d.recent_modals.slice() : [];
    if (typeof d.session_id === "string" && d.session_id) {
      if (next.sessionId && d.session_id !== next.sessionId) next.turnStatuses = Object.create(null);
      next.sessionId = d.session_id;
    }

    rebuildItemMaps(next);

    // Goal cards from data.goals (if present) or active_goal plus inline goal items.
    var goalMap = Object.create(null);
    if (Array.isArray(d.goals)) {
      for (var g = 0; g < d.goals.length; g++) {
        var gg = d.goals[g];
        if (gg && gg.goal_id !== undefined && gg.goal_id !== null) goalMap[String(gg.goal_id)] = gg;
      }
    } else if (d.active_goal && d.active_goal.goal_id !== undefined && d.active_goal.goal_id !== null) {
      goalMap[String(d.active_goal.goal_id)] = d.active_goal;
    }
    for (var i = 0; i < next.items.length; i++) {
      var it = next.items[i];
      if (it && it.goal && it.goal.goal_id !== undefined && it.goal.goal_id !== null) {
        goalMap[String(it.goal.goal_id)] = it.goal;
      }
    }
    next.goalCardsByID = goalMap;

    var orchMap = Object.create(null);
    if (Array.isArray(d.orchestration)) {
      for (var o = 0; o < d.orchestration.length; o++) {
        var oc = d.orchestration[o];
        if (oc && typeof oc.run_id === "string") orchMap[oc.run_id] = oc;
      }
    }
    for (var j = 0; j < next.items.length; j++) {
      var oi = next.items[j];
      if (oi && oi.orchestration && typeof oi.orchestration.run_id === "string") {
        orchMap[oi.orchestration.run_id] = oi.orchestration;
      }
    }
    next.orchestrationCards = orchMap;

    next.pendingInteractions = new Map();
    var pend = Array.isArray(d.pending_interactions) ? d.pending_interactions : [];
    for (var p = 0; p < pend.length; p++) {
      if (pend[p] && typeof pend[p].request_id === "string") {
        next.pendingInteractions.set(pend[p].request_id, pend[p]);
      }
    }

    next.epoch = typeof env.epoch === "string" ? env.epoch : next.epoch;
    next.lastSeq = typeof env.seq === "number" ? env.seq : (typeof d.seq === "number" ? d.seq : 0);
    next.snapshotLoaded = true;
    next.needResync = false;
    next.resyncAttempts = 0;
    next.resyncForcePending = false;

    pruneOptimisticAgainstItems(next, next.items, false);

    next.gapBuf.forEach(function (_v, k) {
      if (k <= next.lastSeq) next.gapBuf.delete(k);
    });
    drainGapBuffer(next, ctx, intents);
    finishGapDrainState(next, intents);

    // Recent view-only modals not dismissed locally (queued without duplicate toasts).
    var recentIntents = [];
    for (var r = 0; r < next.recentModals.length; r++) {
      enqueueUIModal(next, next.recentModals[r], recentIntents, nowMs, true);
    }

    intents.push({ type: "snapshot_applied" });
    intents.push({ type: "reconcile_interactions" });
    intents.push({ type: "theme_changed" });
    intents.push({ type: "tools_changed" });
    intents.push({ type: "render" });
    return { state: next, intents: dedupeResyncIntents(intents) };
  }

  function reduceChatEvents(state, env, ctx) {
    if (typeof env.seq !== "number" || !isFinite(env.seq) || Math.floor(env.seq) !== env.seq || env.seq < 1 || !Array.isArray(env.ops)) {
      return { state: state, intents: [] };
    }
    if (state.epoch === "" || env.epoch !== state.epoch) {
      var stale = cloneState(state);
      stale.staleEpochDropped = (stale.staleEpochDropped || 0) + 1;
      return { state: stale, intents: [] };
    }
    if (env.seq <= state.lastSeq) {
      return { state: state, intents: [] };
    }

    var next = cloneState(state);
    var intents = [];

    if (!state.snapshotLoaded) {
      if (next.gapBuf.size >= GAP_MAX_BUF && !next.gapBuf.has(env.seq)) {
        next.gapBuf = new Map();
        intents.push({ type: "send_resync", forceSnapshot: true });
      } else {
        next.gapBuf.set(env.seq, env);
        intents.push({ type: "send_resync", forceSnapshot: false });
      }
      intents.push({ type: "ensure_gap_timer" });
      return { state: next, intents: dedupeResyncIntents(intents) };
    }

    if (env.seq === state.lastSeq + 1) {
      for (var i = 0; i < env.ops.length; i++) {
        applyOpInPlace(next, env.ops[i], ctx, intents, false);
      }
      next.lastSeq = env.seq;
      drainGapBuffer(next, ctx, intents);
      finishGapDrainState(next, intents);
      intents.push({ type: "render" });
      return { state: next, intents: dedupeResyncIntents(intents) };
    }

    // Gap: env.seq > state.lastSeq + 1.
    if (next.gapBuf.size >= GAP_MAX_BUF && !next.gapBuf.has(env.seq)) {
      next.gapBuf = new Map();
      intents.push({ type: "send_resync", forceSnapshot: true });
    } else {
      next.gapBuf.set(env.seq, env);
      if (next.gapBuf.size > GAP_MAX_BUF) {
        next.gapBuf = new Map();
        intents.push({ type: "send_resync", forceSnapshot: true });
      } else {
        intents.push({ type: "send_resync", forceSnapshot: false });
      }
    }
    intents.push({ type: "ensure_gap_timer" });
    return { state: next, intents: dedupeResyncIntents(intents) };
  }

  // Pure reduceEnvelope(state, env, ctx) -> { state, intents }.
  // Never touches DOM, storage, WebSocket, fetch, Date.now(), or Math.random().
  function reduceEnvelope(state, env, ctx) {
    state = state || initialState();
    ctx = ctx || {};
    if (!isPlainObj(env)) return { state: state, intents: [] };

    if (env.v !== undefined && env.v !== null && env.v !== PROTOCOL_VERSION) {
      return {
        state: state,
        intents: [
          { type: "fatal_alert", code: "unsupported_version", text: "Unsupported protocol version", fatal: true },
          { type: "close_transport" }
        ]
      };
    }

    switch (env.t) {
      case "chat.hello_ack":
        return reduceHelloAck(state, env);
      case "chat.ack":
        return reduceChatAck(state, env);
      case "chat.error":
        return reduceChatError(state, env, ctx);
      case "chat.ctrl":
        return reduceChatCtrl(state, env, ctx);
      case "session.rotated":
        return applySessionRotated(state, env, ctx);
      case "chat.bye":
        return reduceChatBye(state, env);
      case "chat.snapshot":
        return reduceChatSnapshot(state, env, ctx);
      case "chat.events":
        return reduceChatEvents(state, env, ctx);
      default:
        return { state: state, intents: [] };
    }
  }

  // ---------------------------------------------------------------------------
  // Incremental SSE parser (string chunks; no URL/EventSource globals).
  // ---------------------------------------------------------------------------

  function parseSSEBlock(rawEvent, acc) {
    var lines = rawEvent.split("\n");
    var dataLines = [];
    var id = null;
    var evName = "";
    for (var i = 0; i < lines.length; i++) {
      var line = lines[i];
      if (!line || line.charAt(0) === ":") continue; // comment / keepalive
      var colon = line.indexOf(":");
      var field = colon >= 0 ? line.slice(0, colon) : line;
      var val = colon >= 0 ? line.slice(colon + 1) : "";
      if (val.charAt(0) === " ") val = val.slice(1);
      if (field === "data") dataLines.push(val);
      else if (field === "id") { if (val.indexOf("\u0000") < 0) id = val; }
      else if (field === "event") evName = val;
      else if (field === "retry") {
        if (/^\d+$/.test(val)) {
          acc.retryMS = parseInt(val, 10);
          acc.hasRetry = true;
        }
      }
    }
    if (dataLines.length === 0) {
      if (id !== null) acc.lastEventId = id;
      return null;
    }
    var dataStr = dataLines.join("\n");
    if (id !== null) acc.lastEventId = id;
    var parsed = null;
    try { parsed = JSON.parse(dataStr); } catch (e) { parsed = null; }
    return {
      data: dataStr,
      id: id,
      event: evName,
      parsed: parsed,
      json: parsed,
      envelope: isPlainObj(parsed) ? parsed : null
    };
  }

  // parseSSEChunk(accObj, chunkStr) OR parseSSEChunk(chunkStr).
  function parseSSEChunk(a, b) {
    var isBytes = typeof Uint8Array !== "undefined" && a instanceof Uint8Array;
    var acc;
    var chunk;
    if (typeof a === "string" || isBytes) {
      acc = { buf: "", lastEventId: "", retryMS: 0, hasRetry: false };
      chunk = a;
    } else {
      acc = a && typeof a === "object" ? a : { buf: "" };
      if (typeof acc.buf !== "string") acc.buf = "";
      if (typeof acc.lastEventId !== "string") acc.lastEventId = "";
      chunk = typeof b === "string" ? b : "";
    }
    if (chunk) {
      var text = typeof chunk === "string" ? chunk : decodeUTF8Bytes(chunk);
      acc.buf += text.replace(/\r\n/g, "\n").replace(/\r/g, "\n");
    }
    // Also support double-newline and \r\r separators after normalization.
    var events = [];
    var buf = acc.buf;
    var pos = 0;
    while (pos < buf.length) {
      var idx = buf.indexOf("\n\n", pos);
      if (idx < 0) break;
      var rawEvent = buf.slice(pos, idx);
      pos = idx + 2;
      var ev = parseSSEBlock(rawEvent, acc);
      if (ev) events.push(ev);
    }
    var rest = buf.slice(pos);
    // Bound pathological unterminated line buffers (256 KiB guard).
    if (rest.length > 262144) rest = rest.slice(rest.length - 262144);
    acc.buf = rest;
    var out = {
      events: events,
      rest: rest,
      buf: rest,
      remaining: rest,
      lastEventId: acc.lastEventId || "",
      retryMS: acc.retryMS || 0
    };
    if (typeof a === "object" && a !== null && b !== undefined) {
      out.state = acc;
    } else {
      out.state = { buf: rest, lastEventId: acc.lastEventId || "", retryMS: acc.retryMS || 0 };
    }
    return out;
  }

  function decodeUTF8Bytes(u8) {
    if (typeof TextDecoder === "function") {
      try { return new TextDecoder("utf-8").decode(u8); } catch (e) { /* fallback below */ }
    }
    var out = "";
    var i = 0;
    while (i < u8.length) {
      var b0 = u8[i++];
      if (b0 < 0x80) { out += String.fromCharCode(b0); continue; }
      if (b0 < 0xe0 && i < u8.length) {
        out += String.fromCharCode(((b0 & 0x1f) << 6) | (u8[i++] & 0x3f));
      } else if (b0 < 0xf0 && i + 1 < u8.length) {
        var b1 = u8[i++], b2 = u8[i++];
        out += String.fromCharCode(((b0 & 0x0f) << 12) | ((b1 & 0x3f) << 6) | (b2 & 0x3f));
      } else if (i + 2 < u8.length) {
        var c1 = u8[i++], c2 = u8[i++], c3 = u8[i++];
        var cp = ((b0 & 7) << 18) | ((c1 & 0x3f) << 12) | ((c2 & 0x3f) << 6) | (c3 & 0x3f);
        cp -= 0x10000;
        out += String.fromCharCode(0xd800 + (cp >> 10), 0xdc00 + (cp & 0x3ff));
      } else break;
    }
    return out;
  }

  // ---------------------------------------------------------------------------
  // Default HTTP JSON seam and FormData factory (tests inject G._requestJSON).
  // ---------------------------------------------------------------------------

  function defaultRequestJSON(url, opts) {
    opts = opts || {};
    var headers = {};
    var srcH = opts.headers || {};
    Object.keys(srcH).forEach(function (k) {
      if (srcH[k] !== undefined && srcH[k] !== null && srcH[k] !== "") headers[k] = String(srcH[k]);
    });
    var isFormData = false;
    if (opts.body && typeof opts.body === "object") {
      if (opts.body.__isFormData === true) isFormData = true;
      else if (typeof window.FormData === "function" && opts.body instanceof window.FormData) isFormData = true;
    }
    var body = opts.body;
    if (opts.rawBody === true || isFormData) {
      Object.keys(headers).forEach(function (k) {
        if (k.toLowerCase() === "content-type") delete headers[k];
      });
    } else if (body !== undefined && body !== null) {
      if (typeof body !== "string") body = JSON.stringify(body);
      var hasCT = false;
      Object.keys(headers).forEach(function (k) { if (k.toLowerCase() === "content-type") hasCT = true; });
      if (!hasCT) headers["Content-Type"] = "application/json";
    }

    var fetchOpts = {
      method: opts.method || "GET",
      credentials: opts.credentials || "same-origin",
      headers: headers
    };
    if (body !== undefined && body !== null) fetchOpts.body = body;
    if (opts.signal) fetchOpts.signal = opts.signal;

    return new Promise(function (resolve) {
      var f = window.fetch;
      if (typeof f !== "function") {
        resolve({ ok: false, status: 0, data: null, retryAfterMS: 0 });
        return;
      }
      f.call(window, url, fetchOpts).then(function (resp) {
        var status = resp && typeof resp.status === "number" ? resp.status : 0;
        var ok = !!(resp && resp.ok);
        var retryAfterMS = 0;
        if (resp && resp.headers && typeof resp.headers.get === "function") {
          var ra = resp.headers.get("Retry-After");
          if (ra) {
            var sec = parseInt(ra, 10);
            if (isFinite(sec) && sec >= 0) retryAfterMS = sec * 1000;
          }
        }
        if (!resp || typeof resp.json !== "function") {
          resolve({ ok: ok, status: status, data: null, retryAfterMS: retryAfterMS });
          return;
        }
        resp.json().then(function (data) {
          resolve({ ok: ok, status: status, data: data, retryAfterMS: retryAfterMS });
        }, function () {
          resolve({ ok: ok, status: status, data: null, retryAfterMS: retryAfterMS });
        });
      }, function () {
        resolve({ ok: false, status: 0, data: null, retryAfterMS: 0 });
      });
    });
  }

  if (typeof G._requestJSON !== "function") G._requestJSON = defaultRequestJSON;
  if (typeof G._createFormData !== "function") {
    G._createFormData = function () { return new window.FormData(); };
  }

  // ---------------------------------------------------------------------------
  // Controller (DOM side effects, timers, WS/SSE transport, outbox, boot).
  // ---------------------------------------------------------------------------

  function mintClientID() {
    return "ci_" + G._randHex(16);
  }

  function isValidClientID(cid) {
    return typeof cid === "string" && /^ci_[0-9a-f]{32}$/.test(cid);
  }

  function createController(bootOpts) {
    var doc = window.document;
    var bodyEl = doc && doc.body ? doc.body : null;
    var bodyDS = bodyEl && bodyEl.dataset ? bodyEl.dataset : {};

    var sessionId = bootOpts.sessionId !== undefined ? String(bootOpts.sessionId || "")
      : (typeof bodyDS.session === "string" ? bodyDS.session : "");
    var serverRO = bootOpts.serverReadOnly !== undefined ? !!bootOpts.serverReadOnly
      : (bodyDS.serverReadOnly === "true" || (bodyEl && bodyEl.getAttribute("data-server-read-only") === "true"));

    var storedCID = G.storage ? G.storage.getSession("goa.chat.clientId") : "";
    var clientID = isValidClientID(storedCID) ? storedCID : mintClientID();
    if (!isValidClientID(storedCID) && G.storage) G.storage.setSession("goa.chat.clientId", clientID);

    var dismissed = G.storage ? G.storage.loadDismissedModals() : [];
    var state = initialState({
      sessionId: sessionId,
      serverReadOnly: serverRO,
      clientId: clientID,
      dismissedModals: dismissed
    });

    var destroyed = false;
    var ws = null;
    var wsHelloAck = false;
    var wsGen = 0;
    var sseAbort = null;
    var sseGen = 0;
    var transportMode = bootOpts.transport || detectTransportPref();
    var connStatus = "connecting";
    var reconnectTimer = null;
    var reconnectAttempt = 0;
    var reconnectRetryAfterMS = 0;
    var gapTimerHandle = null;
    var resyncThrottleTimer = null;
    var resyncSentOnce = false;
    var outboxTimers = Object.create(null);
    var entrySentConnGen = Object.create(null);
    var connGen = 0;
    var autoTokenRetries = 0;
    var ackLog = [];
    var lastHistoryAnchor = null;
    var historyAnchorPending = false;

    function detectTransportPref() {
      var search = window.location && typeof window.location.search === "string" ? window.location.search : "";
      var m = /[?&]transport=(ws|sse)\b/.exec(search);
      if (m) return m[1];
      if (typeof window.WebSocket !== "function") return "sse";
      return "ws";
    }

    function setState(next) {
      state = next;
      G._activeState = state;
      return state;
    }

    function getState() { return state; }

    function apiURL(path) {
      var p = String(path || "");
      var sid = state.sessionId || "";
      if (!sid) return p;
      return p + (p.indexOf("?") >= 0 ? "&" : "?") + "s=" + encodeURIComponent(sid);
    }

    function setConnStatus(nextStatus) {
      if (connStatus === nextStatus) return;
      var prev = connStatus;
      connStatus = nextStatus;
      state.connStatus = nextStatus;
      state.reconnectAttempts = reconnectAttempt;
      if (G.ui && G.ui.onConnectionStatusChange) G.ui.onConnectionStatusChange(prev, nextStatus);
      requestRender();
    }

    function requestRender() {
      if (destroyed || !doc || ctx.inRender) return;
      ctx.inRender = true;
      try {
        if (G.ui && G.ui.render) G.ui.render(ctx);
      } finally {
        ctx.inRender = false;
      }
    }

    var lastAckModalOnly = false;

    function requestModalRender() {
      if (destroyed || !doc || ctx.inRender) return;
      ctx.inRender = true;
      try {
        if (G.ui && G.ui.renderModals) G.ui.renderModals(ctx);
        else if (G.ui && G.ui.render) G.ui.render(ctx);
      } finally {
        ctx.inRender = false;
      }
    }

    function addToast(level, text, sticky, actionLabel, actionFn) {
      if (G.ui && G.ui.addLocalToast) return G.ui.addLocalToast(level, text, sticky, actionLabel, actionFn);
      return null;
    }

    function announcePolite(text) {
      if (G.ui && G.ui.announcePolite) G.ui.announcePolite(text);
    }

    function showPersistentBanner(text) {
      if (!doc) return;
      var notices = doc.getElementById("gchat-notices");
      if (!notices) return;
      var bannerID = "gchat-persistent-banner";
      var b = doc.getElementById(bannerID);
      if (!b) {
        b = doc.createElement("div");
        b.setAttribute("id", bannerID);
        b.setAttribute("class", "gchat-banner gchat-banner-warning");
        b.setAttribute("role", "status");
        var msgP = doc.createElement("p");
        msgP.setAttribute("class", "gchat-banner-text");
        b.appendChild(msgP);
        var retryB = doc.createElement("button");
        retryB.setAttribute("type", "button");
        retryB.setAttribute("class", "gchat-btn");
        retryB.setAttribute("id", "gchat-reconnect-retry");
        retryB.textContent = "Retry connection";
        retryB.addEventListener("click", function () { reconnectTransport(); });
        b.appendChild(retryB);
        notices.appendChild(b);
      }
      var p = b.children && b.children[0];
      if (p) p.textContent = cleanPlainText(text, 400);
      else b.textContent = cleanPlainText(text, 400);
    }

    function setAlertText(text) {
      if (!doc) return;
      var al = doc.getElementById("gchat-alerts");
      if (al) al.textContent = cleanPlainText(text, 512);
    }

    function focusComposerSafe() {
      if (!doc) return;
      var input = doc.getElementById("gchat-input");
      if (input && typeof input.focus === "function" && !input.disabled) {
        try { input.focus(); } catch (e) { /* ignore */ }
      }
    }

    function clearGapTimer() {
      if (gapTimerHandle !== null && gapTimerHandle !== undefined) {
        G._clock.clearTimeout(gapTimerHandle);
      }
      gapTimerHandle = null;
      if (state.resyncTimer !== null) state.resyncTimer = null;
    }

    function armGapTimer() {
      if (gapTimerHandle !== null || destroyed) return;
      gapTimerHandle = G._clock.setTimeout(onGapTimerFire, GAP_TIMER_MS);
      state.resyncTimer = gapTimerHandle;
    }

    function onGapTimerFire() {
      gapTimerHandle = null;
      state.resyncTimer = null;
      if (destroyed || state.stopReconnect || state.fatalCode === "unsupported_version") return;
      if (!state.gapBuf || state.gapBuf.size === 0) {
        state.resyncAttempts = 0;
        return;
      }
      var next = cloneState(state);
      next.resyncAttempts = (next.resyncAttempts || 0) + 1;
      setState(next);
      if (next.resyncAttempts >= 8) {
        doReload();
        return;
      }
      sendResync({ forceSnapshot: next.resyncAttempts >= 5 });
      armGapTimer();
    }

    function clearResyncThrottleTimer() {
      if (resyncThrottleTimer !== null) {
        G._clock.clearTimeout(resyncThrottleTimer);
        resyncThrottleTimer = null;
      }
      if (state.resyncThrottleTimer !== null) state.resyncThrottleTimer = null;
    }

    function cancelAllResyncTimers() {
      clearGapTimer();
      clearResyncThrottleTimer();
      state.resyncTimer = null;
      state.resyncThrottleTimer = null;
      state.resyncForcePending = false;
      state.resyncAttempts = 0;
    }

    function doReload() {
      if (window.location && typeof window.location.reload === "function") {
        window.location.reload();
      }
    }

    function flushSendResync() {
      if (destroyed || state.stopReconnect) return;
      resyncSentOnce = true;
      state.lastResyncSentAt = G._clock.now();
      var forceNow = !!state.resyncForcePending;
      state.resyncForcePending = false;
      var env = {
        v: PROTOCOL_VERSION,
        t: "chat.resync",
        data: { since: state.lastSeq, epoch: state.epoch || "", force_snapshot: forceNow }
      };
      var raw = JSON.stringify(env);
      if (ws && ws.readyState === 1 && wsHelloAck) {
        try { ws.send(raw); return; } catch (e) { /* fall through to HTTP */ }
      }
      if (state.clientToken) {
        var headers = {
          "Content-Type": "application/json",
          "X-Goa-Client-Token": state.clientToken
        };
        G._requestJSON(apiURL("/chat/actions"), {
          method: "POST",
          credentials: "same-origin",
          headers: headers,
          body: raw
        }).then(function (res) {
          if (res && res.data && res.data.t === "chat.ack") receiveEnvelope(res.data);
        }, function () { /* throttled resync will retry */ });
      }
    }

    function sendResync(opts) {
      opts = opts || {};
      var force = !!opts.forceSnapshot;
      if (force) state.resyncForcePending = true;
      var now = G._clock.now();
      var wait = RESYNC_MIN_INTERVAL_MS - (now - (state.lastResyncSentAt || 0));
      if (resyncSentOnce && wait <= 0 && resyncThrottleTimer === null) {
        flushSendResync();
      } else if (!resyncSentOnce && resyncThrottleTimer === null) {
        flushSendResync();
      } else if (resyncThrottleTimer === null) {
        var delay = resyncSentOnce ? Math.max(1, wait) : 0;
        resyncThrottleTimer = G._clock.setTimeout(function () {
          resyncThrottleTimer = null;
          state.resyncThrottleTimer = null;
          if (destroyed) return;
          sendResync({ forceSnapshot: state.resyncForcePending });
        }, delay);
        state.resyncThrottleTimer = resyncThrottleTimer;
      }
    }

    function clearOutboxTimer(id) {
      if (Object.prototype.hasOwnProperty.call(outboxTimers, id)) {
        G._clock.clearTimeout(outboxTimers[id]);
        delete outboxTimers[id];
      }
    }

    function armOutboxTimer(id) {
      clearOutboxTimer(id);
      outboxTimers[id] = G._clock.setTimeout(function () {
        onOutboxTimeout(id);
      }, OUTBOX_TIMEOUT_MS);
    }

    function onOutboxTimeout(id) {
      delete outboxTimers[id];
      if (destroyed) return;
      var entry = state.outbox.get(id);
      if (!entry) return;
      var now = G._clock.now();
      if ((entry.retries || 0) === 0 && !entry.retransmitted) {
        var next = cloneState(state);
        var e2 = Object.assign({}, entry, {
          retransmitted: true,
          retries: 1,
          sentAt: now,
          state: "pending"
        });
        next.outbox.set(id, e2);
        setState(next);
        transmitEntry(e2);
        armOutboxTimer(id);
        requestRender();
        return;
      }
      var nextFail = cloneState(state);
      nextFail.outbox.delete(id);
      setState(nextFail);
      var failedCopy = Object.assign({}, entry, { state: "failed", lastError: "ack_timeout" });
      handleAck(failedCopy, {
        ok: false,
        code: "ack_timeout",
        message: CLIENT_LOCAL_MESSAGES.ack_timeout
      });
    }

    function handleHTTPActionResponse(entry, res) {
      if (!res) {
        receiveEnvelope({
          v: PROTOCOL_VERSION, t: "chat.ack", id: entry.id,
          data: { ok: false, code: "ack_timeout", message: CLIENT_LOCAL_MESSAGES.ack_timeout }
        });
        return;
      }
      if (res.data && typeof res.data === "object" && res.data.t === "chat.ack") {
        receiveEnvelope(res.data);
        return;
      }
      if (res.data && typeof res.data === "object" && res.data.error && typeof res.data.error === "object") {
        var eobj = res.data.error;
        receiveEnvelope({
          v: PROTOCOL_VERSION, t: "chat.ack", id: entry.id,
          data: {
            ok: false,
            code: normalizeErrorCode(eobj.code || httpStatusFallbackCode(res.status)),
            message: cleanPlainText(eobj.message || "", 512)
          }
        });
        return;
      }
      if (!res.ok) {
        receiveEnvelope({
          v: PROTOCOL_VERSION, t: "chat.ack", id: entry.id,
          data: {
            ok: false,
            code: httpStatusFallbackCode(res.status),
            message: res.status === 401 ? "Authentication or connection token required — reconnecting" :
              (res.status === 403 ? "Forbidden (check origin/auth)" : "Request failed (HTTP " + res.status + ")")
          }
        });
      }
    }

    function httpStatusFallbackCode(status) {
      if (status === 401) return "client_token_invalid";
      if (status === 403) return "read_only";
      if (status === 404) return "not_found";
      if (status === 409) return "stale_session";
      if (status === 413) return "payload_too_large";
      if (status === 415) return "unsupported_media_type";
      if (status === 429) return "rate_limited";
      if (status === 503) return "command_loop_busy";
      return "internal_error";
    }

    function transmitEntry(entry) {
      if (destroyed || !entry || entry.state === "failed") return;
      var gen = connGen;
      if (ws && ws.readyState === 1 && wsHelloAck) {
        try {
          ws.send(entry.envelopeRaw);
          entrySentConnGen[entry.id] = gen;
          return;
        } catch (e) { /* try HTTP below if token exists */ }
      }
      if (state.clientToken) {
        var headers = { "Content-Type": "application/json" };
        if (entry.kind !== "ping") headers["X-Goa-Client-Token"] = state.clientToken;
        entrySentConnGen[entry.id] = gen;
        G._requestJSON(apiURL("/chat/actions"), {
          method: "POST",
          credentials: "same-origin",
          headers: headers,
          body: entry.envelopeRaw
        }).then(function (res) {
          handleHTTPActionResponse(entry, res);
        }, function () {
          // Leave in outbox for 20s timer/reconnect flush rather than dropping silently.
        });
      }
      // If neither WS-open nor clientToken yet: stay state:"pending" in outbox until hello_ack.
    }

    function flushOutboxOnHello() {
      var now = G._clock.now();
      var entries = [];
      state.outbox.forEach(function (e) { if (e && e.state !== "failed") entries.push(e); });
      for (var i = 0; i < entries.length; i++) {
        var e = entries[i];
        if (state.outbox.get(e.id) !== e) continue;
        var lastGen = entrySentConnGen[e.id] || 0;
        if (lastGen === connGen) {
          // Already sent on this connection (e.g. HTTP fallback before hello_ack); ensure timer armed.
          if (!Object.prototype.hasOwnProperty.call(outboxTimers, e.id)) armOutboxTimer(e.id);
          continue;
        }
        if (lastGen !== 0) {
          if ((e.retries || 0) !== 0) continue;
          if (now - (e.sentAt || 0) > OUTBOX_TIMEOUT_MS) continue;
          var next = cloneState(state);
          var upd = Object.assign({}, e, { retries: 1, retransmitted: true, sentAt: now, state: "pending" });
          next.outbox.set(e.id, upd);
          setState(next);
          transmitEntry(upd);
          armOutboxTimer(e.id);
          continue;
        }
        var n2 = cloneState(state);
        var u2 = Object.assign({}, e, { sentAt: now, state: "pending" });
        n2.outbox.set(e.id, u2);
        setState(n2);
        transmitEntry(u2);
        armOutboxTimer(e.id);
      }
    }

    function sendAction(kind, bodyObj, opts) {
      if (destroyed) return null;
      opts = opts || {};
      bodyObj = isPlainObj(bodyObj) ? bodyObj : {};
      if (!ACTION_KIND_MAP[kind]) return null;
      if (kind !== "ping" && isReadOnlyState(state)) return null;
      if (state.outbox.size >= OUTBOX_MAX) {
        addToast("warning", "Too many pending actions; wait for acknowledgements", false);
        return null;
      }
      var wantOpt = kind === "prompt.submit" && opts.optimistic && !opts.noOptimistic;
      if (wantOpt && state.optimisticItems.length >= OPTIMISTIC_MAX) {
        addToast("warning", "Too many unsent messages — wait for delivery", false);
        return null;
      }

      var id = typeof opts.id === "string" && opts.id ? opts.id : ("act_" + G._randHex(16));
      var crid = "";
      if (kind === "prompt.submit") {
        crid = typeof opts.clientRequestId === "string" && opts.clientRequestId
          ? opts.clientRequestId : ("crq_" + G._randHex(16));
      }
      var actionBody = { kind: kind, body: bodyObj };
      if (crid) actionBody.client_request_id = crid;
      var rawBody = JSON.stringify(actionBody);
      var env = { v: PROTOCOL_VERSION, t: "chat.action", id: id, data: actionBody };
      var rawEnv = JSON.stringify(env);

      var optID = opts.optimistic
        ? (opts.optimistic.optimisticID || opts.optimistic.id || ("opt_" + crid)) : "";

      var entry = {
        id: id,
        actionId: id,
        kind: kind,
        bodyData: actionBody,
        bodyObj: bodyObj,
        env: env,
        envelopeRaw: rawEnv,
        rawBody: rawBody,
        sentAt: G._clock.now(),
        retries: 0,
        retransmitted: false,
        clientRequestId: crid,
        optimisticID: optID || undefined,
        meta: opts.meta || null,
        state: "pending",
        text: typeof bodyObj.text === "string" ? bodyObj.text : undefined
      };

      var next = cloneState(state);
      next.outbox.set(id, entry);
      if (wantOpt) {
        var optCopy = Object.assign({}, opts.optimistic, {
          optimisticID: optID,
          action_id: id,
          client_request_id: opts.optimistic.client_request_id || crid
        });
        if (canonicalTimestampMs(optCopy) <= 0) optCopy.created_at_ms = entry.sentAt;
        next.optimisticItems = next.optimisticItems.concat([optCopy]);
      }
      setState(next);
      transmitEntry(entry);
      armOutboxTimer(id);
      // Modal responses and tool toggles only touch outbox bookkeeping; never
      // rebuild stream, session list or topbar just to queue the action.
      if (kind === "interaction.respond" || kind === "tool.set") requestModalRender();
      else requestRender();
      return id;
    }

    function findOptimisticIndex(list, entry) {
      var i;
      for (i = 0; i < list.length; i++) {
        if (list[i] && entry.id && list[i].action_id === entry.id) return i;
      }
      if (entry.optimisticID) {
        for (i = 0; i < list.length; i++) {
          if (list[i] && list[i].optimisticID === entry.optimisticID) return i;
        }
      }
      var crid = entry.clientRequestId || (entry.bodyData && entry.bodyData.client_request_id) || "";
      if (crid) {
        for (i = 0; i < list.length; i++) {
          if (list[i] && list[i].client_request_id === crid) return i;
        }
      }
      return -1;
    }

    function markOptimisticFailed(entry, code, msg) {
      var cur = Array.isArray(state.optimisticItems) ? state.optimisticItems : [];
      var idx = findOptimisticIndex(cur, entry);
      if (idx < 0) return;
      var copy = Object.assign({}, cur[idx], {
        status: "failed",
        failed: true,
        error_code: normalizeErrorCode(code),
        error: cleanPlainText(msg || "Message could not be sent", 300)
      });
      var nextList = cur.slice();
      nextList[idx] = copy;
      var next = cloneState(state);
      next.optimisticItems = nextList;
      setState(next);
    }

    function handleAck(entry, data) {
      lastAckModalOnly = false;
      if (!entry) return;
      clearOutboxTimer(entry.id);
      data = isPlainObj(data) ? data : {};

      if (state.outbox.has(entry.id)) {
        var nx = cloneState(state);
        nx.outbox.delete(entry.id);
        setState(nx);
      }

      var code = data.ok === true ? "" : normalizeErrorCode(data.code || "internal_error");
      ackLog.push({
        id: entry.id,
        kind: entry.kind,
        ok: data.ok === true,
        code: code,
        atMS: G._clock.now()
      });
      if (ackLog.length > 512) ackLog.splice(0, ackLog.length - 512);

      if (entry.kind === "interaction.respond") {
        if (G.modal && G.modal.onAck) G.modal.onAck(ctx, entry, data);
        lastAckModalOnly = true;
        requestModalRender();
        return;
      }

      // tool.set owns a row-level busy state inside the Tools palette. A failure
      // stays inline there (and falls through to the standard toast when the
      // palette is closed, so a background failure is never silent).
      if (entry.kind === "tool.set" && G.modal && G.modal.onToolSetAck) {
        var handledToolAck = G.modal.onToolSetAck(ctx, entry, data) === true;
        if (data.ok === true || handledToolAck) {
          lastAckModalOnly = true;
          if (G.ui && G.ui.syncToolsButton) G.ui.syncToolsButton();
          requestModalRender();
          return;
        }
      }

      if (data.ok === true) {
        if (entry.kind === "prompt.submit" && data.result &&
            typeof data.result.delivered_as === "string" && data.result.delivered_as !== "new_turn") {
          var next = cloneState(state);
          next.optimisticItems = state.optimisticItems.filter(function (o) {
            if (!o) return false;
            if (entry.optimisticID && o.optimisticID === entry.optimisticID) return false;
            if (entry.id && o.action_id === entry.id) return false;
            return true;
          });
          setState(next);
        }
        if (entry.kind === "turn.cancel" && data.result &&
            typeof data.result.restored_steering === "string" && data.result.restored_steering !== "") {
          var rtext = data.result.restored_steering;
          var rtoken = typeof data.result.restore_token === "string" && data.result.restore_token
            ? data.result.restore_token : (entry.id || "");
          var pr = applySteerRestoreTokenPure(state, rtoken);
          if (pr.apply) {
            setState(pr.state);
            if (!isReadOnlyState(state) && G.ui && G.ui.applyRestoreSteeringMerge) {
              G.ui.applyRestoreSteeringMerge(ctx, rtext);
            }
          }
        }
      } else {
        var msg = errorMessageFor(code, typeof data.message === "string" ? cleanPlainText(data.message, 300) : "");
        if (code === "client_token_invalid") {
          if (autoTokenRetries < 1) {
            autoTokenRetries++;
            reconnectTransport();
          }
        } else if (code === "stale_session") {
          showPersistentBanner("Session changed in another tab — reloading current session");
          sendResync({ forceSnapshot: true });
        }
        if (entry.kind === "prompt.submit") {
          markOptimisticFailed(entry, code, msg);
        } else if (code !== "stale_session") {
          var lvl = (code === "rate_limited" || code === "command_loop_busy" || code === "command_busy" ||
            code === "turn_busy" || code === "ack_timeout") ? "warning" : "error";
          var label = null;
          var fn = null;
          if (code === "ack_timeout" && entry.kind !== "interaction.respond") {
            label = "Retry";
            fn = (function (ek, eb) {
              return function () { sendAction(ek, eb, null); };
            })(entry.kind, entry.bodyObj || {});
          }
          addToast(lvl, msg, false, label, fn);
        }
      }

      if (G.ui && G.ui.onSteerRemoveAck) G.ui.onSteerRemoveAck(ctx, entry, data);
      requestRender();
    }

    // -----------------------------------------------------------------------
    // Intents execution (pure reducer output -> DOM/transport side effects).
    // -----------------------------------------------------------------------

    function executeIntents(intents) {
      if (!Array.isArray(intents) || !intents.length) return;
      for (var i = 0; i < intents.length; i++) {
        executeOneIntent(intents[i]);
      }
    }

    function executeOneIntent(inIt) {
      if (!inIt || typeof inIt.type !== "string") return;
      switch (inIt.type) {
        case "ack":
          handleAck(inIt.entry, inIt.data);
          break;
        case "send_resync":
          sendResync({ forceSnapshot: !!inIt.forceSnapshot });
          break;
        case "ensure_gap_timer":
          armGapTimer();
          break;
        case "cancel_gap_timer":
          clearGapTimer();
          break;
        case "cancel_resync_timers":
          cancelAllResyncTimers();
          break;
        case "composer_prefill":
          if (G.ui && G.ui.applyComposerPrefillIntent) G.ui.applyComposerPrefillIntent(ctx, inIt.text, inIt.mode);
          break;
        case "composer_restore_steering":
          if (!isReadOnlyState(state) && G.ui && G.ui.applyRestoreSteeringMerge) {
            G.ui.applyRestoreSteeringMerge(ctx, inIt.text);
          }
          break;
        case "persist_session_client_id":
          if (G.storage) G.storage.setSession("goa.chat.clientId", inIt.client_id);
          break;
        case "clear_session_drafts":
          if (G.storage) G.storage.clearAllDrafts();
          break;
        case "clear_draft":
          if (G.storage && inIt.request_id) G.storage.clearDraft(inIt.request_id, false);
          break;
        case "persist_dismissed_modal":
          if (G.storage) G.storage.persistDismissedModals(state.dismissedModals);
          break;
        case "replace_url":
          if (window.history && typeof window.history.replaceState === "function") {
            try { window.history.replaceState(null, "", inIt.url || (inIt.pathname + (inIt.search || ""))); } catch (e) { /* ignore */ }
          }
          break;
        case "session_rotated_dom":
          applySessionRotatedDOM(inIt.session_id);
          break;
        case "fatal_alert":
          applyFatalAlert(inIt);
          break;
        case "reload":
          doReload();
          break;
        case "close_transport":
          closeCurrentTransport(false);
          break;
        case "schedule_reconnect":
          scheduleReconnect();
          break;
        case "bye":
          applyByeUI(inIt);
          break;
        case "close_popups":
          if (G.ui && G.ui.closeCompletion) G.ui.closeCompletion();
          break;
        case "interaction_requested":
          if (G.ui && G.ui.onInteractionRequestedNotice) G.ui.onInteractionRequestedNotice(inIt.interaction, inIt.visible);
          break;
        case "interaction_updated":
          if (inIt.mode === "set" && inIt.visible && G.modal && G.modal.openInteraction) {
            G.modal.openInteraction(ctx, inIt.interaction, { mode: "set" });
          }
          break;
        case "interaction_resolved":
          if (G.modal && G.modal.handleInteractionResolved) G.modal.handleInteractionResolved(ctx, inIt.data || inIt);
          break;
        case "tools_changed":
          if (G.ui && G.ui.onToolsChanged) G.ui.onToolsChanged(state.tools);
          break;
        case "history_reset":
          historyAnchorPending = true;
          break;
        case "announce":
          announcePolite(inIt.text);
          break;
        case "focus_composer":
          focusComposerSafe();
          break;
        default:
          break;
      }
    }

    function applySessionRotatedDOM(sid) {
      if (G.modal && G.modal.closeAllBrokerDialogs) {
        G.modal.closeAllBrokerDialogs({ suppressFocusRestore: false, clearSecretsOnly: true });
      }
      if (G.modal) {
        G.modal.activeComposerPromptRequestID = null;
      }
      if (doc && doc.body) {
        if (doc.body.dataset) doc.body.dataset.session = sid;
        doc.body.setAttribute("data-session", sid);
      }
      if (G.modal && G.modal.reconcileComposerPrompt) {
        G.modal.reconcileComposerPrompt(ctx);
      }
    }

    function applyFatalAlert(inIt) {
      var code = inIt.code || "";
      var msg = cleanPlainText(inIt.text || "Connection error", 400);
      if (code === "unsupported_version") {
        var alertText = "Unsupported protocol version — reload or open console view";
        setAlertText(alertText);
        showPersistentBanner(alertText);
        state.stopReconnect = true;
        state.fatalCode = code;
        closeCurrentTransport(false);
      } else {
        showPersistentBanner(msg);
      }
    }

    function applyByeUI(inIt) {
      var reason = inIt.reason || "";
      closeCurrentTransport(false);
      if (reason === "session ended") {
        setAlertText("Session ended");
        showPersistentBanner("Session ended — this chat session is no longer running.");
      } else if (reason === "viewer limit reached") {
        showPersistentBanner("Viewer limit reached — too many open tabs. Click Retry when a slot frees.");
      } else {
        showPersistentBanner("Connection closed by server" + (reason ? ": " + cleanPlainText(reason, 160) : ""));
      }
      if (!inIt.stopReconnect && !state.stopReconnect) {
        scheduleReconnect();
      }
    }

    function receiveEnvelope(env) {
      if (destroyed || !isPlainObj(env)) return { state: state, intents: [] };

      var hadHistoryReset = false;
      if (env.t === "chat.events" && Array.isArray(env.ops)) {
        for (var i = 0; i < env.ops.length; i++) {
          if (env.ops[i] && env.ops[i].op === "history.reset") { hadHistoryReset = true; break; }
        }
      } else if (env.t === "chat.ctrl" && isPlainObj(env.data) && env.data.op === "history.reset") {
        hadHistoryReset = false; // not on ctrl allowlist anyway
      }
      var anchor = hadHistoryReset && G.ui && G.ui.captureHistoryResetAnchor ? G.ui.captureHistoryResetAnchor() : null;

      var reducerCtx = {
        nowMs: G._clock.now(),
        search: window.location && typeof window.location.search === "string" ? window.location.search : "",
        hash: window.location && typeof window.location.hash === "string" ? window.location.hash : ""
      };
      var res = reduceEnvelope(state, env, reducerCtx);
      var prevState = state;
      var modalOnlyEnvelope = isModalOnlyEventBatch(prevState, res.state, env, res);
      if (env.t === "chat.ack") lastAckModalOnly = false;
      if (res.state !== state) setState(res.state);

      if (env.t === "chat.hello_ack" && res.state !== prevState) {
        autoTokenRetries = 0;
        reconnectAttempt = 0;
        reconnectRetryAfterMS = 0;
        state.reconnectAttempts = 0;
        clearReconnectTimer();
        wsHelloAck = true;
        setConnStatus("live");
        flushOutboxOnHello();
        if (state.needResync) sendResync({ forceSnapshot: false });
      }

      executeIntents(res.intents);
      if (env.t === "chat.ack") modalOnlyEnvelope = lastAckModalOnly;

      if (hadHistoryReset && anchor && G.ui) {
        var hReason = "";
        if (env.t === "chat.events" && Array.isArray(env.ops)) {
          for (var j = 0; j < env.ops.length; j++) {
            if (env.ops[j] && env.ops[j].op === "history.reset" && env.ops[j].data) {
              hReason = env.ops[j].data.reason || "";
            }
          }
        }
        if (G.ui.applyHistoryResetAnchor) G.ui.applyHistoryResetAnchor(hReason, anchor);
      }

      if (res.state !== state || (res.intents && res.intents.length)) {
        if (modalOnlyEnvelope) requestModalRender();
        else requestRender();
      }
      return res;
    }

    // -----------------------------------------------------------------------
    // Backoff & transport management (WebSocket primary, SSE fetch fallback).
    // -----------------------------------------------------------------------

    function clearReconnectTimer() {
      if (reconnectTimer !== null) {
        G._clock.clearTimeout(reconnectTimer);
        reconnectTimer = null;
      }
    }

    function computeBackoffMS() {
      var base = transportMode === "sse" ? 2000 : 1000;
      var exp = base * Math.pow(1.5, reconnectAttempt);
      if (exp > 30000) exp = 30000;
      var jitter = exp * 0.2 * (G._random() * 2 - 1);
      var delay = Math.max(100, Math.round(exp + jitter));
      if (reconnectRetryAfterMS > 0 && reconnectRetryAfterMS > delay) delay = reconnectRetryAfterMS;
      return delay;
    }

    function scheduleReconnect() {
      if (destroyed || state.stopReconnect || state.fatalCode === "unsupported_version") return;
      if (reconnectTimer !== null) return;
      var delay = computeBackoffMS();
      reconnectAttempt++;
      // Issue 11: surface the attempt count on state so the UI banner can
      // show "Reconnecting… attempt N".
      state.reconnectAttempts = reconnectAttempt;
      setConnStatus("reconnecting");
      reconnectRetryAfterMS = 0;
      requestRender();
      reconnectTimer = G._clock.setTimeout(function () {
        reconnectTimer = null;
        if (destroyed || state.stopReconnect) return;
        openTransport();
      }, delay);
    }

    function buildWSURL() {
      var loc = window.location || {};
      var proto = loc.protocol === "https:" ? "wss://" : "ws://";
      var host = loc.host || "localhost";
      var sid = state.sessionId || "";
      var u = proto + host + "/ws?plane=chat";
      if (sid) u += "&s=" + encodeURIComponent(sid);
      return u;
    }

    function buildSSEURL() {
      var base = apiURL("/events");
      var sep = base.indexOf("?") >= 0 ? "&" : "?";
      var u = base + sep + "plane=chat&ci=" + encodeURIComponent(state.clientId || "") +
        "&epoch=" + encodeURIComponent(state.epoch || "") + "&since=" + state.lastSeq;
      if (state.needResync || !state.snapshotLoaded) u += "&force_snapshot=1";
      return u;
    }

    function closeCurrentTransport(markIntentional) {
      wsGen++;
      sseGen++;
      wsHelloAck = false;
      if (ws) {
        var sock = ws;
        ws = null;
        try {
          if (markIntentional !== false || sock.readyState === 0 || sock.readyState === 1) {
            sock.close(1000);
          }
        } catch (e) { /* ignore */ }
      }
      if (sseAbort) {
        try { sseAbort.abort(); } catch (e) { /* ignore */ }
        sseAbort = null;
      }
    }

    function openTransport() {
      if (destroyed) return;
      clearReconnectTimer();
      closeCurrentTransport(true);
      connGen++;
      if (transportMode === "sse" && typeof window.fetch === "function") {
        openSSETransport();
      } else if (typeof window.WebSocket === "function") {
        openWSTransport();
      } else if (typeof window.fetch === "function") {
        transportMode = "sse";
        openSSETransport();
      }
    }

    function openWSTransport() {
      var myGen = ++wsGen;
      var sock;
      try {
        sock = new window.WebSocket(buildWSURL());
      } catch (e) {
        scheduleReconnect();
        return;
      }
      ws = sock;
      wsHelloAck = false;

      function handleSockOpen() {
        if (destroyed || myGen !== wsGen || ws !== sock) return;
        var hello = {
          v: PROTOCOL_VERSION,
          t: "chat.hello",
          data: {
            client_id: state.clientId,
            since: state.lastSeq,
            epoch: state.epoch || "",
            force_snapshot: !state.snapshotLoaded
          }
        };
        try { sock.send(JSON.stringify(hello)); } catch (e) { /* ignore */ }
      }

      function handleSockMessage(ev) {
        if (destroyed || myGen !== wsGen || ws !== sock) return;
        if (!ev || typeof ev.data !== "string") return;
        var parsed;
        try { parsed = JSON.parse(ev.data); } catch (e) { return; }
        if (!isPlainObj(parsed)) return;
        if (parsed.t === "chat.hello_ack") {
          // hello_ack belongs to this fresh socket generation.
          wsHelloAck = true;
        }
        receiveEnvelope(parsed);
      }

      function handleSockClose(ev) {
        if (destroyed || myGen !== wsGen || ws !== sock) return;
        ws = null;
        wsHelloAck = false;
        var code = ev && typeof ev.code === "number" ? ev.code : 1006;
        if (state.fatalCode === "unsupported_version" || code === 1000 || state.byeReason === "session ended") {
          if (code === 1000 && !state.stopReconnect && state.byeReason !== "session ended") {
            state.stopReconnect = true;
            // Issue 11: the generic "Connection lost" banner is rendered by
            // chat-ui from connStatus === "closed" — no separate persistent
            // banner here (specific guidance banners keep showPersistentBanner).
          }
          setConnStatus("closed");
          return;
        }
        if (!state.stopReconnect) scheduleReconnect();
      }

      if (typeof sock.addEventListener === "function") {
        sock.addEventListener("open", handleSockOpen);
        sock.addEventListener("message", handleSockMessage);
        sock.addEventListener("close", handleSockClose);
        sock.addEventListener("error", function () { /* close handler drives reconnect */ });
      } else {
        sock.onopen = handleSockOpen;
        sock.onmessage = handleSockMessage;
        sock.onclose = handleSockClose;
        sock.onerror = function () {};
      }
    }

    function readRetryAfterFromResp(resp) {
      if (resp && resp.headers && typeof resp.headers.get === "function") {
        var ra = resp.headers.get("Retry-After");
        if (ra) {
          var sec = parseInt(ra, 10);
          if (isFinite(sec) && sec > 0) return sec * 1000;
        }
      }
      return 0;
    }

    function handleSSEPreUpgradeError(resp, myGen) {
      if (myGen !== sseGen || destroyed) return;
      var status = resp && typeof resp.status === "number" ? resp.status : 0;
      reconnectRetryAfterMS = readRetryAfterFromResp(resp);

      var proceed = function (errCode) {
        if (myGen !== sseGen || destroyed) return;
        errCode = errCode || "";
        if (status === 401 || errCode === "auth_required") {
          state.stopReconnect = true;
          showPersistentBanner("Authentication required — reload page or sign in again.");
          setConnStatus("closed");
          return;
        }
        if (status === 404) {
          state.stopReconnect = true;
          showPersistentBanner("Chat session ended or was not found.");
          setConnStatus("closed");
          return;
        }
        if (status === 503 && errCode === "session_ended") {
          state.stopReconnect = true;
          state.streamEnded = true;
          state.byeReason = "session ended";
          setAlertText("Session ended");
          showPersistentBanner("Session ended — server is shutting down.");
          setConnStatus("closed");
          return;
        }
        if (errCode === "viewer_limit_reached") {
          state.stopReconnect = true;
          showPersistentBanner("Viewer limit reached — click Retry when a driver/viewer slot frees.");
          setConnStatus("closed");
          return;
        }
        scheduleReconnect();
      };

      if (resp && typeof resp.json === "function") {
        var doneSync = false;
        resp.json().then(function (j) {
          doneSync = true;
          var code = j && j.error && j.error.code ? j.error.code : "";
          proceed(code);
        }, function () {
          doneSync = true;
          proceed("");
        });
        if (!doneSync) proceed("");
      } else {
        proceed("");
      }
    }

    function openSSETransport() {
      var myGen = ++sseGen;
      var headers = {
        "Accept": "text/event-stream",
        "Last-Event-ID": String(state.lastSeq)
      };
      var fetchOpts = { method: "GET", credentials: "same-origin", headers: headers };
      if (typeof window.AbortController === "function") {
        var ac = new window.AbortController();
        sseAbort = ac;
        fetchOpts.signal = ac.signal;
      }

      window.fetch(buildSSEURL(), fetchOpts).then(function (resp) {
        if (destroyed || myGen !== sseGen) return;
        var ctype = "";
        if (resp && resp.headers && typeof resp.headers.get === "function") {
          ctype = resp.headers.get("Content-Type") || "";
        }
        if (!resp || !resp.ok || (ctype && ctype.toLowerCase().indexOf("text/event-stream") !== 0)) {
          handleSSEPreUpgradeError(resp, myGen);
          return;
        }
        if (!resp.body || typeof resp.body.getReader !== "function") {
          scheduleReconnect();
          return;
        }
        var reader = resp.body.getReader();
        var decoder = typeof window.TextDecoder === "function" ? new window.TextDecoder("utf-8") : null;
        var sseAcc = { buf: "", lastEventId: "", retryMS: 0 };
        var syncSteps = 0;

        var pump = function () {
          if (destroyed || myGen !== sseGen) return;
          reader.read().then(function (r) {
            if (destroyed || myGen !== sseGen) return;
            if (!r || r.done) {
              if (sseAcc.buf && sseAcc.buf.trim()) {
                var tailOut = parseSSEChunk(sseAcc, "\n\n");
                for (var t = 0; t < tailOut.events.length; t++) {
                  if (tailOut.events[t].envelope) receiveEnvelope(tailOut.events[t].envelope);
                }
              }
              if (!state.stopReconnect) scheduleReconnect();
              return;
            }
            if (r.value) {
              var text = typeof r.value === "string" ? r.value :
                (decoder ? decoder.decode(r.value, { stream: true }) : decodeUTF8Bytes(r.value));
              var out = parseSSEChunk(sseAcc, text);
              if (out.retryMS > 0 && reconnectRetryAfterMS === 0) reconnectRetryAfterMS = out.retryMS;
              for (var i = 0; i < out.events.length; i++) {
                var env = out.events[i].envelope;
                if (env) receiveEnvelope(env);
              }
            }
            syncSteps++;
            if (syncSteps < 4096) pump();
            else {
              syncSteps = 0;
              G._clock.setTimeout(pump, 0);
            }
          }, function () {
            if (!destroyed && myGen === sseGen && !state.stopReconnect) scheduleReconnect();
          });
        };
        pump();
      }, function () {
        if (!destroyed && myGen === sseGen && !state.stopReconnect) scheduleReconnect();
      });
    }

    function reconnectTransport() {
      if (destroyed) return;
      clearReconnectTimer();
      reconnectAttempt = 0;
      state.reconnectAttempts = 0;
      reconnectRetryAfterMS = 0;
      if (state.stopReconnect || state.fatalCode || state.byeReason) {
        var next = cloneState(state);
        next.stopReconnect = false;
        next.fatalCode = "";
        next.byeReason = "";
        next.streamEnded = false;
        setState(next);
      }
      if (doc) {
        var al = doc.getElementById("gchat-alerts");
        if (al) al.textContent = "";
      }
      openTransport();
    }

    function setDismissedModals(arr) {
      var clean = Array.isArray(arr) ? arr.slice(0, 64) : [];
      state.dismissedModals = clean;
      if (G.storage) G.storage.persistDismissedModals(clean);
    }

    function destroy() {
      if (destroyed) return;
      destroyed = true;
      Object.keys(outboxTimers).forEach(function (k) { G._clock.clearTimeout(outboxTimers[k]); });
      outboxTimers = Object.create(null);
      clearGapTimer();
      clearResyncThrottleTimer();
      clearReconnectTimer();
      closeCurrentTransport(true);
    }

    var ctx = {
      inRender: false,
      getState: getState,
      setState: function (next) { setState(next); requestRender(); },
      sendAction: sendAction,
      sendResync: sendResync,
      apiURL: apiURL,
      requestRender: requestRender,
      requestModalRender: requestModalRender,
      addToast: addToast,
      announcePolite: announcePolite,
      setDismissedModals: setDismissedModals,
      reconnectTransport: reconnectTransport,
      onAck: handleAck
    };

    var controller = {
      ctx: ctx,
      getState: getState,
      setState: ctx.setState,
      requestModalRender: requestModalRender,
      sendAction: sendAction,
      sendResync: sendResync,
      apiURL: apiURL,
      receiveEnvelope: receiveEnvelope,
      onAck: handleAck,
      reconnectTransport: reconnectTransport,
      openTransport: openTransport,
      closeTransport: function () { closeCurrentTransport(true); },
      close: destroy,
      destroy: destroy,
      ackLog: ackLog,
      _clearOutboxTimer: clearOutboxTimer,
      _armOutboxTimer: armOutboxTimer,
      _getWSSocket: function () { return ws; }
    };

    return { controller: controller, ctx: ctx, initial: state };
  }

  // ---------------------------------------------------------------------------
  // Public boot API.
  // ---------------------------------------------------------------------------

  function boot(opts) {
    opts = opts || {};
    if (G._booted && G._controller) return G._controller;
    G._booted = true;

    var built = createController(opts);
    var controller = built.controller;
    var ctx = built.ctx;
    G._controller = controller;
    G._activeState = built.initial;

    G.apiURL = function (path) { return controller.apiURL(path); };
    G.sendAction = function (kind, body, extra) { return controller.sendAction(kind, body, extra); };
    G.receiveEnvelope = function (env) { return controller.receiveEnvelope(env); };
    G.getState = function () { return controller.getState(); };
    G.effectiveReadOnly = function () { return isReadOnlyState(controller.getState()); };
    G.readOnlyReason = function () { return readOnlyReasonText(controller.getState()); };

    if (typeof window.document !== "undefined" && window.document) {
      if (G.modal && G.modal.init) G.modal.init(ctx);
      if (G.ui && G.ui.init) G.ui.init(ctx);
      if (G.ui && G.ui.applyThemePreference) G.ui.applyThemePreference(G.ui.getThemePref());
    }

    if (opts.autoConnect !== false) {
      controller.openTransport();
    }
    return controller;
  }

  G.protocol = {
    PROTOCOL_VERSION: PROTOCOL_VERSION,
    ACTION_KINDS: ACTION_KINDS.slice(),
    OP_NAMES: OP_NAMES.slice(),
    CTRL_OPS: ["status.changed", "notice", "composer.prefill"],
    SERVER_ERROR_CODES: SERVER_ERROR_CODES.slice(),
    initialState: initialState,
    cloneState: cloneState,
    reduceEnvelope: reduceEnvelope,
    applySingleOp: applySingleOpPublic,
    applyOpInPlace: applyOpInPlace,
    applySessionRotated: applySessionRotated,
    applySteerRestoreToken: applySteerRestoreTokenPure,
    buildRotatedURL: buildRotatedURL,
    effectiveReadOnly: isReadOnlyState,
    readOnlyReason: readOnlyReasonText,
    scopeVisible: scopeVisible,
    parseSSEChunk: parseSSEChunk
  };

  G.reduceEnvelope = reduceEnvelope;
  G.initialState = initialState;
  G.parseSSEChunk = parseSSEChunk;
  G.buildRotatedURL = buildRotatedURL;
  G.applySteerRestoreToken = applySteerRestoreTokenPure;
  G.boot = boot;
  G._controller = null;
  G._booted = false;
  G._activeState = null;

  G._resetForTest = function () {
    if (G._controller && typeof G._controller.destroy === "function") {
      try { G._controller.destroy(); } catch (e) { /* ignore */ }
    }
    G._controller = null;
    G._booted = false;
    G._activeState = null;
    if (G.ui && G.ui.resetForTest) G.ui.resetForTest();
    if (G.modal && G.modal.resetForTest) G.modal.resetForTest();
  };

  if (!G.apiURL) {
    G.apiURL = function (path) {
      var p = String(path || "");
      var sid = "";
      try {
        if (window.document && window.document.body && window.document.body.dataset) {
          sid = window.document.body.dataset.session || "";
        }
      } catch (e) { sid = ""; }
      if (!sid) return p;
      return p + (p.indexOf("?") >= 0 ? "&" : "?") + "s=" + encodeURIComponent(sid);
    };
  }

  // Auto-boot only when explicitly permitted and a document is present.
  if (!G._noAutoBoot) {
    var docObj = window.document;
    if (docObj) {
      if (docObj.readyState === "loading" && typeof docObj.addEventListener === "function") {
        docObj.addEventListener("DOMContentLoaded", function () { G.boot(); });
      } else {
        G.boot();
      }
    }
  }
})();
