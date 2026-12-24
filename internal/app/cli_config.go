// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/internal"
)

// configCLIUsage is the single help text shared by `goa config --help`,
// `goa help config` and the `goa config` unit in `goa --help`.
const configCLIUsage = `Usage:
  goa config get [<key>] [--json]
  goa config set <key> <value...>
  goa config schema [--json]
  goa config help | --help | -h

Flags (before or after subcommands; --config/--home also accepted before config;
both -flag and --flag spellings work like Go's flag package):
  --json          Output JSON: for get, the pure JSON value (strings are quoted
                  JSON strings); for schema, a JSON array of key specs.
  --config <path> Explicit config file: read from and persist to <path> for
                  every layer instead of the cascade files.
  --home <dir>    Home root (parent of .goa) for the home layer (~/.goa).
  --              End of flags: remaining tokens are positional arguments.
  -h, --help      Print this help and exit 0.

Subcommands:
  get <key>       Prints the effective value followed by a newline:
                  strings unquoted raw, numbers/bools plain, slices/maps JSON.
                  With --json prints the pure JSON-encoded value. Exit 0 on
                  success; unknown key prints "unknown config key: <key>" to
                  stderr and exits 1. Stderr is empty on success.
  get             Prints a non-secret summary of key count, top-level sections
                  and usage hints (never dumps API keys). Exit 0.
  set <key> <value...>
                  Validates <value> on a candidate copy and persists to the
                  same layer /config:set uses. A single value argument is used
                  verbatim (preserving spaces); multiple value tokens are
                  joined with one space. Pass "" to clear string values.
                  On success prints "set <key> = <value> (<file path>)" to
                  stdout and exits 0.
  schema          Lists settable key patterns, summaries and examples.
                  With --json prints the JSON array of key specs. Exit 0.

Persistence layers (unless --config is given):
  teams.active                 -> <project>/.goa/config.local.yaml (local)
  tools.enabled.*              -> <project>/.goa/config.yaml (canonical toggle flag)
  tools.image_generation.*     -> <project>/.goa/config.yaml (project)
  execution.auto_heal_tool_calls -> <project>/.goa/config.yaml (project)
  all other keys               -> <home>/.goa/config.yaml (home)
Whole map entries (orchestrator.roles.NAME, orchestrator.templates.NAME,
teams.definitions.NAME, tools.<t>.roles.NAME) are written as complete entries to
the highest-precedence layer already defining that entry (defaulting to home),
and providers/models sequence items are written by id as complete elements.

Safety and exit codes:
  Loads the real cascade via LoadWithReport. If loading fails, a layer file is
  dropped/unparseable, or the loader falls back to defaults (FallbackErr or
  UsedDefaults), get and set print the problem to stderr and exit 1 without
  writing anything. Invalid set values are rejected before touching disk, so
  existing layer files stay byte-identical on failure.
  Runs offline with no TUI, no provider initialization and no LLM calls.
  Exit codes: 0 on success or help; 1 on error, bare ` + "`goa config`" + ` or unknown subcommand.

In-process API for tests and docs verification:
  app.RunConfigCLI(args, homeDir, workDir, stdout, stderr) int
  args are the tokens after ` + "`goa config`" + `; homeDir and workDir are explicit paths
  (homeDir is the parent of .goa, workDir is the project root). Never calls
  os.Exit or mutates process environment variables.`

type configCLIOptions struct {
	jsonOut        bool
	explicitConfig string
	homeFlag       string
	help           bool
	pos            []string
}

// RunConfigCLI runs the goa config subcommand in-process. args are the tokens
// after "config". homeDir is the parent directory of .goa; workDir is the
// project root whose .goa holds project/local layers. Returns 0 or 1 and never
// calls os.Exit or mutates global environment variables.
func RunConfigCLI(args []string, homeDir, workDir string, stdout, stderr io.Writer) int {
	return runConfigCLI(args, homeDir, workDir, stdout, stderr)
}

func configCLIUsageText() string {
	return strings.TrimRight(configCLIUsage, "\n") + "\n"
}

