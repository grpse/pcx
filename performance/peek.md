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

## 2026-12-21 — Rex quit with peek open

Compared 5fb171a with the Rex shutdown change on Linux amd64, AMD EPYC
9V74, Go 1.24.6, using the command and fixtures above. The first run
overlapped interactive checks and cross-compilation, so the table uses
a second pair of runs with those tasks stopped. Raw results for both
pairs are in `results/2026-12-21-linux-amd64-rex-quit-*.txt`.
These microbenchmarks exclude pane closure and terminal resizing.

| Benchmark | Before ns/op | After ns/op | B/op before → after | allocs/op before → after |
| --- | ---: | ---: | ---: | ---: |
| Render | 44,752 | 45,747 | 21,024 → 21,024 | 208 → 208 |
| Open | 30,788 | 25,483 | 27,528 → 27,528 | 169 → 169 |
| Switch | 26,408 | 24,398 | 24,591 → 24,592 | 171 → 172 |
| Clear | 31,468 | 25,199 | 35,376 → 35,376 | 164 → 164 |
| Enter | 25,584 | 24,486 | 30,512 → 30,512 | 163 → 163 |
| RepeatedClear | 25,982 | 25,820 | 35,360 → 35,360 | 163 → 163 |
| DecorateMarkers/markers_0 | 11.03 | 10.84 | 0 → 0 | 0 → 0 |
| DecorateMarkers/markers_100 | 14.06 | 14.36 | 0 → 0 | 0 → 0 |
| DecorateMarkers/markers_10000 | 25.13 | 24.4 | 0 → 0 | 0 → 0 |
| DecorateDenseMarkers | 23,087 | 24,953 | 59,760 → 59,760 | 12 → 12 |

The initial slowdown in marker decoration did not persist. All three
off-page marker cases remained allocation-free. Switch varied by one
allocation in the repeat and was unchanged in the initial comparison.

## Cross-worktree log lookup, 2026-12-23

Compared [4414f30](results/2026-12-23-linux-amd64-workdir-before.txt) with
[the lookup change](results/2026-12-23-linux-amd64-workdir-after.txt) using
the command above on Linux 6.18.64 amd64, AMD EPYC 9V74, Go 1.24.6.
Median time changes ranged from −12.8% to +10.0%. Median bytes and allocations
per operation were unchanged except for Switch, down one byte and one allocation.
These fixtures exercise the viewer after path selection. They exclude discovery
of a process in another session.
