#!/usr/bin/env python3
"""Unit tests proving verify_run.py rejects each §13.3 failure mode."""

import argparse
import copy
import json
import os
import tempfile
import unittest

import verify_run


def base_args():
    return argparse.Namespace(
        objective="Create the artifact",
        template="kimi-live",
        topology="hub",
        provider="kimi-code",
        orch_model="k3-1-pro",
        orch_thinking="xhigh",
        worker_model="k3-2-flash",
        worker_thinking="xhigh",
        forbid_model=["k3-256k"],
        expect_bytes=b"KIMI_TEMPLATE_OK_abc123",
    )


def base_events():
    return [
        {
            "type": "run_started",
            "run_id": "r1",
            "payload": {
                "objective": "Create the artifact",
                "template": "kimi-live",
                "config_source": "template",
                "topology": "hub",
                "snapshot_version": 1,
                "config_digest": "a" * 64,
                "resolved_config": {
                    "roles": {
                        "orchestrator": {"model": "k3-1-pro", "provider": "kimi-code", "thinking_level": "xhigh"},
                        "worker": {"model": "k3-2-flash", "provider": "kimi-code", "thinking_level": "xhigh"},
                    }
                },
            },
        },
        {"type": "agent_started", "role": "orchestrator", "model": "k3-1-pro",
         "payload": {"provider": "kimi-code", "thinking": "xhigh"}},
        {"type": "agent_tool_call", "role": "orchestrator",
         "payload": {"tool": "delegate", "call_id": "c1", "is_delta": False,
                     "input": json.dumps({"role": "worker", "task": "write file"})}},
        {"type": "agent_started", "role": "worker", "model": "k3-2-flash",
         "payload": {"provider": "kimi-code", "thinking": "xhigh"}},
        {"type": "agent_tool_result", "role": "orchestrator",
         "payload": {"call_id": "c1", "ok": True, "text": "delegated"}},
        {"type": "agent_tool_call", "role": "worker",
         "payload": {"tool": "write", "call_id": "c2", "is_delta": False,
                     "input": json.dumps({"path": "out.txt", "content": "KIMI_TEMPLATE_OK_abc123"})}},
        {"type": "agent_tool_result", "role": "worker",
         "payload": {"call_id": "c2", "ok": True, "text": "written"}},
        {"type": "agent_finished", "role": "worker", "payload": {"outcome": "ok", "text": "done"}},
        {"type": "agent_finished", "role": "orchestrator", "payload": {"outcome": "ok", "text": "synthesis"}},
        {"type": "run_finished", "payload": {"ok": True}},
    ]


class VerifyRunTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.artifact = os.path.join(self.tmp.name, "artifact.txt")
        with open(self.artifact, "wb") as f:
            f.write(base_args().expect_bytes)

    def check(self, events, args=None):
        return verify_run.verify_run(events, args or base_args(), self.artifact)

    def assertRejected(self, events, args=None):
        with self.assertRaises(verify_run.VerifyError):
            self.check(events, args)

    def test_valid_run_passes(self):
        rep = self.check(base_events())
        self.assertTrue(rep["run_finished_ok"])
        self.assertEqual(rep["artifact_bytes"], len(base_args().expect_bytes))

    def test_rejects_fallback_to_session_model(self):
        ev = base_events()
        for e in ev:
            if e["type"] == "agent_started" and e["role"] == "worker":
                e["model"] = "k3-256k"
        self.assertRejected(ev)

    def test_rejects_wrong_thinking_level(self):
        ev = base_events()
        for e in ev:
            if e["type"] == "agent_started" and e["role"] == "orchestrator":
                e["payload"]["thinking"] = "high"
        self.assertRejected(ev)

    def test_rejects_two_delegate_calls(self):
        ev = base_events()
        extra = copy.deepcopy(ev[2])
        extra["payload"]["call_id"] = "c1b"
        ev.insert(3, extra)
        self.assertRejected(ev)

    def test_rejects_delegate_without_matching_result(self):
        ev = [e for e in base_events()
              if not (e["type"] == "agent_tool_result" and e["payload"]["call_id"] == "c1")]
        self.assertRejected(ev)

    def test_rejects_delegate_failed_result(self):
        ev = base_events()
        for e in ev:
            if e["type"] == "agent_tool_result" and e["payload"]["call_id"] == "c1":
                e["payload"]["ok"] = False
        self.assertRejected(ev)

    def test_rejects_crashed_agent_even_with_run_finished(self):
        ev = base_events()
        ev.insert(7, {"type": "agent_finished", "role": "worker", "payload": {"outcome": "crashed"}})
        self.assertRejected(ev)

    def test_rejects_trailing_newline_in_artifact(self):
        with open(self.artifact, "wb") as f:
            f.write(base_args().expect_bytes + b"\n")
        self.assertRejected(base_events())

    def test_rejects_uncompleted_worker_write(self):
        ev = [e for e in base_events()
              if not (e["type"] == "agent_tool_result" and e["payload"]["call_id"] == "c2")]
        self.assertRejected(ev)


if __name__ == "__main__":
    unittest.main()