func runConfigCLI(args []string, homeDir, workDir string, stdout, stderr io.Writer) int {
	opt, err := parseConfigCLIFlags(args)
	if err != nil {
		fmt.Fprintf(stderr, "goa config: %v\n%s", err, configCLIUsageText())
		return 1
	}
	if opt.help || isConfigCLIHelpPos(opt.pos) {
		_, _ = io.WriteString(stdout, configCLIUsageText())
		return 0
	}
	if len(opt.pos) == 0 {
		_, _ = io.WriteString(stderr, configCLIUsageText())
		return 1
	}
	if !validConfigCLISubcommand(opt.pos[0]) {
		fmt.Fprintf(stderr, "goa config: unknown subcommand %q\n%s", opt.pos[0], configCLIUsageText())
		return 1
	}
	cl, err := newConfigCLILoader(opt, homeDir, workDir)
	if err != nil {
		fmt.Fprintf(stderr, "goa config: %v\n", err)
		return 1
	}
	switch opt.pos[0] {
	case "get":
		return runConfigGetCLI(cl, opt, stdout, stderr)
	case "set":
		return runConfigSetCLI(cl, opt.pos[1:], stdout, stderr)
	default:
		return runConfigSchemaCLI(opt.jsonOut, stdout, stderr)
	}
}

func isConfigCLIHelpPos(pos []string) bool {
	return len(pos) > 0 && pos[0] == "help"
}

func validConfigCLISubcommand(cmd string) bool {
	return cmd == "get" || cmd == "set" || cmd == "schema"
}

func parseConfigCLIFlags(args []string) (configCLIOptions, error) {
	var opt configCLIOptions
	flags := true
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if flags && arg == "--" {
			flags = false
			continue
		}
		if !flags {
			opt.pos = append(opt.pos, arg)
			continue
		}
		handled, err := applyConfigCLIFlag(arg, args, &i, &opt)
		if err != nil {
			return opt, err
		}
		if !handled {
			opt.pos = append(opt.pos, arg)
		}
	}
	return opt, nil
}

func applyConfigCLIFlag(arg string, args []string, i *int, opt *configCLIOptions) (bool, error) {
	if !strings.HasPrefix(arg, "-") {
		return false, nil
	}
	name := strings.TrimLeft(arg, "-")
	switch {
	case name == "json":
		opt.jsonOut = true
	case name == "help" || name == "h":
		opt.help = true
	case name == "config":
		v, err := nextConfigCLIFlagValue(arg, args, i)
		if err != nil {
			return false, err
		}
		opt.explicitConfig = v
	case strings.HasPrefix(name, "config="):
		opt.explicitConfig = strings.TrimPrefix(name, "config=")
	case name == "home":
		v, err := nextConfigCLIFlagValue(arg, args, i)
		if err != nil {
			return false, err
		}
		opt.homeFlag = v
	case strings.HasPrefix(name, "home="):
		opt.homeFlag = strings.TrimPrefix(name, "home=")
	default:
		return false, nil
	}
	return true, nil
}

func nextConfigCLIFlagValue(name string, args []string, i *int) (string, error) {
	if *i+1 >= len(args) {
		return "", fmt.Errorf("flag %s requires a value", name)
	}
	*i = *i + 1
	return args[*i], nil
}

func newConfigCLILoader(opt configCLIOptions, homeDir, workDir string) (*config.CascadeLoader, error) {
	if workDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("resolve working directory: %w", err)
		}
		workDir = wd
	}
	if opt.homeFlag != "" {
		homeDir = opt.homeFlag
	}
	cl := config.NewCascadeLoader(workDir, opt.explicitConfig, nil)
	if homeDir != "" {
		cl.SetHomeDir(homeDir)
	}
	// Loader diagnostics belong in the returned error or suppressed on clean
	// loads, never written to global os.Stderr behind the caller's writer.
	cl.SetDiagnosticSink(func(config.Diagnostic) {})
	return cl, nil
}

func configLoadUsedFallback(rep *config.LoadReport) bool {
	return rep == nil || rep.FallbackErr != nil || rep.UsedDefaults
}

func droppedLayerFileMissing(p config.LayerProblem) bool {
	if p.Source == "" {
		return false
	}
	_, err := os.Stat(p.Source)
	return os.IsNotExist(err)
}

