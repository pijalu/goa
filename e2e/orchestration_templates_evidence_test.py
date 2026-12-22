#!/usr/bin/env python3
"""Unit tests for orchestration_templates_evidence.py helpers."""

import json
import tempfile
import unittest
from pathlib import Path

import orchestration_templates_evidence as ev


class EvidenceHelperTests(unittest.TestCase):
    def test_merge_maps_pass_fail_and_sanitizes_fields(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            tui = root / "tui"
            tui.mkdir()
            (tui / "results.tsv").write_text(
                "scenario\tassertion\tstatus\tdetail\n"
                "s1\ta1\tPASS\tok\n"
                "s1\ta2\tFAIL\tbad\textra\ttab\n",
                encoding="utf-8",
            )
            rows, passes, fails = ev.merge_subsuite_rows(root, "tui")
            self.assertEqual((passes, fails, len(rows)), (1, 1, 2))
            self.assertEqual(rows[0][3], "pass")
            self.assertEqual(rows[1][3], "fail")
            line = "\t".join(ev.clean_field(c) for c in rows[1])
            self.assertEqual(len(line.split("\t")), 5)

    def test_write_outputs_results_tsv_headerless_pass_fail_in_col4(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            rows = [
                ("tui", "s1", "a1", "pass", "ok"),
                ("runner", "cleanup", "c1", "fail", "pid still alive"),
            ]
            ev.write_outputs(root, rows, {"ok": False}, {"ok": False})
            lines = (root / "results.tsv").read_text(encoding="utf-8").splitlines()
            self.assertEqual(len(lines), len(rows))
            for line, row in zip(lines, rows):
                fields = line.split("\t")
                self.assertEqual(len(fields), 5)
                self.assertIn(fields[3], ("pass", "fail"))
                self.assertEqual(fields, list(row))
            self.assertIn("Headerless", (root / "README.txt").read_text(encoding="utf-8"))

    def test_missing_results_tsv_reports_zero_rows(self):
        with tempfile.TemporaryDirectory() as td:
            rows, passes, fails = ev.merge_subsuite_rows(Path(td), "webui")
            self.assertEqual((rows, passes, fails), ([], 0, 0))

    def test_credential_scan_allows_mock_key_and_flags_real_patterns(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            (root / "ok.yaml").write_text(
                'api_key: "mock-key"\n"api_key": "mock-key"\nother: value\n',
                encoding="utf-8",
            )
            (root / "screenshot.png").write_bytes(b"\x89PNG\r\n\x1a\nmock-key binary noise")
            findings, scanned = ev.scan_credentials(root)
            self.assertEqual(scanned, 2)
            self.assertEqual(findings, [])

            fake_key = "sk-" + ("a1b2c3d4" * 6)
            (root / "leak.log").write_text(f"Authorization: Bearer {fake_key}\n", encoding="utf-8")
            (root / "keycfg.yaml").write_text('api_key: "real-looking-key-99999"\n', encoding="utf-8")
            findings, scanned = ev.scan_credentials(root)
            self.assertEqual(scanned, 4)
            rules = {(f["file"], f["rule"]) for f in findings}
            self.assertIn(("leak.log", "openai_legacy_key"), rules)
            self.assertIn(("keycfg.yaml", "non_mock_api_key_literal"), rules)
            # Reported dicts must never carry matched secret text.
            for f in findings:
                self.assertEqual(set(f), {"file", "rule"})
                self.assertNotIn(fake_key, json.dumps(f))

    def test_provider_loopback_and_dummy_key_checks(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            for rel in [
                "tui/scenario_a/home/.goa/config.yaml",
                "tui/scenario_b/home/.goa/config.yaml",
                "tui/scenario_c/home/.goa/config.yaml",
                "webui/home/.goa/config.yaml",
            ]:
                p = root / rel
                p.parent.mkdir(parents=True)
                p.write_text(json.dumps({
                    "active_provider": "mock",
                    "providers": [{"id": "mock", "endpoint": "http://127.0.0.1:18081/v1", "api_key": "mock-key"}],
                }), encoding="utf-8")
            lb, keys, prov, ports = ev.check_providers(root)
            self.assertEqual((lb, keys, prov), ([], [], []))
            self.assertEqual(ports, {18081})

            bad_cfg = root / "webui/home/.goa/config.yaml"
            bad_cfg.write_text(json.dumps({
                "active_provider": "mock",
                "providers": [{"id": "mock", "endpoint": "https://example.com/v1", "api_key": "real-secret-key-value"}],
            }), encoding="utf-8")
            lb, keys, prov, ports = ev.check_providers(root)
            self.assertTrue(lb)
            self.assertTrue(keys)
            self.assertTrue(all("real-secret-key-value" not in k for k in keys))


if __name__ == "__main__":
    unittest.main()
