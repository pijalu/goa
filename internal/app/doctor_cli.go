// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pijalu/goa/config"
	"gopkg.in/yaml.v3"
)

type staleModelConfig struct {
	path string
	id   string
	key  []string
}

// runDoctorCLI handles `goa doctor` outside the interactive startup path.
func runDoctorCLI(args []string) bool {
	if len(args) == 0 || args[0] != "doctor" {
		return false
	}
	if len(args) != 1 {
		fatalExitf("goa doctor: no arguments expected\n")
	}
	if err := runDoctorConsole(MustGetwd(), os.Stdin, os.Stdout); err != nil {
		fatalExitf("goa doctor: %v\n", err)
	}
	return true
}

func runDoctorConsole(projectDir string, input io.Reader, output io.Writer) error {
	loader := config.NewCascadeLoader(projectDir, "", nil)
	cfg, _, err := loader.LoadWithReport()
	if err != nil {
		return err
	}
	known := make(map[string]bool, len(cfg.Models))
	for _, model := range cfg.Models {
		known[model.ID] = true
	}
	stale, err := collectStaleModelConfigs(loader, known)
	if err != nil {
		return err
	}
	toolStale, err := collectStaleToolSwitches(loader)
	if err != nil {
		return err
	}
	if len(stale) == 0 && len(toolStale) == 0 {
		fmt.Fprintln(output, "No stale model-specific configuration found.")
		return nil
	}
	if len(stale) > 0 {
		removed, err := confirmAndRemoveStaleModelConfigs(loader, stale, input, output)
		if err != nil {
			return err
		}
		fmt.Fprintf(output, "Removed %d stale model-specific configuration entr(y/ies).\n", removed)
	}
	if len(toolStale) > 0 {
		fmt.Fprintf(output, "Stale tool-switch pins in %s (home value shadows the shipped default):\n\n", loader.HomeConfigPath())
		fmt.Fprint(output, staleToolSwitchTable(toolStale))
		fmt.Fprintln(output)
		removed, err := confirmAndRemoveStaleToolSwitches(loader, toolStale, input, output)
		if err != nil {
			return err
		}
		fmt.Fprintf(output, "Removed %d stale tool-switch pin(s).\n", removed)
	}
	return nil
}

// collectStaleModelConfigs gathers and orders every stale model-specific
// configuration entry across the writable config paths.
func collectStaleModelConfigs(loader *config.CascadeLoader, known map[string]bool) ([]staleModelConfig, error) {
	var stale []staleModelConfig
	for _, path := range loader.WritableConfigPaths() {
		ids, err := stalePerModelIDs(path, known)
		if err != nil {
			return nil, err
		}
		for _, entry := range ids {
			entry.path = path
			stale = append(stale, entry)
		}
	}
	sort.Slice(stale, func(i, j int) bool { return staleModelConfigLess(stale[i], stale[j]) })
	return stale, nil
}

// staleModelConfigLess orders config entries by path then model ID.
func staleModelConfigLess(a, b staleModelConfig) bool {
	if a.path == b.path {
		return a.id < b.id
	}
	return a.path < b.path
}

// confirmAndRemoveStaleModelConfigs prompts for each stale entry and removes the
// accepted ones, stopping at EOF.
func confirmAndRemoveStaleModelConfigs(loader *config.CascadeLoader, stale []staleModelConfig, input io.Reader, output io.Writer) (int, error) {
	reader := bufio.NewReader(input)
	removed := 0
	for _, entry := range stale {
		ok, eof, err := promptRemoveStaleModelConfig(loader, entry, reader, output)
		if err != nil {
			return removed, err
		}
		if ok {
			removed++
		}
		if eof {
			break
		}
	}
	return removed, nil
}

// promptRemoveStaleModelConfig asks about one entry and removes it on a yes
// answer. It reports whether the entry was removed and whether input hit EOF.
func promptRemoveStaleModelConfig(loader *config.CascadeLoader, entry staleModelConfig, reader *bufio.Reader, output io.Writer) (bool, bool, error) {
	fmt.Fprintf(output, "Remove config for model %s in %s? (y/N) ", entry.id, entry.path)
	answer, readErr := reader.ReadString('\n')
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return false, false, fmt.Errorf("read confirmation: %w", readErr)
	}
	eof := errors.Is(readErr, io.EOF)
	if !isYesAnswer(answer) {
		return false, eof, nil
	}
	if err := removeStaleModelConfig(loader, entry); err != nil {
		return false, eof, err
	}
	return true, eof, nil
}

// isYesAnswer reports whether the confirmation answer accepts the prompt.
func isYesAnswer(answer string) bool {
	trimmed := strings.TrimSpace(answer)
	return strings.EqualFold(trimmed, "y") || strings.EqualFold(trimmed, "yes")
}

func stalePerModelIDs(path string, known map[string]bool) ([]staleModelConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var raw struct {
		ContextCompression struct {
			PerModel map[string]any `yaml:"per_model"`
		} `yaml:"context_compression"`
		Orchestrator struct {
			Pool struct {
				MaxAgentsPerModel map[string]any `yaml:"max_agents_per_model"`
			} `yaml:"pool"`
		} `yaml:"orchestrator"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	var stale []staleModelConfig
	for id := range raw.ContextCompression.PerModel {
		if !known[id] {
			stale = append(stale, staleModelConfig{id: id, key: []string{"context_compression", "per_model", id}})
		}
	}
	for id := range raw.Orchestrator.Pool.MaxAgentsPerModel {
		if !known[id] {
			stale = append(stale, staleModelConfig{id: id, key: []string{"orchestrator", "pool", "max_agents_per_model", id}})
		}
	}
	return stale, nil
}

func removeStaleModelConfig(loader *config.CascadeLoader, entry staleModelConfig) error {
	if entry.path == loader.HomeConfigPath() {
		return loader.DeleteHomeField(entry.key)
	}
	if filepath.Base(entry.path) == "config.local.yaml" {
		return loader.DeleteLocalField(entry.key)
	}
	return loader.DeleteProjectField(entry.key)
}

const doctorCLIUsage = `goa doctor — diagnose stale configuration

Usage:
   goa doctor

Two checks run in sequence:

1. Stale model-specific configuration: config layers are scanned for
   per-model compression overrides and orchestrator caps that refer to
   models which are no longer configured.

2. Stale tool-switch pins: the home config.yaml is scanned for
   tools.enabled (and related) switches it states explicitly. Each stated
   switch is shown with its home value next to the shipped default from the
   embedded configuration; a pin freezes that default forever, so removing
   the key lets shipped defaults flow again on upgrade.

Each removal requires explicit confirmation; the default answer is N, so
pressing Enter leaves the setting unchanged.
`
