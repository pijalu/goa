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
	var stale []staleModelConfig
	for _, path := range loader.WritableConfigPaths() {
		ids, err := stalePerModelIDs(path, known)
		if err != nil {
			return err
		}
		for _, entry := range ids {
			entry.path = path
			stale = append(stale, entry)
		}
	}
	sort.Slice(stale, func(i, j int) bool {
		if stale[i].path == stale[j].path {
			return stale[i].id < stale[j].id
		}
		return stale[i].path < stale[j].path
	})
	if len(stale) == 0 {
		fmt.Fprintln(output, "No stale model-specific configuration found.")
		return nil
	}
	reader := bufio.NewReader(input)
	removed := 0
	for _, entry := range stale {
		fmt.Fprintf(output, "Remove config for model %s in %s? (y/N) ", entry.id, entry.path)
		answer, readErr := reader.ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return fmt.Errorf("read confirmation: %w", readErr)
		}
		if strings.EqualFold(strings.TrimSpace(answer), "y") || strings.EqualFold(strings.TrimSpace(answer), "yes") {
			if err := removeStaleModelConfig(loader, entry); err != nil {
				return err
			}
			removed++
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
	}
	fmt.Fprintf(output, "Removed %d stale model-specific configuration entr(y/ies).\n", removed)
	return nil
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

const doctorCLIUsage = `goa doctor — diagnose stale model-specific configuration

Usage:
   goa doctor

Checks config layers for per-model compression overrides and orchestrator caps
that refer to models which are no longer configured. Each removal requires
explicit confirmation; default answer is N, so pressing Enter leaves the
setting unchanged.
`
