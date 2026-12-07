// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"log"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/background"
	"github.com/pijalu/goa/tools"
)

// wireBackgroundNotifications routes background-process completions the agent
// asked about (bg_exec start with notify) to the agent manager as host
// notices: woven into the running turn at the next round boundary, or a
// system-originated turn when the agent is idle. The manager only calls back
// for natural exits of notify tasks — never for processes it stopped itself
// (StopAll at shutdown, bg_exec stop) — so a shutdown never surfaces as a
// flood of completions. Safe with nil arguments.
func wireBackgroundNotifications(agentMgr *core.AgentManager, mgr *background.Manager) {
	if agentMgr == nil || mgr == nil {
		return
	}
	mgr.SetOnExit(func(task *background.Task) {
		// Runs on the process's exit goroutine. Notify never blocks on the
		// agent (busy → queued as steering, idle → spawns the turn
		// goroutine), so the manager is never held up by a slow turn.
		if err := agentMgr.Notify(tools.BGNoticeText(task)); err != nil {
			log.Printf("Background notification for %s not delivered: %v\n", task.ID, err)
		}
	})
}
