package chat

// defaultDarkThemeVars is chat's built-in static dark palette used when
// Options.Theme is nil (spec §12.1). Kept as plain literals so package chat
// never imports webui or tui. Values are hex only (client applyThemeVars and
// FilterThemeVars accept #rrggbb values exclusively).
var defaultDarkThemeVars = map[string]string{
	"--gchat-bg":             "#0d1117",
	"--gchat-bg-elev":        "#161b22",
	"--gchat-sidebar-bg":     "#161b22",
	"--gchat-panel-bg":       "#161b22",
	"--gchat-header-bg":      "#161b22",
	"--gchat-fg":             "#c9d1d9",
	"--gchat-fg-muted":       "#8b949e",
	"--gchat-fg-subtle":      "#8b949e",
	"--gchat-border":         "#30363d",
	"--gchat-border-strong":  "#484f58",
	"--gchat-accent":         "#58a6ff",
	"--gchat-accent-bg":      "#1b2d45",
	"--gchat-accent-fg":      "#ffffff",
	"--gchat-link":           "#58a6ff",
	"--gchat-link-hover":     "#79b8ff",
	"--gchat-user-bg":        "#343541",
	"--gchat-user-fg":        "#ececec",
	"--gchat-assistant-bg":   "#0d1117",
	"--gchat-code-bg":        "#21262d",
	"--gchat-code-fg":        "#e6edf3",
	"--gchat-code-border":    "#30363d",
	"--gchat-selection-bg":   "#1f6feb",
	"--gchat-selection-fg":   "#ffffff",
	"--gchat-ok":             "#3fb950",
	"--gchat-ok-bg":          "#12261a",
	"--gchat-error":          "#f85149",
	"--gchat-error-bg":       "#2d1618",
	"--gchat-warning":        "#d29922",
	"--gchat-warning-bg":     "#2b2110",
	"--gchat-info":           "#58a6ff",
	"--gchat-info-bg":        "#162538",
	"--gchat-tool-bg":        "#161b22",
	"--gchat-tool-header-bg": "#1c2128",
	"--gchat-input-bg":       "#161b22",
	"--gchat-input-fg":       "#e6edf3",
	"--gchat-input-border":   "#30363d",
	"--gchat-modal-bg":       "#161b22",
	"--gchat-hover-bg":       "#1c2128",
	"--gchat-active-bg":      "#1b2d45",
	"--gchat-danger":         "#f85149",
	"--gchat-success":        "#3fb950",
}

// defaultThemePayload returns the built-in dark palette ThemePayload.
func defaultThemePayload() ThemePayload {
	return ThemePayload{
		Mode:      "dark",
		ThemeName: "goa-dark",
		Vars:      cloneMap(defaultDarkThemeVars),
	}
}

// mergedServerTheme overlays validated vars onto a complete base palette so
// Snapshot.Theme.Vars is always full (non-partial) and filter-safe.
func mergedServerTheme(base ThemePayload, overlays ...ThemePayload) ThemePayload {
	if base.Mode == "" {
		base.Mode = "dark"
	}
	if base.ThemeName == "" {
		base.ThemeName = "goa-" + base.Mode
	}
	base.Vars = FilterThemeVars(base.Vars)
	for k, v := range defaultDarkThemeVars {
		if _, ok := base.Vars[k]; !ok {
			base.Vars[k] = v
		}
	}
	for _, ov := range overlays {
		if ov.Mode == "dark" || ov.Mode == "light" || ov.Mode == "system" {
			base.Mode = ov.Mode
		}
		if ov.ThemeName != "" {
			base.ThemeName = ov.ThemeName
		}
		for k, v := range FilterThemeVars(ov.Vars) {
			base.Vars[k] = v
		}
	}
	return base
}
