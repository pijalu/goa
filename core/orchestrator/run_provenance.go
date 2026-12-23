// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/pijalu/goa/config"
)

// RunSnapshotSchemaVersion is the initial schema version of the resolved
// orchestrator configuration persisted in run_started events.
const RunSnapshotSchemaVersion = 1

// Configuration source labels recorded on run provenance.
const (
	SourceLegacy   = "legacy"
	SourceTemplate = "template"
)

// Optional run_started payload keys carrying run provenance and the resolved
// execution configuration. Old logs omit all of them and decode unchanged.
const (
	PayloadConfigSource    = "config_source"
	PayloadTemplate        = "template"
	PayloadSnapshotVersion = "snapshot_version"
	PayloadConfigDigest    = "config_digest"
	PayloadResolvedConfig  = "resolved_config"
)

// CanonicalResolvedConfig returns a deep copy of oCfg suitable for persisting
// as a run's resolved execution configuration. The template catalog and
// default-template reference are omitted so snapshots never grow recursively
// and never depend on later template edits. OrchestratorConfig carries only
// provider/model identifiers and role/pool/default settings — never provider
// credentials.
func CanonicalResolvedConfig(oCfg config.OrchestratorConfig) config.OrchestratorConfig {
	out := oCfg.Clone()
	out.Templates = nil
	out.DefaultTemplate = ""
	out.Roles = config.NormalizeOrchestratorRoles(out.Roles)
	out.Defaults.EntryRole = config.CanonicalOrchestratorRoleName(out.Defaults.EntryRole)
	return out
}

// CanonicalConfigDigest returns the hex SHA-256 of the canonical JSON encoding
// of the resolved execution configuration. Go's encoding/json sorts map keys,
// so the digest is independent of map iteration/insertion order.
func CanonicalConfigDigest(oCfg config.OrchestratorConfig) string {
	data, err := json.Marshal(CanonicalResolvedConfig(oCfg))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum[:])
}

// persistRunStarted writes the run_started record synchronously to the durable
// store BEFORE any agent/provider execution begins, so a failed write aborts
// startup instead of leaving an unrecoverable run. The live bus still receives
// run_started first. For in-memory runs (nil store) it fans out on the bus only.
func (r *Runtime) persistRunStarted(evt Event) error {
	if evt.RunID == "" {
		evt.RunID = r.runID
	}
	if evt.Timestamp.IsZero() {
		evt.Timestamp = time.Now()
	}
	if r.store != nil {
		if err := r.store.Append(evt); err != nil {
			return err
		}
		if f, ok := r.store.(flusher); ok {
			f.Flush()
		}
	}
	r.emitLive(evt)
	return nil
}

// closeDone closes Done exactly once (safe on both normal and abort paths).
func (r *Runtime) closeDone() {
	r.doneOnce.Do(func() { close(r.doneCh) })
}

// SetProvenance records the configuration source ("template" or "legacy") and
// selected template ID (empty for legacy) for a new run. The resolved role and
// topology configuration and its digest are captured from the runtime's own
// configuration when the run starts.
func (r *Runtime) SetProvenance(source, template string) {
	r.provSource = source
	r.provTemplate = template
}

// Config returns a deep copy of the runtime's effective orchestrator config.
func (r *Runtime) Config() config.OrchestratorConfig {
	return r.cfg.Clone()
}

