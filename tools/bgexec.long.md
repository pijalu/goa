<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

Manage long-running background processes.

Actions:
    start   Start a new background process
    status  Check process status (running/exited)
    read    Read recent output from stdout/stderr
    write   Write input to process stdin
    stop    Terminate a process (SIGTERM → SIGKILL)
    list    List all active processes

Output is buffered in a 10,000-line ring buffer per stream.

Completion notifications (start with "notify": true): when the process
exits on its own you are told — a "[bg_exec] Background process proc-N
exited …" system message arrives at your next step if you are still
working, or starts a new turn if you are idle. Use it for builds, tests,
deploys: start the process, keep doing other work, and act on the
notification instead of polling status or sleeping in bash. The
notification carries the exit code, duration and how to read the output;
it never includes the output itself. Not delivered when the process is
stopped (stop, goa shutdown) or when it outlives a goa restart.
