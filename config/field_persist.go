// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/pijalu/goa/internal"
	"gopkg.in/yaml.v3"
)

// Persistence layer names shared by slash commands and goa config CLI.
const (
	PersistLayerHome    = "home"
	PersistLayerProject = "project"
	PersistLayerLocal   = "local"
)

// PersistPlan describes one field/entry write or delete in a cascade layer.
// Path holds exact YAML key segments (a map key containing dots is ONE
// segment). Scalar selects the scalar-preserving writer (SaveHomeField /
// SaveProjectField); non-scalar values use Save...FieldValue (yaml marshal).
type PersistPlan struct {
	Layer  string   `json:"layer"`
	Path   []string `json:"path"`
	Value  any      `json:"value,omitempty"`
	Remove bool     `json:"remove,omitempty"`
	Scalar bool     `json:"scalar,omitempty"`

	sliceRoot []string // non-nil when plan targets a YAML sequence element entry
	seqID     string   // element id within sliceRoot's sequence
}

// PersistLayerForKey returns the default layer ("home", "project", "local").
func PersistLayerForKey(key string) string {
	ck := CanonicalConfigKey(key)
	if ck == "teams.active" {
		return PersistLayerLocal
	}
	if _, _, found := toolToggleForKey(ck); found || strings.HasPrefix(ck, "tools.enabled.") {
		return PersistLayerProject
	}
	if strings.HasPrefix(ck, "tools.image_generation.") || ck == "execution.auto_heal_tool_calls" {
		return PersistLayerProject
	}
	return PersistLayerHome
}

// BuildPersistPlan computes the default-layer persistence plan for key on c
// (c is expected to hold the already-updated candidate value). Map entries in
// wholesale-merged maps (orchestrator.roles, orchestrator.templates,
// teams.definitions, tools.*.roles) always write the complete entry so editing
// one leaf never drops sibling fields on reload.
func BuildPersistPlan(c *Config, key string, remove bool) (PersistPlan, error) {
	if c == nil {
		return PersistPlan{}, fmt.Errorf("persist plan: nil config")
	}
	ck := CanonicalConfigKey(key)
	if ct, _, found := toolToggleForKey(ck); found {
		return buildToolTogglePlan(c, ct.FlagPath(), ct.FlagValue(ct.Default), remove), nil
	}
	if ck == "teams.active" {
		return buildTeamActivePlan(c, remove), nil
	}
	return buildGeneralPersistPlan(c, ck, key, remove)
}

func buildToolTogglePlan(c *Config, flagPath string, defaultRaw bool, remove bool) PersistPlan {
	path := strings.Split(flagPath, ".")
	if remove {
		return PersistPlan{Layer: PersistLayerProject, Path: path, Remove: true}
	}
	raw, ok := BoolFlag(c, flagPath)
	if !ok {
		raw = defaultRaw
	}
	return PersistPlan{Layer: PersistLayerProject, Path: path, Value: raw, Scalar: true}
}

func buildTeamActivePlan(c *Config, remove bool) PersistPlan {
	path := []string{"teams", "active"}
	if remove || c.Teams.Active == "" {
		return PersistPlan{Layer: PersistLayerLocal, Path: path, Remove: true}
	}
	return PersistPlan{Layer: PersistLayerLocal, Path: path, Value: c.Teams.Active, Scalar: true}
}

func buildGeneralPersistPlan(c *Config, ck, origKey string, remove bool) (PersistPlan, error) {
	layer := PersistLayerForKey(ck)
	root := reflect.ValueOf(c).Elem()
	h, _ := walkValue(root, strings.Split(ck, "."), &walkCtx{mode: walkType, key: ck})
	if !h.ok {
		return PersistPlan{}, fmt.Errorf("%w: %s", ErrUnknownConfigKey, origKey)
	}
	if len(h.sliceRoot) == 0 {
		if entryLen := wholeEntryPrefixLen(h.segs); entryLen > 0 {
			return buildEntryPersistPlan(c, ck, h.segs[:entryLen], len(h.segs) == entryLen, layer, remove)
		}
	}
	if len(h.sliceRoot) > 0 {
		return buildSequenceEntryPersistPlan(c, ck, h.segs, h.sliceRoot, layer, remove)
	}
	p := PersistPlan{Layer: layer, Path: h.segs}
	leaf, stated := indirectLeafValue(h.leaf)
	p.Remove = remove || !stated || !h.stated
	if !p.Remove {
		p.Value = scalarPersistValue(leaf)
		p.Scalar = isScalarReflectKind(leaf.Kind())
	}
	return p, nil
}

