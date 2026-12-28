package chat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func assertStructTags(t *testing.T, typ reflect.Type, want map[string]string) {
	t.Helper()
	if typ.Kind() != reflect.Struct {
		t.Fatalf("expected struct type, got %s", typ.Kind())
	}
	got := map[string]string{}
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		got[f.Name] = f.Tag.Get("json")
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s json tags mismatch:\ngot  %v\nwant %v", typ.Name(), got, want)
	}
}

func TestProtocolStructTags(t *testing.T) {
	assertStructTags(t, reflect.TypeOf(Envelope{}), map[string]string{
		"V": "v", "T": "t", "ID": "id,omitempty", "Epoch": "epoch,omitempty",
		"Seq": "seq,omitempty", "ServerTimeMS": "server_time_unix_ms,omitempty",
		"Ops": "ops,omitempty", "Data": "data,omitempty",
	})
	assertStructTags(t, reflect.TypeOf(Op{}), map[string]string{
		"Op": "op", "TargetClientID": "target_client_id,omitempty", "Data": "data",
	})
	assertStructTags(t, reflect.TypeOf(HelloData{}), map[string]string{
		"ClientID": "client_id,omitempty", "Since": "since,omitempty",
		"Epoch": "epoch,omitempty", "ForceSnapshot": "force_snapshot,omitempty",
	})
	assertStructTags(t, reflect.TypeOf(ResyncData{}), map[string]string{
		"Since": "since,omitempty", "Epoch": "epoch", "ForceSnapshot": "force_snapshot,omitempty",
	})
	assertStructTags(t, reflect.TypeOf(ActionBody{}), map[string]string{
		"Kind": "kind", "ClientRequestID": "client_request_id,omitempty", "Body": "body",
	})
	assertStructTags(t, reflect.TypeOf(HelloAckData{}), map[string]string{
		"ProtocolVersion": "protocol_version", "SessionID": "session_id", "Epoch": "epoch",
		"ServerSeq": "server_seq", "ClientID": "client_id", "ClientToken": "client_token",
		"Role": "role", "ReadOnly": "read_only", "Resumed": "resumed",
	})
	assertStructTags(t, reflect.TypeOf(AckData{}), map[string]string{
		"OK": "ok", "Code": "code,omitempty", "Message": "message,omitempty",
		"Dedup": "dedup,omitempty", "Result": "result,omitempty",
	})
	assertStructTags(t, reflect.TypeOf(ErrorData{}), map[string]string{
		"Code": "code", "Message": "message", "Fatal": "fatal,omitempty",
	})
	assertStructTags(t, reflect.TypeOf(SessionRotatedData{}), map[string]string{
		"OldSessionID": "old_session_id", "NewSessionID": "new_session_id",
		"NewEpoch": "new_epoch", "Reason": "reason",
	})
	assertStructTags(t, reflect.TypeOf(ByeData{}), map[string]string{"Reason": "reason"})

	raw := string(mustJSONRaw(t, Envelope{V: 1, T: TypeChatAck}))
	for _, forbidden := range []string{"\"id\"", "\"seq\"", "\"epoch\"", "\"ops\"", "\"data\"", "\"server_time_unix_ms\""} {
		if strings.Contains(raw, forbidden) {
			t.Errorf("unexpected field %s in %s", forbidden, raw)
		}
	}
}

