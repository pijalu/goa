#!/usr/bin/env python3
"""Shared headless agent-browser driver for Goa WebUI e2e scripts.

Drives ONLY the page's own key vocabulary (`agent-browser press` via `batch`)
and DOM reads (`agent-browser eval`). Never runs headed Chromium, never touches
browser clipboard shortcuts, and never closes another session.
"""

import json
import os
import re
import subprocess
import time


SPECIAL_KEYS = {
    "Enter", "Escape", "ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight",
    "Backspace", "Tab", "Control+c",
}


class DriverError(Exception):
    pass


def sel(label):
    """Regex matching selector cursor row '› <label>' or '› ✓ <label>'."""
    return r"› (?:✓ )?" + re.escape(label)


def flat(s, limit=300):
    s = re.sub(r"\s+", " ", str(s)).strip()
    return s[:limit]


class WebUIDriver:
    def __init__(self, ab_bin, session, evidence_dir, cdp_prep_bin=None):
        self.ab_bin = ab_bin
        self.session = session
        self.evidence_dir = evidence_dir
        self.shot_dir = os.path.join(evidence_dir, "shots")
        os.makedirs(self.shot_dir, exist_ok=True)
        self.results_tsv = os.path.join(evidence_dir, "results.tsv")
        if not os.path.exists(self.results_tsv):
            with open(self.results_tsv, "w", encoding="utf-8") as f:
                f.write("scenario\tassertion\tstatus\tdetail\n")
        self.scenario = "setup"
        self.cdp_prep_bin = cdp_prep_bin
        self._step_seq = 0
        self._last_state = {}

    # ------------------------------------------------------------------ I/O
    def record(self, assertion, status, detail=""):
        with open(self.results_tsv, "a", encoding="utf-8") as f:
            f.write(f"{self.scenario}\t{assertion}\t{status}\t{flat(detail, 500)}\n")
        print(f"{status} [{self.scenario}] {assertion} :: {flat(detail, 160)}", flush=True)

    def pass_(self, assertion, detail=""):
        self.record(assertion, "PASS", detail)

    def fail(self, assertion, detail=""):
        self.record(assertion, "FAIL", detail)
        raise DriverError(f"[{self.scenario}] {assertion}: {detail}")

    def check(self, assertion, cond, detail=""):
        if cond:
            self.pass_(assertion, detail)
        else:
            self.fail(assertion, detail or f"assertion {assertion} failed")

    def ab(self, args, inp=None, timeout=45):
        env = dict(os.environ)
        env["AGENT_BROWSER_SESSION"] = self.session
        p = subprocess.run(
            [self.ab_bin] + list(args),
            input=None if inp is None else inp.encode("utf-8"),
            capture_output=True,
            timeout=timeout,
            env=env,
        )
        out = p.stdout.decode("utf-8", "replace").strip()
        err = p.stderr.decode("utf-8", "replace").strip()
        return p.returncode, out, err

    def eval_js(self, expr):
        rc, out, err = self.ab(["eval", "JSON.stringify(" + expr + ")"])
        if rc != 0:
            raise DriverError(f"eval rc={rc}: {err or out}")
        if out == "" or out == "undefined":
            return None
        inner = json.loads(out)
        if inner is None:
            return None
        return json.loads(inner)

    # ------------------------------------------------------------- inspection
    def page_state(self):
        expr = r"""(function(){
            var rows = document.getElementById('rows');
            var grid = '';
            if (rows) {
                var a = [];
                for (var i = 0; i < rows.children.length; i++) a.push(rows.children[i].textContent || '');
                grid = a.join('\n');
            } else {
                var g = document.getElementById('grid');
                grid = g ? (g.innerText || g.textContent || '') : '';
            }
            var bl = document.getElementById('blocks');
            var bp = [];
            if (bl) {
                for (var j = 0; j < bl.children.length; j++) {
                    bp.push(bl.children[j].innerText || bl.children[j].textContent || '');
                }
            }
            var sc = document.getElementById('screen');
            var st = document.getElementById('status');
            var isOverlay = sc ? sc.classList.contains('overlay-mode') : false;
            var chrome = parseInt(getComputedStyle(document.documentElement).getPropertyValue('--chrome') || '0', 10);
            var visible = a;
            if (!isOverlay && document.body && document.body.dataset.plane === 'blocks' && chrome > 0) {
                visible = a.slice(Math.max(0, a.length - chrome));
            }
            return {
                grid: visible.join('\n'),
                all_rows: a.join('\n'),
                blocks: bp.join('\n'),
                overlay: isOverlay,
                state: st ? (st.dataset.state || '') : '',
                plane: document.body ? (document.body.dataset.plane || '') : ''
            };
        })()"""
        st = self.eval_js(expr) or {}
        st["transcript"] = (st.get("blocks") or "") + "\n" + (st.get("grid") or "")
        self._last_state = st
        return st

    def wait_for(self, pattern, timeout=25, target="grid", desc=None, flags=0):
        assertion = desc or f"wait:{flat(pattern, 60)}"
        deadline = time.monotonic() + timeout
        last_text = ""
        while True:
            try:
                st = self.page_state()
            except Exception as exc:  # transient page reload/transport hiccup
                st = None
                last_text = f"page_state error: {exc}"
            if st is not None:
                text = st.get(target) or ""
                last_text = text
                m = re.search(pattern, text, flags)
                if m:
                    snippet = m.group(0)
                    self.pass_(assertion, snippet)
                    return st, m
            if time.monotonic() >= deadline:
                self._save_debug("timeout")
                self.fail(assertion, f"timeout after {timeout}s matching {pattern!r}; tail={flat(last_text[-600:], 500)}")
            time.sleep(0.35)

    def _save_debug(self, tag):
        self._step_seq += 1
        base = f"debug_{self._step_seq:02d}_{tag}"
        try:
            st = self.page_state()
            with open(os.path.join(self.evidence_dir, base + "_state.json"), "w", encoding="utf-8") as f:
                json.dump(st, f, indent=2)
        except Exception:
            pass
        try:
            self.screenshot(base, check=False)
        except Exception:
            pass

    def screenshot(self, name, check=True):
        path = os.path.join(self.shot_dir, name + ".png")
        rc, out, err = self.ab(["screenshot", path])
        ok = rc == 0 and os.path.isfile(path) and os.path.getsize(path) > 5000
        if check:
            self.check(f"screenshot_{name}", ok, f"{path} ({os.path.getsize(path) if os.path.exists(path) else 0} bytes)")
        return path

    def bring_to_front(self, page_url, permissions=""):
        if not self.cdp_prep_bin:
            return {}
        rc, out, err = self.ab(["get", "cdp-url"])
        if rc != 0 or not out:
            self.fail("cdp_get_url", f"rc={rc} err={err}")
        ws_url = out.strip().strip('"')
        args = [self.cdp_prep_bin, "--ws", ws_url, "--url", page_url]
        if permissions:
            args += ["--permissions", permissions]
        p = subprocess.run(args, capture_output=True, timeout=25)
        if p.returncode != 0:
            self.fail("cdp_prepare", p.stderr.decode("utf-8", "replace")[:300])
        info = json.loads(p.stdout.decode("utf-8"))
        self.pass_("cdp_bring_to_front_focus_emulation", json.dumps(info, sort_keys=True))
        return info

    def focus_grid(self):
        self.ab(["click", "#grid"])
        self.eval_js("(function(){var g=document.getElementById('grid'); if(g && g.focus) g.focus(); return true;})()")

    def scroll_bottom(self):
        self.eval_js("(function(){var s=document.getElementById('screen'); if(s) s.scrollTop=s.scrollHeight; return true;})()")

    # ------------------------------------------------------------------ input
    def key_batch(self, keys):
        cmds = []
        for k in keys:
            if k in SPECIAL_KEYS or len(k) == 1:
                cmds.append(["press", k])
            else:
                raise ValueError(f"unsupported key token {k!r}")
        if not cmds:
            return
        rc, out, err = self.ab(["batch", "--bail"], inp=json.dumps(cmds), timeout=60)
        if rc != 0:
            raise DriverError(f"key batch failed rc={rc}: {err or out}")

    def type_text(self, s):
        self.key_batch(list(s))

    def press_key(self, k):
        self.key_batch([k])

    def submit_command(self, text):
        self.type_text(text)
        self.wait_for(re.escape(text[-min(len(text), 20):]), timeout=10, target="grid",
                      desc=f"editor_echo_{flat(text, 24)}")
        self.press_key("Enter")

    def type_filter_and_pick(self, filter_text, expected_label=None, timeout=20):
        if filter_text:
            self.type_text(filter_text)
            label = expected_label or filter_text
            self.wait_for(sel(label), timeout=timeout, target="grid", desc=f"filter_sel_{flat(label, 30)}")
        self.press_key("Enter")
