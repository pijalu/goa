// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/pijalu/goa/tools"
	"gopkg.in/yaml.v3"
)

// walkMode selects how walkValue treats pointers, missing map keys and leaves.
type walkMode uint8

const (
	walkGet walkMode = iota
	walkSet
	walkRemove
	walkType // non-mutating path resolution that tolerates absent map keys
)

type walkCtx struct {
	mode        walkMode
	raw         string
	key         string
	prefix      []string // exact YAML segments from root to current value
	sliceRoot   []string // non-nil when current value is inside a slice element
	behindNilPt bool     // current value is a synthetic zero behind a nil pointer
}

type fieldHit struct {
	ok        bool
	segs      []string
	leaf      reflect.Value
	stated    bool
	sliceRoot []string
}

func copySegs(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	out := make([]string, len(s))
	copy(out, s)
	return out
}

func appendSeg(s []string, seg string) []string {
	out := make([]string, len(s), len(s)+1)
	copy(out, s)
	return append(out, seg)
}


func walkValue(v reflect.Value, rem []string, wc *walkCtx) (fieldHit, error) {
	if len(rem) == 0 {
		return walkLeaf(v, wc)
	}
	if v.Kind() == reflect.Pointer {
		return walkPointerMid(v, rem, wc)
	}
	if !v.IsValid() {
		return fieldHit{}, nil
	}
	switch v.Kind() {
	case reflect.Struct:
		return walkStructField(v, rem, wc)
	case reflect.Map:
		return walkMapKey(v, rem, wc)
	case reflect.Slice:
		return walkSliceID(v, rem, wc)
	default:
		return fieldHit{}, nil
	}
}

func walkLeaf(v reflect.Value, wc *walkCtx) (fieldHit, error) {
	h := fieldHit{segs: copySegs(wc.prefix), stated: leafStated(v), sliceRoot: copySegs(wc.sliceRoot)}
	if wc.behindNilPt {
		h.stated = false
	}
	switch wc.mode {
	case walkSet:
		if !v.IsValid() || !v.CanSet() {
			return fieldHit{}, fmt.Errorf("set %s: field is not settable", wc.key)
		}
		if err := setLeafValue(v, wc.raw, wc.key); err != nil {
			return fieldHit{}, err
		}
		h.ok = true
		h.stated = leafStated(v)
		h.leaf = v
		return h, nil
	case walkRemove:
		if !v.IsValid() || !v.CanSet() {
			return fieldHit{}, nil
		}
		v.Set(reflect.Zero(v.Type()))
		h.ok = true
		h.stated = false
		return h, nil
	default:
		h.ok = v.IsValid()
		h.leaf = v
		return h, nil
	}
}

func walkPointerMid(v reflect.Value, rem []string, wc *walkCtx) (fieldHit, error) {
	if v.IsNil() {
		if wc.mode == walkSet {
			if !v.CanSet() {
				return fieldHit{}, fmt.Errorf("set %s: pointer field is not settable", wc.key)
			}
			v.Set(reflect.New(v.Type().Elem()))
		} else {
			if wc.mode == walkRemove {
				return fieldHit{}, nil
			}
			wc2 := *wc
			wc2.behindNilPt = true
			return walkValue(reflect.New(v.Type().Elem()).Elem(), rem, &wc2)
		}
	}
	return walkValue(v.Elem(), rem, wc)
}

func structYAMLTag(sf reflect.StructField) (string, bool) {
	if !sf.IsExported() {
		return "", false
	}
	tag := sf.Tag.Get("yaml")
	if tag == "" || tag == "-" {
		return "", false
	}
	name := strings.Split(tag, ",")[0]
	if name == "" {
		return "", false
	}
	return name, true
}

func yamlTagField(v reflect.Value, name string) (reflect.Value, bool) {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		tag, ok := structYAMLTag(t.Field(i))
		if ok && tag == name {
			return v.Field(i), true
		}
	}
	return reflect.Value{}, false
}

func yamlTagFieldType(t reflect.Type, name string) (reflect.Type, bool) {
	for i := 0; i < t.NumField(); i++ {
		tag, ok := structYAMLTag(t.Field(i))
		if ok && tag == name {
			return t.Field(i).Type, true
		}
	}
	return nil, false
}

func walkStructField(v reflect.Value, rem []string, wc *walkCtx) (fieldHit, error) {
	f, ok := yamlTagField(v, rem[0])
	if !ok {
		return fieldHit{}, nil
	}
	wc2 := *wc
	wc2.prefix = appendSeg(wc.prefix, rem[0])
	if wc.mode == walkRemove && len(rem) == 1 {
		if !f.CanSet() {
			return fieldHit{}, nil
		}
		f.Set(reflect.Zero(f.Type()))
		return fieldHit{ok: true, segs: wc2.prefix, stated: false, sliceRoot: copySegs(wc.sliceRoot)}, nil
	}
	return walkValue(f, rem[1:], &wc2)
}

