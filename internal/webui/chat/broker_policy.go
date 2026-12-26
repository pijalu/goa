package chat

import (
	"strconv"
	"strings"
)

type SelectorPolicyFactory func(entry *InteractionView) SelectorPolicy

type SelectorPolicy interface {
	CanDeleteItem(opt OptionItem) bool
	CanEditItem(opt OptionItem) bool
	CanAdd() bool
	CanReorder() bool
	ClosesOn(emit string) bool
	ResolveEmit(action, value string) (emit string, closes bool, ok bool)
}

// selectorViewPolicy is the built-in pure SelectorPolicy over InteractionView
// fields used when BrokerConfig.PolicyFactory is nil. It mirrors tui.ResolveSelectorEmit
// and Selector.closesOn exactly while importing no tui package.
type selectorViewPolicy struct {
	view InteractionView
}

func isSelectorSentinelValue(v string) bool {
	switch v {
	case "__add__", "__custom__", "__add_first__", "__add_last__", "__done__":
		return true
	}
	return false
}

func closesOnSelectorValue(emit string, opt *OptionItem, sticky bool) bool {
	if emit == "" || !sticky || opt == nil {
		return true
	}
	return opt.CloseOnSelect
}

// findOption matches tui.findSelectorItem: first option with matching Value
// returns false when that option is Disabled.
func findOption(opts []OptionItem, value string) (OptionItem, bool) {
	for _, opt := range opts {
		if opt.Value != value {
			continue
		}
		if opt.Disabled {
			return OptionItem{}, false
		}
		return opt, true
	}
	return OptionItem{}, false
}

func findOptionAny(opts []OptionItem, value string) (OptionItem, bool) {
	for _, opt := range opts {
		if opt.Value == value {
			return opt, true
		}
	}
	return OptionItem{}, false
}

func (p selectorViewPolicy) CanDeleteItem(opt OptionItem) bool { return opt.CanDelete }
func (p selectorViewPolicy) CanEditItem(opt OptionItem) bool   { return opt.CanEdit }
func (p selectorViewPolicy) CanAdd() bool                      { return p.view.CanAdd }
func (p selectorViewPolicy) CanReorder() bool                  { return p.view.CanReorder }

func (p selectorViewPolicy) ClosesOn(emit string) bool {
	opt, ok := findOptionAny(p.view.Options, emit)
	if !ok {
		return closesOnSelectorValue(emit, nil, p.view.Sticky)
	}
	return closesOnSelectorValue(emit, &opt, p.view.Sticky)
}

func (p selectorViewPolicy) ResolveEmit(action, value string) (emit string, closes bool, ok bool) {
	switch action {
	case "select", "toggle":
		opt, found := findOption(p.view.Options, value)
		if !found {
			return "", false, false
		}
		return opt.Value, closesOnSelectorValue(opt.Value, &opt, p.view.Sticky), true
	case "done":
		return p.resolveDone(value)
	case "add":
		if !p.CanAdd() {
			return "", false, false
		}
		return "__add__", !p.view.Sticky, true
	case "delete":
		return p.resolveDelete(value)
	case "edit":
		return p.resolveEdit(value)
	case "move_up", "move_down":
		return p.resolveMove(action, value)
	}
	return "", false, false
}

func (p selectorViewPolicy) resolveDone(value string) (string, bool, bool) {
	if value != "" && value != "__done__" {
		return "", false, false
	}
	opt, found := findOption(p.view.Options, "__done__")
	if !found {
		return "", false, false
	}
	return "__done__", closesOnSelectorValue("__done__", &opt, p.view.Sticky), true
}

func (p selectorViewPolicy) resolveDelete(value string) (string, bool, bool) {
	opt, found := findOption(p.view.Options, value)
	if !found || !opt.CanDelete || opt.NonDeletable || isSelectorSentinelValue(opt.Value) {
		return "", false, false
	}
	emit := "__delete__" + opt.Value
	return emit, closesOnSelectorValue(emit, &opt, p.view.Sticky), true
}

func (p selectorViewPolicy) resolveEdit(value string) (string, bool, bool) {
	opt, found := findOption(p.view.Options, value)
	if !found || !opt.Editable {
		return "", false, false
	}
	emit := "__edit__" + opt.Value
	return emit, closesOnSelectorValue(emit, &opt, p.view.Sticky), true
}

