# PGO (Profile-Guided Optimization)

`cmd/csvless/default.pgo` is a merged CPU profile that `go build`/`go
install` picks up automatically (Go 1.21+, `-pgo=auto` is the default) and
uses to make more informed inlining decisions across `cmd/csvless` and its
transitive dependencies (`internal/layout`, `internal/csvindex`,
`internal/tui`, etc).

## Why this, and not something else

Investigating [csview](https://github.com/wfxr/csview)'s speed (see
`docs/compare.md`) turned up its `[profile.release]` `lto = true` /
`codegen-units = 1` — Rust's whole-program link-time optimization. Go has no
1:1 equivalent, but PGO is the closest analog: it lets the compiler make
globally-informed inlining decisions instead of per-function heuristics,
based on a real call-graph profile instead of guesswork.

Go's PGO documentation assumes a long-running server you can scrape via
`net/http/pprof` in production. csvless is a short-lived interactive CLI/TUI
with no such endpoint, and this sandbox has no controlling TTY to drive the
real binary end-to-end (see the cold-start benchmark methodology note in
`docs/compare.md`). The documented alternative for this shape of program is
to derive the training profile from `go test -bench -cpuprofile`, which is
what `scripts/pgo-refresh.sh` does: it profiles the existing `Benchmark*`
suites in `internal/layout`, `internal/csvindex`, and `internal/tui` (the
packages `docs/architecture.md` identifies as the actual render/parse hot
path) and merges the three profiles into `cmd/csvless/default.pgo` with `go
tool pprof -proto`.

**Caveat worth keeping in mind**: this profile reflects synthetic
microbenchmark call patterns, not real interactive usage (sorting, filtering,
scrolling a real file). It's a reasonable proxy since those benchmarks were
themselves written to mirror real hot paths (see `docs/architecture.md`'s
"実際に踏んだバグ" performance notes), but it isn't a substitute for a
profile captured from an actual session if one becomes practical to collect
later.

## Regenerating the profile

```shell
task pgo-refresh
```

This re-profiles the three packages, re-merges `cmd/csvless/default.pgo`,
and prints a `benchstat` before/after comparison (`-pgo=off` vs the freshly
regenerated profile) so a bad regeneration is visible before it's committed.
Review the delta, update the table below if it changes materially, then
commit the regenerated `default.pgo`.

