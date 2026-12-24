// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/pijalu/goa/tools"
	"gopkg.in/yaml.v3"
)

// ErrStallPairRefused is returned when an explicit activity_warn_after value
// is not shorter than the auto-retry stall window.
var ErrStallPairRefused = errors.New("the stall warning must be shorter than the auto-retry stall window")

// ErrUnknownConfigKey is wrapped by SetConfigField / RemoveConfigField when
// key does not name a known config field, map path or tool switch.
var ErrUnknownConfigKey = errors.New("unknown config key")

// CanonicalConfigKey maps user-facing alias keys to canonical dotted YAML paths.
func CanonicalConfigKey(key string) string {
	switch strings.TrimSpace(key) {
	case "thinking_level":
		return "thinking_levels.main_agent"
	case "execution.max_tool_repeat":
		return "execution.max_tool_repeat_total"
	default:
		return strings.TrimSpace(key)
	}
}

// SetConfigField sets key on c from raw value without persisting or validating
// cross-field invariants (call ValidateSetCandidate on a candidate copy).
// String values preserve raw whitespace and colons verbatim (surrounding double
// quotes are unquoted when valid); pointer values accept "", "null", "inherit"
// or "(inherit)" to clear to nil; string slices accept JSON/YAML arrays or
// comma-separated lists; struct/map/slice leaves accept YAML or JSON.
func SetConfigField(c *Config, key, value string) error {
	_, err := SetConfigFieldResolved(c, key, value)
	return err
}

// SetConfigFieldResolved sets key and returns exact YAML path segments.
func SetConfigFieldResolved(c *Config, key, value string) ([]string, error) {
	if c == nil {
		return nil, errors.New("set config field: nil config")
	}
	ck := CanonicalConfigKey(key)
	if ct, byName, found := toolToggleForKey(ck); found {
		return setToolToggleByConfig(c, ct, byName, ck, value)
	}
	if strings.HasPrefix(ck, "tools.enabled.") && !toolsEnabledStructHas(c, ck) {
		return nil, fmt.Errorf("unknown configurable tool: %s", strings.TrimPrefix(ck, "tools.enabled."))
	}
	h, err := walkValue(reflect.ValueOf(c).Elem(), strings.Split(ck, "."), &walkCtx{mode: walkSet, raw: value, key: ck})
	if err != nil {
		return nil, err
	}
	if !h.ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownConfigKey, key)
	}
	return h.segs, nil
}

func toolsEnabledStructHas(c *Config, key string) bool {
	name := strings.TrimPrefix(key, "tools.enabled.")
	_, ok := yamlTagField(reflect.ValueOf(c.Tools.Enabled), name)
	return ok
}

func setToolToggleByConfig(c *Config, ct tools.ConfigurableTool, byName bool, key, value string) ([]string, error) {
	b, err := strconv.ParseBool(strings.TrimSpace(value))
	if err != nil {
		return nil, fmt.Errorf("set %s: expected boolean (true/false), got %q", key, value)
	}
	stored := b
	if byName {
		stored = ct.FlagValue(b)
	}
	if !SetBoolFlag(c, ct.FlagPath(), stored) {
		return nil, fmt.Errorf("set %s: unable to write flag path %s", key, ct.FlagPath())
	}
	return strings.Split(ct.FlagPath(), "."), nil
}

// GetConfigField returns the typed value at key and whether the path exists.
// Nil pointer leaves and paths behind unset pointer structs report (nil, true);
// absent map keys and unknown fields report ok=false. Tool switches return the
// tool's enabled state for tools.enabled.<tool> and the raw flag for its
// canonical FlagPath.
func GetConfigField(c *Config, key string) (any, bool) {
	if c == nil {
		return nil, false
	}
	ck := CanonicalConfigKey(key)
	if ct, byName, found := toolToggleForKey(ck); found {
		raw, ok := BoolFlag(c, ct.FlagPath())
		if !ok {
			raw = ct.FlagValue(ct.Default)
		}
		if byName {
			return ct.FlagValue(raw), true
		}
		return raw, true
	}
	if strings.HasPrefix(ck, "tools.enabled.") && !toolsEnabledStructHas(c, ck) {
		return nil, false
	}
	h, _ := walkValue(reflect.ValueOf(c).Elem(), strings.Split(ck, "."), &walkCtx{mode: walkGet, key: ck})
	if !h.ok || !h.leaf.IsValid() {
		return nil, false
	}
	if !h.stated || (h.leaf.Kind() == reflect.Pointer && h.leaf.IsNil()) {
		return nil, true
	}
	return h.leaf.Interface(), true
}