func realDroppedConfigLayers(rep *config.LoadReport) []string {
	var out []string
	if rep == nil {
		return out
	}
	for _, p := range rep.Dropped {
		if !droppedLayerFileMissing(p) {
			out = append(out, p.Error())
		}
	}
	return out
}

// loadStrictConfigCLICascade loads the cascade and refuses broken/partial
// results (fallback to defaults, validation failure, dropped/unparseable
// layer). A missing file — including a --config file being created for the
// first time — is a normal absent layer, not a dropped file.
func loadStrictConfigCLICascade(cl *config.CascadeLoader) (*config.Config, error) {
	cfg, rep, err := cl.LoadWithReport()
	if err != nil {
		return nil, fmt.Errorf("load configuration cascade: %w", err)
	}
	if cfg == nil {
		return nil, errors.New("load configuration cascade: nil config")
	}
	var problems []string
	if dropped := realDroppedConfigLayers(rep); len(dropped) > 0 {
		problems = append(problems, "dropped/unreadable layer(s): "+strings.Join(dropped, "; "))
	}
	if configLoadUsedFallback(rep) {
		problems = append(problems, config.FallbackProblemSummary(rep))
	}
	if len(problems) > 0 {
		return nil, errors.New(strings.Join(problems, "; "))
	}
	return cfg, nil
}

func runConfigGetCLI(cl *config.CascadeLoader, opt configCLIOptions, stdout, stderr io.Writer) int {
	cfg, err := loadStrictConfigCLICascade(cl)
	if err != nil {
		fmt.Fprintf(stderr, "goa config: %v\n", err)
		return 1
	}
	rest := opt.pos[1:]
	if len(rest) == 0 {
		_, _ = io.WriteString(stdout, configCLIBareGetSummary())
		return 0
	}
	key := strings.TrimSpace(rest[0])
	val, ok := config.GetConfigField(cfg, key)
	if !ok {
		fmt.Fprintf(stderr, "unknown config key: %s\n", key)
		return 1
	}
	return writeConfigGetValue(stdout, stderr, val, opt.jsonOut)
}

func configCLIBareGetSummary() string {
	return strings.TrimRight(commands.ConfigGetBareSummary(), "\n") + "\n" +
		"Use goa config get <key> or goa config schema [--json].\n"
}

func writeConfigGetValue(stdout, stderr io.Writer, val any, jsonOut bool) int {
	if !jsonOut {
		_, _ = io.WriteString(stdout, config.FormatConfigValue(val)+"\n")
		return 0
	}
	b, err := json.Marshal(config.ToJSONCompatible(val))
	if err != nil {
		fmt.Fprintf(stderr, "goa config: encode value as JSON: %v\n", err)
		return 1
	}
	_, _ = io.WriteString(stdout, string(b)+"\n")
	return 0
}

