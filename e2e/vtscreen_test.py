#!/usr/bin/env python3
import unittest

import vtscreen


class VtScreenTests(unittest.TestCase):
    def test_cursor_position_diff_fragments_land_on_right_rows(self):
        scr = vtscreen.Screen(cols=40, rows=5)
        scr.feed("row0")
        scr.feed("\x1b[3;1Hfooter left")
        scr.feed("\x1b[3;30HMODEL")
        scr.feed("\x1b[1;1Hchanged")
        txt = scr.text()
        lines = txt.split("\n")
        self.assertTrue(lines[0].startswith("changed"))
        self.assertIn("footer left", lines[2])
        self.assertIn("MODEL", lines[2])
        self.assertTrue(lines[2].endswith("MODEL"))

    def test_osc_apc_and_kitty_sequences_ignored(self):
        scr = vtscreen.Screen(cols=20, rows=3)
        scr.feed("\x1b_pi:c\x07hello\x1b[<u\x1b]0;title\x07 world")
        self.assertEqual(scr.text().split("\n")[0], "hello world")

    def test_decstbm_region_scroll_preserves_chrome_and_cursor(self):
        scr = vtscreen.Screen(cols=60, rows=50)
        for r in range(44, 50):
            scr.feed(f"\x1b[{r + 1};1Hchrome-row-{r}")
        scr.feed("\x1b[46;1H----| Max loop iterations |----")
        border_before = "".join(scr.grid[45])

        scr.feed("\x1b[1;44r")
        self.assertEqual((scr.r, scr.c), (0, 0), "DECSTBM must home the cursor per DEC spec")
        scr.feed("\x1b[44;1H")
        for i in range(80):
            scr.feed(f"\n\r\x1b[2Kchat-line-{i}")
            self.assertLessEqual(scr.r, 43, "cursor must not cross bottom scroll margin")

        self.assertEqual(scr.r, 43, "cursor must stay on bottom margin row (row 44 1-indexed)")
        self.assertEqual("".join(scr.grid[45]), border_before)
        for r in range(44, 50):
            expected = "----| Max loop iterations |----" if r == 45 else f"chrome-row-{r}"
            self.assertEqual("".join(scr.grid[r]).rstrip(), expected, f"row {r} must not scroll")

        scr.feed("\x1b[r")
        self.assertEqual((scr.r, scr.c), (0, 0))
        scr.feed("\x1b[50;1H\n")
        self.assertEqual(scr.r, 49, "after DECSTBM reset full screen must scroll")

    def test_decstbm_partial_params_and_invalid_order(self):
        scr = vtscreen.Screen(cols=20, rows=10)
        scr.feed("\x1b[6;10Hignored")
        scr.feed("\x1b[3;6r")
        self.assertEqual((scr.top, scr.bot, scr.r, scr.c), (2, 5, 0, 0))
        scr.feed("\x1b[3;1H")
        scr.feed("\n" * 5)
        self.assertEqual(scr.r, 5, "inside-region LF stops and scrolls at bottom margin")
        scr.feed("\x1b[8;1H")
        scr.feed("\n" * 5)
        self.assertEqual(scr.r, 9, "below-region LF advances without scrolling, clamped to screen bottom")
        scr.feed("\x1b[;r")
        self.assertEqual((scr.top, scr.bot), (0, 9))

    def test_csi_scroll_up_down_respects_margins(self):
        scr = vtscreen.Screen(cols=20, rows=6)
        for i in range(6):
            scr.feed(f"\x1b[{i + 1};1HR{i}")
        scr.feed("\x1b[2;4r")
        scr.feed("\x1b[2S")
        lines = scr.text().split("\n")
        self.assertEqual(lines[0], "R0")
        self.assertEqual(lines[1], "R3")
        self.assertEqual(lines[2], "")
        self.assertEqual(lines[3], "")
        self.assertEqual(lines[4], "R4")
        scr.feed("\x1b[1T")
        lines = scr.text().split("\n")
        self.assertEqual(lines[0], "R0")
        self.assertEqual(lines[1], "")
        self.assertEqual(lines[2], "R3")

    def test_wide_and_combining_characters_advance_by_display_width(self):
        scr = vtscreen.Screen(cols=20, rows=3)
        scr.feed("⚡CMax")
        self.assertEqual(scr.grid[0][0], "⚡")
        self.assertEqual(scr.grid[0][1], " ")
        self.assertEqual(scr.grid[0][2], "C")
        self.assertEqual(scr.grid[0][3], "M")
        self.assertEqual(scr.grid[0][4], "a")
        self.assertEqual(scr.grid[0][5], "x")
        self.assertEqual(scr.c, 6)

        scr.feed("\x1b[2;1H───日")
        self.assertEqual(scr.grid[1][0], "─")
        self.assertEqual(scr.grid[1][2], "─")
        self.assertEqual(scr.grid[1][3], "日")
        self.assertEqual(scr.c, 5)

        scr.feed("\x1b[3;1He\u0301x")
        self.assertEqual(scr.grid[2][0], "e\u0301")
        self.assertEqual(scr.grid[2][1], "x")
        self.assertEqual(scr.c, 2)

    def test_deferred_wrap_defers_scroll_until_next_printable(self):
        scr = vtscreen.Screen(cols=10, rows=6)
        scr.feed("\x1b[1;4r")
        scr.feed("\x1b[4;1H")
        scr.feed("0123456789")
        self.assertEqual(scr.r, 3, "filling last column must defer wrap")
        scr.feed("\x1b[1;1HNEW")
        self.assertEqual(scr.text().split("\n")[3], "0123456789",
                         "cursor move after full-width line must not scroll region")
        scr.feed("\x1b[4;1H")
        scr.feed("0123456789")
        scr.feed("X")
        lines = scr.text().split("\n")
        self.assertEqual(lines[3], "X", "next printable after full-width line wraps inside region")


if __name__ == "__main__":
    unittest.main()
