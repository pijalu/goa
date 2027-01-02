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
	"github.com/pijalu/goa/internal/ansi"
	"gopkg.in/yaml.v3"
)

// homeDefaultEntry is one key the home config.yaml states explicitly, shown
// next to the shipped (embedded default.yaml) value. A statement equal to
// the default is a pin: it freezes that value forever, so future default
// changes never reach the install. A statement that differs from the
// default is a deviation and is underlined in the doctor table so the user
// can confirm it is an expected override.
type homeDefaultEntry struct {
	key     string   // dotted path, as used across the configuration docs
	path    []string // YAML key segments for DeleteHomeField
	home    string   // rendered home-layer value
	def     string   // rendered shipped default ("<unset>" when home-only)
	differs bool     // home value differs from the shipped default
}

// collectHomeDefaultEntries reads the home config.yaml raw YAML and returns
// every key it states, each with the shipped default next to it. Only the
// home layer is inspected: project and local overrides are deliberate
// opt-ins the doctor must not touch.
func collectHomeDefaultEntries(loader *config.CascadeLoader) ([]homeDefaultEntry, error) {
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
	var entries []homeDefaultEntry
	collectStatedDefaultEntries(yamlDocumentRoot(home), yamlDocumentRoot(&def), nil, &entries)
	sort.Slice(entries, func(i, j int) bool { return entries[i].key < entries[j].key })
	return entries, nil
}

// collectStatedDefaultEntries walks the home tree against the default tree
// and records one entry per stated leaf. Mappings recurse so every nested
// key is reported individually; any other node kind (scalar, sequence, …)
// is compared as one rendered value. Keys the home layer does not state are
// not home statements and stay unlisted.
func collectStatedDefaultEntries(home, def *yaml.Node, prefix []string, out *[]homeDefaultEntry) {
	if isNullNode(home) {
		return
	}
	if home.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(home.Content); i += 2 {
			key := home.Content[i]
			if key.Kind != yaml.ScalarNode {
				continue
			}
			next := append(append([]string{}, prefix...), key.Value)
			var defChild *yaml.Node
			if def != nil {
				defChild = yamlMappingChild(def, key.Value)
			}
			collectStatedDefaultEntries(home.Content[i+1], defChild, next, out)
		}
		return
	}
	homeRendered := renderYAMLLeaf(home)
	defRendered := "<unset>"
	if !isNullNode(def) {
		defRendered = renderYAMLLeaf(def)
	}
	*out = append(*out, homeDefaultEntry{
		key:     strings.Join(prefix, "."),
		path:    prefix,
		home:    homeRendered,
		def:     defRendered,
		differs: homeRendered != defRendered,
	})
}

// homeDefaultEntriesTable renders the key | home value | shipped default
// table shown before any confirmation prompt. Rows that differ from the
// shipped default are underlined when styled is set (a terminal), so the
// user can spot the deviations to confirm — or decline — among the pins.
func homeDefaultEntriesTable(entries []homeDefaultEntry, styled bool) string {
	const keyW = 34
	var b strings.Builder
	fmt.Fprintf(&b, "%-*s  %-6s  %s\n", keyW, "KEY", "HOME", "SHIPPED DEFAULT")
	for _, e := range entries {
		row := fmt.Sprintf("%-*s  %-6s  %s", keyW, e.key, e.home, e.def)
		if e.differs && styled {
			row = ansi.Underline + row + ansi.UnderlineReset
		}
		b.WriteString(row + "\n")
	}
	return b.String()
}

// confirmAndRemoveHomeDefaultEntries prompts for each stated key and removes
// the accepted ones from the home layer, stopping at EOF.
func confirmAndRemoveHomeDefaultEntries(loader *config.CascadeLoader, entries []homeDefaultEntry, input io.Reader, output io.Writer) (int, error) {
	reader := bufio.NewReader(input)
	removed := 0
	for _, entry := range entries {
		ok, eof, err := promptRemoveHomeDefaultEntry(loader, entry, reader, output)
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

// promptRemoveHomeDefaultEntry asks about one home statement and deletes the
// home key on a yes answer. It reports whether the key was removed and
// whether input hit EOF. The default answer is N: a home config may be a
// deliberate general override, so nothing is removed without confirmation.
func promptRemoveHomeDefaultEntry(loader *config.CascadeLoader, entry homeDefaultEntry, reader *bufio.Reader, output io.Writer) (bool, bool, error) {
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

// renderYAMLLeaf renders a leaf node for comparison and display: scalars
// show their value ("null" for explicit nulls), any other node is marshalled
// to YAML with whitespace collapsed so tables and prompts stay one-line.
func renderYAMLLeaf(node *yaml.Node) string {
	if node.Kind == yaml.ScalarNode {
		if node.Tag == "!!null" {
			return "null"
		}
		return node.Value
	}
	data, err := yaml.Marshal(node)
	if err != nil {
		return node.Value
	}
	return strings.Join(strings.Fields(string(data)), " ")
}

// isNullNode reports whether the node is absent or an explicit YAML null.
func isNullNode(node *yaml.Node) bool {
	return node == nil || (node.Kind == yaml.ScalarNode && node.Tag == "!!null")
}

// yamlDocumentRoot returns the document's single root node, or nil (also for
// empty documents, which parse to a zero-valued node).
func yamlDocumentRoot(doc *yaml.Node) *yaml.Node {
	if doc == nil || doc.Kind == 0 {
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
