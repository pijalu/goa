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
	"unicode/utf8"

	"github.com/pijalu/goa/config"
	"gopkg.in/yaml.v3"
)

// homeDefaultEntry is one key the home config.yaml states explicitly, shown
// next to the shipped (embedded default.yaml) value. A statement that
// differs from the default is a deviation (or a home-only addition); a
// statement equal to the default is a stale pin: it freezes that value
// forever, so future default changes never reach the install.
type homeDefaultEntry struct {
	key     string   // dotted path, as used across the configuration docs
	path    []string // YAML key segments for DeleteHomeField
	home    string   // rendered home-layer value
	def     string   // rendered shipped default ("<unset>" when home-only)
	differs bool     // home value differs from the shipped default
}

// Table column caps keep long per-model keys and multi-token values from
// blowing up the layout; prompts still print the full key and values.
const (
	doctorMaxKeyWidth   = 44
	doctorMaxValueWidth = 20
	doctorMinColWidth   = 8
)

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

// classifyHomeDefaultEntries splits home statements by whether config
// tooling manages the key in the home layer at all: a key whose tooling
// target is another layer (tool enable/disable toggles, image generation
// and auto-heal persist to project; teams.active to local) must not live
// in home — a home copy only shadows the tooling-managed value and freezes
// the shipped default. Keys whose tooling target IS home are the user's
// own settings (customizations) and stay untouched.
func classifyHomeDefaultEntries(entries []homeDefaultEntry) (shadowDiffering, shadowPins, customizations []homeDefaultEntry) {
	for _, e := range entries {
		if config.PersistLayerForKey(e.key) == config.PersistLayerHome {
			customizations = append(customizations, e)
			continue
		}
		if e.differs {
			shadowDiffering = append(shadowDiffering, e)
		} else {
			shadowPins = append(shadowPins, e)
		}
	}
	sortHomeDefaultEntries(shadowDiffering)
	sortHomeDefaultEntries(shadowPins)
	sortHomeDefaultEntries(customizations)
	return shadowDiffering, shadowPins, customizations
}

// sortHomeDefaultEntries orders entries by dotted key for stable output.
func sortHomeDefaultEntries(entries []homeDefaultEntry) {
	sort.Slice(entries, func(i, j int) bool { return entries[i].key < entries[j].key })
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
// table for the differing keys. Column widths adapt to the content and long
// cells truncate (…), so the table stays aligned and readable even with
// deeply nested per-model keys.
func homeDefaultEntriesTable(entries []homeDefaultEntry) string {
	keys := make([]string, len(entries))
	homes := make([]string, len(entries))
	defs := make([]string, len(entries))
	for i, e := range entries {
		keys[i], homes[i], defs[i] = e.key, e.home, e.def
	}
	keyW := doctorColumnWidth(keys, doctorMaxKeyWidth)
	homeW := doctorColumnWidth(homes, doctorMaxValueWidth)
	defW := doctorColumnWidth(defs, doctorMaxValueWidth)
	var b strings.Builder
	b.WriteString(padCell("KEY", keyW) + "  " + padCell("HOME", homeW) + "  " + "SHIPPED DEFAULT" + "\n")
	for i := range entries {
		b.WriteString(padCell(truncateCell(keys[i], keyW), keyW) + "  " +
			padCell(truncateCell(homes[i], homeW), homeW) + "  " +
			truncateCell(defs[i], defW) + "\n")
	}
	return b.String()
}

// doctorColumnWidth sizes a column to its widest cell, clamped to the
// readable minimum and cap.
func doctorColumnWidth(values []string, cap int) int {
	w := doctorMinColWidth
	for _, v := range values {
		if l := utf8.RuneCountInString(v); l > w {
			w = l
		}
	}
	if w > cap {
		w = cap
	}
	return w
}

// truncateCell shortens s to max runes, marking the cut with an ellipsis.
func truncateCell(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max <= 1 {
		return string(runes[:max])
	}
	return string(runes[:max-1]) + "…"
}

// padCell right-pads s to w runes so columns align even for truncated or
// multi-byte content.
func padCell(s string, w int) string {
	l := utf8.RuneCountInString(s)
	if l >= w {
		return s
	}
	return s + strings.Repeat(" ", w-l)
}

// confirmAndRemoveHomeDefaultEntries prompts for each differing key and
// removes the accepted ones from the home layer, stopping at EOF.
func confirmAndRemoveHomeDefaultEntries(loader *config.CascadeLoader, entries []homeDefaultEntry, input io.Reader, output io.Writer) (removed int, eof bool, err error) {
	reader := bufio.NewReader(input)
	for _, entry := range entries {
		ok, entryEOF, err := promptRemoveHomeDefaultEntry(loader, entry, reader, output)
		if err != nil {
			return removed, entryEOF, err
		}
		if ok {
			removed++
		}
		if entryEOF {
			return removed, true, nil
		}
	}
	return removed, false, nil
}

// promptRemoveHomeDefaultEntry asks about one differing key and deletes the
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

// confirmAndRemoveHomeDefaultPins asks once about the whole set of stale
// pins (home keys equal to the shipped default) and prunes all of them on a
// yes answer — one prompt instead of one per pin.
func confirmAndRemoveHomeDefaultPins(loader *config.CascadeLoader, pins []homeDefaultEntry, input io.Reader, output io.Writer) (int, error) {
	if len(pins) == 0 {
		return 0, nil
	}
	fmt.Fprintf(output, "Also remove all %d stale pin(s) (home keys equal to the shipped default)? (y/N) ", len(pins))
	reader := bufio.NewReader(input)
	answer, readErr := reader.ReadString('\n')
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return 0, fmt.Errorf("read confirmation: %w", readErr)
	}
	if !isYesAnswer(answer) {
		return 0, nil
	}
	removed := 0
	for _, pin := range pins {
		if err := loader.DeleteHomeField(pin.path); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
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