func runConfigSetCLI(cl *config.CascadeLoader, rest []string, stdout, stderr io.Writer) int {
	if len(rest) < 2 {
		_, _ = io.WriteString(stderr, "usage: goa config set <key> <value...>\n\n"+configCLIUsageText())
		return 1
	}
	key := rest[0]
	rawVal := configCLIRawValue(rest[1:])
	oldCfg, err := loadStrictConfigCLICascade(cl)
	if err != nil {
		fmt.Fprintf(stderr, "goa config: %v\n", err)
		return 1
	}
	cand, err := commands.PreviewStrictConfigSet(oldCfg, key, rawVal)
	if err != nil {
		fmt.Fprintf(stderr, "goa config: %v\n", err)
		return 1
	}
	plans, err := cl.PlanPersistTransaction(oldCfg, cand, key, false)
	if err != nil {
		fmt.Fprintf(stderr, "goa config: %v\n", err)
		return 1
	}
	targetFile, err := persistConfigCLIPlans(cl, plans)
	if err != nil {
		fmt.Fprintf(stderr, "goa config: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "set %s = %s (%s)\n", key, rawVal, targetFile)
	return 0
}

func configCLIRawValue(vargs []string) string {
	if len(vargs) == 1 {
		return vargs[0]
	}
	return strings.Join(vargs, " ")
}

func snapshotConfigCLIPlanFiles(cl *config.CascadeLoader, plans []config.PersistPlan) ([]config.PersistFileSnapshot, error) {
	seen := map[string]bool{}
	var snaps []config.PersistFileSnapshot
	for _, plan := range plans {
		p := cl.PersistFilePath(plan.Layer)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		snap, err := cl.SnapshotPersistFile(plan.Layer)
		if err != nil {
			return nil, errors.Join(err, rollbackConfigCLISnapshots(cl, snaps))
		}
		snaps = append(snaps, snap)
	}
	return snaps, nil
}

func rollbackConfigCLISnapshots(cl *config.CascadeLoader, snaps []config.PersistFileSnapshot) error {
	var errs []error
	for i := len(snaps) - 1; i >= 0; i-- {
		if err := cl.RestorePersistFileSnapshot(snaps[i]); err != nil {
			errs = append(errs, fmt.Errorf("restore %s: %w", snaps[i].Path, err))
		}
	}
	return errors.Join(errs...)
}

func persistConfigCLIPlans(cl *config.CascadeLoader, plans []config.PersistPlan) (string, error) {
	snaps, err := snapshotConfigCLIPlanFiles(cl, plans)
	if err != nil {
		return "", err
	}
	target := ""
	if len(plans) > 0 {
		target = cl.PersistFilePath(plans[0].Layer)
	}
	for _, plan := range plans {
		if err := config.ApplyPersistPlan(cl, plan); err != nil {
			return "", errors.Join(err, rollbackConfigCLISnapshots(cl, snaps))
		}
	}
	return target, nil
}

func runConfigSchemaCLI(jsonOut bool, stdout, stderr io.Writer) int {
	specs := commands.ConfigSchemaList()
	if !jsonOut {
		_, _ = io.WriteString(stdout, strings.TrimRight(commands.FormatConfigSchema(specs, ""), "\n")+"\n")
		return 0
	}
	b, err := json.Marshal(specs)
	if err != nil {
		fmt.Fprintf(stderr, "goa config: encode schema JSON: %v\n", err)
		return 1
	}
	_, _ = io.WriteString(stdout, string(b)+"\n")
	return 0
}

// DispatchEarlyCLI handles non-interactive CLI subcommands before crash-log
// creation, flag parsing and subsystem construction. Only a leading "config"
// verb (optionally preceded by --config/--home flags) is intercepted, so
// `goa --prompt config`, `goa server`, `goa mcp` and `goa --help` pass through
// to the normal bootstrap untouched.
func DispatchEarlyCLI(args []string, stdout, stderr io.Writer) (handled bool, code int) {
	combined, found := collectEarlyConfigArgs(args)
	if !found {
		return false, 0
	}
	homeDir, _ := internal.GoaHome()
	workDir, _ := os.Getwd()
	return true, runConfigCLI(combined, homeDir, workDir, stdout, stderr)
}

func collectEarlyConfigArgs(args []string) ([]string, bool) {
	var pre []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "config" {
			combined := append(append([]string{}, pre...), args[i+1:]...)
			return combined, true
		}
		switch earlyPathFlagKind(arg) {
		case earlyFlagSplit:
			if i+1 >= len(args) {
				return nil, false
			}
			pre = append(pre, arg, args[i+1])
			i++
			continue
		case earlyFlagInline:
			pre = append(pre, arg)
			continue
		default:
			return nil, false
		}
	}
	return nil, false
}

type earlyFlagKind int

const (
	earlyFlagNone earlyFlagKind = iota
	earlyFlagSplit
	earlyFlagInline
)

func earlyPathFlagKind(arg string) earlyFlagKind {
	name := strings.TrimLeft(arg, "-")
	if strings.HasPrefix(arg, "-") && (name == "config" || name == "home") {
		return earlyFlagSplit
	}
	if strings.HasPrefix(arg, "-") && (strings.HasPrefix(name, "config=") || strings.HasPrefix(name, "home=")) {
		return earlyFlagInline
	}
	return earlyFlagNone
}
