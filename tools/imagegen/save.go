// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
	"github.com/pijalu/goa/internal/perms"
)

// plan is the resolved destination set for one call: the stems (path without
// extension) plus the directory they live in. The extension is deliberately not
// part of the stem because it is decided by the bytes the host returns, not by the
// name the model asked for (§11.2).
type plan struct {
	// stems are the absolute, cleaned paths without an extension, one per image.
	stems []string
	// note explains a fallback the user should see, such as a missing session id.
	note string
}

// layout carries everything path resolution needs, so the function takes data
// rather than a tool: it stays testable without a Config or a session.
type layout struct {
	projectDir string
	sessionID  string
	cfg        config.ImageGenConfig
	bashJail   bool
	requested  string
	count      int
	// sessionRoot is the per-session output root under the user's home, set only
	// when save_root asks for it. It is exempt from the protected-path and jail
	// rules because it *is* this tool's designated destination: refusing
	// $HOME/.goa/images for containing ".goa" would forbid the documented layout.
	sessionRoot string
}

// resolvePlan decides every destination before the first paid byte (§9 step 4).
// A bad path or an unwritable directory is therefore free, and no partial state
// exists if the request then fails.
func resolvePlan(l layout) (plan, *internal.ToolError) {
	dir, note := effectiveDir(l)
	if l.requested == "" {
		stem, err := defaultStem(dir)
		if err != nil {
			return plan{}, err
		}
		return finalize(plan{stems: stemList(l.count, stem), note: note}, l)
	}
	requested, err := requestedStem(l)
	if err != nil {
		return plan{}, err
	}
	return finalize(plan{stems: stemList(l.count, requested), note: note}, l)
}

// effectiveDir resolves the directory images are written to, preferring the
// per-session root when asked for it (§11.2).
func effectiveDir(l layout) (string, string) {
	if l.cfg.SaveRootOrDefault() == "session" {
		if l.sessionRoot == "" {
			return filepath.Join(l.projectDir, l.cfg.OutputDirOrDefault()),
				"no session id was available; the image was written into the project instead of ~/.goa/images"
		}
		return l.sessionRoot, ""
	}
	if filepath.IsAbs(l.cfg.OutputDirOrDefault()) {
		return filepath.Clean(l.cfg.OutputDirOrDefault()), ""
	}
	return filepath.Join(l.projectDir, l.cfg.OutputDirOrDefault()), ""
}

// imageSessionRoot is the per-session directory under the goa home, or "" when
// there is no session id to name it.
func imageSessionRoot(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	return filepath.Join(goaHomeDir(), "images", sessionID)
}

// goaHomeDir is the goa state root (~/.goa, honouring --home and GOA_HOME), or the
// current directory when none can be resolved: the caller's project is a better
// landing spot than "/".
func goaHomeDir() string {
	if dir := internal.GoaHomeDir(); dir != "" {
		return dir
	}
	return "."
}

// defaultStem builds <dir>/image_<id>. The id is random rather than a timestamp:
// the only requirement is uniqueness inside a directory, and a clock reading would
// leak the creation time into a filename the user may share.
func defaultStem(dir string) (string, *internal.ToolError) {
	id, err := randomID()
	if err != nil {
		return "", &internal.ToolError{Tool: ToolImageGen, Type: "invalid_input",
			Detail: "could not allocate an output name: " + err.Error()}
	}
	return filepath.Join(dir, "image_"+id), nil
}

// randomID returns a 16-character hex id from 8 random bytes. It is not a ULID:
// the only requirement here is uniqueness inside a directory, and a monotonic
// timestamp would leak the clock into a name the user may share.
func randomID() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// requestedStem turns the model's `path` argument into an absolute stem: relative
// paths resolve under the project, and the extension is dropped because the host's
// bytes decide it.
func requestedStem(l layout) (string, *internal.ToolError) {
	raw := strings.TrimSpace(l.requested)
	if raw == "" {
		return "", errInvalidInput("path is empty", "omit path to let the tool choose <output_dir>/image_<id>")
	}
	if err := rejectTraversal(raw); err != nil {
		return "", err
	}
	absolute := resolveAgainst(raw, l.projectDir)
	if err := checkDestination(absolute, l); err != nil {
		return "", err
	}
	dir, base := filepath.Split(absolute)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	if stem == "" {
		return "", errInvalidInput(
			fmt.Sprintf("path %q names a directory, not a file", raw),
			"pass a file path such as generated-images/cat.png")
	}
	return filepath.Join(filepath.Clean(dir), stem), nil
}