func TestProtocolConstants(t *testing.T) {
	sizes := map[string][2]int{
		"ProtocolVersion":    {ProtocolVersion, 1},
		"MaxFrameBytes":      {MaxFrameBytes, 1 << 20},
		"MaxChatActionBytes": {MaxChatActionBytes, 1 << 20},
		"MaxPromptTextBytes": {MaxPromptTextBytes, 256 << 10},
	}
	for name, pair := range sizes {
		if pair[0] != pair[1] {
			t.Errorf("%s = %d, want %d", name, pair[0], pair[1])
		}
	}
	typeTypes := map[string]string{
		TypeChatHello: "chat.hello", TypeChatHelloAck: "chat.hello_ack", TypeChatSnapshot: "chat.snapshot",
		TypeChatEvents: "chat.events", TypeChatResync: "chat.resync", TypeChatAction: "chat.action",
		TypeChatAck: "chat.ack", TypeChatError: "chat.error", TypeChatCtrl: "chat.ctrl",
		TypeSessionRotated: "session.rotated", TypeChatBye: "chat.bye",
	}
	for got, want := range typeTypes {
		if got != want {
			t.Errorf("type constant %q != %q", got, want)
		}
	}
	opNames := map[string]string{
		OpMessageUpsert: "message.upsert", OpMessageAppend: "message.append", OpMessageRemove: "message.remove",
		OpHistoryReset: "history.reset", OpToolUpsert: "tool.upsert", OpToolAppend: "tool.append",
		OpTurnStarted: "turn.started", OpTurnFinished: "turn.finished", OpGoalUpsert: "goal.upsert",
		OpOrchestrationUpsert: "orchestration.upsert", OpSteeringChanged: "steering.changed",
		OpSteerTargetsChanged: "steer_targets.changed",
		OpFollowupsChanged:    "followups.changed", OpModelChanged: "model.changed", OpModeChanged: "mode.changed",
		OpStatusChanged: "status.changed", OpThemeChanged: "theme.changed", OpSpinnerChanged: "spinner.changed",
		OpInteractionRequested: "interaction.requested", OpInteractionUpdated: "interaction.updated",
		OpInteractionResolved: "interaction.resolved", OpComposerPrefill: "composer.prefill",
		OpComposerRestoreSteer: "composer.restore_steering", OpCompletionInvalidate: "completion.invalidate",
		OpSessionsChanged: "sessions.changed", OpToolsChanged: "tools.changed", OpUIModal: "ui.modal", OpPluginSegmentsChanged: "plugin_segments.changed", OpNotice: "notice",
	}
	if len(opNames) != 29 {
		t.Fatalf("op constant map size = %d, want 29", len(opNames))
	}
	for got, want := range opNames {
		if got != want {
			t.Errorf("op constant %q != %q", got, want)
		}
	}
	if len(projectorOpHandlers) != 29 || len(CtrlOpsAllowlist) != 3 {
		t.Fatal("op dispatch/ctrl allowlist sizes must be 29 and 3")
	}
	for op := range CtrlOpsAllowlist {
		if _, ok := projectorOpHandlers[op]; !ok {
			t.Errorf("ctrl allowlist op %q missing from projector handlers", op)
		}
	}
}

func TestEventsAndSnapshotEnvelopeBuilders(t *testing.T) {
	op1 := Op{Op: OpNotice, Data: json.RawMessage(`{"text":"hi"}`)}
	env := NewEventsEnvelope("epoch1", 7, []Op{op1})
	wantEnv := Envelope{V: 1, T: TypeChatEvents, Epoch: "epoch1", Seq: ptr(uint64(7)), Ops: []Op{op1}}
	if !reflect.DeepEqual(env, wantEnv) {
		t.Fatalf("NewEventsEnvelope = %+v, want %+v", env, wantEnv)
	}
	op1.Data[0] = 'X'
	if string(env.Ops[0].Data) != `{"text":"hi"}` {
		t.Fatal("NewEventsEnvelope did not deep-copy ops data")
	}

	items := numberedItems(130)
	senv := NewSnapshotEnvelope("ep9", 42, Snapshot{Epoch: "old", Seq: 1, Items: items})
	if senv.T != TypeChatSnapshot || senv.Epoch != "ep9" || senv.Seq == nil || *senv.Seq != 42 {
		t.Fatalf("NewSnapshotEnvelope envelope wrong: %+v", senv)
	}
	gotSnap := decodeData[Snapshot](t, senv.Data)
	wantSnap := (Snapshot{
		Epoch: "ep9", Seq: 42, Items: items[30:],
		OldestCursor: encodeHistoryCursor(items[30].ID),
	}).DeepCopy()
	if !reflect.DeepEqual(gotSnap, wantSnap) {
		t.Fatalf("snapshot envelope payload mismatch: seq=%d items=%d", gotSnap.Seq, len(gotSnap.Items))
	}
	emptySnap := decodeData[Snapshot](t, NewSnapshotEnvelope("ep", 0, Snapshot{}).Data)
	if emptySnap.Items == nil || len(emptySnap.Items) != 0 || emptySnap.OldestCursor != "" {
		t.Fatal("empty snapshot items must be non-nil [] with empty cursor")
	}
}