func scalarPersistValue(leaf reflect.Value) any {
	switch leaf.Kind() {
	case reflect.String:
		return leaf.String()
	case reflect.Bool:
		return leaf.Bool()
	case reflect.Int:
		return int(leaf.Int())
	default:
		return leaf.Interface()
	}
}

// BuildPersistPlans builds the ordered write/delete transaction for a set or
// remove, including side-effect plans (stale stall-warning removal before the
// window write, paired active_provider/active_model, legacy threshold_percent
// cleanup, per-mode execution.mode default).
func BuildPersistPlans(old, cand *Config, key string, remove bool) ([]PersistPlan, error) {
	ck := CanonicalConfigKey(key)
	var plans []PersistPlan
	if !remove && cand != nil && old != nil && ck == "execution.activity_timeout" &&
		old.Execution.ActivityWarnAfter != "" && cand.Execution.ActivityWarnAfter == "" {
		plans = append(plans, PersistPlan{Layer: PersistLayerHome, Path: []string{"execution", "activity_warn_after"}, Remove: true})
	}
	p, err := BuildPersistPlan(cand, key, remove)
	if err != nil {
		return nil, err
	}
	plans = append(plans, p)
	if remove {
		return plans, nil
	}
	return appendSideEffectPlans(plans, old, cand, ck), nil
}

func appendSideEffectPlans(plans []PersistPlan, old, cand *Config, ck string) []PersistPlan {
	switch ck {
	case "active_provider":
		if cand.ActiveModel != "" {
			plans = append(plans, PersistPlan{Layer: PersistLayerHome, Path: []string{"active_model"}, Value: cand.ActiveModel, Scalar: true})
		}
	case "active_model":
		if cand.ActiveProvider != "" && old != nil && old.ActiveProvider != cand.ActiveProvider {
			plans = append(plans, PersistPlan{Layer: PersistLayerHome, Path: []string{"active_provider"}, Value: cand.ActiveProvider, Scalar: true})
		}
	case "context_compression.thresholds.trigger_percent":
		plans = append(plans, PersistPlan{Layer: PersistLayerHome, Path: []string{"context_compression", "threshold_percent"}, Remove: true})
	case "execution.mode":
		major := cand.DefaultModeState().Major
		if major == "" {
			major = internal.MajorCoder
		}
		val := cand.Mode.Defaults[major]
		plans = append(plans, PersistPlan{Layer: PersistLayerHome, Path: []string{"mode", "defaults", string(major)}, Value: string(val), Scalar: true})
	}
	return plans
}

func buildEntryPersistPlan(c *Config, ck string, entrySegs []string, wholeEntry bool, layer string, remove bool) (PersistPlan, error) {
	if remove && wholeEntry {
		return PersistPlan{Layer: layer, Path: copySegs(entrySegs), Remove: true}, nil
	}
	val, ok := valueAtExactSegs(reflect.ValueOf(c).Elem(), entrySegs)
	if !ok {
		return PersistPlan{}, fmt.Errorf("%w: %s", ErrUnknownConfigKey, ck)
	}
	if remove {
		cCopy := c.DeepCopy()
		if err := RemoveConfigField(cCopy, ck); err != nil {
			return PersistPlan{}, err
		}
		val, _ = valueAtExactSegs(reflect.ValueOf(cCopy).Elem(), entrySegs)
	}
	return PersistPlan{Layer: layer, Path: copySegs(entrySegs), Value: val.Interface(), Scalar: false}, nil
}

func wholeEntryPrefixLen(segs []string) int {
	if len(segs) >= 3 {
		if segs[0] == "orchestrator" && (segs[1] == "roles" || segs[1] == "templates") {
			return 3
		}
		if segs[0] == "teams" && segs[1] == "definitions" {
			return 3
		}
	}
	if len(segs) >= 5 && segs[0] == "tools" && segs[3] == "roles" {
		switch segs[1] {
		case "agent", "agent_swarm", "delegate_to":
			return 5
		}
	}
	return 0
}

func buildSequenceEntryPersistPlan(c *Config, ck string, hSegs, sliceRoot []string, layer string, remove bool) (PersistPlan, error) {
	if len(hSegs) < len(sliceRoot)+1 {
		return PersistPlan{}, fmt.Errorf("sequence persist plan: path %v has no element id", hSegs)
	}
	entrySegs := copySegs(hSegs[:len(sliceRoot)+1])
	id := entrySegs[len(entrySegs)-1]
	wholeEntry := len(hSegs) == len(entrySegs)
	if remove && wholeEntry {
		return PersistPlan{Layer: layer, Path: entrySegs, Remove: true, sliceRoot: copySegs(sliceRoot), seqID: id}, nil
	}
	src := c
	if remove {
		src = c.DeepCopy()
		if err := RemoveConfigField(src, ck); err != nil {
			return PersistPlan{}, err
		}
	}
	val, ok := sliceEntryValue(src, sliceRoot, id)
	if !ok {
		return PersistPlan{}, fmt.Errorf("%w: %s", ErrUnknownConfigKey, ck)
	}
	return PersistPlan{Layer: layer, Path: entrySegs, Value: val, Scalar: false, sliceRoot: copySegs(sliceRoot), seqID: id}, nil
}

