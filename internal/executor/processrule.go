package executor

// This file holds only text that names the tools it forbids:
// scripts/check-signals.py allows it by name.

// ProcessRule is the line a brief turn carries for every executor: other
// agents' processes run on the same machine, so a stop by name or pattern
// can end their work.
const ProcessRule = "Other agents run on this machine. End only processes you started (your own process group or a pid you recorded). Never use pkill or killall, and never kill processes by name or pattern."
