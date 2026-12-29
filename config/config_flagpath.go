// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"reflect"
	"strings"
)

// Boolean config flags addressed by their YAML path.
//
// A configurable tool's on/off switch is not always `tools.enabled.<tool>`: the
// image generation tool is gated by `tools.image_generation.enabled`, smartsearch
// by `tools.smartsearch.enabled`, and ask_user_question is stored inverted on
// `tools.enabled.clarify_disabled`. Every surface that reads or writes such a
// switch (the /config menu, /tools and /docs toggles, the config key setter and
// its completion) therefore needs ONE way to resolve "dotted yaml path → boolean
// leaf" instead of a hand-written switch that grows with every tool.
//
// The resolver walks the struct by YAML tag, so a field that exists in the config
// is immediately addressable by the same path the user writes in YAML. It only
// accepts boolean leaves (`bool` or `*bool`): a path that lands on a string, an
// int or a struct reports "not a flag" rather than coercing a value.

// BoolFlag reads the boolean at the dotted YAML path (for example
// "tools.image_generation.enabled").
//
// ok is false when the path does not exist, does not end on a boolean leaf, or
// lands on a nil *bool. A nil pointer means "not stated in this layer", which is
// a third state, not false: the caller decides the default (see
// ConfigurableTool.Default in the tools package), so it must not be reported as
// an explicit false.
func BoolFlag(cfg *Config, path string) (value bool, ok bool) {
	if cfg == nil {
		return false, false
	}
	leaf, ok := followYAMLPath(reflect.ValueOf(cfg).Elem(), strings.Split(path, "."))
	if !ok {
		return false, false
	}
	leaf = derefValue(leaf)
	if !leaf.IsValid() || leaf.Kind() != reflect.Bool {
		return false, false
	}
	return leaf.Bool(), true
}

// SetBoolFlag writes the boolean at the dotted YAML path, allocating a nil
// *bool on the way. It reports whether the path names a boolean leaf, so a
// caller can reject an unknown key instead of silently doing nothing.
// Paths under tools.enabled.* also mark the key as explicitly set on
// ToolEnabledConfig so subsequent DeepMerge layers preserve the write.
func SetBoolFlag(cfg *Config, path string, value bool) bool {
	if cfg == nil {
		return false
	}
	if strings.HasPrefix(path, "tools.enabled.") {
		name := strings.TrimPrefix(path, "tools.enabled.")
		if cfg.Tools.Enabled.fieldPtr(name) == nil {
			return false
		}
		cfg.Tools.Enabled.SetEnabled(name, value)
		return true
	}
	leaf, ok := followYAMLPathAlloc(reflect.ValueOf(cfg).Elem(), strings.Split(path, "."))
	if !ok {
		return false
	}
	leaf = derefValue(leaf)
	if !leaf.IsValid() || leaf.Kind() != reflect.Bool || !leaf.CanSet() {
		return false
	}
	leaf.SetBool(value)
	return true
}

// followYAMLPath walks struct fields by YAML tag name, dereferencing pointers.
func followYAMLPath(v reflect.Value, segments []string) (reflect.Value, bool) {
	for _, segment := range segments {
		v = derefValue(v)
		if !v.IsValid() || v.Kind() != reflect.Struct {
			return reflect.Value{}, false
		}
		field, ok := yamlField(v, segment)
		if !ok {
			return reflect.Value{}, false
		}
		v = field
	}
	return v, true
}

// followYAMLPathAlloc is followYAMLPath for writes: a nil pointer encountered on
// the way to the leaf is allocated so the value can be set.
func followYAMLPathAlloc(v reflect.Value, segments []string) (reflect.Value, bool) {
	for i, segment := range segments {
		v = allocatePointer(v)
		if !v.IsValid() || v.Kind() != reflect.Struct {
			return reflect.Value{}, false
		}
		field, ok := yamlField(v, segment)
		if !ok {
			return reflect.Value{}, false
		}
		// The final segment may itself be a *bool: allocate it so the caller can
		// write through it.
		if i == len(segments)-1 {
			return allocatePointer(field), true
		}
		v = field
	}
	return reflect.Value{}, false
}

// yamlField returns the struct field whose YAML tag names segment.
func yamlField(v reflect.Value, segment string) (reflect.Value, bool) {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		tag := t.Field(i).Tag.Get("yaml")
		if tag == "" || tag == "-" {
			continue
		}
		name := strings.Split(tag, ",")[0]
		if name != segment {
			continue
		}
		field := v.Field(i)
		if !field.CanInterface() && !field.CanSet() {
			continue
		}
		return field, true
	}
	return reflect.Value{}, false
}

// derefValue unwraps pointers to their element, reporting an invalid value for a
// nil pointer.
func derefValue(v reflect.Value) reflect.Value {
	for v.IsValid() && v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return reflect.Value{}
		}
		v = v.Elem()
	}
	return v
}

// allocatePointer replaces a nil pointer with a new value of its element type.
func allocatePointer(v reflect.Value) reflect.Value {
	if !v.IsValid() || v.Kind() != reflect.Pointer {
		return v
	}
	if v.IsNil() {
		if !v.CanSet() {
			return reflect.Value{}
		}
		v.Set(reflect.New(v.Type().Elem()))
	}
	return v
}
