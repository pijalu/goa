// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"fmt"
	"os"
)

type DiagnosticSeverity uint8

const (
	DiagnosticInfo DiagnosticSeverity = iota
	DiagnosticWarning
	DiagnosticError
)

type Diagnostic struct {
	Severity DiagnosticSeverity
	Message  string
}

func (s DiagnosticSeverity) String() string {
	switch s {
	case DiagnosticInfo:
		return "Info"
	case DiagnosticWarning:
		return "Warning"
	case DiagnosticError:
		return "Error"
	default:
		return "Unknown"
	}
}

// String formats a diagnostic for console output. Panels should use Message and Severity separately.
func (d Diagnostic) String() string {
	return d.Severity.String() + ": " + d.Message
}

func reportStartupWarning(report []func(string), message string) {
	if len(report) > 0 && report[0] != nil {
		report[0](message)
		return
	}
	fmt.Fprintln(os.Stderr, "Warning: "+message)
}

func (cl *CascadeLoader) ReportDiagnostic(rep *LoadReport, severity DiagnosticSeverity, message string) {
	diagnostic := Diagnostic{Severity: severity, Message: message}
	if rep != nil {
		rep.Diagnostics = append(rep.Diagnostics, diagnostic)
	}
	cl.reportDiagnostic(diagnostic)
}

func (cl *CascadeLoader) reportDiagnostic(diagnostic Diagnostic) {
	if cl.diagnosticSink != nil {
		cl.diagnosticSink(diagnostic)
		return
	}
	fmt.Fprintln(os.Stderr, diagnostic.String())
}
