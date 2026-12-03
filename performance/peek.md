# Peek performance report

This report tracks the log viewer's page rendering, reopening, process
switching, and temporary Enter/clear display state. The benchmarks live in
`logview_bench_test.go`. Results are microbenchmarks, not end-to-end interactive
latency or process peak memory measurements. The `B/op` numbers measure Go heap
allocations per operation, not resident memory or the size of the log file.

## How to compare

Run correctness tests and benchmarks sequentially: pcx intentionally detects
processes across sessions, so simultaneous full test suites can interfere.
Run benchmarks on the same machine, Go version and CPU setting as the reference
when possible, with similar system load. Disk caching and load affect open,
switch, and clear timings. Do not compare results across operating systems or
machines as a regression without re-establishing a local baseline.

```sh
go test ./...
go test -run '^$' -bench '^BenchmarkLogView' -benchmem -benchtime=500ms -count=3 -cpu=1
```

Compare the median `ns/op`, `B/op`, and `allocs/op` for each benchmark. Repeat
measurements when a median changes by roughly 20% or more, and investigate
consistent changes in context; this is a review signal, not an automated pass/fail
threshold. Compare the same benchmark names and fixture sizes, and record any
intentional changes to the workload, Go version, hardware, or methodology. Keep
raw `go test` output under `performance/results/` with a date and platform in
its filename, and add a dated summary here. For rigorous comparisons, collect
several runs of both revisions under the same conditions and use `benchstat`
if available. Do not overwrite historical baselines.

These benchmarks cover:

- **Render:** render 40 visible colored lines, including ANSI filtering and width clipping.
- **Open:** read the last page of a 100,000-line, 8,300,000-byte log into a fresh viewer.
- **Switch:** alternate between two log files while retaining temporary state for one of them; each operation switches once.
- **Clear:** apply Ctrl+L to an independently reset model of the large log.
- **Enter:** add one temporary line to an independently reset model of the large log.
- **RepeatedClear:** repeatedly clear an already-cleared view without new output.
- **DecorateMarkers:** decorate a 128-line page when 0, 100, or 10,000 markers fall outside it. This catches work that scales with history outside the visible page.
- **DecorateDenseMarkers:** decorate a 128-line page containing 1,000 markers, including the cost of building the visible result.

The benchmarks do not include multiplexer startup, physical keyboard handling,
macOS Command+K routing, or the time to draw in a terminal. Test those separately
when those paths change. Enter and clear must never change the captured log;
temporary state must survive switching and reset when the pane is reopened.

## Baseline: 2026-12-01, Linux amd64

Measured with Go 1.27.3, Intel Core i5-7200U @ 2.50 GHz, Linux
6.18.36-amd64-desktop-rolling, `-cpu=1`, `-benchtime=500ms`, `-count=3`.
This baseline covers the peek state persistence and page-marker lookup changes
on top of commit `9f46332`; it was measured before those changes were committed.
Raw samples: [2026-12-01-linux-amd64.txt](results/2026-12-01-linux-amd64.txt).
Enter and repeated-clear samples were collected separately with the same settings:
[2026-12-01-linux-amd64-controls.txt](results/2026-12-01-linux-amd64-controls.txt).
Values below are medians of three samples.

| Benchmark | ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: |
| Render | 71,855 | 21,024 | 208 |
| Open | 65,969 | 27,249 | 164 |
| Switch | 59,456 | 24,313 | 167 |
| Clear | 57,695 | 35,376 | 164 |
| Enter | 55,418 | 30,512 | 163 |
| Repeated clear | 60,658 | 35,360 | 163 |
| Decorate: 0 markers outside page | 9.796 | 0 | 0 |
| Decorate: 100 markers outside page | 22.00 | 0 | 0 |
| Decorate: 10,000 markers outside page | 36.26 | 0 | 0 |
| Decorate: 1,000 markers in page | 33,548 | 59,760 | 12 |

### Marker lookup investigation