func (p selectorViewPolicy) resolveMove(action, value string) (string, bool, bool) {
	if !p.CanReorder() {
		return "", false, false
	}
	opt, found := findOption(p.view.Options, value)
	if !found || isSelectorSentinelValue(opt.Value) {
		return "", false, false
	}
	prefix := "__moveup__"
	if action == "move_down" {
		prefix = "__movedown__"
	}
	emit := prefix + opt.Value
	return emit, closesOnSelectorValue(emit, &opt, p.view.Sticky), true
}

func policyForView(factory SelectorPolicyFactory, view InteractionView) SelectorPolicy {
	vc := view.DeepCopy()
	if factory != nil {
		factoryArg := view.DeepCopy()
		if pol := factory(&factoryArg); pol != nil {
			return pol
		}
	}
	return selectorViewPolicy{view: vc}
}

func entryPolicy(e *brokerEntry) SelectorPolicy {
	if e.policy != nil {
		return e.policy
	}
	return selectorViewPolicy{view: e.view.DeepCopy()}
}

// validatedAction describes an outcome of per-kind broker validation.
type validatedAction struct {
	closing      bool
	status       ResponseStatus
	outcome      Outcome
	wireReason   string
	action       string
	restoreDraft bool
	result       map[string]any
}

type actionValidator func(e *brokerEntry, resp Response) (*validatedAction, error)

// brokerActionValidators is the closed 12-action validation dispatch table.
var brokerActionValidators = map[string]actionValidator{
	"select":        validateActionSelect,
	"submit_text":   validateActionSubmitText,
	"confirm":       validateActionConfirm,
	"confirm_multi": validateActionConfirmMulti,
	"toggle":        validateActionToggle,
	"done":          validateActionDone,
	"add":           validateActionAdd,
	"delete":        validateActionDelete,
	"edit":          validateActionEdit,
	"move_up":       validateMoveUp,
	"move_down":     validateMoveDown,
	"cancel":        validateActionCancel,
}

func validateInteractionAction(e *brokerEntry, resp Response) (*validatedAction, error) {
	fn, ok := brokerActionValidators[resp.Action]
	if !ok {
		return nil, NewActionError("invalid_action", "unknown interaction action")
	}
	return fn(e, resp)
}

func closingVA(action string, status ResponseStatus, oc Outcome, wireReason string, restoreDraft bool) *validatedAction {
	return &validatedAction{
		closing:      true,
		status:       status,
		outcome:      oc,
		wireReason:   wireReason,
		action:       action,
		restoreDraft: restoreDraft,
	}
}

func selectorEmitVA(action, emit string, closes bool) *validatedAction {
	if !closes {
		return &validatedAction{
			closing: false,
			status:  StatusAnswered,
			outcome: Outcome{Status: StatusAnswered, Reason: action, Value: emit, Open: true},
			action:  action,
			result:  map[string]any{"resolved": false, "open": true},
		}
	}
	return closingVA(action, StatusAnswered, Outcome{Status: StatusAnswered, Reason: "answered", Value: emit}, "answered", false)
}

func validateActionSelect(e *brokerEntry, resp Response) (*validatedAction, error) {
	if e.view.Kind != "selector" {
		return nil, NewActionError("invalid_action", "select requires selector kind")
	}
	emit, closes, ok := entryPolicy(e).ResolveEmit("select", resp.Value)
	if !ok {
		return nil, NewActionError("invalid_option", "option is missing or disabled")
	}
	return selectorEmitVA("select", emit, closes), nil
}

func validateActionSubmitText(e *brokerEntry, resp Response) (*validatedAction, error) {
	switch e.view.Kind {
	case "prompt", "composer_prompt", "clarify":
	default:
		return nil, NewActionError("invalid_action", "submit_text not allowed for this kind")
	}
	if len(resp.Text) > MaxInteractionTextBytes {
		return nil, NewActionError("validation_error", "text exceeds 64 KiB limit")
	}
	if e.view.Kind == "clarify" {
		return validateClarifyText(e, resp.Text)
	}
	if resp.Text == "" && e.view.Required {
		return nil, NewActionError("validation_error", "text is required")
	}
	return closingVA("submit_text", StatusAnswered,
		Outcome{Status: StatusAnswered, Reason: "answered", Text: resp.Text},
		"answered", e.view.Kind == "composer_prompt"), nil
}