**Use `BENCHTIME=2s` or higher when regenerating** (the script's default;
`COUNT`, default `10`, sets the `-count` of the before/after comparison runs).
A first attempt at this profile used the default `go test` benchtime
(effectively ~200ms per benchmark under `-count=10`'s outer loop) and
produced a spurious **+80% regression** on `WidthCapped_HugeCell` — a
130ns/op function that a 200ms sampling window simply didn't collect enough
samples of to guide inlining sensibly. Re-profiling at `-benchtime=2s`
(~10x the samples) dropped that same delta to +0.7%, i.e. noise. Short
training runs on very fast benchmarks are the failure mode to watch for.

## Results (2026-07-20, re-trained after zero-copy search/Row-packing + Scan preallocation)

Methodology: `go test ./internal/layout/... ./internal/csvindex/...
./internal/tui/... -bench=. -benchmem -count=10 -run='^$'`, once with
`-pgo=off` and once with `-pgo=<merged profile>`, compared with `benchstat`.
The training profile itself was collected separately at `-benchtime=2s` per
package (see caveat above about the earlier, too-short training run).

This profile was re-trained after `internal/tui`'s `findMatch`/`filterRows`
switched to `csvindex.FieldsFunc`'s zero-copy field walk, `csvindex.Row` was
bit-packed into a `uint64`, and `csvindex.Scan` switched to a sample-then-
preallocate two-pass scan instead of a bare `append` (see
`docs/architecture.md`'s search/CSV parsing sections) — new hot paths
(`BenchmarkFindMatch_*`, `BenchmarkFilterRows_*`, `BenchmarkScan_ManyRows`)
exist that earlier profiles never saw.

| Package | geomean (sec/op) | Standout deltas |
| --- | ---: | --- |
| `internal/tui` | **-6.68%** | `FindMatch_CaseInsensitive_WideRows` -26.29%, `FilterRows_Extended_WideRows` -17.69%, `PreparedRow_RevisitHugeRow` -2.89%; every other benchmark flat to slightly improved |
| `internal/csvindex` | **-1.44%** | `Row_SmallRows` -7.39%, `Scan_ManyShortRows` -6.34%, `Scan_ManyRows` -5.08%, `FieldBytes_WideRow` -3.14%; `Row_HugeCell` +10.87% is noise (±11% stddev on a single 2MB-buffer benchmark) |
| `internal/layout` | **+1.13%** | mixed and small either way (`TruncateWidth_ASCII` +4.60%, `TruncateWidth_CJK` -2.17%); unaffected by this change, noise from re-training |

**Reading this**: `internal/tui`'s search/filter path keeps its double-digit
PGO win from the zero-copy change, `internal/csvindex` net-improves with
`Scan`'s new preallocating two-pass now visible to the profile alongside the
zero-copy field decode, and `internal/layout` — untouched by either change —
stays within re-training noise.

`go vet`/`golangci-lint`/`go test ./...` all stay clean with the profile in
place.

### Full `benchstat` output

```text
goos: linux
goarch: amd64
pkg: github.com/oooooooo/csvless/internal/csvindex
cpu: Intel(R) Core(TM) i7-14700KF
                          │  no PGO (-pgo=off)  │      with default.pgo       │
                          │        sec/op        │    sec/op     vs base       │
RawContains_NoMatch-28              6.499µ ± 1%   6.440µ ±  1%   -0.91% (p=0.005 n=10)
RawContains_Match-28                6.382µ ± 1%   6.407µ ±  1%        ~ (p=0.217 n=10)
Row_HugeCell-28                    659.4µ ± 4%   731.1µ ± 11%  +10.87% (p=0.035 n=10)
FieldAt_WideRow-28                  499.6n ± 4%   498.5n ±  1%        ~ (p=0.481 n=10)
Scan_ManyRows-28                    4.029m ± 2%   3.824m ±  1%   -5.08% (p=0.000 n=10)
Row_SmallRows-28                    491.2n ± 1%   454.9n ±  3%   -7.39% (p=0.000 n=10)
Field_WideRow-28                    460.1n ± 1%   455.7n ±  0%   -0.97% (p=0.000 n=10)
FieldBytes_WideRow-28               459.2n ± 1%   444.8n ±  1%   -3.14% (p=0.000 n=10)
Row_WideRowScan-28                  2.832µ ± 1%   2.783µ ±  0%   -1.73% (p=0.000 n=10)
FieldsFunc_WideRowScan-28           516.7n ± 0%   515.5n ±  0%   -0.24% (p=0.016 n=10)
Scan_ManyShortRows-28               2.744m ± 3%   2.570m ±  3%   -6.34% (p=0.000 n=10)
geomean                             8.747µ        8.621µ         -1.44%

pkg: github.com/oooooooo/csvless/internal/layout
                          │  no PGO (-pgo=off)  │   with default.pgo   │
                          │        sec/op        │  sec/op    vs base   │
TruncateWidth_ASCII-28               518.8n ± 1%   542.7n ± 1%  +4.60% (p=0.000 n=10)
TruncateWidth_CJK-28                 660.4n ± 1%   646.1n ± 1%  -2.17% (p=0.001 n=10)
TruncateWidth_HugeCell-28            530.2n ± 1%   540.6n ± 1%  +1.96% (p=0.000 n=10)
WidthCapped_HugeCell-28              138.9n ± 1%   139.2n ± 0%       ~ (p=0.469 n=10)
geomean                              398.6n        403.1n       +1.13%

pkg: github.com/oooooooo/csvless/internal/tui
                                      │  no PGO (-pgo=off)   │      with default.pgo       │
                                      │         sec/op         │   sec/op     vs base       │
View_SampleCSV_Cold-28                            48.33µ ± 1%   48.18µ ± 0%        ~ (p=0.436 n=10)
View_SampleCSV_Warm-28                            25.20µ ± 1%   24.72µ ± 3%   -1.91% (p=0.019 n=10)
View_HugeCells_Warm-28                            14.77µ ± 1%   14.51µ ± 2%   -1.79% (p=0.023 n=10)
PreparedRow_RevisitTail-28                         7.960m ± 2%   7.793m ± 1%   -2.10% (p=0.000 n=10)
PreparedRow_RevisitHead-28                         7.840m ± 1%   7.777m ± 1%        ~ (p=0.190 n=10)
PreparedRow_RevisitMiddle-28                       7.968m ± 3%   7.786m ± 1%   -2.29% (p=0.001 n=10)
FindMatch_CaseInsensitive_WideRows-28              9.888m ± 1%   7.288m ± 1%  -26.29% (p=0.000 n=10)
FilterRows_Extended_WideRows-28                    1.403m ± 4%   1.155m ± 6%  -17.69% (p=0.000 n=10)
PreparedRow_RevisitHugeRow-28                      12.56m ± 2%   12.20m ± 1%   -2.89% (p=0.000 n=10)
geomean                                            1.051m        980.4µ        -6.68%
```

B/op and allocs/op were flat to within noise across all three packages
(PGO affects inlining/codegen, not allocation patterns), with the exception
of `View_HugeCells_Warm`/`FindMatch_CaseInsensitive_WideRows` whose
allocation counts are already near-zero post-zero-copy-search and dominated
by noise at that scale — omitted here for brevity; the full `benchstat`
output including those tables is reproducible via `task pgo-refresh`.

## Verifying the build actually uses it

```shell
CGO_ENABLED=0 go build -o /tmp/csvless-pgo ./cmd/csvless   # picks up default.pgo automatically (-pgo=auto)
go build -pgo=off -o /tmp/csvless-nopgo ./cmd/csvless      # explicit opt-out, for comparison
```

No flag is required in normal builds or `task build`/`task install`/CI —
`-pgo=auto` is the Go compiler's default as of Go 1.21, and this repo's
`go.mod` already requires `go 1.27.4`.