On the same machine and with the same benchmark settings, an isolated temporary
checkout using the same benchmark and current code but restoring the previous
full marker scan produced the following medians. This isolates the lookup
change; it is not a measurement of an earlier released binary. The two runs
were sequential, so normal run-to-run variation still applies.

| Workload | Previous scan ns/op | Indexed ns/op | Previous B/op | Indexed B/op |
| --- | ---: | ---: | ---: | ---: |
| 100 markers outside page | 17,652 | 22.00 | 4,464 | 0 |
| 10,000 markers outside page | 1,444,210 | 36.26 | 4,464 | 0 |
| 1,000 markers in page | 170,342 | 33,548 | 59,760 | 59,760 |

Raw previous-scan samples:
[2026-12-01-linux-amd64-before-marker-lookup.txt](results/2026-12-01-linux-amd64-before-marker-lookup.txt).
The outside-page workloads are targeted worst-case tests, not measurements of
normal typing or end-to-end pane latency.

## Command+K keyboard handling: 2026-12-01, Linux amd64

Compared on the same host and Go version, using the same command and fixture as
above, after adding Kitty keyboard-protocol handling to the viewer. These
measurements include model rendering and updates, not terminal keyboard delivery
or actual drawing. Raw samples:
[2026-12-01-linux-amd64-cmd-k.txt](results/2026-12-01-linux-amd64-cmd-k.txt).
Values are medians of three samples; allocation counts and bytes were unchanged.
No latency median moved by the 20% investigation threshold.

| Benchmark | Baseline ns/op | Command+K ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: | ---: |
| Render | 71,855 | 78,108 | 21,024 | 208 |
| Open | 65,969 | 67,454 | 27,249 | 164 |
| Switch | 59,456 | 61,455 | 24,313 | 167 |
| Clear | 57,695 | 54,533 | 35,376 | 164 |
| Enter | 55,418 | 53,378 | 30,512 | 163 |
| Repeated clear | 60,658 | 55,148 | 35,360 | 163 |
| Decorate: 0 markers outside page | 9.796 | 9.771 | 0 | 0 |
| Decorate: 100 markers outside page | 22.00 | 21.03 | 0 | 0 |
| Decorate: 10,000 markers outside page | 36.26 | 36.44 | 0 | 0 |
| Decorate: 1,000 markers in page | 33,548 | 35,276 | 59,760 | 12 |

## Alternative instances and HTTP MCP: 2026-12-03, Linux amd64

Measured before and after the changes on the same host with Go 1.27.3,
Intel Core i5-7200U @ 2.50 GHz, Linux 6.18.36-amd64-desktop-rolling,
`-cpu=1`, `-benchtime=500ms`, `-count=3`. These are microbenchmarks of the
existing fixtures, not end-to-end terminal latency or process memory. Raw
samples: [before](results/2026-12-03-linux-amd64-alternatives-before.txt) and
[after](results/2026-12-03-linux-amd64-alternatives-after.txt). Values are
medians; allocations are unchanged, and no latency change reached the 20%
investigation threshold.

| Benchmark | Before ns/op | After ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: | ---: |
| Render | 70,991 | 69,529 | 21,024 | 208 |
| Open | 59,437 | 61,809 | 27,249 | 164 |
| Switch | 53,713 | 56,290 | 24,313 | 167 |
| Clear | 52,614 | 53,562 | 35,376 | 164 |
| Enter | 51,953 | 52,004 | 30,512 | 163 |
| Repeated clear | 53,525 | 53,673 | 35,360 | 163 |
| Decorate: 0 markers outside page | 9.508 | 9.563 | 0 | 0 |
| Decorate: 100 markers outside page | 20.74 | 20.63 | 0 | 0 |
| Decorate: 10,000 markers outside page | 34.76 | 34.56 | 0 | 0 |
| Decorate: 1,000 markers in page | 31,417 | 33,749 | 59,760 | 12 |

## Alternative instance removal and process trees: 2026-12-03, Linux amd64

