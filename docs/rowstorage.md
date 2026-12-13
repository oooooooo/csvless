# Row storage: `[]Row` vs `offsets []int64` / `lengths []int32`

A past experiment (run on a throwaway worktree branch that was never
merged and is no longer in this repository) measuring whether splitting
`File`'s row index from one `[]Row` slice into two parallel slices — a
struct-of-arrays (SoA) layout — pays off on `internal/csvindex`'s actual
hot paths.

**Current state (not part of the experiment)**: the SoA layout was not
adopted. `File` still keeps a single `[]Row`, but `Row` is no longer the
16-byte struct described below: it is now `type Row uint64`
(`internal/csvindex/scan.go`), with the record's offset in the upper
40 bits and its length in the lower 24 bits (`rowLengthBits`), accessed
through `Row.Offset()`/`Row.Length()`. A row of 16 MiB − 1 bytes or
more stores that largest length as a marker, and `File` keeps its exact end in
`longEnds` (issue #60). That packing gets 8 bytes/row —
denser than either layout measured here — without the second slice.
Everything below describes the code as it was at the time of the
experiment.

## The hypothesis

Before this experiment, `Row` was:

```go
type Row struct {
    Offset int64
    Length int32
}
```

`unsafe.Sizeof(Row{})` is 16 bytes: the `int32` pads to keep the next
element's `int64` aligned. An `offsets []int64` / `lengths []int32` pair
carries the same information in 12 bytes/row — 25% less memory for the
row index — and the hypothesis was that on a large file this both shrinks
peak memory and improves cache behavior for hot loops that only need one
of the two fields (e.g. `RawContains`/`FieldAt` random access after a
sort or filter permutes row order).

## Methodology

- Machine: Intel i7-14700KF, 33 MiB L3.
- A synthetic 4,000,000-row CSV, so the row index itself — 64 MB as
  `[]Row`, 48 MB as `offsets`+`lengths` — comfortably exceeds L3 in
  *both* layouts. This is the regime where a denser layout should show a
  cache-miss-rate advantage, if index-array misses were actually the
  bottleneck.
- Benchmarks added for the experiment in
  `internal/csvindex/rowstorage_bench_test.go` (that file lived only on
  the experiment branch and does not exist in this repository):
  - `FieldAt_Sequential_Large` — mirrors `extractSortKeys`/`computeSum`/
    `filterRows` (internal/tui/model.go) sweeping one column across
    every row in file order.
  - `FieldAt_Random_Large` — mirrors accessing rows through a sorted or
    filtered `universe []int32` (i.e. permuted, prefetch-unfriendly row
    order).
  - `RawContains_Sequential_Large` — mirrors the filter/search raw-bytes
    pre-filter pass, which reads a row's full span rather than one
    column.
  - `Scan_Build_Medium` — isolates just `Scan`'s row-index construction
    (500K rows, no mmap/goroutine/polling overhead), to separate "does
    the layout change help *building* the index" from "does it help
    *querying* it."
- `go test -bench=... -benchtime=2s -count=10 -benchmem -pgo=off`,
  compared with `benchstat`.
- `-cpuprofile`/`-memprofile` on the two `FieldAt_*` benchmarks, to see
  where the time and allocations in `FieldAt` actually go, in both
  layouts.
- A PGO delta per layout: a training profile from that same cpuprofile
  capture, `benchstat -pgo=off` vs `-pgo=<that version's own profile>`,
  to see whether the layout change interacts with PGO's inlining
  differently. **Caveat**: this training profile only covers the four
  benchmarks above (a 2–3s capture), narrower than the full-package
  `default.pgo` docs/pgo.md builds from `-benchtime=2s` across three
  packages — see docs/pgo.md's own note about under-sampled profiles
  producing spurious deltas. Treat the PGO numbers below as
  directional, not load-bearing.

## Results

### Benchmark: `[]Row` vs `offsets`/`lengths`, no PGO

```text
                                │      []Row (before)      │  offsets+lengths (after)  │
                                │        sec/op            │   sec/op     vs base      │
FieldAt_Sequential_Large-28              34.83n ± 2%                35.15n ±  2%       ~ (p=0.353 n=10)
FieldAt_Random_Large-28                  143.3n ± 6%               151.2n ± 11%       ~ (p=0.123 n=10)
RawContains_Sequential_Large-28          23.47n ± 2%                23.56n ±  1%       ~ (p=0.782 n=10)
Scan_Build_Medium-28                     9.767m ± 1%                8.791m ±  2%  -9.99% (p=0.000 n=10)
geomean                                  1.034µ                     1.024µ        -0.96%

                                │      []Row (before)      │  offsets+lengths (after)  │
                                │         B/op              │   B/op       vs base      │
Scan_Build_Medium-28                    42.66Mi ± 0%               30.19Mi ± 0%  -29.22% (p=0.000 n=10)

                                │      []Row (before)      │  offsets+lengths (after)  │
                                │       allocs/op           │  allocs/op   vs base      │
Scan_Build_Medium-28                    36.00 ± 0%                 68.00 ± 0%  +88.89% (p=0.000 n=10)
```

(FieldAt/RawContains allocs and B/op were flat at 1 alloc/16B and
0 alloc/0B respectively in both layouts — that 16B is `Field`'s
`string(span[i:end])` copy, unrelated to row storage.)

### pprof

`FieldAt_Sequential_Large`/`FieldAt_Random_Large`, both layouts, CPU
profile top entries (`go tool pprof -top`):

```text
     flat%   cum%   function
before: 30.96% 58.00%  csvindex.Field
        19.68%  —      sync/atomic.(*Int32).Add   (RWMutex bookkeeping)
        12.43% 90.22%  (*File).FieldAt
         —     16.11%  runtime.slicebytetostring  (Field's string(span[i:end]) copy)
after:  30.48% 55.92%  csvindex.Field
        20.03%  —      sync/atomic.(*Int32).Add
        12.85% 88.92%  (*File).FieldAt
         —     16.62%  runtime.slicebytetostring
```

The two profiles are shape-for-shape identical. **Reading
`offsets[i]`/`lengths[i]` vs `rows[i].Offset`/`rows[i].Length` never
appears as its own line in either profile** — it's inlined into
`FieldAt` and too cheap to show up separately. `Field`'s own
field-splitting loop, the `RWMutex` read-lock's atomic bookkeeping, and
the field's `string(span[i:end])` copy account for essentially all of
`FieldAt`'s cost, in both layouts, by a wide margin over anything
touching the row index itself.

### PGO delta (see caveat above)

```text
                          │  []Row: -pgo=off → own profile  │  offsets+lengths: -pgo=off → own profile  │
FieldAt_Sequential_Large  │           ~ (p=0.739)            │            -8.45% (p=0.000)                │
FieldAt_Random_Large      │     +16.95% (p=0.002, WORSE)     │            -9.12% (p=0.000, better)        │
RawContains_Sequential    │      -1.12% (p=0.000)            │            -1.84% (p=0.030)                │
Scan_Build_Medium         │      -5.23% (p=0.000)             │            ~ (p=0.631)                     │
geomean                   │      +2.55% (WORSE overall)      │            -5.09% (better overall)         │
```

`FieldAt_Random_Large` flips sign between the two runs (+17% vs -9%) on
the *same* code shape (only the row storage differs), which is the
under-sampled-training-profile symptom docs/pgo.md's own caveat warns
about: a profile trained on just these four benchmarks (2–3s of
sampling, not the `-benchtime=2s` × full-package capture `default.pgo`
uses) doesn't have enough samples to guide inlining consistently. Take
this section as "PGO's effect here is noisy at this profile size," not
as evidence the row-storage change interacts with PGO one way or the
other — a proper `default.pgo`-style full-package profile would be
needed to say anything load-bearing about PGO specifically.

## Interpretation

- **Build/index construction** (`Scan_Build_Medium`): a real, if modest,
  win — -10% wall time, -29% peak allocated bytes, matching the
  16B→12B/row density math (with some slack from Go's slice-growth
  rounding). The +89% allocs/op is the tradeoff: growing two slices in
  lockstep pays for two sets of doubling reallocations instead of one,
  even though each individual allocation is smaller.
- **Query hot path** (`FieldAt_Sequential_Large`, `FieldAt_Random_Large`,
  `RawContains_Sequential_Large`): no statistically significant change,
  even with the row index sized to exceed L3 by ~1.5–2x and even under
  the random-access pattern the hypothesis specifically targeted. pprof
  explains why: `Field`'s own decode loop, the `RWMutex`'s atomic
  overhead, and the field's string copy dominate `FieldAt`'s total cost
  by roughly 5–10x over anything index-storage-related. One `int64` +
  one `int32` (12B) vs one padded struct (16B) are both far smaller than
  a cache line (64B) to begin with — the load itself was never the
  bottleneck, so shrinking it further doesn't move a query-path number
  that's dominated by unrelated work.

## Recommendation

The win this experiment set out to measure — cheaper random-access
reads on a large, cache-exceeding row index — didn't materialize. The
build-time win is real but one-time-per-file-open and small in absolute
terms; it doesn't address the actual "巨大CSV" pain point, which is
per-query cost during scrolling/sorting/filtering, not initial indexing.

Given (a) no measurable win on the query hot path this was meant to
help, (b) a real but modest win confined to one-time index construction,
and (c) the API churn of removing `Row` everywhere it's threaded
through (`Scan`, `Fields`, `Field`, every test), **I'd lean toward not
adopting this specific change**. The pprof evidence instead points at
`Field`'s own `string(span[i:end])` copy and the per-call `RWMutex` lock
as the actual dominant costs on this path — see the parallel
`FieldBytes`/zero-copy investigation, which targets that copy directly
and is a much higher-leverage change for the same "large CSV, search/
scan heavy" workload this project cares about.

**Outcome**: the SoA change was not adopted. The zero-copy work landed
instead (`csvindex.FieldBytes` and `csvindex.FieldsFunc` in
`internal/csvindex/row.go`; `internal/tui`'s `findMatch`/
`filterRows` call it through `File.FieldsFunc`), together with the
`uint64` `Row` packing described at the top of this document.
