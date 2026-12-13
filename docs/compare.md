# csvless 競合調査

`AGENTS.md`(= CLAUDE.md)から切り出した、既存 CSV ビューア/加工ツールの比較調査。読み込み頻度を下げるため通常の会話コンテキストには含めていない。

参考にした既存ツールと、そこから得た教訓:

- `less -S`: 高速・最強。CSV を意識しないが基準点
- [csvlens](https://github.com/YS-L/csvlens) (Rust, 2.4k): 高速だが space でページ送りしない等
  、less/vi の作法からズレていて直感的でない
- [qsv](https://github.com/dathere/qsv) `view` / `lens`: csvlens エンジンを使用。Tab 移動・
  `>` で列拡大・Enter でセル全体表示は良い UX。ただしサブコマンド必須で `qsv view file.csv` のように第二引数が要る
- [VisiData](https://www.visidata.org/): 直感的だが `esc` でなく `q` 等の独自色あり。長いセルの折り返し不可
  。有料版あり
- [csview](https://github.com/wfxr/csview): CJK/絵文字幅対応、横スクロールも直感的。ベンチマーク上は主張ほど速く
  ない
- [xsv](https://github.com/BurntSushi/xsv): 開発終了
- [xan](https://github.com/medialab/xan): `view`/`column` など第二引数必須
- [tv (tidy-viewer)](https://github.com/alexhallam/tv): 小数点表示が綺麗だが全行出さない
- csvtk / csvkit / tsv-utils / miller / q (harelba): ビューアではなく加工・SQL 系ツール。miller
  は横に収めない

**避けるべき失敗パターン**: 第二引数必須のサブコマンド化、less/vi の作法からのズレ、誇張されたベンチマーク、省略セルが最後まで見えないこと。
**取り入れたい良パターン**: qsv lens の Tab/`>`/Enter 操作感、tv の数値フォーマット、csview の CJK 幅対応。

DuckDB の採用は検討したが不採用と決定(理由は docs/architecture.md の「DuckDB 不採用の理由」を参照)。

## csview の実装調査

上表では「ベンチマーク上は主張ほど速くない」とだけ書いていたが、
根拠を確認するため csview(Rust)のソース
(`main.rs`/`table/mod.rs`/`table/printer.rs`/`table/row.rs`/`Cargo.toml`)
を実際に読んだ。csvless 固有の高速化に使える新しい発見はほぼ無く、
csvless が既に上回っている点の確認と、csview の速さの実体が何かの裏付けになった。

- **出力は `BufWriter` + 末尾1回だけ `flush()`**。標準的な syscall 削減で、目新しさは無い
- **列幅計算のための先読み行数 `sniff_rows` のデフォルトは `usize::MAX`**。
  つまり `--sniff` を明示しない限り、表示前にファイル全体を読み切って全行の幅を計算している。
  README の `large.csv`(100万行, 61MB)ベンチマークの `1.686s` は
  実質「全行読んで幅計算して書き出す」時間そのもので、
  「ストリーミングで速い」という触れ込みとは裏腹に、
  大きいファイルほどフルスキャンが避けられない設計。
  csvless の「起動時は先頭 500 行だけ同期スキャン」
  (`internal/csvindex/file.go` の `initialRowTarget`、
  docs/architecture.md の CSV パース戦略)の方が、
  ページャとしての「最初の1画面が出るまでの速さ」では構造的に優位
- **セル書式化は `format!()` で1セルごとにヒープ確保**しており、
  csvless が pprof で実測して潰した「セル単位の書式化コスト」
  (docs/architecture.md 参照)をそのまま抱えている。
  この点は csvless の方が既に踏み込んだ最適化をしている
- **幅計算に ASCII 高速パスが無い**。`unicode_width::width_cjk()` を全セル無条件に呼んでおり、
  `internal/layout` の LUT・ASCII 幅1ショートカットに相当するものは無い
- **端末出力時は `less` にパイプして丸投げ**(Unix限定 `pager` crate)。
  csview は「印字して終わり」の一発実行ツールなので成立するが、
  csvless はソート・フィルタ・編集ができる本物の TUI なので転用不可
- **Rust 側のビルド最適化**
  (`Cargo.toml` `[profile.release]` の `lto = true` / `codegen-units = 1`)
  に相当する Go の等価物として PGO(Profile-Guided Optimization)を検討 →
  採用済み(`cmd/csvless/default.pgo`)、経緯と結果は docs/pgo.md 参照
- **絵文字幅の扱いは自前実装ゼロ**:
  `Cargo.toml` に `unicode-width = "0"` と `unicode-truncate = "2.0"` を素で使うのみ。
  列幅計算(`table/mod.rs` の `sniff_widths`)は
  `UnicodeWidthStr::width_cjk` を全セルへ無条件適用、
  セルの切り詰め/パディング(`table/row.rs` の `Row::write`)は
  `unicode-truncate` クレートの `unicode_pad` に丸投げ。
  `unicode-truncate` はグラフェムクラスタ(`unicode-segmentation`)単位で
  幅を積算・切り詰める実装で、ZWJ家族絵文字が真っ二つに割れないことを検証するテスト
  (`family_stays_together`)まで持っている。
  ただし列幅計算側(`width_cjk`)とセル整形側(`unicode_pad`)で使うクレートが別々かつ
  両方ともグラフェム境界の扱いが独立しているため、
  csview 自身が ZWJ/肌色トーン絵文字を正しく扱えているかは未検証
  (ソース読解の範囲では確認できなかった)。
  いずれにせよ csvless の `hasClusterRune` のような
  「どのルーンでコストの高い経路に切り替えるか」を自前で選別する層は無く、
  `internal/layout` 固有の高速化(ASCII fast path、LUT)に相当するものも無い(既出)

### 実測比較(small.csv 相当)

csview は表示して終了する一発実行ツールなので、
csview 自身が公開している hyperfine ベンチマークをこの環境で再現することはできなかった
(サンドボックスに制御端末が無く、bubbletea が起動時に `/dev/tty` を開けないため)。
代わりに csvless の「起動〜最初の描画まで」
(`csvindex.Open` → `tui.New` → 最初の `View()`)を `testing.B` で直接計測した
(プロセス起動・端末モード切替は除く)。

| Tool | Command | Mean Time | Min Time | Memory |
| --- | --- | ---: | ---: | ---: |
| [xsv](https://github.com/BurntSushi/xsv/tree/0.13.0) | `xsv table small.csv` | 2.0ms | 1.8ms | 3.9mb |
| [column](https://github.com/util-linux/util-linux/blob/stable/v2.37/text-utils/column.c) | `column -s, -t small.csv` | 1.3ms | 1.1ms | 2.4mb |
| [csview](https://github.com/wfxr/csview) | `csview small.csv` | 0.3ms | 0.1ms | 2.4mb |
| [csvlook](https://github.com/wireservice/csvkit/tree/1.0.6) | `csvlook small.csv` | 148.1ms | 142.4ms | 27.3mb |
| **csvless**(実測) | Open→New→View(10 rows, 220 bytes, 4 cols) | **0.045ms** | **0.040ms** | **24.2kb**(267 allocs) |

上段4行は csview README 掲載値の引用(この環境では再実行していない)。csvless の行のみ実測(2026-07-19)。

ファイルサイズを変えても「最初の描画」までの時間がほぼ一定であることの検証結果(mmap アーキテクチャの裏付け):

| データセット | 行数 / 列数 / サイズ | Mean | Min |
| --- | --- | ---: | ---: |
| small(合成データ) | 10 rows / 4 cols / 220B | 45.4µs | 39.8µs |
| medium(`utf_ken_all.csv`、日本語地名) | 124,513 rows / 15 cols / 18MB | 601.6µs | 494.0µs |
| large(`testdata/demo-taxi.csv`、NYC タクシーデータ) | 9,000,000 rows / 17 cols / 1.1GB | 926.6µs | 640.3µs |

ファイルサイズが60倍・行数が72倍になっても1ms未満のまま。
large は medium の約1.5倍かかるが、ファイルサイズの差(約60倍)に比べれば小さい。
