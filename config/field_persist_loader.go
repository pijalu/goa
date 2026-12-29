// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// PersistFileSnapshot captures one YAML file's exact bytes before a multi-step
// persistence transaction so rollback can restore them byte-identically.
type PersistFileSnapshot struct {
	Path   string
	Data   []byte
	Exists bool
}

// SetHomeDir overrides the cascade home directory (parent of .goa) without
// touching process environment variables.
func (cl *CascadeLoader) SetHomeDir(homeDir string) {
	if homeDir != "" {
		cl.homeDir = homeDir
	}
}

// HomeDir returns the loader's home directory (parent of .goa).
func (cl *CascadeLoader) HomeDir() string { return cl.homeDir }

// ExplicitConfigPath returns the explicit --config path, if any.
func (cl *CascadeLoader) ExplicitConfigPath() string { return cl.configPath }

// LayerSourceForPath reports which cascade layer file provides segs
// (precedence local > project > home) and that file's path, falling back to
// defaultLayer when no layer file states the path. Sequence segments match
// items by their id field. With explicit --config all layers resolve there.
func (cl *CascadeLoader) LayerSourceForPath(segs []string, defaultLayer string) (layer, file string) {
	if cl.configPath != "" {
		return defaultLayer, cl.configPath
	}
	for _, l := range []string{PersistLayerLocal, PersistLayerProject, PersistLayerHome} {
		p := cl.LayerFilePath(l)
		if yamlConfigFileHasPath(p, segs) {
			return l, p
		}
	}
	return defaultLayer, cl.LayerFilePath(defaultLayer)
}

func yamlConfigFileHasPath(path string, segs []string) bool {
	if path == "" || len(segs) == 0 {
		return false
	}
	root, err := loadYAMLDocument(path, "config")
	if err != nil || root == nil || len(root.Content) == 0 {
		return false
	}
	return findConfigYAMLNode(root.Content[0], segs) != nil
}

func findConfigYAMLNode(node *yaml.Node, segs []string) *yaml.Node {
	if node == nil || len(segs) == 0 {
		return nil
	}
	if node.Kind == yaml.MappingNode {
		child := mappingChild(node, segs[0])
		if len(segs) == 1 {
			return child
		}
		return findConfigYAMLNode(child, segs[1:])
	}
	if node.Kind == yaml.SequenceNode {
		idx := sequenceItemIndexByID(node, segs[0])
		if idx < 0 {
			return nil
		}
		if len(segs) == 1 {
			return node.Content[idx]
		}
		return findConfigYAMLNode(node.Content[idx], segs[1:])
	}
	return nil
}

// LayerFilePath returns the absolute YAML file path for layer ("home",
// "project", "local"). It does not redirect for an explicit --config file;
// see PersistFilePath for the effective target file of a layer.
func (cl *CascadeLoader) LayerFilePath(layer string) string {
	switch layer {
	case PersistLayerHome:
		return filepath.Join(cl.homeDir, ".goa", "config.yaml")
	case PersistLayerProject:
		return filepath.Join(cl.projectDir, ".goa", "config.yaml")
	case PersistLayerLocal:
		return filepath.Join(cl.projectDir, ".goa", "config.local.yaml")
	default:
		return ""
	}
}

// PersistFilePath returns the file that a plan with Layer will actually write
// to: the explicit --config file when set, otherwise LayerFilePath(layer).
func (cl *CascadeLoader) PersistFilePath(layer string) string {
	if cl.configPath != "" {
		return cl.configPath
	}
	return cl.LayerFilePath(layer)
}

// LowerLayerTeamActive returns teams.active merged from home+project layers
// (excluding the local layer), or from the explicit --config file when set.
func (cl *CascadeLoader) LowerLayerTeamActive() string {
	type teamActiveFile struct {
		Teams struct {
			Active string `yaml:"active"`
		} `yaml:"teams"`
	}
	readActive := func(path string) string {
		if path == "" {
			return ""
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return ""
		}
		var f teamActiveFile
		if err := yaml.Unmarshal(data, &f); err != nil {
			return ""
		}
		return f.Teams.Active
	}
	if cl.configPath != "" {
		return readActive(cl.configPath)
	}
	active := readActive(cl.LayerFilePath(PersistLayerHome))
	if v := readActive(cl.LayerFilePath(PersistLayerProject)); v != "" {
		active = v
	}
	return active
}

