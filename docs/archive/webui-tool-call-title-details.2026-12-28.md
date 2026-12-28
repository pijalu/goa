# WebUI tool-call title details

Observed: Tool-call titles omitted target filenames for edit/write calls and search parameters; long or multiline details were not summarized usefully.

Resolution: Tool summaries now derive edit/write paths and search query/location from JSON arguments. Values are whitespace-collapsed, bounded with ellipses, and inserted as text nodes through the existing renderer, preserving status/name layout and safe escaping.

Validation: `go test -count=1 -timeout 120s ./internal/webui/...` passed, including regression coverage for edit/write/search details, multiline values, long paths, and hostile HTML-like text.