func validateClarifyText(e *brokerEntry, text string) (*validatedAction, error) {
	if text == "" {
		if !e.view.Required {
			return closingVA("submit_text", StatusCancelled,
				Outcome{Status: StatusCancelled, Reason: "skipped"}, "skipped", false), nil
		}
		return nil, NewActionError("validation_error", "answer is required")
	}
	canonical, ok := matchClarifyOption(e.view, text)
	if !ok {
		return nil, NewActionError("invalid_option", "answer does not match a valid option")
	}
	return closingVA("submit_text", StatusAnswered,
		Outcome{Status: StatusAnswered, Reason: "answered", Text: canonical, Value: canonical},
		"answered", false), nil
}

func matchClarifyOption(view InteractionView, text string) (string, bool) {
	if opt, found := findOptionAny(view.Options, text); found {
		if opt.Disabled {
			return "", false
		}
		return opt.Value, true
	}
	trimmed := strings.TrimSpace(text)
	if k, err := strconv.Atoi(trimmed); err == nil && k >= 1 && k <= len(view.Options) && !view.Sticky {
		opt := view.Options[k-1]
		if !opt.Disabled {
			return opt.Value, true
		}
	}
	if view.AllowFreeText && trimmed != "" {
		return trimmed, true
	}
	return "", false
}

func validateActionConfirm(e *brokerEntry, resp Response) (*validatedAction, error) {
	if e.view.Kind != "confirm" {
		return nil, NewActionError("invalid_action", "confirm requires confirm kind")
	}
	if resp.Value == "" {
		return nil, NewActionError("invalid_option", "confirm value must be a non-empty option id")
	}
	if _, ok := findOption(e.view.Options, resp.Value); !ok {
		return nil, NewActionError("invalid_option", "unknown or disabled confirm option")
	}
	return closingVA("confirm", StatusAnswered,
		Outcome{Status: StatusAnswered, Reason: "answered", Value: resp.Value},
		"answered", false), nil
}

func hasConfirmMultiAction(actions []OptionItem, id string) bool {
	if id == "" {
		return false
	}
	for _, a := range actions {
		if a.Value == id && !a.Disabled {
			return true
		}
	}
	return false
}

func orderConfirmMultiToggles(toggles []OptionItem, ids []string) ([]string, bool) {
	allowed := make(map[string]bool, len(toggles))
	for _, t := range toggles {
		allowed[t.Value] = true
	}
	for _, id := range ids {
		if !allowed[id] {
			return nil, false
		}
	}
	ordered := make([]string, 0, len(ids))
	picked := make(map[string]bool, len(ids))
	for _, id := range ids {
		picked[id] = true
	}
	for _, t := range toggles {
		if picked[t.Value] {
			ordered = append(ordered, t.Value)
			picked[t.Value] = false
		}
	}
	return ordered, true
}

func validateActionConfirmMulti(e *brokerEntry, resp Response) (*validatedAction, error) {
	if e.view.Kind != "confirm_multi" {
		return nil, NewActionError("invalid_action", "confirm_multi requires confirm_multi kind")
	}
	if !hasConfirmMultiAction(e.view.Actions, resp.ActionID) {
		return nil, NewActionError("invalid_option", "unknown confirm_multi action_id")
	}
	ordered, ok := orderConfirmMultiToggles(e.view.Toggles, resp.SelectedIDs)
	if !ok {
		return nil, NewActionError("invalid_option", "selected_ids contains unknown toggle")
	}
	return closingVA("confirm_multi", StatusAnswered,
		Outcome{Status: StatusAnswered, Reason: "answered", ActionID: resp.ActionID, SelectedIDs: ordered},
		"answered", false), nil
}

func validateActionToggle(e *brokerEntry, resp Response) (*validatedAction, error) {
	if e.view.Kind != "selector" || !e.view.Sticky {
		return nil, NewActionError("invalid_action", "toggle requires a sticky selector")
	}
	emit, closes, ok := entryPolicy(e).ResolveEmit("toggle", resp.Value)
	if !ok {
		return nil, NewActionError("invalid_option", "option is missing or disabled")
	}
	return selectorEmitVA("toggle", emit, closes), nil
}

func validateActionDone(e *brokerEntry, resp Response) (*validatedAction, error) {
	if e.view.Kind != "selector" {
		return nil, NewActionError("invalid_action", "done requires selector kind")
	}
	emit, closes, ok := entryPolicy(e).ResolveEmit("done", resp.Value)
	if !ok {
		return nil, NewActionError("invalid_option", "done option not available")
	}
	return selectorEmitVA("done", emit, closes), nil
}

