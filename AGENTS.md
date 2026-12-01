# Repository guidance

For changes to log viewing, peek, paging, ANSI rendering, process switching,
or temporary Enter/clear state, read [the peek performance report](performance/peek.md)
before implementation and validation. Preserve its behavioral invariants and
use its documented benchmark command and fixture descriptions to compare median
latency and allocations against a like-for-like baseline. Investigate persistent
regressions, especially scaling with markers outside the visible page. Record
new dated results and environment details without overwriting old baselines
when measuring a performance-relevant change. Treat reported numbers as
microbenchmarks, not as terminal latency or resident-memory measurements.

Run full test suites sequentially: separate pcx test processes can identify each
other's commands as external processes and interfere. Confirm real terminal and
multiplexer behavior separately when changing shortcut handling or pane routing;
Command+K may be intercepted by the macOS terminal before pcx receives it.