// rejectTraversal refuses a path that walks upwards. filepath.Clean alone would
// silently resolve it to somewhere inside the project, which hides the mistake
// instead of reporting it.
func rejectTraversal(raw string) *internal.ToolError {
	cleaned := filepath.Clean(raw)
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return &internal.ToolError{
			Tool: ToolImageGen, Type: "outside_project",
			Detail:   fmt.Sprintf("path %q escapes the project directory", raw),
			HintText: "use a path inside the project, or an absolute path the sandbox allows",
		}
	}
	return nil
}

// resolveAgainst makes a relative path absolute against base.
func resolveAgainst(path, base string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(base, path)
}

// checkDestination enforces the protected-path and jail rules before any spend.
func checkDestination(target string, l layout) *internal.ToolError {
	return checkAllowed(target, l, "write")
}

// checkAllowed applies the same protected-path and jail rules to a path the call
// will read or write. Inputs need it as much as outputs: without it a prompt could
// read a file outside the jail and hand its bytes to a paid host (§11.3).
func checkAllowed(target string, l layout, verb string) *internal.ToolError {
	if l.sessionRoot != "" && isUnder(target, l.sessionRoot) {
		return nil
	}
	if perms.IsProtectedPath(target) {
		return &internal.ToolError{
			Tool: ToolImageGen, Type: "protected_path",
			Detail:   fmt.Sprintf("cannot %s %q: .goa and .git are protected", verb, target),
			HintText: "use a path under the project or under tools.image_generation.output_dir",
		}
	}
	if jailEnabled(l) && !isUnder(target, l.projectDir) {
		return &internal.ToolError{
			Tool: ToolImageGen, Type: "outside_project",
			Detail:   fmt.Sprintf("path %q is outside the project and the jail is on", target),
			HintText: fmt.Sprintf("%s inside the project directory, or unset tools.image_generation.jail", verb),
		}
	}
	return nil
}

// jailEnabled reports whether the image jail applies. An explicit
// tools.image_generation.jail overrides the bash jail, which is the documented
// inheritance rule (§5.1).
func jailEnabled(l layout) bool {
	enabled, stated := l.cfg.JailSetting()
	if stated {
		return enabled
	}
	return l.bashJail
}

// isUnder reports whether path is inside dir.
func isUnder(path, dir string) bool {
	cleanDir := filepath.Clean(dir)
	cleanPath := filepath.Clean(path)
	if cleanDir == "" || cleanDir == "." {
		return false
	}
	relative, err := filepath.Rel(cleanDir, cleanPath)
	if err != nil {
		return false
	}
	return relative == "." || (!strings.HasPrefix(relative, ".."+string(filepath.Separator)) && relative != "..")
}

// stemList expands one stem into one path per requested image. A single image
// keeps the plain stem; several get a "-<n>" suffix so the model can name them
// without guessing (§11.2).
func stemList(count int, stem string) []string {
	if count <= 1 {
		return []string{stem}
	}
	paths := make([]string, count)
	for i := range paths {
		paths[i] = fmt.Sprintf("%s-%d", stem, i+1)
	}
	return paths
}

// finalize runs the destination rules over every stem, so a plan is fully
// validated before anything is created.
func finalize(p plan, l layout) (plan, *internal.ToolError) {
	for _, stem := range p.stems {
		if err := checkDestination(stem, l); err != nil {
			return plan{}, err
		}
	}
	return p, nil
}

// saveResult is one written file.
type saveResult struct {
	// Path is the absolute path written.
	Path string
	// Bytes is the file size, for the result text.
	Bytes int
	// Format is the sniffed format (`png`, `jpeg`, `webp`), never the requested one.
	Format string
}

