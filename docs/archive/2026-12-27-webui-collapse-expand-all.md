# WebUI collapse/expand all cards

- Observed: Disclosure cards and tool-call sections had to be collapsed or expanded individually.
- Resolution: Added one topbar control covering reasoning/activity and tool-call disclosures. Existing per-disclosure overrides remain keyed and preserved across rerenders; new disclosures follow the last global action, including live/streaming items.
- Verification: `go test -count=1 -timeout 120s ./internal/webui/...` passed, including `TestCollapseExpandAllPreservesIndividualAndStreamingState`.