func assertStatusChangedCtrlEnvelope(t *testing.T, i int, f any) {
	t.Helper()
	cenv, err := NewCtrlEnvelope(TypeChatCtrl, f)
	if err != nil {
		t.Fatalf("form %d NewCtrlEnvelope error: %v", i, err)
	}
	if cenv.T != TypeChatCtrl || cenv.Seq != nil || cenv.Epoch != "" || cenv.ID != "" {
		t.Fatalf("chat.ctrl envelope has forbidden fields: %+v", cenv)
	}
	if got := decodeData[Op](t, cenv.Data); got.Op != OpStatusChanged || string(got.Data) != `{"busy":true}` {
		t.Fatalf("form %d inner op wrong: %+v", i, got)
	}
}

func TestNewCtrlEnvelopeAllowlist(t *testing.T) {
	validOp := Op{Op: OpStatusChanged, Data: json.RawMessage(`{"busy":true}`)}
	forms := []any{
		validOp,
		&validOp,
		map[string]any{"op": OpStatusChanged, "data": map[string]any{"busy": true}},
		json.RawMessage(`{"op":"status.changed","data":{"busy":true}}`),
	}
	for i, f := range forms {
		assertStatusChangedCtrlEnvelope(t, i, f)
	}
	t.Run("direct-and-empty", func(t *testing.T) {
		direct, err := NewCtrlEnvelope(OpNotice, map[string]any{"text": "n"})
		if err != nil || decodeData[Op](t, direct.Data).Op != OpNotice {
			t.Fatalf("direct op name form failed: %v", err)
		}
		emptyDataEnv, err := NewCtrlEnvelope(TypeChatCtrl, Op{Op: OpNotice})
		if err != nil || string(decodeData[Op](t, emptyDataEnv.Data).Data) != "{}" {
			t.Fatalf("empty Op.Data default failed: %v", err)
		}
	})
	var nilOp *Op
	badCases := []struct {
		t    string
		data any
	}{
		{OpMessageUpsert, Op{Op: OpMessageUpsert}},
		{TypeChatCtrl, Op{Op: OpMessageUpsert}},
		{TypeChatCtrl, nilOp},
		{TypeChatCtrl, func() {}},
		{TypeChatCtrl, `123`},
	}
	for i, bc := range badCases {
		if _, err := NewCtrlEnvelope(bc.t, bc.data); err == nil {
			t.Errorf("bad case %d (%q) expected error", i, bc.t)
		}
	}
}

func TestMarshalEnvelopeClockAndTime(t *testing.T) {
	fc := newFakeClock()
	fc.Advance(1234 * time.Millisecond)
	b, err := MarshalEnvelopeClock(NewEventsEnvelope("ep", 1, []Op{{Op: OpNotice}}), fc)
	if err != nil {
		t.Fatalf("MarshalEnvelopeClock: %v", err)
	}
	decoded := decodeData[Envelope](t, b)
	if decoded.V != 1 || decoded.ServerTimeMS != fc.Now().UnixMilli() {
		t.Fatalf("clock server time not applied: %+v", decoded)
	}
	b2, err := MarshalEnvelopeClock(Envelope{V: 1, T: TypeChatCtrl, Data: json.RawMessage(`{"op":"notice"}`)}, nil)
	if err != nil || len(b2) == 0 {
		t.Fatalf("MarshalEnvelopeClock with nil clock failed: %v", err)
	}
}

