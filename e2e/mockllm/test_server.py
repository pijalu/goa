#!/usr/bin/env python3
"""Stdlib unit tests for e2e/mockllm/server.py scripted mode.

Run: python3 -m unittest discover -s e2e/mockllm -p 'test_*.py'
"""
import json
import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import server


class ScriptedModeTests(unittest.TestCase):
    def setUp(self):
        self._orig_rules = list(server.RULES)
        server.RULES = [
            {"model": "mock-orch", "match": "Specialist outputs:", "reply": "SYNTH_OK"},
            {
                "model": "mock-orch",
                "tool": {"id": "call_orch_1", "name": "delegate", "args": {"role": "worker", "task": "t"}},
                "after_tool": "INNER_DONE",
            },
            {
                "model": "mock-work",
                "tool": {"id": "call_work_1", "name": "write", "args": {"path": "a.txt", "content": "BODY\n"}},
                "after_tool": "WORK_DONE",
            },
        ]

    def tearDown(self):
        server.RULES = self._orig_rules

    def test_pick_rule_prioritizes_match_then_model_context(self):
        r1 = server.pick_rule([{"role": "user", "content": "hello"}], "mock-orch", "")
        self.assertEqual(r1["tool"]["name"], "delegate")
        r2 = server.pick_rule([{"role": "user", "content": "Specialist outputs:\nfoo"}], "mock-orch", "")
        self.assertEqual(r2["reply"], "SYNTH_OK")
        r3 = server.pick_rule([{"role": "user", "content": "task"}], "mock-work", "")
        self.assertEqual(r3["tool"]["name"], "write")
        self.assertIsNone(server.pick_rule([{"role": "user", "content": "task"}], "other-model", ""))

    def test_sse_stream_text_and_tool_frames_non_empty(self):
        # Exhaustion regression: _respond_scripted must materialize SSE events
        # before passing them to _stream (iterating a generator twice drops all).
        handler = server.Handler.__new__(server.Handler)
        written = []
        handler.wfile = type("W", (), {"write": lambda self, b: written.append(b), "flush": lambda self: None})()
        sent_headers = []
        handler.send_response = lambda code: sent_headers.append(code)
        handler.send_header = lambda k, v: None
        handler.end_headers = lambda: None

        rule = server.RULES[0]
        handler._respond_scripted(rule, [{"role": "user", "content": "Specialist outputs:"}], {"model": "mock-orch", "stream": True})
        blob = b"".join(written).decode("utf-8")
        frames = [line[len("data: "):] for line in blob.split("\n") if line.startswith("data: ") and line != "data: [DONE]"]
        texts = []
        for f in frames:
            obj = json.loads(f)
            for ch in obj.get("choices") or []:
                c = (ch.get("delta") or {}).get("content")
                if c:
                    texts.append(c)
                self.assertEqual(obj.get("model"), "mock-orch")
        self.assertEqual("".join(texts), "SYNTH_OK")

    def test_tool_call_id_default_and_explicit(self):
        self.assertEqual(server.tool_call_id(server.RULES[1]), "call_orch_1")
        self.assertEqual(server.tool_call_id({"tool": {"name": "x"}}), "call_mock_1")


if __name__ == "__main__":
    unittest.main()
