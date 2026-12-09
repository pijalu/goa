<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

Run commands on a remote host over a REUSED SSH session.

A session is one authenticated connection carrying one interactive shell on a
pty. The first call pays for the connection — and for whatever interactive gate
the host imposes — and every later call rides the same shell. Sessions live in
memory only: they are never persisted, they do not survive goa exiting, and
`StopAll` (the host's shutdown hook) closes them all.

Actions:
  run       (default) execute `command` on the host's session
  connect   establish the session without running a command, so the login cost
            is paid before the first real command
  sessions  list configured hosts and which of them have a live session
  close     end one host's session

Parameters:
  action     run | connect | sessions | close   (default run)
  host_id    Host ID from the ssh hosts configuration
  command    Remote command (required for action=run)
  workdir    Remote working directory for this command ONLY (confined to a
             subshell, so it cannot leak into the next command)
  timeout    Seconds for the command (default 60). A timeout closes the session
             because the shell's stream can no longer be trusted to be
             synchronized; the next call reconnects.
  init       Login recipe used only when this call has to CONNECT: a list of
             expect/send steps that drives the host's gate to a shell.

Init steps (`{expect, send, timeout, optional}`):
  expect    Regular expression to wait for in the session output
  send      Bytes sent once it matches. `${password}`, `${user}`, `${host}` and
            `${port}` are substituted; `\n`, `\r`, `\t` are escapes.
  timeout   Seconds to wait for `expect` (default from config, else 30)
  optional  Continue when `expect` never appears (a stale optional step does not
            fail the connect)

Behaviour:
  - One shell per host, commands serialized: two commands never interleave.
  - Output is attributed to its command by markers containing a per-session
    nonce; the marker text never appears contiguously in the bytes sent, so a
    pty that echoes input cannot fake a boundary.
  - Exit status comes from the remote shell (`$?`), not from ssh.
  - A failed exchange (timeout, closed channel) drops the session; the next call
    reconnects and re-runs the recipe.

Authentication and secrets:
  - key_file, ssh-agent (agent_auth), or a password.
  - The password is NEVER a tool parameter. It comes from `password_env` (an
    environment variable name) or `password_command` (a command that prints it,
    e.g. a keychain lookup) in the host configuration.
  - The value is read when the session connects, held in that session's memory,
    and redacted from everything the model sees: command output, error text and
    even the echoed command header. Writing a password in `command` shows `***`.

Host verification:
  - `host_key_policy: strict` (default) requires a matching known_hosts entry.
  - `accept-new` records an unknown key once and still rejects a CHANGED one.
  - `insecure` disables verification and must be configured explicitly.

Example:
  {"action": "run", "host_id": "server1", "command": "systemctl status app"}

  {"action": "connect", "host_id": "gateway",
   "init": [{"expect": "Press ENTER", "send": "\n"},
            {"expect": "Continuing in \\d+ sec", "optional": true},
            {"expect": "Continuing in 1 sec", "timeout": 100}]}

  {"action": "sessions"}
  {"action": "close", "host_id": "server1"}