Measured before and after on the same Intel Core i5-7200U @ 2.50 GHz host,
Linux 6.18.36-amd64-desktop-rolling, Go 1.27.3, with `-cpu=1`,
`-benchtime=500ms`, and `-count=3`. Raw samples: [before](results/2026-12-03-linux-amd64-instance-removal-before.txt)
and [after](results/2026-12-03-linux-amd64-instance-removal-after.txt). These
are microbenchmarks, not terminal latency or resident-memory measurements.
Values below are medians; allocations were unchanged and no latency change
reached the 20% investigation threshold.

| Benchmark | Before ns/op | After ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: | ---: |
| Render | 69,042 | 69,419 | 21,024 | 208 |
| Open | 60,717 | 58,687 | 27,249 | 164 |
| Switch | 55,578 | 53,563 | 24,313 | 167 |
| Clear | 54,396 | 51,496 | 35,376 | 164 |
| Enter | 51,677 | 49,930 | 30,512 | 163 |
| Repeated clear | 54,855 | 52,450 | 35,360 | 163 |
| Decorate: 0 markers outside page | 9.449 | 9.571 | 0 | 0 |
| Decorate: 100 markers outside page | 20.41 | 20.37 | 0 | 0 |
| Decorate: 10,000 markers outside page | 34.61 | 35.57 | 0 | 0 |
| Decorate: 1,000 markers in page | 32,888 | 33,784 | 59,760 | 12 |

## Interactive shell startup and shell indicator: 2026-12-03, Linux amd64

Measured before and after on the same Intel Core i5-7200U @ 2.50 GHz host,
Linux 6.18.36-amd64-desktop-rolling, Go 1.27.3, with `-cpu=1`,
`-benchtime=500ms`, and `-count=3`. Raw samples: [before](results/2026-12-03-linux-amd64-shell-rc-before.txt)
and [after](results/2026-12-03-linux-amd64-shell-rc-after.txt). These are
microbenchmarks, not terminal latency or resident-memory measurements. Values
are medians; allocations were unchanged and no latency change reached the 20%
investigation threshold.

| Benchmark | Before ns/op | After ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: | ---: |
| Render | 70,771 | 70,624 | 21,024 | 208 |
| Open | 62,256 | 60,536 | 27,249 | 164 |
| Switch | 53,685 | 54,041 | 24,313 | 167 |
| Clear | 54,831 | 54,468 | 35,376 | 164 |
| Enter | 52,282 | 53,436 | 30,512 | 163 |
| Repeated clear | 53,032 | 55,260 | 35,360 | 163 |
| Decorate: 0 markers outside page | 9.628 | 9.855 | 0 | 0 |
| Decorate: 100 markers outside page | 20.83 | 20.95 | 0 | 0 |
| Decorate: 10,000 markers outside page | 34.45 | 35.05 | 0 | 0 |
| Decorate: 1,000 markers in page | 34,379 | 32,797 | 59,760 | 12 |

A final repeat after the runner shutdown and environment-override changes used
the same fixture and settings; its [raw samples](results/2026-12-03-linux-amd64-shell-rc-after-final.txt)
are reported below against the same baseline. Allocation counts were unchanged,
and no median latency change reached the investigation threshold.

| Benchmark | Baseline ns/op | Final ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: | ---: |
| Render | 70,771 | 70,619 | 21,024 | 208 |
| Open | 62,256 | 59,949 | 27,249 | 164 |
| Switch | 53,685 | 52,556 | 24,313 | 167 |
| Clear | 54,831 | 51,060 | 35,376 | 164 |
| Enter | 52,282 | 52,051 | 30,512 | 163 |
| Repeated clear | 53,032 | 51,535 | 35,360 | 163 |
| Decorate: 0 markers outside page | 9.628 | 9.466 | 0 | 0 |
| Decorate: 100 markers outside page | 20.83 | 19.69 | 0 | 0 |
| Decorate: 10,000 markers outside page | 34.45 | 35.00 | 0 | 0 |
| Decorate: 1,000 markers in page | 34,379 | 35,003 | 59,760 | 12 |
