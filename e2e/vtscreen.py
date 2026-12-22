#!/usr/bin/env python3
"""Minimal VT100/ANSI screen emulator (stdlib only) for ptydrive raw captures.

Goa's TUI renders differentially with CSI cursor positioning, so concatenating
ANSI-stripped bytes scrambles fragments from different rows. This reconstructs
the actual (cols x rows) character grid and supports snapshots at offsets.
"""
import re
import sys

CSI_RE = re.compile(r"\x1b\[([0-9;?<>=!]*)([a-zA-Z])")
OSC_RE = re.compile(r"\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)")
APC_RE = re.compile(r"\x1b_[^\x07\x1b]*(?:\x07|\x1b\\)")
OTHER_ESC_RE = re.compile(r"\x1b[()][0-9A-Z]|\x1b[=>]")


class Screen:
    def __init__(self, cols=200, rows=50):
        self.cols = cols
        self.rows = rows
        self.grid = [[" "] * cols for _ in range(rows)]
        self.r = 0
        self.c = 0

    def clear(self):
        self.grid = [[" "] * self.cols for _ in range(self.rows)]

    def _scroll_up(self):
        self.grid.pop(0)
        self.grid.append([" "] * self.cols)

    def putc(self, ch):
        if self.c >= self.cols:
            self.c = 0
            self.r += 1
            if self.r >= self.rows:
                self._scroll_up()
                self.r = self.rows - 1
        if self.r < 0:
            self.r = 0
        self.grid[self.r][self.c] = ch
        self.c += 1

    def csi(self, params, cmd):
        clean = params.lstrip("?<>=!")
        nums = []
        for p in clean.split(";"):
            try:
                nums.append(int(p) if p else 0)
            except ValueError:
                nums.append(0)
        n = nums[0] if nums and nums[0] else 1
        if cmd in ("H", "f"):
            row = (nums[0] if len(nums) >= 1 and nums[0] else 1) - 1
            col = (nums[1] if len(nums) >= 2 and nums[1] else 1) - 1
            self.r = max(0, min(self.rows - 1, row))
            self.c = max(0, min(self.cols - 1, col))
        elif cmd == "A":
            self.r = max(0, self.r - n)
        elif cmd == "B":
            self.r = min(self.rows - 1, self.r + n)
        elif cmd == "C":
            self.c = min(self.cols - 1, self.c + n)
        elif cmd == "D":
            self.c = max(0, self.c - n)
        elif cmd == "G":
            self.c = max(0, min(self.cols - 1, n - 1))
        elif cmd == "d":
            self.r = max(0, min(self.rows - 1, n - 1))
        elif cmd == "K":
            mode = nums[0] if nums else 0
            if mode == 0:
                for x in range(self.c, self.cols):
                    self.grid[self.r][x] = " "
            elif mode == 2:
                self.grid[self.r] = [" "] * self.cols
        elif cmd == "J":
            mode = nums[0] if nums else 0
            if mode == 2:
                self.clear()
            elif mode == 0:
                for x in range(self.c, self.cols):
                    self.grid[self.r][x] = " "
                for rr in range(self.r + 1, self.rows):
                    self.grid[rr] = [" "] * self.cols

    def feed(self, text):
        i = 0
        n = len(text)
        while i < n:
            ch = text[i]
            if ch == "\x1b":
                m = CSI_RE.match(text, i)
                if m:
                    self.csi(m.group(1), m.group(2))
                    i = m.end()
                    continue
                m = OSC_RE.match(text, i) or APC_RE.match(text, i) or OTHER_ESC_RE.match(text, i)
                if m:
                    i = m.end()
                    continue
                i += 2
                continue
            if ch == "\r":
                self.c = 0
            elif ch == "\n":
                self.r += 1
                if self.r >= self.rows:
                    self._scroll_up()
                    self.r = self.rows - 1
            elif ch == "\b":
                self.c = max(0, self.c - 1)
            elif ch >= " ":
                self.putc(ch)
            i += 1

    def text(self):
        return "\n".join("".join(row).rstrip() for row in self.grid)


def render_file(path, cols=200, rows=50):
    scr = Screen(cols, rows)
    with open(path, "rb") as f:
        scr.feed(f.read().decode("utf-8", "replace"))
    return scr.text()


if __name__ == "__main__":
    print(render_file(sys.argv[1], int(sys.argv[2]) if len(sys.argv) > 2 else 200,
                      int(sys.argv[3]) if len(sys.argv) > 3 else 50))
