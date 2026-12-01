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