func TestMarshalEnvelopeErrorsAndFallback(t *testing.T) {
	fc := newFakeClock()
	nEnv := decodeData[Envelope](t, mustMarshalEnvelope(Envelope{V: 99, T: TypeChatCtrl, Data: json.RawMessage(`{"op":"notice"}`)}))
	if nEnv.V != ProtocolVersion || nEnv.ServerTimeMS == 0 {
		t.Fatalf("MarshalEnvelope did not force V=1 / server time: %+v", nEnv)
	}
	b3, err := MarshalEnvelope(Envelope{V: 99, T: TypeChatCtrl})
	if err != nil || decodeData[Envelope](t, b3).V != ProtocolVersion {
		t.Fatalf("MarshalEnvelope override V failed: %v", err)
	}
	emptyEv := Envelope{V: 1, T: TypeChatEvents}
	if _, err := MarshalEnvelope(emptyEv); err == nil {
		t.Fatal("empty chat.events must fail MarshalEnvelope")
	}
	if _, err := MarshalEnvelopeClock(emptyEv, fc); err == nil {
		t.Fatal("empty chat.events must fail MarshalEnvelopeClock")
	}
	if fb := string(mustMarshalEnvelope(emptyEv)); !strings.Contains(fb, `"chat.events"`) {
		t.Fatalf("mustMarshalEnvelope fallback invalid: %s", fb)
	}
	if string(mustMarshalJSON(func() {})) != "{}" {
		t.Fatal("mustMarshalJSON fallback must be {}")
	}
	cloned := cloneOps([]Op{{Op: OpNotice, Data: json.RawMessage(`{"a":1}`)}})
	cloned[0].Data[2] = 'X'
	if string(cloned[0].Data) == `{"a":1}` {
		t.Fatal("cloneOps did not copy data")
	}
}

func assertCatalogCode(t *testing.T, code string) {
	t.Helper()
	if !IsServerErrorCode(code) {
		t.Errorf("IsServerErrorCode(%q) false for catalog code", code)
	}
	if DefaultErrorMessage(code) == "" {
		t.Errorf("DefaultErrorMessage(%q) empty", code)
	}
	ae := NewActionError(code, "")
	if ae.Code != code || ae.Message == "" || ae.HTTPStatus() != HTTPStatusForCode(code) {
		t.Errorf("NewActionError(%q) = %+v", code, ae)
	}
}

func TestServerErrorCatalog55Codes(t *testing.T) {
	codes := ServerErrorCodes()
	if len(codes) != 55 || !sort.StringsAreSorted(codes) {
		t.Fatalf("ServerErrorCodes count/sort wrong: %d", len(codes))
	}
	wantSpecialStatus := map[string]int{
		"expected_hello": 400, "binary_not_supported": 400, "protocol_violation": 400,
		"too_many_interactions": 429, "server_error": 500,
	}
	seen := map[string]int{}
	for _, code := range codes {
		assertCatalogCode(t, code)
		seen[code] = 1
		st := HTTPStatusForCode(code)
		if want, ok := wantSpecialStatus[code]; ok {
			if st != want {
				t.Errorf("%s special status = %d, want %d", code, st, want)
			}
		} else if st < 400 || st > 599 || st != serverErrorCatalog[code].Status {
			t.Errorf("%s status = %d vs catalog %d", code, st, serverErrorCatalog[code].Status)
		}
	}
	for _, nonServer := range []string{"ack_timeout", "session_rotated", "", "not_a_code"} {
		if IsServerErrorCode(nonServer) {
			t.Errorf("client-local/unknown code %q must not be in server catalog", nonServer)
		}
	}
	if len(seen) != 55 {
		t.Fatalf("catalog iteration size = %d, want 55", len(seen))
	}
}

