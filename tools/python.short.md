<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

Execute Python code in an embedded gpython interpreter. Standard file API (os.walk/os.stat/os.path/open) is jail-confined to the project when the jail is enabled (tools.python.jail, default on in solo autonomy); with the jail off, absolute paths reach the whole filesystem.
