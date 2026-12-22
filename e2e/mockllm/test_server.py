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

    @staticmethod
    def _assistant_call(call_id, name, args):
        return {
            "role": "assistant",
            "tool_calls": [{
                "id": call_id,
                "type": "function",
                "function": {"name": name, "arguments": json.dumps(args)},
            }],
        }

    def test_tool_once_chains_two_calls_to_same_proxy_tool(self):
        # Both steps go through the outer `tool` proxy with different args:
        # step 1 search -> step 2 exec -> step 3 final reply.
        server.RULES = [
            {
                "match": "T5-MARK",
                "tool_once": True,
                "tool": {"id": "call_search", "name": "tool",
                         "args": {"operation": "search", "query": "select:generate_image"}},
            },
            {
                "match": "T5-MARK",
                "tool_once": True,
                "tool": {"id": "call_exec", "name": "tool",
                         "args": {"operation": "exec", "name": "generate_image",
                                  "args": {"prompt": "red square"}}},
            },
            {"match": "T5-MARK", "reply": "DONE"},
        ]
        msgs = [{"role": "user", "content": "T5-MARK go"}]
        r1 = server.pick_rule(msgs)
        self.assertEqual(r1["tool"]["args"]["operation"], "search")

        args1 = r1["tool"]["args"]
        msgs += [
            self._assistant_call("call_search", "tool", args1),
            {"role": "tool", "tool_call_id": "call_search", "content": "schema"},
        ]
        r2 = server.pick_rule(msgs)
        self.assertIsNotNone(r2)
        self.assertEqual(r2["tool"]["args"]["operation"], "exec",
                         "second tool_once step through the same proxy must fire after step 1")

        args2 = r2["tool"]["args"]
        msgs += [
            self._assistant_call("call_exec", "tool", args2),
            {"role": "tool", "tool_call_id": "call_exec", "content": "Saved: t5.png"},
        ]
        r3 = server.pick_rule(msgs)
        self.assertEqual(r3.get("reply"), "DONE")

    def test_tool_once_still_skips_repeated_identical_call(self):
        server.RULES = [
            {"match": "M", "tool_once": True, "tool": {"name": "bash", "args": {"command": "ls"}}},
            {"match": "M", "reply": "FINISHED"},
        ]
        msgs = [
            {"role": "user", "content": "M"},
            self._assistant_call("c1", "bash", {"command": "ls"}),
            {"role": "tool", "tool_call_id": "c1", "content": "file"},
        ]
        self.assertEqual(server.pick_rule(msgs).get("reply"), "FINISHED")

    def test_not_match_skips_rule_with_string_or_list(self):
        server.RULES = [
            {"match": "M", "not_match": "STOP1", "reply": "R1"},
            {"match": "M", "not_match": ["STOP2", "STOP3"], "reply": "R2"},
            {"match": "M", "reply": "R3"},
        ]
        self.assertEqual(server.pick_rule([{"role": "user", "content": "M go"}])["reply"], "R1")
        self.assertEqual(server.pick_rule([{"role": "user", "content": "M STOP1"}])["reply"], "R2")
        self.assertEqual(server.pick_rule([{"role": "user", "content": "M STOP1 STOP3"}])["reply"], "R3")

    def test_not_match_applies_to_context_and_lines_rules(self):
        server.RULES = [
            {"model": "m1", "not_match": "CTX_OFF", "reply": "CTX"},
            {"lines": ["ANCHOR"], "not_match": "LINES_OFF", "reply": "LINES"},
            {"model": "m1", "reply": "CTX_FALLBACK"},
        ]
        ctx_off = [{"role": "user", "content": "CTX_OFF"}]
        self.assertEqual(server.pick_rule(ctx_off, "m1", "")["reply"], "CTX_FALLBACK")
        lines_off = [{"role": "user", "content": "ANCHOR LINES_OFF"}]
        self.assertIsNone(server.pick_rule(lines_off, "other", ""))
        lines_on = [{"role": "user", "content": "ANCHOR"}]
        self.assertEqual(server.pick_rule(lines_on, "other", "")["reply"], "LINES")

    def _post_nonstream(self, payload):
        body = json.dumps(payload).encode("utf-8")
        handler = server.Handler.__new__(server.Handler)
        handler.path = "/v1/chat/completions"
        handler.headers = {"Content-Length": str(len(body))}
        import io
        handler.rfile = io.BytesIO(body)
        written = []
        handler.wfile = type("W", (), {"write": lambda self, b: written.append(b), "flush": lambda self: None})()
        handler.send_response = lambda code: None
        handler.send_header = lambda k, v: None
        handler.end_headers = lambda: None
        handler.do_POST()
        return json.loads(b"".join(written).decode("utf-8"))

    def test_user_text_handles_cache_control_content_parts(self):
        server.RULES = [{"match": "T1_CODER_TASK", "reply": "MATCHED"}]
        msgs = [{"role": "user", "content": [
            {"type": "text", "text": "Do the task: T1_CODER_TASK",
             "cache_control": {"type": "ephemeral"}},
        ]}]
        self.assertIn("T1_CODER_TASK", server.user_text(msgs))
        rule = server.pick_rule(msgs, "google/gemma-4-e4b", "")
        self.assertIsNotNone(rule, "user content-part lists (cache_control breakpoints) must match rules")
        self.assertEqual(rule["reply"], "MATCHED")

    def test_fallback_post_handles_list_system_and_user_content(self):
        server.RULES = []
        resp = self._post_nonstream({
            "model": "m", "stream": False,
            "messages": [
                {"role": "system", "content": [{"type": "text", "text": "You are a coder"}]},
                {"role": "user", "content": [{"type": "text", "text": "hello"}]},
            ],
        })
        self.assertEqual(resp["choices"][0]["message"]["content"], server.FILLER)

        summary = self._post_nonstream({
            "model": "m", "stream": False,
            "messages": [
                {"role": "system", "content": [{"type": "text", "text": "Summarize the history"}]},
                {"role": "user", "content": "prior text"},
            ],
        })
        self.assertEqual(summary["choices"][0]["message"]["content"], server.SUMMARY)

    def test_stream_chunk_delay_sleeps_between_events_only(self):
        handler = server.Handler.__new__(server.Handler)
        handler.wfile = type("W", (), {"write": lambda self, b: None, "flush": lambda self: None})()
        sleeps = []
        orig_sleep = server.time.sleep
        orig_delay = getattr(server, "STREAM_CHUNK_DELAY_MS", None)
        try:
            server.time.sleep = lambda s: sleeps.append(s)
            if orig_delay is None:
                self.fail("server.STREAM_CHUNK_DELAY_MS not defined")
            server.STREAM_CHUNK_DELAY_MS = 40
            events = [{"n": 1}, {"n": 2}, {"n": 3}]
            handler._stream(events, {"prompt_tokens": 1}, "mock")
            self.assertEqual(sleeps, [0.04, 0.04])

            sleeps.clear()
            server.STREAM_CHUNK_DELAY_MS = 0
            handler._stream(events, {"prompt_tokens": 1}, "mock")
            self.assertEqual(sleeps, [])
        finally:
            server.time.sleep = orig_sleep
            if orig_delay is not None:
                server.STREAM_CHUNK_DELAY_MS = orig_delay


if __name__ == "__main__":
    unittest.main()