func TestNewActionErrorAndStatusOverrides(t *testing.T) {
	if HTTPStatusForCode("unknown") != 500 || DefaultErrorMessage("unknown") != DefaultErrorMessage("internal_error") {
		t.Fatal("unknown code fallbacks wrong")
	}
	unknownAE := NewActionError("not_a_real_code", "custom")
	wantFallback := NewActionError("internal_error", "")
	if !reflect.DeepEqual(unknownAE, wantFallback) {
		t.Fatalf("unknown code NewActionError = %+v, want %+v", unknownAE, wantFallback)
	}
	customMsg := NewActionError("bad_message", "specific detail").WithRetryAfter(1500)
	if customMsg.Message != "specific detail" || customMsg.HTTPStatus() != 400 || customMsg.RetryAfterMS != 1500 {
		t.Fatalf("custom ActionError fields wrong: %+v", customMsg)
	}
	if (&ActionError{Code: "bad_message", Status: 499}).HTTPStatus() != 499 || (&ActionError{Code: "bad_message"}).HTTPStatus() != 400 {
		t.Fatal("HTTPStatus explicit vs catalog fallback wrong")
	}
}

func TestActionErrorNilAndCleaning(t *testing.T) {
	var nilAE *ActionError
	if nilAE.Error() != "<nil>" || nilAE.HTTPStatus() != 500 || nilAE.Is(ErrInvalidResponse) {
		t.Fatal("nil ActionError methods not safe")
	}
	noCode := &ActionError{Message: "just msg", Status: 418}
	if noCode.Error() != "just msg" || noCode.HTTPStatus() != 418 {
		t.Fatalf("ActionError without code formatting wrong: %s", noCode.Error())
	}
}

func TestCleanMessageUTF8Bounds(t *testing.T) {
	long := strings.Repeat("é", 300) // 600 bytes
	if cleaned := cleanMessage(long); len(cleaned) != 512 || !utf8.ValidString(cleaned) {
		t.Fatalf("cleanMessage cut len=%d", len(cleaned))
	}
	odd := strings.Repeat("a", 511) + "🙂" + "b"
	if cOdd := cleanMessage(odd); len(cOdd) != 511 || !utf8.ValidString(cOdd) {
		t.Fatalf("cleanMessage odd boundary len=%d", len(cOdd))
	}
	if cleanMessage("short") != "short" || cleanMessage("") != "" || len(NewActionError("validation_error", long).Message) > 512 {
		t.Fatal("cleanMessage passthrough or NewActionError cleaning failed")
	}
}

func TestActionErrorSentinelMapping(t *testing.T) {
	for _, m := range sentinelErrorMap {
		t.Run(m.code, func(t *testing.T) {
			ae := NewActionError(m.code, "")
			if !errors.Is(ae, m.target) {
				t.Errorf("errors.Is(%s, %v) should be true", m.code, m.target)
			}
			ack := MapError(m.target)
			if ack.OK || ack.Code != m.code || ack.Message != DefaultErrorMessage(m.code) {
				t.Errorf("MapError(%v) = %+v, want code %s", m.target, ack, m.code)
			}
		})
	}
	if errors.Is(errors.New("plain"), ErrReadOnly) {
		t.Fatal("plain error must not match sentinel")
	}
	if MapError(errors.Join(errors.New("ctx"), ErrReadOnly)).Code != "read_only" {
		t.Fatal("wrapped sentinel must map")
	}
}

func assertMapErrorResult(t *testing.T, ack AckData, wantRes string, wantNil bool) {
	t.Helper()
	if wantNil && ack.Result != nil {
		t.Fatalf("expected nil Result, got %s", ack.Result)
	}
	if wantRes != "" && string(ack.Result) != wantRes {
		t.Fatalf("Result = %s, want %s", ack.Result, wantRes)
	}
}

