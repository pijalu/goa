// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import "errors"

var (
	// ErrNoGoal is returned when an operation requires a current goal but none
	// is stored. Error text is "no active goal" (unchanged from legacy callers).
	ErrNoGoal = errors.New("no active goal")
	// ErrGoalIDMismatch is returned by CancelGoalByID when the current goal's ID
	// differs from the requested one. Error text is "active goal ID mismatch".
	ErrGoalIDMismatch = errors.New("active goal ID mismatch")
)
