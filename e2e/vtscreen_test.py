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


if __name__ == "__main__":
    unittest.main()