func TestMapErrorMatrix(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantCode string
		wantRes  string
		wantNil  bool
	}{
		{name: "deadline", err: context.DeadlineExceeded, wantCode: "command_loop_busy", wantNil: true},
		{name: "unknown-leak", err: errors.New("dial 127.0.0.1:54321 secret"), wantCode: "internal_error", wantNil: true},
		{name: "bad-cat", err: &ActionError{Code: "not_in_catalog", Message: "x"}, wantCode: "internal_error", wantNil: true},
		{name: "empty-msg", err: &ActionError{Code: "turn_busy"}, wantCode: "turn_busy", wantNil: true},
		{name: "rate-retry", err: NewActionError("rate_limited", "").WithRetryAfter(2500), wantCode: "rate_limited", wantRes: `{"retry_after_ms":2500}`},
		{name: "rate-default", err: NewActionError("rate_limited", ""), wantCode: "rate_limited", wantRes: `{"retry_after_ms":1000}`},
		{name: "stale-extra", err: &ActionError{Code: "stale_session", Extra: map[string]any{"current_session_id": "sess-2"}}, wantCode: "stale_session", wantRes: `{"current_session_id":"sess-2"}`},
		{name: "stale-no-extra", err: &ActionError{Code: "stale_session"}, wantCode: "stale_session", wantNil: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ack := MapError(tc.err)
			assertActionCode(t, tc.err, tc.wantCode)
			if ack.OK || ack.Code != tc.wantCode || ack.Message == "" {
				t.Fatalf("MapError = %+v, want code %s", ack, tc.wantCode)
			}
			assertMapErrorResult(t, ack, tc.wantRes, tc.wantNil)
		})
	}
	t.Run("nil-and-badcode", func(t *testing.T) {
		okAck := MapError(nil)
		if !okAck.OK || string(okAck.Result) != "{}" {
			t.Fatalf("MapError(nil) = %+v", okAck)
		}
		if failureAck("not_a_code", "m", 0, nil).Code != "internal_error" {
			t.Fatal("failureAck unknown code must become internal_error")
		}
	})
}

func assertUTF16Cursor(t *testing.T, s string, cursor, wantOff int, ok bool) {
	t.Helper()
	got, err := UTF16CursorToByteOffset(s, cursor)
	if ok {
		if err != nil || got != wantOff {
			t.Errorf("UTF16CursorToByteOffset(%d) = (%d, %v), want %d", cursor, got, err, wantOff)
		}
		return
	}
	assertActionCode(t, err, "invalid_cursor")
	var ae *ActionError
	if !errors.As(err, &ae) || ae.Status != 400 || got != 0 {
		t.Errorf("expected *ActionError status 400, got %v", err)
	}
}

func TestUTF16CursorConversion(t *testing.T) {
	s := "aé世🙂z"
	cases := []struct {
		cursor  int
		wantOff int
		ok      bool
	}{
		{0, 0, true}, {1, 1, true}, {2, 3, true}, {3, 6, true},
		{4, 0, false}, {5, 10, true}, {6, 11, true}, {7, 0, false}, {-1, 0, false},
	}
	for _, tc := range cases {
		assertUTF16Cursor(t, s, tc.cursor, tc.wantOff, tc.ok)
	}
	wantLens := []int{utf16LenString(s), utf16Len(s), utf16LenString(""), utf16LenString("e\u0301")}
	if !reflect.DeepEqual(wantLens, []int{6, 6, 0, 2}) {
		t.Fatalf("utf16Len mismatch: %v", wantLens)
	}
	if off, err := UTF16CursorToByteOffset("", 0); err != nil || off != 0 {
		t.Fatalf("empty string cursor 0 failed: %d %v", off, err)
	}
}