func validateActionAdd(e *brokerEntry, resp Response) (*validatedAction, error) {
	if e.view.Kind != "selector" {
		return nil, NewActionError("invalid_action", "add requires selector kind")
	}
	if resp.Value == "__add__" || !entryPolicy(e).CanAdd() {
		return nil, NewActionError("invalid_action", "add is not allowed")
	}
	emit, closes, ok := entryPolicy(e).ResolveEmit("add", "")
	if !ok {
		return nil, NewActionError("invalid_action", "add is not allowed")
	}
	return selectorEmitVA("add", emit, closes), nil
}

func validateActionDelete(e *brokerEntry, resp Response) (*validatedAction, error) {
	if e.view.Kind != "selector" {
		return nil, NewActionError("invalid_action", "delete requires selector kind")
	}
	opt, found := findOptionAny(e.view.Options, resp.Value)
	if !found || !opt.CanDelete || opt.NonDeletable || opt.Disabled || isSelectorSentinelValue(opt.Value) || !entryPolicy(e).CanDeleteItem(opt) {
		return nil, NewActionError("delete_not_allowed", DefaultErrorMessage("delete_not_allowed"))
	}
	emit, closes, ok := entryPolicy(e).ResolveEmit("delete", resp.Value)
	if !ok {
		return nil, NewActionError("delete_not_allowed", DefaultErrorMessage("delete_not_allowed"))
	}
	return selectorEmitVA("delete", emit, closes), nil
}

func validateActionEdit(e *brokerEntry, resp Response) (*validatedAction, error) {
	if e.view.Kind != "selector" {
		return nil, NewActionError("invalid_action", "edit requires selector kind")
	}
	opt, found := findOptionAny(e.view.Options, resp.Value)
	if !found {
		return nil, NewActionError("invalid_option", "option not found")
	}
	if !opt.CanEdit || !opt.Editable || opt.Disabled || !entryPolicy(e).CanEditItem(opt) {
		return nil, NewActionError("edit_not_allowed", DefaultErrorMessage("edit_not_allowed"))
	}
	emit, closes, ok := entryPolicy(e).ResolveEmit("edit", resp.Value)
	if !ok {
		return nil, NewActionError("edit_not_allowed", DefaultErrorMessage("edit_not_allowed"))
	}
	return selectorEmitVA("edit", emit, closes), nil
}

func validateMoveUp(e *brokerEntry, resp Response) (*validatedAction, error) {
	return validateMove("move_up", e, resp)
}

func validateMoveDown(e *brokerEntry, resp Response) (*validatedAction, error) {
	return validateMove("move_down", e, resp)
}

func validateMove(action string, e *brokerEntry, resp Response) (*validatedAction, error) {
	if e.view.Kind != "selector" || !e.view.CanReorder || !entryPolicy(e).CanReorder() {
		return nil, NewActionError("invalid_action", "selector is not in reorder mode")
	}
	emit, closes, ok := entryPolicy(e).ResolveEmit(action, resp.Value)
	if !ok {
		return nil, NewActionError("invalid_option", "move target is missing, disabled, or sentinel")
	}
	return selectorEmitVA(action, emit, closes), nil
}

func validateActionCancel(e *brokerEntry, _ Response) (*validatedAction, error) {
	if !e.view.AllowCancel {
		return nil, NewActionError("cancel_not_allowed", DefaultErrorMessage("cancel_not_allowed"))
	}
	reason := "cancelled"
	if e.view.Kind == "clarify" && !e.view.Required {
		reason = "skipped"
	}
	return closingVA("cancel", StatusCancelled,
		Outcome{Status: StatusCancelled, Reason: reason},
		reason, e.view.Kind == "composer_prompt"), nil
}

func buildInteractionOp(opName string, payload any) Op {
	return Op{Op: opName, Data: mustMarshalJSON(payload)}
}

func buildInteractionResolvedOp(e *brokerEntry, answeredBy string, va *validatedAction) Op {
	wireValue := ""
	if va.action == "select" && !e.view.Sensitive {
		wireValue = va.outcome.Value
	}
	payload := struct {
		RequestID    string `json:"request_id"`
		Reason       string `json:"reason"`
		AnsweredBy   string `json:"answered_by,omitempty"`
		Value        string `json:"value,omitempty"`
		RestoreDraft bool   `json:"restore_draft,omitempty"`
	}{
		RequestID:    e.view.RequestID,
		Reason:       va.wireReason,
		AnsweredBy:   answeredBy,
		Value:        wireValue,
		RestoreDraft: va.restoreDraft,
	}
	return buildInteractionOp(OpInteractionResolved, payload)
}
