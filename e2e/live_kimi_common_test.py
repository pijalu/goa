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

    def test_strip_ansi_handles_st_terminated_strings(self):
        s = "start\x1b_\x1b\\mid\x1b]8;;http://x\x1b\\link\x1b]8;;\x1b\\\x1b[31mred\x1b[0m"
        self.assertEqual(lc._strip_ansi_text(s), "startmidlinkred")

    def test_assert_tui_rendered_logic(self):
        with tempfile.TemporaryDirectory() as root:
            params = {
                "orch_model": "k3-1-pro",
                "worker_model": "k3-2-flash",
                "session_model": "k3-256k",
                "orch_thinking": "xhigh",
                "worker_thinking": "xhigh",
                "provider_id": "kimi-code",
            }
            with open(os.path.join(root, "run_params.json"), "w") as f:
                json.dump(params, f)

            def sync(rows, clear=True):
                prefix = "\x1b[?2026h\x1b[2J\x1b[H" if clear else "\x1b[?2026h"
                return (prefix + "\n\r".join(rows) + "\x1b[?2026l").encode("utf-8")

            def build_log(role_think="xhigh", foot_think="xhigh", include_footer=True):
                f1 = [
                    "▶ orchestrator (k3-1-pro) started",
                    "▶ worker (k3-2-flash) started",
                ]
                if include_footer:
                    f1 += [
                        f"Orchestrator: ↑1.0K ↓500 - (kimi-code) k3-1-pro • {foot_think}",
                        f"Worker: ↑1.5K ↓305 - (kimi-code) k3-2-flash • {foot_think}",
                    ]
                f1.append("(kimi-code) k3-256k")
                # Frame 2 does not clear the screen: thinking output pushes start
                # cards above the 50-row viewport, ending with run_finished banner.
                f2 = [f"thinking output line {i}" for i in range(55)]
                f2.append("orchestration kimi-tui-live finished")
                # Frame 3 is the post-run read-only template role detail overlay.
                f3 = [
                    "Template kimi-tui-live:",
                    "Role: orchestrator    kimi-code/k3-1-pro · xhigh · 1 tools",
                    f"Role: worker        kimi-code/k3-2-flash · {role_think} · 2 tools",
                    "(kimi-code) k3-256k",
                ]
                return sync(f1) + sync(f2, clear=False) + sync(f3)

            args = type("A", (), {"root": root})()
            good = build_log()
            with open(os.path.join(root, "pty.raw"), "wb") as f:
                f.write(good)
            self.assertEqual(lc.cmd_assert_tui_rendered(args), 0)
            with open(os.path.join(root, "tui_rendered_checks.json"), encoding="utf-8") as f:
                info = json.load(f)
            self.assertTrue(info["ok"])
            self.assertTrue(info["role_screen_snapshot_found"])
            self.assertTrue(all(info["snapshots_present"].values()))

            # Start cards must NOT be expected on the post-run roles screen.
            with open(os.path.join(root, "screen_template_roles.txt"), encoding="utf-8") as f:
                self.assertNotIn("started", f.read())

            # 1. Forbidden fallback session model start card -> must fail.
            with open(os.path.join(root, "pty.raw"), "wb") as f:
                f.write(good + b"\nworker (k3-256k) started\n")
            self.assertEqual(lc.cmd_assert_tui_rendered(args), 1)

            # 2. Downgraded thinking rendered on role row -> must fail.
            with open(os.path.join(root, "pty.raw"), "wb") as f:
                f.write(build_log(role_think="high"))
            self.assertEqual(lc.cmd_assert_tui_rendered(args), 1)

            # 3. Downgraded thinking in live footer -> must fail even if role rows ok.
            with open(os.path.join(root, "pty.raw"), "wb") as f:
                f.write(build_log(foot_think="high"))
            self.assertEqual(lc.cmd_assert_tui_rendered(args), 1)
            with open(os.path.join(root, "tui_rendered_checks.json"), encoding="utf-8") as f:
                info = json.load(f)
            self.assertFalse(info["vt_footer_worker_model_thinking"])
            self.assertTrue(info["vt_worker_role_model_thinking"])

            # 4. Missing live footer stats -> must fail (role rows do not substitute).
            with open(os.path.join(root, "pty.raw"), "wb") as f:
                f.write(build_log(include_footer=False))
            self.assertEqual(lc.cmd_assert_tui_rendered(args), 1)

if __name__ == "__main__":
    unittest.main()