// runStartedPayload builds the run_started payload including template/legacy
// provenance and the immutable resolved execution configuration. Resumed runs
// of snapshotted logs re-affirm the original provenance and resolved snapshot.
func (r *Runtime) runStartedPayload(objective string) map[string]any {
	resolved := CanonicalResolvedConfig(r.cfg)
	source := r.provSource
	template := r.provTemplate
	version := RunSnapshotSchemaVersion
	digest := CanonicalConfigDigest(resolved)

	if r.resume != nil && r.resume.ResolvedConfig != nil {
		resolved = CanonicalResolvedConfig(*r.resume.ResolvedConfig)
		if r.resume.Source != "" {
			source = r.resume.Source
		}
		template = r.resume.Template
		if r.resume.SchemaVersion > 0 {
			version = r.resume.SchemaVersion
		}
		if r.resume.Digest != "" {
			digest = r.resume.Digest
		} else {
			digest = CanonicalConfigDigest(resolved)
		}
	}
	if source == "" {
		source = SourceLegacy
	}

	payload := map[string]any{
		"objective":            objective,
		"topology":             string(r.topology),
		PayloadConfigSource:    source,
		PayloadSnapshotVersion: version,
		PayloadConfigDigest:    digest,
		PayloadResolvedConfig:  marshalRawConfig(resolved),
	}
	if template != "" {
		payload[PayloadTemplate] = template
	}
	if r.name != "" {
		payload["name"] = r.name
	}
	if r.goalID != "" {
		payload["goal_id"] = r.goalID
	}
	if r.planID != "" {
		payload["plan_id"] = r.planID
	}
	return payload
}

func marshalRawConfig(oCfg config.OrchestratorConfig) json.RawMessage {
	data, _ := json.Marshal(oCfg)
	return json.RawMessage(data)
}

// RestoreResumeConfig computes the effective orchestrator configuration a
// resumed run must be built and executed with. It is shared by interactive and
// headless resume so both paths restore identical role/topology settings.
//
//   - Runs carrying resolved snapshot data restore roles (provider, model,
//     thinking level, prompt, tools, context window, token limits) and topology
//     from the snapshot, independent of current template edits or deletion.
//   - Old logs without resolved snapshot data keep current global roles and
//     restore topology from the old snapshot.
//   - Operational settings (pool caps, retention, run/activity timeouts) always
//     come from current global configuration because they are not snapshotted
//     role-execution settings.
func RestoreResumeConfig(snap *RunSnapshot, current config.OrchestratorConfig) (config.OrchestratorConfig, error) {
	if snap == nil {
		return config.OrchestratorConfig{}, errors.New("orchestrator: nil run snapshot")
	}
	if snap.ConfigError != nil {
		return config.OrchestratorConfig{}, fmt.Errorf("orchestrator: malformed run snapshot: %w", snap.ConfigError)
	}
	oCfg := current.Clone()
	oCfg.Templates = nil
	oCfg.DefaultTemplate = ""
	oCfg.Roles = config.NormalizeOrchestratorRoles(oCfg.Roles)

	if snap.ResolvedConfig == nil {
		if snap.Topology != "" {
			oCfg.Defaults.Topology = string(snap.Topology)
		}
		return oCfg, nil
	}

	resolved := CanonicalResolvedConfig(*snap.ResolvedConfig)
	oCfg.Roles = resolved.Roles
	topo := resolved.Defaults.Topology
	if topo == "" {
		topo = string(snap.Topology)
	}
	if topo != "" {
		top, err := ParseTopology(topo, "")
		if err != nil {
			return config.OrchestratorConfig{}, fmt.Errorf("orchestrator: snapshot topology: %w", err)
		}
		oCfg.Defaults.Topology = string(top)
	}
	return oCfg, nil
}

// decodeRunStartedProvenance replays optional provenance and resolved-config
// fields from a run_started payload into snap. Missing keys leave prior values
// intact (so later run_started records that omit them do not erase provenance).
// Present-but-malformed values return an explicit error rather than letting
// resume silently fall back to current configuration.
func decodeRunStartedProvenance(snap *RunSnapshot, p map[string]any) error {
	if p == nil {
		return nil
	}
	if err := applyOptionalProvenanceStrings(snap, p); err != nil {
		return err
	}
	return applyOptionalSnapshotPayload(snap, p)
}