func suffixMatchesType(t reflect.Type, sub []string) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if len(sub) == 0 {
		return true
	}
	switch t.Kind() {
	case reflect.Struct:
		ft, ok := yamlTagFieldType(t, sub[0])
		return ok && suffixMatchesType(ft, sub[1:])
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return false
		}
		for i := 1; i <= len(sub); i++ {
			if suffixMatchesType(t.Elem(), sub[i:]) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func mapKeyStringValue(m reflect.Value, k string) reflect.Value {
	return reflect.ValueOf(k).Convert(m.Type().Key())
}

func mapHasJoinedKey(m reflect.Value, rem []string, i int) bool {
	if m.IsNil() {
		return false
	}
	return m.MapIndex(mapKeyStringValue(m, strings.Join(rem[:i], "."))).IsValid()
}

// chooseMapSplit picks how many leading segments of rem form the map key,
// returning 0 when no valid split exists. Existing shorter keys with a valid
// sub-path win so dotted map keys never shadow their parent's subfields.
func chooseMapSplit(m reflect.Value, rem []string, wc *walkCtx) int {
	elemT := m.Type().Elem()
	for i := 1; i < len(rem); i++ {
		if mapHasJoinedKey(m, rem, i) && suffixMatchesType(elemT, rem[i:]) {
			return i
		}
	}
	if wc.mode == walkGet || wc.mode == walkRemove {
		if mapHasJoinedKey(m, rem, len(rem)) {
			return len(rem)
		}
		return 0
	}
	if wc.mode == walkSet && strings.HasPrefix(strings.TrimSpace(wc.raw), "{") {
		return len(rem)
	}
	for i := 1; i <= len(rem); i++ {
		if suffixMatchesType(elemT, rem[i:]) {
			return i
		}
	}
	return 0
}

func mapElemCopy(m reflect.Value, kval reflect.Value) reflect.Value {
	elem := reflect.New(m.Type().Elem()).Elem()
	existing := m.MapIndex(kval)
	if existing.IsValid() {
		elem.Set(existing)
	}
	return elem
}

func walkMapKey(v reflect.Value, rem []string, wc *walkCtx) (fieldHit, error) {
	if v.Type().Key().Kind() != reflect.String {
		return fieldHit{}, nil
	}
	i := chooseMapSplit(v, rem, wc)
	if i == 0 {
		return fieldHit{}, nil
	}
	mkey := strings.Join(rem[:i], ".")
	kval := mapKeyStringValue(v, mkey)
	sub := rem[i:]
	wc2 := *wc
	wc2.prefix = appendSeg(wc.prefix, mkey)

	if len(sub) == 0 && wc.mode == walkRemove {
		v.SetMapIndex(kval, reflect.Value{})
		return fieldHit{ok: true, segs: wc2.prefix, stated: false, sliceRoot: copySegs(wc.sliceRoot)}, nil
	}
	elem := mapElemCopy(v, kval)
	h, err := walkValue(elem, sub, &wc2)
	if err != nil || !h.ok {
		return h, err
	}
	if wc.mode == walkSet || wc.mode == walkRemove {
		if v.IsNil() {
			if !v.CanSet() {
				return fieldHit{}, fmt.Errorf("set %s: map is not settable", wc.key)
			}
			v.Set(reflect.MakeMap(v.Type()))
		}
		v.SetMapIndex(kval, elem)
	}
	return h, nil
}

func sliceElementID(elem reflect.Value) (string, bool) {
	for elem.Kind() == reflect.Pointer {
		if elem.IsNil() {
			return "", false
		}
		elem = elem.Elem()
	}
	if elem.Kind() != reflect.Struct {
		return "", false
	}
	idv, ok := yamlTagField(elem, "id")
	if !ok || idv.Kind() != reflect.String {
		return "", false
	}
	return idv.String(), true
}

func walkSliceID(v reflect.Value, rem []string, wc *walkCtx) (fieldHit, error) {
	for split := 1; split <= len(rem); split++ {
		wantID := strings.Join(rem[:split], ".")
		sub := rem[split:]
		for j := 0; j < v.Len(); j++ {
			id, ok := sliceElementID(v.Index(j))
			if !ok || id != wantID || !suffixMatchesType(v.Type().Elem(), sub) {
				continue
			}
			return walkSliceElement(v, j, sub, wantID, wc)
		}
	}
	return fieldHit{}, nil
}

func walkSliceElement(v reflect.Value, idx int, sub []string, id string, wc *walkCtx) (fieldHit, error) {
	wc2 := *wc
	wc2.prefix = appendSeg(wc.prefix, id)
	if wc2.sliceRoot == nil {
		wc2.sliceRoot = copySegs(wc.prefix)
	}
	if len(sub) == 0 && wc.mode == walkRemove {
		if !v.CanSet() {
			return fieldHit{}, nil
		}
		v.Set(reflect.AppendSlice(v.Slice(0, idx), v.Slice(idx+1, v.Len())))
		return fieldHit{ok: true, segs: wc2.prefix, stated: false, sliceRoot: copySegs(wc2.sliceRoot)}, nil
	}
	return walkValue(v.Index(idx), sub, &wc2)
}

func leafStated(v reflect.Value) bool {
	if !v.IsValid() {
		return false
	}
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return false
		}
		v = v.Elem()
	}
	return v.IsValid()
}