// saveImages writes every image and returns the files in request order. The
// extension comes from the sniffed bytes, so a host that ignores output_format
// cannot leave a .png name on JPEG data (§11.2).
//
// Every destination is resolved and checked against the overwrite policy before
// the first write, so a collision refuses the whole batch without partial state;
// the generated bytes are preserved to a temp location instead of being lost.
func saveImages(p plan, assets []schema.ImageAsset, overwrite overwritePolicy) ([]saveResult, *internal.ToolError) {
	targets, err := destinations(p, assets)
	if err != nil {
		return nil, err
	}
	if err := checkOverwrite(targets, overwrite); err != nil {
		return nil, refuseOverwrite(err, targets, assets)
	}
	for i, target := range targets {
		if err := writeAtomic(target.Path, assets[i].Data); err != nil {
			return nil, err
		}
	}
	return targets, nil
}

// destinations computes each image's target path, format and size without
// writing anything. Indices stay aligned with assets for the write loop and for
// preservation.
func destinations(p plan, assets []schema.ImageAsset) ([]saveResult, *internal.ToolError) {
	results := make([]saveResult, 0, len(assets))
	for i, asset := range assets {
		stem, err := stemFor(p, i)
		if err != nil {
			return nil, err
		}
		format := images.MimeToFormat(asset.MimeType)
		results = append(results, saveResult{
			Path:   stem + extensionFor(format),
			Bytes:  len(asset.Data),
			Format: format,
		})
	}
	return results, nil
}

// checkOverwrite refuses the batch when any destination collides under the
// overwrite policy. Checking every target first keeps a refused call free of
// partial writes.
func checkOverwrite(results []saveResult, overwrite overwritePolicy) *internal.ToolError {
	for _, target := range results {
		if err := overwrite.allows(target.Path); err != nil {
			return err
		}
	}
	return nil
}

// stemFor picks the stem for image i, refusing a plan that does not cover it.
func stemFor(p plan, index int) (string, *internal.ToolError) {
	if index >= len(p.stems) {
		return "", &internal.ToolError{
			Tool: ToolImageGen, Type: "server",
			Detail: fmt.Sprintf("the host returned %d images for %d requested destinations", index+1, len(p.stems)),
		}
	}
	return p.stems[index], nil
}

// extensionFor maps the sniffed format to the file extension.
func extensionFor(format string) string {
	switch format {
	case "jpeg":
		return ".jpg"
	case "webp":
		return ".webp"
	default:
		return ".png"
	}
}

// overwritePolicy is the resolved `overwrite` behaviour (§11.2).
//
// `ask` refuses a collision here rather than prompting: the host's path policy has
// already asked the user about this exact path before the call ran, and the bytes
// are paid for by the time this code sees them, so the only safe reading of "ask"
// at this point is "do not destroy a file the user did not approve".
type overwritePolicy struct {
	// mode is "ask", "always" or "never".
	mode string
}

// allows reports whether writing target is permitted.
func (o overwritePolicy) allows(target string) *internal.ToolError {
	info, err := os.Stat(target)
	if err != nil || info.IsDir() {
		return nil
	}
	switch o.mode {
	case "never":
		return &internal.ToolError{
			Tool: ToolImageGen, Type: "file_exists",
			Detail:   fmt.Sprintf("%q already exists and overwrite is set to never", target),
			HintText: "pass a different path",
		}
	case "ask":
		return &internal.ToolError{
			Tool: ToolImageGen, Type: "file_exists",
			Detail:   fmt.Sprintf("%q already exists", target),
			HintText: "pass a different path, or set tools.image_generation.overwrite to always",
		}
	default:
		return nil
	}
}

// writeAtomic writes through a temporary file in the same directory then renames,
// so a crash never leaves a half-written image where the model believes one
// exists (§11.2).
func writeAtomic(target string, data []byte) *internal.ToolError {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return &internal.ToolError{
			Tool: ToolImageGen, Type: "invalid_input",
			Detail:   fmt.Sprintf("cannot create directory %q: %v", dir, err),
			HintText: "check the path and permissions",
		}
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(target)+".tmp-*")
	if err != nil {
		return writeError(target, err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return writeError(target, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return writeError(target, err)
	}
	if err := tmp.Close(); err != nil {
		return writeError(target, err)
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return writeError(target, err)
	}
	if err := os.Rename(tmp.Name(), target); err != nil {
		return writeError(target, err)
	}
	return nil
}

// writeError is the failure shape for a filesystem problem.
func writeError(target string, err error) *internal.ToolError {
	return &internal.ToolError{
		Tool: ToolImageGen, Type: "invalid_input",
		Detail:   fmt.Sprintf("cannot write %q: %v", target, err),
		HintText: "check the path and permissions",
	}
}