func applyOptionalProvenanceStrings(snap *RunSnapshot, p map[string]any) error {
	if v, ok := lookupPayload(p, PayloadConfigSource, "source"); ok {
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("orchestrator: %s must be a string, got %T", PayloadConfigSource, v)
		}
		snap.Source = s
	}
	if v, ok := lookupPayload(p, PayloadTemplate, "template_name"); ok {
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("orchestrator: %s must be a string, got %T", PayloadTemplate, v)
		}
		snap.Template = s
	}
	if v, ok := lookupPayload(p, PayloadConfigDigest, "digest"); ok {
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("orchestrator: %s must be a string, got %T", PayloadConfigDigest, v)
		}
		snap.Digest = s
	}
	return nil
}

func applyOptionalSnapshotPayload(snap *RunSnapshot, p map[string]any) error {
	verRaw, hasVersion := lookupPayload(p, PayloadSnapshotVersion, "schema_version")
	cfgRaw, hasResolved := lookupPayload(p, PayloadResolvedConfig, "orchestrator_config")

	if hasVersion {
		v, err := snapshotVersionInt(verRaw)
		if err != nil {
			return err
		}
		if v != RunSnapshotSchemaVersion {
			return fmt.Errorf("orchestrator: unsupported snapshot_version %d (supported: %d)", v, RunSnapshotSchemaVersion)
		}
		snap.SchemaVersion = v
	}
	if !hasResolved || cfgRaw == nil {
		if hasVersion && snap.ResolvedConfig == nil {
			return errors.New("orchestrator: snapshot_version present without resolved_config")
		}
		return nil
	}
	resolved, err := decodeResolvedConfig(cfgRaw)
	if err != nil {
		return err
	}
	snap.ResolvedConfig = &resolved
	return nil
}

func lookupPayload(p map[string]any, keys ...string) (any, bool) {
	for _, k := range keys {
		if v, ok := p[k]; ok {
			return v, true
		}
	}
	return nil, false
}

func snapshotVersionInt(v any) (int, error) {
	switch n := v.(type) {
	case int:
		return n, nil
	case int64:
		return int(n), nil
	case float64:
		if math.Trunc(n) != n || n > math.MaxInt || n < math.MinInt {
			return 0, fmt.Errorf("orchestrator: snapshot_version must be an integer, got %v", n)
		}
		return int(n), nil
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, fmt.Errorf("orchestrator: invalid snapshot_version %q", n.String())
		}
		return int(i), nil
	default:
		return 0, fmt.Errorf("orchestrator: invalid snapshot_version type %T", v)
	}
}

func decodeResolvedConfig(raw any) (config.OrchestratorConfig, error) {
	if rc, ok := raw.(config.OrchestratorConfig); ok {
		out := CanonicalResolvedConfig(rc)
		return out, validateSnapshotTopology(out)
	}
	data, err := resolvedConfigBytes(raw)
	if err != nil {
		return config.OrchestratorConfig{}, err
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return config.OrchestratorConfig{}, fmt.Errorf("orchestrator: resolved_config must be a JSON object, got %s", string(trimmed))
	}
	var out config.OrchestratorConfig
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return config.OrchestratorConfig{}, fmt.Errorf("orchestrator: decode resolved_config: %w", err)
	}
	out = CanonicalResolvedConfig(out)
	if err := validateSnapshotTopology(out); err != nil {
		return config.OrchestratorConfig{}, err
	}
	return out, nil
}

func resolvedConfigBytes(raw any) ([]byte, error) {
	switch v := raw.(type) {
	case json.RawMessage:
		return []byte(v), nil
	case []byte:
		return v, nil
	default:
		data, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("orchestrator: encode resolved_config: %w", err)
		}
		return data, nil
	}
}

func validateSnapshotTopology(oCfg config.OrchestratorConfig) error {
	if oCfg.Defaults.Topology == "" {
		return nil
	}
	if _, err := ParseTopology(oCfg.Defaults.Topology, ""); err != nil {
		return fmt.Errorf("orchestrator: malformed resolved_config: %w", err)
	}
	return nil
}
