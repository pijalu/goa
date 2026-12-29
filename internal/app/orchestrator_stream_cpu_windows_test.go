//go:build windows

// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"time"

	"golang.org/x/sys/windows"
)

// getProcessCPUSeconds returns this process's kernel + user CPU time on
// Windows (Getrusage is unix-only).
func getProcessCPUSeconds() (float64, error) {
	handle, err := windows.GetCurrentProcess()
	if err != nil {
		return 0, err
	}
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &creation, &exit, &kernel, &user); err != nil {
		return 0, err
	}
	const filetimeTick = 100 * time.Nanosecond
	k := time.Duration(uint64(kernel.HighDateTime)<<32|uint64(kernel.LowDateTime)) * filetimeTick
	u := time.Duration(uint64(user.HighDateTime)<<32|uint64(user.LowDateTime)) * filetimeTick
	return (k + u).Seconds(), nil
}
