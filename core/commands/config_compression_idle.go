// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"fmt"

	"github.com/pijalu/goa/tui"
)

func (m *configMenu) settingCompressionIdleTrigger() {
	m.current = m.settingCompressionIdleTrigger
	current := fmt.Sprintf("%d", m.ctx.Config.ContextCompression.IdleSummarize.TriggerPercentValue())
	m.ctx.SelectOption("Idle summarize minimum context occupancy:", idleSummarizeTriggerItems(), current, func(v string, ok bool) {
		if !ok {
			m.back()
			return
		}
		m.applySet("context_compression.idle_summarize.trigger_percent", v)
		m.back()
	})
}

func (m *configMenu) settingCompressionIdleDelay() {
	m.current = m.settingCompressionIdleDelay
	current := m.ctx.Config.ContextCompression.IdleSummarize.DelaySecondsValue()
	m.ctx.SelectOption("Idle summarize delay (seconds; 0 = disabled):", idleSummarizeDelayItems(), fmt.Sprintf("%d", current), func(v string, ok bool) {
		if !ok {
			m.back()
			return
		}
		m.applySet("context_compression.idle_summarize.delay_seconds", v)
		m.back()
	})
}

// idleSummarizeTriggerItems returns the global idle trigger options (0..100 in
// 5% steps). Per-model pickers prepend their inherit row via
// prependPerModelInheritItem with the resolved inherited occupancy.
func idleSummarizeTriggerItems() []tui.SelectorItem {
	items := make([]tui.SelectorItem, 0, 21)
	for percent := 0; percent <= 100; percent += 5 {
		description := "compact at or above this occupancy"
		if percent == 0 {
			description = "allow any non-empty history"
		}
		items = append(items, tui.SelectorItem{
			Value: fmt.Sprintf("%d", percent), Label: fmt.Sprintf("%d%%", percent), Description: description, PreserveOrder: true,
		})
	}
	return items
}

// idleSummarizeDelayItems returns the global idle delay options. Zero is an
// actual override (disabled), distinct from the optional inheritance row.
func idleSummarizeDelayItems() []tui.SelectorItem {
	items := make([]tui.SelectorItem, 0, 8)
	for _, seconds := range []int{0, 30, 60, 120, 240, 300, 600, 900} {
		items = append(items, tui.SelectorItem{
			Value: fmt.Sprintf("%d", seconds), Label: idleSummarizeDelayLabel(seconds), Description: "inactivity after a completed stop", PreserveOrder: true,
		})
	}
	return items
}

func idleSummarizeDelayLabel(seconds int) string {
	if seconds == 0 {
		return "off"
	}
	return fmt.Sprintf("%ds", seconds)
}