func sliceEntryValue(root *Config, sliceRoot []string, id string) (any, bool) {
	if root == nil {
		return nil, false
	}
	sv := reflect.ValueOf(root).Elem()
	for _, seg := range sliceRoot {
		child, ok := exactSegmentChild(sv, seg)
		if !ok {
			return nil, false
		}
		sv = child
	}
	if sv.Kind() != reflect.Slice {
		return nil, false
	}
	for i := 0; i < sv.Len(); i++ {
		eid, ok := sliceElementID(sv.Index(i))
		if !ok || eid != id {
			continue
		}
		elem := reflect.New(sv.Type().Elem()).Elem()
		elem.Set(sv.Index(i))
		if idf, ok := yamlTagField(elem, "id"); ok && idf.Kind() == reflect.String && idf.CanSet() {
			idf.SetString(id)
		}
		return elem.Interface(), true
	}
	return nil, false
}

// InversePersistPlan returns the plan that restores the state old had at
// plan.Path on the same layer, for mock/ConfigSaver rollback when no file
// snapshot exists. Paths absent in old become removals.
func InversePersistPlan(old *Config, p PersistPlan) PersistPlan {
	inv := p
	if old == nil {
		inv.Remove = true
		inv.Value = nil
		return inv
	}
	if len(p.sliceRoot) > 0 {
		return inverseSequencePlan(old, p, inv)
	}
	rv, ok := valueAtExactSegs(reflect.ValueOf(old).Elem(), p.Path)
	if !ok {
		inv.Remove = true
		inv.Value = nil
		return inv
	}
	leaf, stated := indirectLeafValue(rv)
	if !stated {
		inv.Remove = true
		inv.Value = nil
		return inv
	}
	inv.Remove = false
	if p.Scalar || isScalarReflectKind(leaf.Kind()) {
		// Zero scalars represent an unset override for non-file savers: remove
		// the override we added rather than writing a default literal.
		if leaf.IsZero() {
			inv.Remove = true
			inv.Value = nil
			return inv
		}
		inv.Value = scalarPersistValue(leaf)
		inv.Scalar = true
	} else {
		inv.Value = leaf.Interface()
		inv.Scalar = false
	}
	return inv
}

func inverseSequencePlan(old *Config, p, inv PersistPlan) PersistPlan {
	val, ok := sliceEntryValue(old, p.sliceRoot, p.seqID)
	if !ok {
		inv.Remove = true
		inv.Value = nil
		return inv
	}
	inv.Remove = false
	inv.Value = val
	inv.Scalar = false
	return inv
}

func valueAtExactSegs(v reflect.Value, segs []string) (reflect.Value, bool) {
	cur := v
	for _, seg := range segs {
		child, ok := exactSegmentChild(cur, seg)
		if !ok {
			return reflect.Value{}, false
		}
		cur = child
	}
	return cur, cur.IsValid()
}

func exactSegmentChild(cur reflect.Value, seg string) (reflect.Value, bool) {
	for cur.Kind() == reflect.Pointer || cur.Kind() == reflect.Interface {
		if cur.IsNil() {
			return reflect.Value{}, false
		}
		cur = cur.Elem()
	}
	switch cur.Kind() {
	case reflect.Struct:
		return yamlTagField(cur, seg)
	case reflect.Map:
		if cur.Type().Key().Kind() != reflect.String {
			return reflect.Value{}, false
		}
		child := cur.MapIndex(reflect.ValueOf(seg).Convert(cur.Type().Key()))
		return child, child.IsValid()
	default:
		return reflect.Value{}, false
	}
}

func indirectLeafValue(v reflect.Value) (reflect.Value, bool) {
	cur := v
	for cur.IsValid() && (cur.Kind() == reflect.Pointer || cur.Kind() == reflect.Interface) {
		if cur.IsNil() {
			return reflect.Value{}, false
		}
		cur = cur.Elem()
	}
	return cur, cur.IsValid() && cur.CanInterface()
}

func isScalarReflectKind(k reflect.Kind) bool {
	switch k {
	case reflect.String, reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	default:
		return false
	}
}

