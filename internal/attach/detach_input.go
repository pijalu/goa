// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package attach

import "strings"

// isLocalDetachInput reports whether a NON-PASTE terminal input event is a
// local detach chord that `goa attach` keeps for itself instead of sending to
// the remote session. Bracketed-paste payloads are routed separately (see
// Client.handleLocalPaste) so a literal 0x03 inside pasted text never detaches.
func isLocalDetachInput(s string) bool {
	switch s {
	case DetachKey, "\x03", "\x1b[99;5u", "\x1b[27;5;99~":
		return true
	}
	// Raw 0x03 bundled inside a non-paste chunk also detaches. Nothing from
	// such a chunk is forwarded: the socket closes immediately on detach, so
	// forwarding neighbor bytes would race process exit and could leak
	// trailing text into the session after Ctrl+C.
	return strings.IndexByte(s, 0x03) >= 0
}

// handleLocalInput handles one non-paste input event from the terminal's
// key callback: detach locally on detach chords, forward everything else.
func (c *Client) handleLocalInput(in string) {
	if isLocalDetachInput(in) {
		c.finish(nil)
		return
	}
	c.sendInput(in)
}

// handleLocalPaste forwards one assembled bracketed-paste payload verbatim to
// the session as a single MsgInput event (so server paste handling receives it
// whole, exactly as a local TUI's bracketed paste after StdinBuffer strips the
// 200~/201~ wrappers). Paste bodies never trigger local detach chords.
func (c *Client) handleLocalPaste(text string) {
	c.sendInput(text)
}
