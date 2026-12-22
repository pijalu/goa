#!/usr/bin/env python3
import base64
import json
import os
import sys
import tempfile
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import live_kimi_common as lc


class LiveKimiCommonTests(unittest.TestCase):
    def test_make_objective_exact_filename_content_and_rules(self):
        fn, raw, obj = lc.make_objective("abc123def456")
        self.assertEqual(fn, "kimi-template-e2e-abc123def456.txt")
        self.assertEqual(raw, b"KIMI_TEMPLATE_OK_abc123def456")
        self.assertFalse(raw.endswith(b"\n"))
        self.assertIn(fn, obj)
        self.assertIn("KIMI_TEMPLATE_OK_abc123def456", obj)
        self.assertIn("delegate", obj)
        self.assertIn("worker", obj)
        self.assertIn("one-sentence", obj)
        self.assertNotIn("\n", obj)
        with self.assertRaises(ValueError):
            lc.make_objective("bad token!")

    def test_configs_never_contain_api_key_and_bind_expected_models(self):
        ids = {"orchestrator": "k3-1-pro", "worker": "k3-2-flash", "session": "k3-256k"}
        hc = lc.build_home_config("https://api.kimi.com/coding/v1", ids, "kimi-tui-live")
        pc = lc.build_project_config(ids)
        blob = (json.dumps(hc) + json.dumps(pc)).lower()
        self.assertNotIn("api_key", blob)
        self.assertEqual(hc["active_model"], "k3-256k")
        t = hc["orchestrator"]["templates"]["kimi-tui-live"]
        self.assertEqual(t["topology"], "hub")
        self.assertEqual(t["roles"]["orchestrator"]["thinking_level"], "xhigh")
        self.assertEqual(t["roles"]["worker"]["thinking_level"], "xhigh")
        self.assertEqual(t["roles"]["orchestrator"]["allowed_tools"], ["read"])
        self.assertEqual(t["roles"]["worker"]["allowed_tools"], ["read", "write"])
        # Models carry provider wire names via `model` mapping.
        by_id = {m["id"]: m for m in hc["models"]}
        self.assertEqual(by_id["k3-1-pro"]["model"], "k3.1-pro")
        self.assertEqual(by_id["k3-2-flash"]["model"], "k3.2-flash")

        np_hc = lc.build_home_config("https://api.kimi.com/coding/v1", ids, None)
        self.assertNotIn("templates", np_hc["orchestrator"])

    def test_redact_masks_key_and_bearer(self):
        secret = "sk-test-verysecretkey123456789"
        s = f"Authorization: Bearer {secret} failed for api_key={secret}"
        out = lc.redact(s, secret)
        self.assertNotIn(secret, out)
        self.assertIn("<REDACTED>", out)

    def test_assert_tui_rendered_logic(self):
        with tempfile.TemporaryDirectory() as root:
            params = {
                "orch_model": "k3-1-pro",
                "worker_model": "k3-2-flash",
                "session_model": "k3-256k",
                "orch_thinking": "xhigh",
                "worker_thinking": "xhigh",
            }
            with open(os.path.join(root, "run_params.json"), "w") as f:
                json.dump(params, f)
            stripped = (
                "▶ orchestrator (k3-1-pro) started\n"
                "▶ worker (k3-2-flash) started\n"
                "orchestrator: ... - (kimi-code) k3-1-pro • xhigh\n"
                "worker: ... - (kimi-code) k3-2-flash • xhigh\n"
            )
            with open(os.path.join(root, "pty.stripped.txt"), "w") as f:
                f.write(stripped)
            with open(os.path.join(root, "screen_final.txt"), "w") as f:
                f.write(stripped)
            args = type("A", (), {"root": root})()
            self.assertEqual(lc.cmd_assert_tui_rendered(args), 0)
            # Inject forbidden fallback session model start card -> must fail.
            with open(os.path.join(root, "pty.stripped.txt"), "w") as f:
                f.write(stripped + "\n▶ worker (k3-256k) started\n")
            self.assertEqual(lc.cmd_assert_tui_rendered(args), 1)


if __name__ == "__main__":
    unittest.main()
