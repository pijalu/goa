// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

// Collapse recovery: a canvas that shrinks below its own scrollback watermark
// (the reported stall blackout and the reported blank screen).
//
// The compositor clamps the viewport top to the scrollback watermark
// (windowTop) so a row already committed to terminal scrollback is never
// repainted — repainting it duplicates the row on screen (the mascot-redraw
// bug, TestCompositor_ShrinkBelowWatermarkDoesNotRedrawScrollbackRows). That
// clamp is ground truth about the TERMINAL, and for a mid-transcript shrink it
// is also correct for the canvas: the shrunken canvas is a prefix of the old
// one, so the rows the terminal shows are still the rows the canvas names.
//
// A shrink that outruns the watermark breaks that premise. handleStreamFailure
// resets the round and the TUI retracts the partial assistant/thinking bubble
// (handleUserOrSystemContent → RemoveLastMessageOfType on the stream_retry
// notification); a tool widget finalizes into its summary view; a thinking
// block re-renders shorter; a message is edited down. The canvas is then
// shorter than the watermark already committed, and the clamp yields a window
// top ABOVE the natural bottom anchor. The screen shows the surviving rows
// from the top and blank filler beneath them, up to two forms:
//
//   - Partial collapse (any shrink smaller than the window height): the
//     clamped window exposes only canvas rows [scrollTop, contentEnd), so the
//     transcript region renders its content at the top followed by
//     windowH-transcriptRows blank filler rows, with the chrome band pinned to
//     the screen bottom. This is the reported "sometimes a screen will blank,
//     a resize brings the content back": a blank block between the last line
//     and the chrome.
//   - Full collapse (shrink beyond the window height, vt >= contentEnd): the
//     window holds NO transcript row at all, so the whole transcript region is
//     black and only the pinned chrome band remains (the stall blackout, with
//     the status line spinning "Reconnecting (attempt N/M)...").
//
// The watermark is never lowered by a shrink, so no later frame recovers
// either form; only a resize (which re-anchors the window) does. Both are
// caught by windowCollapsed.
//
// Honoring the watermark and avoiding the collapse are NOT in conflict, and
// this is where they are reconciled. Honoring the watermark means never
// repainting a COMMITTED row; recovering a settled collapse is allowed to
// re-emit them because it WIPES the scrollback first, so nothing is duplicated.
//
// The discriminator is transient vs settled. A collapse still in flux is painted
// exactly as before — a transient shrink must still clear the rows it deleted,
// or removed messages linger on screen. Only a collapse that REPEATS the same
// canvas (a stall holding a retracted bubble, a settled finalize) is recovered,
// with ONE full scrollback reset. Because hosts render on demand, the deferred
// frame also requests the follow-up frame that settles it (RecoveryPending).

// windowCollapsed reports whether the scrollback watermark clamp shortens the
// TRANSCRIPT phase — the canvas shrank below the watermark's natural bottom
// anchor, so the window exposes fewer transcript rows than its row budget and
// the rows it cannot reach become blank filler beneath the content (or the
// window is emptied entirely, the full blackout).
//
// Measured by comparing the clamped mapping against the natural bottom-anchored
// one: collapsed exactly when the clamp hides transcript rows the natural
// anchor would show. An empty watermark (scrollTop == 0) has committed nothing
// and never collapses; a genuinely short canvas (a conversation that fits the
// screen) has naturalTop == clamped top and is not collapsed either.
func (c *Compositor) windowCollapsed(canvasLen, height int) bool {
	contentEnd := canvasLen - c.chromeH
	if contentEnd <= 0 || c.scrollTop <= 0 {
		return false
	}
	clamped := newWindowMapping(canvasLen, height, c.chromeH, c.scrollTop)
	natural := newWindowMapping(canvasLen, height, c.chromeH, 0)
	if clamped.transcriptRows() >= natural.transcriptRows() {
		return false
	}
	// A bottom-chrome band getting SHORTER (a status line expiring, a bubble
	// closing) lowers the natural bottom anchor into rows already committed to
	// scrollback without removing any transcript row (contentEnd unchanged).
	// The watermark clamp stays exact there — only bottom filler above chrome
	// appears, which the incremental painter repaints O(viewport) — whereas a
	// scrollback wipe + full transcript re-emit destroys valid scrollback and
	// burns CPU for nothing. Arm a NEW collapse only when transcript rows above
	// chrome actually shrank; an episode already armed still settles normally.
	if c.blackoutPending != nil || c.prevLines == nil {
		return true
	}
	return contentEnd < len(c.prevLines)-c.prevChromeH
}

