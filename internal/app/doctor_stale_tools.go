// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/tools"
	"gopkg.in/yaml.v3"
)

// staleToolSwitch is one home-layer tool-switch pin: the home config.yaml
// states a ConfigurableTools() switch key explicitly, so the shipped default
// no longer flows on upgrade — a materialized snapshot of an older default
// list. Home value and shipped default are kept as raw rendered scalars so
// the doctor can show the exact difference.
type staleToolSwitch struct {
	name string   // configurable tool (or family) the switch belongs to
	key  string   // dotted FlagPath, as used across the tools documentation
	path []string // YAML key segments for DeleteHomeField
	home string   // raw home-layer value
	def  string   // shipped (embedded default.yaml) value
}

// collectStaleToolSwitches reads the home config.yaml raw YAML and returns
// every ConfigurableTools() switch the home layer states. Only the home layer
// is inspected: project and local toggles are deliberate opt-ins the doctor
// must not touch.
func collectStaleToolSwitches(loader *config.CascadeLoader) ([]staleToolSwitch, error) {
	home, stated, err := readRawYAMLDocument(loader.HomeConfigPath())
	if err != nil {
		return nil, err
	}
	if !stated {
		return nil, nil
	}
	defData, err := config.DefaultConfigYAML()
	if err != nil {
		return nil, err
	}
	var def yaml.Node
	if err := yaml.Unmarshal([]byte(defData), &def); err != nil {
		return nil, fmt.Errorf("parse embedded default config: %w", err)
	}
	var stale []staleToolSwitch
	for _, ct := range tools.ConfigurableTools() {
		segs := strings.Split(ct.FlagPath(), ".")
		homeVal, stated := rawYAMLScalarAt(home, segs)
		if !stated {
			continue
		}
		defVal, defStated := rawYAMLScalarAt(&def, segs)
		if !defStated {
			defVal = "<unset>"
		}
		stale = append(stale, staleToolSwitch{
			name: ct.Name,
			key:  ct.FlagPath(),
			path: segs,
			home: homeVal,
			def:  defVal,
		})
	}
	sort.Slice(stale, func(i, j int) bool { return stale[i].key < stale[j].key })
	return stale, nil
}

// staleToolSwitchTable renders the key | home value | shipped default diff
// table shown before any confirmation prompt.
func staleToolSwitchTable(stale []staleToolSwitch) string {
	const keyW = 34
	var b strings.Builder
	fmt.Fprintf(&b, "%-*s  %-6s  %s\n", keyW, "KEY", "HOME", "SHIPPED DEFAULT")
	for _, e := range stale {
		fmt.Fprintf(&b, "%-*s  %-6s  %s\n", keyW, e.key, e.home, e.def)
	}
	return b.String()
}

// confirmAndRemoveStaleToolSwitches prompts for each stale switch and removes
// the accepted ones from the home layer, stopping at EOF.
func confirmAndRemoveStaleToolSwitches(loader *config.CascadeLoader, stale []staleToolSwitch, input io.Reader, output io.Writer) (int, error) {
	reader := bufio.NewReader(input)
	removed := 0
	for _, entry := range stale {
		ok, eof, err := promptRemoveStaleToolSwitch(loader, entry, reader, output)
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

// promptRemoveStaleToolSwitch asks about one switch and deletes the home key
// on a yes answer. It reports whether the key was removed and whether input
// hit EOF.
func promptRemoveStaleToolSwitch(loader *config.CascadeLoader, entry staleToolSwitch, reader *bufio.Reader, output io.Writer) (bool, bool, error) {
	fmt.Fprintf(output, "Remove %s (home: %s, shipped default: %s)? (y/N) ", entry.key, entry.home, entry.def)
	answer, readErr := reader.ReadString('\n')
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return false, false, fmt.Errorf("read confirmation: %w", readErr)
	}
	eof := errors.Is(readErr, io.EOF)
	if !isYesAnswer(answer) {
		return false, eof, nil
	}
	if err := loader.DeleteHomeField(entry.path); err != nil {
		return false, eof, err
	}
	return true, eof, nil
}

// readRawYAMLDocument reads path and parses it as a YAML document. A missing
// file reports stated=false with a nil node.
func readRawYAMLDocument(path string) (*yaml.Node, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read %s: %w", path, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, false, fmt.Errorf("parse %s: %w", path, err)
	}
	return &doc, true, nil
}

// rawYAMLScalarAt walks segs through mapping keys of a document node and
// returns the leaf scalar rendered as a string. stated is false when any
// segment is missing or the leaf is not a scalar.
func rawYAMLScalarAt(doc *yaml.Node, segs []string) (string, bool) {
	node := yamlDocumentRoot(doc)
	for _, seg := range segs {
		if node = yamlMappingChild(node, seg); node == nil {
			return "", false
		}
	}
	if node == nil || node.Kind != yaml.ScalarNode {
		return "", false
	}
	return node.Value, true
}

// yamlDocumentRoot returns the document's single root node, or nil.
func yamlDocumentRoot(doc *yaml.Node) *yaml.Node {
	if doc == nil {
		return nil
	}
	if doc.Kind != yaml.DocumentNode {
		return doc
	}
	if len(doc.Content) == 0 {
		return nil
	}
	return doc.Content[0]
}

// yamlMappingChild returns the value node of the mapping key, or nil when
// node is not a mapping or does not state the key.
func yamlMappingChild(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		k := node.Content[i]
		if k.Kind == yaml.ScalarNode && k.Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}
