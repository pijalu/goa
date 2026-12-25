// SPDX-License-Identifier: GPL-3.0-or-later
package config

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// SaveProjectConfig persists only the mode section to the project
// .goa/config.yaml, preserving every other on-disk key and comment verbatim
// and never baking zero-valued or merged non-mode sections (tools.enabled,
// execution, ...) into the project layer.
func (cl *CascadeLoader) SaveProjectConfig(cfg *Config) error {
	if cfg == nil {
		return fmt.Errorf("save project config: nil config")
	}
	return cl.SaveProjectFieldValue([]string{"mode"}, cfg.Mode)
}
func persistableModels(models []ModelConfig) []ModelConfig {
	out := make([]ModelConfig, 0, len(models))
	for _, m := range models {
		if !m.Ephemeral {
			out = append(out, m)
		}
	}
	return out
}
func (cl *CascadeLoader) HomeConfigPath() string {
	return filepath.Join(cl.homeDir, ".goa", "config.yaml")
}
func (cl *CascadeLoader) WritableConfigPaths() []string {
	paths := []string{cl.HomeConfigPath()}
	if cl.configPath != "" {
		return append(paths, cl.configPath)
	}
	return append(paths, filepath.Join(cl.projectDir, ".goa", "config.yaml"), filepath.Join(cl.projectDir, ".goa", "config.local.yaml"))
}
func skillListsOnDisk(path string) (enabled, disabled, sticky, stickyOff []string, ok bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, nil, nil, false
	}
	var raw struct {
		Skills struct {
			Enabled   []string `yaml:"enabled"`
			Disabled  []string `yaml:"disabled"`
			Sticky    []string `yaml:"sticky"`
			StickyOff []string `yaml:"sticky_off"`
		} `yaml:"skills"`
	}
	if yaml.Unmarshal(data, &raw) != nil {
		return nil, nil, nil, nil, false
	}
	return raw.Skills.Enabled, raw.Skills.Disabled, raw.Skills.Sticky, raw.Skills.StickyOff, true
}