func TestFilterThemeVarsAndMergeStatus(t *testing.T) {
	vars := map[string]string{
		"--gchat-bg": "#fff", "--gchat-fg-2": "#A1b2C3",
		"--gchat-BAD": "#123456", "--other": "#123456", "--gchat-color": "red",
		"--gchat-bad-hex": "#12", "--gchat-extra-bad": "#1234567", "": "#fff",
	}
	wantFiltered := map[string]string{"--gchat-bg": "#fff", "--gchat-fg-2": "#A1b2C3"}
	if got := FilterThemeVars(vars); !reflect.DeepEqual(got, wantFiltered) {
		t.Fatalf("FilterThemeVars = %v", got)
	}
	if got := FilterThemeVars(nil); got == nil || len(got) != 0 {
		t.Fatal("FilterThemeVars(nil) must return non-nil empty map")
	}

	// Verify each of the 17 StatusPatch fields individually via table.
	type patchCase struct {
		name  string
		patch StatusPatch
		want  StatusView
	}
	base := StatusView{Busy: false, Notice: "keep"}
	cases := []patchCase{
		{"busy", StatusPatch{Busy: ptr(true)}, StatusView{Busy: true, Notice: "keep"}},
		{"stopping", StatusPatch{Stopping: ptr(true)}, StatusView{Stopping: true, Notice: "keep"}},
		{"command_busy", StatusPatch{CommandBusy: ptr(true)}, StatusView{CommandBusy: true, Notice: "keep"}},
		{"command_busy_label", StatusPatch{CommandBusyLabel: ptr("lbl")}, StatusView{CommandBusyLabel: "lbl", Notice: "keep"}},
		{"read_only", StatusPatch{ReadOnly: ptr(true)}, StatusView{ReadOnly: true, Notice: "keep"}},
		{"read_only_reason", StatusPatch{ReadOnlyReason: ptr("why")}, StatusView{ReadOnlyReason: "why", Notice: "keep"}},
		{"thinking_level", StatusPatch{ThinkingLevel: ptr("high")}, StatusView{ThinkingLevel: "high", Notice: "keep"}},
		{"session_id", StatusPatch{SessionID: ptr("s2")}, StatusView{SessionID: "s2", Notice: "keep"}},
		{"context_tokens", StatusPatch{ContextTokens: ptr(10)}, StatusView{ContextTokens: 10, Notice: "keep"}},
		{"context_max_tokens", StatusPatch{ContextMaxTokens: ptr(20)}, StatusView{ContextMaxTokens: 20, Notice: "keep"}},
		{"context_auto_max", StatusPatch{ContextAutoMax: ptr(true)}, StatusView{ContextAutoMax: true, Notice: "keep"}},
		{"total_input", StatusPatch{TotalInputTokens: ptr(30)}, StatusView{TotalInputTokens: 30, Notice: "keep"}},
		{"total_output", StatusPatch{TotalOutputTokens: ptr(40)}, StatusView{TotalOutputTokens: 40, Notice: "keep"}},
		{"cache_read", StatusPatch{CacheReadTokens: ptr(50)}, StatusView{CacheReadTokens: 50, Notice: "keep"}},
		{"compactions", StatusPatch{Compactions: ptr(60)}, StatusView{Compactions: 60, Notice: "keep"}},
		{"input_history", StatusPatch{InputHistory: ptr(70)}, StatusView{InputHistory: 70, Notice: "keep"}},
		{"notice", StatusPatch{Notice: ptr("new")}, StatusView{Notice: "new"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dst := base
			MergeStatusPatch(&dst, tc.patch)
			if !reflect.DeepEqual(dst, tc.want) {
				t.Fatalf("got %+v, want %+v", dst, tc.want)
			}
		})
	}
	MergeStatusPatch(nil, StatusPatch{Busy: ptr(true)})
	dst := base
	MergeStatusPatch(&dst, StatusPatch{})
	if dst != base {
		t.Fatal("empty patch must preserve fields")
	}
}

func ptr[T any](v T) *T { return &v }

func TestHistoryCursorCodec(t *testing.T) {
	for _, id := range []string{"1", "42", "item-abc"} {
		got, err := decodeHistoryCursor(encodeHistoryCursor(id))
		if err != nil || got != id {
			t.Fatalf("cursor round-trip failed for %q: %q %v", id, got, err)
		}
	}
	badCursors := []string{
		"!!!not-base64!!!", "",
		base64.RawURLEncoding.EncodeToString([]byte("v1:")),
		base64.RawURLEncoding.EncodeToString([]byte("v2:123")),
		base64.RawURLEncoding.EncodeToString([]byte("123")),
	}
	for _, bad := range badCursors {
		if _, err := decodeHistoryCursor(bad); err == nil {
			t.Errorf("decodeHistoryCursor(%q) expected error", bad)
		}
	}
}