func isNilClearToken(raw string) bool {
	trim := strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(trim, "null") {
		return true
	}
	return trim == "inherit" || trim == "(inherit)"
}

func setLeafValue(v reflect.Value, raw, key string) error {
	if v.Kind() == reflect.Pointer {
		if isNilClearToken(raw) {
			v.SetZero()
			return nil
		}
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		return setLeafValue(v.Elem(), raw, key)
	}
	switch v.Kind() {
	case reflect.String, reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return setScalarLeaf(v, raw, key)
	case reflect.Slice:
		return setSliceLeaf(v, raw, key)
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		return unmarshalLeafYAML(v, raw, key)
	default:
		v.SetZero()
		return unmarshalLeafYAML(v, raw, key)
	}
}

func setScalarLeaf(v reflect.Value, raw, key string) error {
	switch v.Kind() {
	case reflect.String:
		v.SetString(unquoteScalarString(raw))
		return nil
	case reflect.Bool:
		b, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return fmt.Errorf("set %s: expected boolean (true/false), got %q", key, raw)
		}
		v.SetBool(b)
		return nil
	default:
		return setNumberLeaf(v, raw, key)
	}
}

func unquoteScalarString(raw string) string {
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		if u, err := strconv.Unquote(raw); err == nil {
			return u
		}
	}
	return raw
}

func setNumberLeaf(v reflect.Value, raw, key string) error {
	trim := strings.TrimSpace(raw)
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(trim, 10, v.Type().Bits())
		if err != nil {
			return fmt.Errorf("set %s: expected integer, got %q: %w", key, raw, err)
		}
		v.SetInt(n)
		return nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(trim, 10, v.Type().Bits())
		if err != nil {
			return fmt.Errorf("set %s: expected unsigned integer, got %q: %w", key, raw, err)
		}
		v.SetUint(n)
		return nil
	default:
		f, err := strconv.ParseFloat(trim, v.Type().Bits())
		if err != nil {
			return fmt.Errorf("set %s: expected number, got %q: %w", key, raw, err)
		}
		v.SetFloat(f)
		return nil
	}
}

func setSliceLeaf(v reflect.Value, raw, key string) error {
	trim := strings.TrimSpace(raw)
	if raw == "" {
		v.SetZero()
		return nil
	}
	if v.Type().Elem().Kind() == reflect.String && !strings.HasPrefix(trim, "[") {
		return setCommaStringSlice(v, raw)
	}
	v.SetZero()
	return unmarshalLeafYAML(v, raw, key)
}

func setCommaStringSlice(v reflect.Value, raw string) error {
	parts := strings.Split(raw, ",")
	out := reflect.MakeSlice(v.Type(), 0, len(parts))
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t != "" {
			out = reflect.Append(out, reflect.ValueOf(t).Convert(v.Type().Elem()))
		}
	}
	v.Set(out)
	return nil
}

func unmarshalLeafYAML(v reflect.Value, raw, key string) error {
	if err := yaml.Unmarshal([]byte(raw), v.Addr().Interface()); err != nil {
		return fmt.Errorf("set %s: %w", key, err)
	}
	return nil
}

// toolToggleForKey resolves a configurable tool switch by canonical flag path
// (raw polarity) or by tools.enabled.<tool-name> (tool polarity, invert-aware).
func toolToggleForKey(key string) (ct tools.ConfigurableTool, byName bool, found bool) {
	for _, t := range tools.ConfigurableTools() {
		if t.FlagPath() == key {
			return t, false, true
		}
	}
	if strings.HasPrefix(key, "tools.enabled.") {
		name := strings.TrimPrefix(key, "tools.enabled.")
		if t, ok := tools.ConfigurableToolByName(name); ok {
			return t, true, true
		}
		return tools.ConfigurableTool{}, false, false
	}
	return tools.ConfigurableTool{}, false, false
}
