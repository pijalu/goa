# WebUI quota plugin visibility

## Observed

The provider-quota plugin's command and hotkey were registered for WebUI, but its quota status segment was only rendered in the terminal footer and never projected to WebUI clients.

## Fix

Added generic `plugin_segments` snapshot state and `plugin_segments.changed` events. App publishes the existing rendered plugin segments through the chat projector; the WebUI renders them in its status area and clears the area when the plugin reports no segments.

## Validation

- Projector test verifies segment updates and empty-state clearing.
- App test verifies quota segment publication into the WebUI snapshot.
- Client reducer and DOM test verify WebUI status display and clearing.
- Full WebUI package tests and app regression tests pass.

## User-facing behavior

Use `/quota` in the WebUI composer for the complete quota breakdown. The quota segment is shown in the WebUI status area when available; the keyboard-shortcuts dialog exposes plugin hotkeys, including quota refresh.