// PlanPersist computes a loader-aware persistence plan: sequence elements and
// general/whole-entry YAML paths follow the highest-precedence layer (local >
// project > home) that already defines that exact path, falling back to the
// key's default layer when new. teams.active is always pinned to local.
func (cl *CascadeLoader) PlanPersist(c *Config, key string, remove bool) (PersistPlan, error) {
	plan, err := BuildPersistPlan(c, key, remove)
	if err != nil {
		return PersistPlan{}, err
	}
	cl.adjustPlanLayer(&plan)
	return plan, nil
}

// PlanPersistTransaction builds the ordered multi-plan transaction with
// loader-aware layer placement applied to each plan.
func (cl *CascadeLoader) PlanPersistTransaction(old, cand *Config, key string, remove bool) ([]PersistPlan, error) {
	plans, err := BuildPersistPlans(old, cand, key, remove)
	if err != nil {
		return nil, err
	}
	for i := range plans {
		cl.adjustPlanLayer(&plans[i])
	}
	return plans, nil
}

func (cl *CascadeLoader) adjustPlanLayer(plan *PersistPlan) {
	if cl.configPath != "" {
		return
	}
	if len(plan.sliceRoot) > 0 {
		for _, layer := range []string{PersistLayerLocal, PersistLayerProject, PersistLayerHome} {
			if yamlSequenceHasID(cl.LayerFilePath(layer), plan.sliceRoot, plan.seqID) {
				plan.Layer = layer
				return
			}
		}
		return
	}
	if len(plan.Path) == 2 && plan.Path[0] == "teams" && plan.Path[1] == "active" {
		return
	}
	for _, layer := range []string{PersistLayerLocal, PersistLayerProject, PersistLayerHome} {
		if yamlFileHasPath(cl.LayerFilePath(layer), plan.Path) {
			plan.Layer = layer
			return
		}
	}
}

func yamlSequenceHasID(path string, sliceRoot []string, id string) bool {
	root, err := loadYAMLDocument(path, "config")
	if err != nil || root == nil || len(root.Content) == 0 {
		return false
	}
	seq := findSequenceNode(root.Content[0], sliceRoot)
	return sequenceItemIndexByID(seq, id) >= 0
}

func (cl *CascadeLoader) layerDirFile(layer string) (dir, file, label string, err error) {
	switch layer {
	case PersistLayerHome:
		if cl.homeDir == "" {
			return "", "", "", fmt.Errorf("no home directory configured")
		}
		return filepath.Join(cl.homeDir, ".goa"), "config.yaml", "home", nil
	case PersistLayerProject:
		if cl.projectDir == "" {
			return "", "", "", ErrNoProjectDir
		}
		return filepath.Join(cl.projectDir, ".goa"), "config.yaml", "project", nil
	case PersistLayerLocal:
		if cl.projectDir == "" {
			return "", "", "", ErrNoProjectDir
		}
		return filepath.Join(cl.projectDir, ".goa"), "config.local.yaml", "local", nil
	default:
		return "", "", "", fmt.Errorf("unknown persistence layer %q", layer)
	}
}

func (cl *CascadeLoader) applyPersistPlan(plan PersistPlan) error {
	var dir, file, label string
	var err error
	if cl.configPath != "" {
		dir, file, label = filepath.Dir(cl.configPath), filepath.Base(cl.configPath), "explicit"
	} else {
		dir, file, label, err = cl.layerDirFile(plan.Layer)
		if err != nil {
			return err
		}
	}
	return cl.editConfigFile(dir, file, label, plan.Path, func(doc *yaml.Node) error {
		return applyPlanToYAMLNode(doc, plan)
	})
}

// SnapshotPersistFile reads the current bytes of the file a layer's writes
// target (respecting explicit --config), without creating any file.
func (cl *CascadeLoader) SnapshotPersistFile(layer string) (PersistFileSnapshot, error) {
	p := cl.PersistFilePath(layer)
	if p == "" {
		return PersistFileSnapshot{}, fmt.Errorf("no file path for layer %q", layer)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return PersistFileSnapshot{Path: p, Exists: false}, nil
		}
		return PersistFileSnapshot{}, err
	}
	return PersistFileSnapshot{Path: p, Data: data, Exists: true}, nil
}

// RestorePersistFileSnapshot restores a previously snapshotted file's exact
// bytes (or removes it when it did not exist) under the loader write lock.
func (cl *CascadeLoader) RestorePersistFileSnapshot(snap PersistFileSnapshot) error {
	cl.writeMu.Lock()
	defer cl.writeMu.Unlock()
	if !snap.Exists {
		if err := os.Remove(snap.Path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(snap.Path), 0755); err != nil {
		return err
	}
	return os.WriteFile(snap.Path, snap.Data, 0644)
}