// blackoutSettled reports whether this collapsed canvas is the SAME one seen on
// the previous frame — i.e. the collapse is not a one-frame transient.
//
// The distinction matters because the first collapsed frame is legitimately
// painted as it stands: a transient shrink (a thinking block finalizing
// shorter, a message being removed) must still clear the rows it just deleted,
// or the removed content stays on screen
// (TestRenderGolden_ShrinkClearsStaleRows). A repeat of the identical collapsed
// canvas is different — a stream-retry retraction, a finished tool widget
// collapse or a chat clear holds the short canvas until something else
// happens, and painting it as a short window every time is the permanent blank
// the user sees until a resize. Only that settled case is recovered.
//
// The comparison is over the TRANSCRIPT rows only: the pinned chrome band ticks
// (a spinner, an elapsed-time status line) on frames where the transcript has
// not moved at all, and letting that block the comparison would defer the
// recovery for as long as the chrome animates — the reported blank then
// survives indefinitely with the follow-up request spinning at frame rate.
//
// A canvas that CHANGED since the last collapsed frame is still in flux (the
// retry is re-streaming into it), so it is not settled either.
func (c *Compositor) blackoutSettled(canvas []string) bool {
	return sameLines(c.blackoutPending, c.transcriptRowsOf(canvas))
}

// transcriptRowsOf returns the canvas rows above the pinned chrome band — the
// part a collapse is about (see blackoutSettled).
func (c *Compositor) transcriptRowsOf(canvas []string) []string {
	contentEnd := len(canvas) - c.chromeH
	if contentEnd < 0 {
		contentEnd = 0
	}
	if contentEnd > len(canvas) {
		contentEnd = len(canvas)
	}
	return canvas[:contentEnd]
}

// recoverBlackout re-syncs the scrollback with a canvas that has settled below
// its own watermark. Returns true — the frame is fully handled and the caller
// must return without further painting.
//
// compose(0) drops the cull floor so no row is withheld from the re-emit, and
// drawWindowResetScrollback wipes the stale scrollback and re-emits the whole
// surviving transcript, so the content is visible again instead of the screen
// staying black. The retraction that caused this is permanent, so re-emitting
// rows the terminal still holds in scrollback is correct here: they are wiped
// first, so nothing is duplicated.
func (c *Compositor) recoverBlackout(scene *Scene, canvas []string, width, height int) bool {
	c.blackoutPending = nil
	c.recoveryPending = false
	full, _ := scene.compose(0)
	c.drawWindowResetScrollback(full, scene.Cursor, width, height)
	c.prevMutationGen = scene.MutationGen
	c.prevLines = copySlice(full)
	c.prevW = width
	c.prevH = height
	return true
}

// armBlackout records a collapsed canvas so the next frame can tell a settled
// collapse (recover it) from a transient one (paint it as before).
//
// It deliberately does NOT raise scrollbackDirty: a transient shrink is already
// handled by the dip/regrow machinery, and forcing a deferred resync here would
// wipe and re-emit the whole transcript on the regrow — flashing off-screen
// content (the mascot/logo) back onto the screen
// (TestCompositor_RegrowAfterShrinkDoesNotReEmitOffScreenContent). Only a
// settled collapse earns a full reset, and recoverBlackout performs it.
func (c *Compositor) armBlackout(canvas []string) {
	c.blackoutPending = copySlice(c.transcriptRowsOf(canvas))
	c.blackoutArmed = true
	c.recoveryPending = true
}

// RecoveryPending reports whether a collapsed frame was painted as-is and a
// follow-up frame is needed to settle it (see armBlackout). Hosts that render
// on demand (the TUI render loop renders only when the scene mutates) poll this
// after a frame and request one more: without it an app that goes idle right
// after a shrink — the reported blank screen after the goal finished — never
// produces the second identical frame the settle check needs, so the blank
// would survive until a resize.
func (c *Compositor) RecoveryPending() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.recoveryPending
}

// sameLines reports whether two canvases are byte-identical. Used to tell a
// transient collapse (the canvas moves on next frame) from a settled one (the
// same shrunken canvas persists — a stall holding a retracted bubble).
func sameLines(a, b []string) bool {
	if len(a) != len(b) || len(a) == 0 {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