// ApplyPersistPlan writes or deletes a plan through saver. A *CascadeLoader
// uses sequence-aware and explicit-config-aware file edits; other ConfigSaver
// implementations (including test doubles) receive the matching interface
// calls directly.
func ApplyPersistPlan(saver ConfigSaver, plan PersistPlan) error {
	if saver == nil {
		return fmt.Errorf("persist plan: nil config saver")
	}
	if len(plan.Path) == 0 {
		return fmt.Errorf("persist plan: empty field path")
	}
	if cl, ok := saver.(*CascadeLoader); ok {
		return cl.applyPersistPlan(plan)
	}
	return applyPlanViaInterface(saver, plan)
}

func applyPlanViaInterface(saver ConfigSaver, plan PersistPlan) error {
	if plan.Remove {
		return applyDeleteViaInterface(saver, plan)
	}
	switch plan.Layer {
	case PersistLayerLocal:
		return saver.SaveLocalFieldValue(plan.Path, plan.Value)
	case PersistLayerProject:
		if plan.Scalar {
			return saver.SaveProjectField(plan.Path, plan.Value)
		}
		return saver.SaveProjectFieldValue(plan.Path, plan.Value)
	default:
		if plan.Scalar {
			return saver.SaveHomeField(plan.Path, plan.Value)
		}
		return saver.SaveHomeFieldValue(plan.Path, plan.Value)
	}
}

func applyDeleteViaInterface(saver ConfigSaver, plan PersistPlan) error {
	switch plan.Layer {
	case PersistLayerLocal:
		if d, ok := saver.(interface{ DeleteLocalField([]string) error }); ok {
			return d.DeleteLocalField(plan.Path)
		}
		return saver.SaveLocalFieldValue(plan.Path, "")
	case PersistLayerProject:
		return saver.DeleteProjectField(plan.Path)
	default:
		return saver.DeleteHomeField(plan.Path)
	}
}

func applyPlanToYAMLNode(doc *yaml.Node, plan PersistPlan) error {
	if len(plan.sliceRoot) > 0 {
		return applySequenceEntryToYAML(doc, plan)
	}
	if len(plan.Path) == 0 {
		return fmt.Errorf("empty field path")
	}
	if plan.Remove {
		deleteYamlNode(doc, plan.Path)
		return nil
	}
	if plan.Scalar {
		return setYamlNode(doc, plan.Path, plan.Value)
	}
	return setYamlNodeValue(doc, plan.Path, plan.Value)
}

func mappingChild(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func findSequenceNode(doc *yaml.Node, sliceRoot []string) *yaml.Node {
	cur := doc
	for _, seg := range sliceRoot {
		cur = mappingChild(cur, seg)
		if cur == nil {
			return nil
		}
	}
	if cur.Kind != yaml.SequenceNode {
		return nil
	}
	return cur
}

func setMappingChildNode(m *yaml.Node, key string, val *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = val
			return
		}
	}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, val)
}

func ensureSequenceAtPath(doc *yaml.Node, sliceRoot []string) *yaml.Node {
	cur := doc
	for _, seg := range sliceRoot[:len(sliceRoot)-1] {
		next := mappingChild(cur, seg)
		if next == nil || next.Kind != yaml.MappingNode {
			next = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			setMappingChildNode(cur, seg, next)
		}
		cur = next
	}
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	setMappingChildNode(cur, sliceRoot[len(sliceRoot)-1], seq)
	return seq
}

func applySequenceEntryToYAML(doc *yaml.Node, plan PersistPlan) error {
	seq := findSequenceNode(doc, plan.sliceRoot)
	if seq == nil {
		if plan.Remove {
			return nil
		}
		seq = ensureSequenceAtPath(doc, plan.sliceRoot)
	}
	idx := sequenceItemIndexByID(seq, plan.seqID)
	if plan.Remove {
		if idx >= 0 {
			seq.Content = append(seq.Content[:idx], seq.Content[idx+1:]...)
		}
		return nil
	}
	node, err := valueToYAMLNode(plan.Value)
	if err != nil {
		return err
	}
	if idx >= 0 {
		seq.Content[idx] = node
	} else {
		seq.Content = append(seq.Content, node)
	}
	return nil
}

func sequenceItemIndexByID(seq *yaml.Node, id string) int {
	if seq == nil || seq.Kind != yaml.SequenceNode {
		return -1
	}
	for i, item := range seq.Content {
		if item.Kind != yaml.MappingNode {
			continue
		}
		idNode := mappingChild(item, "id")
		if idNode != nil && idNode.Value == id {
			return i
		}
	}
	return -1
}

// isStatedLeafPath reports whether key path is stated in a raw YAML file.
func yamlFileHasPath(path string, segs []string) bool {
	if len(segs) == 0 {
		return false
	}
	root, err := loadYAMLDocument(path, "config")
	if err != nil || root == nil || len(root.Content) == 0 {
		return false
	}
	return findYamlNode(root.Content[0], segs) != nil
}
