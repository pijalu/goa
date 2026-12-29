# WebUI action buttons rely on text labels

**Observed.** Composer actions such as Send, Stop, Attach image and Insert file reference used visible text or glyph labels, consuming space and lacking consistent icon treatment.

**Expected.** Icon-first action controls with hover tooltips and accessible names; preserve native button keyboard behavior and disabled/busy states.

**Resolution.** `internal/webui/assets/chat-ui.js` extends the existing local inline-SVG icon factory with send, stop, attachment and file-reference icons. Composer actions now use native icon buttons. Send's accessible name and tooltip switch to “Steer message” while busy; Stop's name and tooltip switch to “Stopping generation” while stopping. Disabled state and read-only locking remain managed by existing logic; enabled icon controls restore their accessible label as tooltip after temporary disabled-reason tooltips.

**Tests.** `internal/webui/chat_client_action_icons_test.go` verifies native button semantics, decorative SVGs, absence of visible text, accessible names/tooltips, disabled empty-send behavior, and busy-state Send/Stop behavior.

**Validation.** `go test -count=1 -timeout 120s ./internal/webui/...` passed.
