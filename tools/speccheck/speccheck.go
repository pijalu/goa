// speccheck proves a spec file blob exists in a given commit. Used as a
// goal verify command, e.g.:
//
//	go run ./tools/speccheck docs/plans/2026-12-28-webui-attach-issues.md 92db41a9
//
// Exit 0 when the blob exists in the commit, 1 otherwise.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: go run ./tools/speccheck <path> <commit>")
		os.Exit(2)
	}
	path, commit := os.Args[1], os.Args[2]
	rev := commit + ":" + path
	out, err := exec.Command("git", "cat-file", "-t", rev).Output()
	if err != nil || strings.TrimSpace(string(out)) != "blob" {
		fmt.Fprintf(os.Stderr, "speccheck: %s not a blob: %v (%s)\n", rev, err, strings.TrimSpace(string(out)))
		os.Exit(1)
	}
}