// FormatConfigValue formats a value from GetConfigField for text output:
// strings unquoted, scalars in plain form, structs/maps/slices as compact JSON
// keyed by their YAML (snake_case) names.
func FormatConfigValue(v any) string {
	if v == nil {
		return "null"
	}
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return "null"
		}
		rv = rv.Elem()
	}
	switch rv.Kind() {
	case reflect.String:
		return rv.String()
	case reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		if b, err := json.Marshal(rv.Interface()); err == nil {
			return string(b)
		}
		return fmt.Sprint(rv.Interface())
	default:
		if b, err := json.Marshal(ToJSONCompatible(rv.Interface())); err == nil {
			return string(b)
		}
		return fmt.Sprint(rv.Interface())
	}
}

// ToJSONCompatible converts structs/maps with yaml tags into JSON-safe values
// by round-tripping through YAML and normalizing map keys to strings.
func ToJSONCompatible(v any) any {
	if v == nil {
		return nil
	}
	data, err := yaml.Marshal(v)
	if err != nil {
		return nil
	}
	var out any
	if err := yaml.Unmarshal(data, &out); err != nil {
		return nil
	}
	return normalizeYAMLAny(out)
}

func normalizeYAMLAny(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = normalizeYAMLAny(val)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[fmt.Sprint(k)] = normalizeYAMLAny(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = normalizeYAMLAny(val)
		}
		return out
	default:
		return v
	}
}

// RemoveConfigField removes or zeroes the field at key on c. Removing an
// active team definition also clears teams.active so the config stays valid.
func RemoveConfigField(c *Config, key string) error {
	if c == nil {
		return errors.New("remove config field: nil config")
	}
	ck := CanonicalConfigKey(key)
	if ct, _, found := toolToggleForKey(ck); found {
		SetBoolFlag(c, ct.FlagPath(), ct.FlagValue(ct.Default))
		return nil
	}
	if strings.HasPrefix(ck, "tools.enabled.") && !toolsEnabledStructHas(c, ck) {
		return fmt.Errorf("%w: %s", ErrUnknownConfigKey, key)
	}
	h, err := walkValue(reflect.ValueOf(c).Elem(), strings.Split(ck, "."), &walkCtx{mode: walkRemove, key: ck})
	if err != nil {
		return err
	}
	if !h.ok {
		return fmt.Errorf("%w: %s", ErrUnknownConfigKey, key)
	}
	if len(h.segs) == 3 && h.segs[0] == "teams" && h.segs[1] == "definitions" && c.Teams.Active == h.segs[2] {
		c.Teams.Active = ""
	}
	return nil
}

// ResolveConfigSegments returns exact YAML key segments for key (map keys
// containing dots are returned as a single segment).
func ResolveConfigSegments(c *Config, key string) ([]string, bool) {
	if c == nil {
		return nil, false
	}
	ck := CanonicalConfigKey(key)
	if ct, _, found := toolToggleForKey(ck); found {
		return strings.Split(ct.FlagPath(), "."), true
	}
	if strings.HasPrefix(ck, "tools.enabled.") && !toolsEnabledStructHas(c, ck) {
		return nil, false
	}
	root := reflect.ValueOf(c).Elem()
	segs := strings.Split(ck, ".")
	if h, _ := walkValue(root, segs, &walkCtx{mode: walkGet, key: ck}); h.ok {
		return h.segs, true
	}
	if h, _ := walkValue(root, segs, &walkCtx{mode: walkType, key: ck}); h.ok {
		return h.segs, true
	}
	return nil, false
}

// ValidateSetCandidate validates cross-field rules after a set on a candidate
// copy: unknown teams.active gets an explicit message listing defined teams,
// Config.Validate runs, and contradictory stall pairs refuse an explicit
// activity_warn_after (ErrStallPairRefused) or clear the derived warning lead
// on c for any other key.
func ValidateSetCandidate(c *Config, key string) error {
	if c == nil {
		return errors.New("validate candidate: nil config")
	}
	ck := CanonicalConfigKey(key)
	if ck == "teams.active" && c.Teams.Active != "" {
		if _, ok := c.Teams.Definitions[c.Teams.Active]; !ok {
			return fmt.Errorf("teams.active: unknown team %q (defined: %s)", c.Teams.Active, strings.Join(c.TeamNames(), ", "))
		}
	}
	if err := c.Validate(); err != nil {
		return err
	}
	if _, bad := ActivityPairViolation(c.Execution); bad {
		if ck == "execution.activity_warn_after" {
			return ErrStallPairRefused
		}
		c.Execution.ActivityWarnAfter = ""
	}
	return nil
}
