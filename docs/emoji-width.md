# 絵文字の表示幅対応 経緯まとめ

csvless が絵文字を含むセルの幅をどう計算しているか、そこに至るまでの
試行錯誤(1つは取り消し済み)をまとめる。実装の詳細な設計判断は
`docs/architecture.md` の「表示幅計算」節に一次情報があり、ここはその
時系列サマリー。

## 文字幅計算の仕組み(絵文字を含む、現状の全体像)

`internal/layout` が csv/xlsx のセルの表示幅を決める処理は、すべて
`internal/layout/truncate.go` にある。主な呼び出し口は3つ:
`Width`(全体の幅)、`WidthCapped`(先頭だけ見て上限判定、巨大セル用)、
`TruncateWidth`/`Truncate`(切り詰めつつ幅も返す)。いずれも内部で
ルーン単位の幅を積み上げる `runeWidth` を土台にしている。
ほかに `Wrap`(セル全体表示用の折り返し)と `TruncateFront`(先頭側を
切り詰める)も同じ方式で、下記3のトリガーを含むときだけグラフェム
クラスタ単位で数える。

1. **ASCII 高速パス**(`widthScan`):
   印字可能 ASCII(`0x20`–`0x7E`)は表を引かずに即座に幅1を
   返す。CSV データの大半を占める区分であり、この分岐だけで実測
   render CPU を大きく削減できた(詳細は `docs/architecture.md` の
   表示幅計算の節)。
2. **CJK/絵文字などそれ以外**: 描画と同じ displaywidth の1ルーンの幅
   (`graphemeWidth.Rune`)を使う。BMP(U+0000〜U+FFFF)の幅は起動時に
   `bmpWidths`(64KB)へ書き出し、直接参照する(displaywidth を毎回呼ぶと
   CJK のベンチマークが約1.85倍遅くなった)。
   go-runewidth は v0.0.32 で Unicode 18 の表になり、描画(displaywidth)より
   版が新しい。Go がまだ割り当てていない文字などで描画と幅が食い違うため、
   csvless の幅計算には使わない。
3. **ZWJ(U+200D)・肌色トーン修飾子(U+1F3FB–U+1F3FF)・VS16(U+FE0F)・
   地域表示記号(国旗)・結合文字(インド系の母音記号、タイ文字のサラアム等)・
   ハングル字母を含むセルだけ例外**
   (`hasClusterRune` で検出。全部の一覧はそのコメントにある): ルーン単位の単純合算だと、ZWJ と肌色トーンは
   過大に(👍🏽 を 2+2=4)、VS16 は過小に(☘️ を 1+0=1)
   見積もられる。該当セルだけ `clipperhouse/displaywidth` でグラフェム
   クラスタ単位に数える。トリガーが無いセル(大半)ではこの分岐自体が走らず、
   上記1・2だけで完結する。
4. **描画側の幅の数え方と一致させる**: 描画(bubbletea → ultraviolet)は
   画面をセルの格子として持ち、差分の書き込み位置をその格子から決める。
   csvless の幅と格子の幅が食い違うと、その行の後ろの列がずれる。今の
   ultraviolet は幅の広い文字のある行を丸ごと描き直すのでずれは出にくいが、
   格子の幅を大きく数えると、画面幅いっぱいの行の右端が欠ける(家族の絵文字を
   既定の `ansi.WcWidth` は 2 でなく 6 と数える)。そのため、
   - 描画は `ansi.GraphemeWidth` で格子を作る(`cmd/csvless` の `newProgram`)。
     displaywidth と同じ数え方。
   - 曖昧幅の文字(「…」「▲」)は、描画と同じく `RUNEWIDTH_EASTASIAN` が
     真のときだけ2セルにする(`configureAmbiguousWidth`)。go-runewidth は
     `LANG=ja_JP.UTF-8` でも2セルにするが、描画と端末(tmux・herdr・
     Windows Terminal の既定)は1セルなので、切り詰めた行だけ1セル短く
     なっていた。

それ以外の単一コードポイント絵文字(ZWJ/肌色トーン以外)は
1ルーンの幅の判定をそのまま信頼し、csvless 側では一切補正しない
— 一度これを上書きする修正を試みて取り消した経緯が下記。

## 曖昧幅を2セルにする端末(`RUNEWIDTH_EASTASIAN=1`)

「…」「▲」「←」や罫線(`┌─┬│`)は East Asian Ambiguous で、端末の設定
(Windows Terminal・iTerm2・WezTerm などの「曖昧幅を全角にする」)によっては
2セルで描かれる。csvless は、Go の慣習であり描画ライブラリ
(`charmbracelet/x/ansi`)も読む `RUNEWIDTH_EASTASIAN` が真のときだけ2セルと
数える(`layout.AmbiguousWide`)。プログラムから端末の設定は分からないので、
利用者が端末に合わせてこの変数を設定する。

曖昧幅のラテン文字(「Æ」「ü」「é」など、U+0080〜U+017F)も、このとき2セルと
数える。go-runewidth は v0.0.32(PR #116)から、これらを
`EastAsianWidth` でも1セルと数えるようになった。描画(displaywidth)は2セルの
ままで、WezTerm(`treat_east_asian_ambiguous_width_as_wide`)と VTE
(GNOME Terminal の曖昧幅の設定)も、ソースを読むと2セルで描く。csvless は
描画と合わせる。

2セルのとき、1セル前提で並べていた箇所を次のように変えた
(2026-11、他ツールの調査を踏まえて決めた)。

| 箇所 | 対応 | 参考にしたツール |
| --- | --- | --- |
| `-border` の罫線 | ASCII(`+`・`-`・`\|`)で描く | neovim は `ambiwidth=double` のとき区切り線を1セルの代替文字にする。fzf は `─` を幅で割った回数だけ並べるが、`│`・`┼` が2セルのままで、密な表では区切りごとに1列失う |
| 1セルの枠での切り詰め | 「…」(2セル)の代わりに、末尾を切ったら `>`、先頭を切ったら `<` を置く(`cutMark`・`frontCutMark`)。結果は枠より広くならない | neovim の切り詰めの印。fzf は収まらない省略記号を削るが、何も印が無いと切り詰めたセルが元のままに見える。最初に使った `.` は、フッターのファイル名がカレントディレクトリに見えた |
| 1セルの列のソート印 | `▲`・`▼`(2セル)の代わりに `^`・`v` | — |
| `-h` のキー列 | `fmt` の `%-*s`(ルーン数)ではなく `layout.Width` で桁を揃える | — |

テストは既定で1セルの前提で書いてある。`RUNEWIDTH_EASTASIAN` は
パッケージの初期化時に読まれ、テストの中からは変えられないので、
`internal/testenv` が次の2つを受け持つ。

- `testenv.Main`: 開発者の環境に `RUNEWIDTH_EASTASIAN` があれば、
  テストバイナリを変数を外して実行し直す。
- `testenv.Wide`: そのテストだけを `RUNEWIDTH_EASTASIAN=1` の子プロセスで
  実行し直す。2セルの挙動のテストはこれを使う。

## うまくいかなかった方法 / うまくいった方法

| | 方法 | 結果 |
| --- | --- | --- |
| ダメだった方法 | 単一コードポイント絵文字のうち、Unicode の絵文字専用ブロック6つ(Misc Symbols/Dingbats, 各種 Pictographs 系)に属するコードポイントを、go-runewidth の判定に関わらず**一律 width=2 として上書き**する(`isInEmojiPresentationBlock`、PR #21/#22) | WSL/Windows Terminal のスクリーンショットだけを根拠にしたため、GNOME Terminal/VTE では逆に列がズレた。csvlens(`unicode-width` 既定値のまま、追加補正なし)は同じ端末・同じデータで揃って表示されており、上書きそのものがバグだったと判明。PR #23 で取り消し |
| うまくいった方法 | go-runewidth の既定判定(`runewidth.RuneWidth`)を**そのまま信頼**し、ZWJ・肌色トーン修飾子を含むセルだけ(`hasClusterRune`)go-runewidth のグラフェムクラスタ対応 `StringWidth`/`Truncate` にフォールバックする、という**最小限の例外**に留める | 複数端末(WSL/Windows Terminal, GNOME Terminal/VTE)・csvlens との横並び比較のいずれでも列が揃う。当時の実装。今は1ルーンの幅を描画と同じ displaywidth から取る(上記「文字幅計算の仕組み」参照) |

「絵文字だから」で一括して幅を決め打ちするのではなく、go-runewidth が実際に測定を誤る(過大・過小に見積もる)ケースだけをピンポイントで補正する方が、端末間の食い違いに巻き込まれにくい。

## 経緯(時系列)

1. **ZWJ/肌色トーンの過大カウント修正**(`e99d72a` ほか) — 実データで
   絵文字を含む列がズレる不具合が報告され、上記の `hasClusterRune`
   フォールバックを実装。CI の lint(生の ZWJ 文字がソースに残っていた)
   とベンチマーク回帰(`TruncateWidth` が同じ文字列を複数回スキャンして
   いた)を追加コミットで修正。ここまでは今も有効な修正。

2. **単一コードポイント絵文字の追加修正を試みる**(`fa45c3e`〜、
   PR #21/#22、**後に取り消し**) — 別の実データ(faker生成のランダム
   絵文字1列、966行)で、ZWJ/肌色トーンを含まない単一コードポイントの
   絵文字の一部(🛍🌨🌧⚕✔☎☍➛➶♗⚇❩✛➳❒🛈🕬 等)が、ある WSL 端末の
   スクリーンショットでは実際より幅2で描画されているように見え、列が
   ズレて見えた。go-runewidth はこれらを `EastAsianWidth`/
   `StrictEmojiNeutral` のどの設定でも幅1と判定していたため、Unicode
   の絵文字専用ブロック6つ(Misc Symbols/Dingbats, 各種 Pictographs 系)
   に属するコードポイントは go-runewidth の判定に関わらず一律 width=2
   として扱う修正を実装し、マージした。

3. **GNOME Terminal で検証すると誤りだと判明**(`7cbce5f`、PR #23、
   **取り消しコミット**) — 同じ実データを GNOME Terminal(Ubuntu, VTE)
   で確認すると、この一律 width=2 化がむしろ列をズレさせていた。
   さらに比較対象の csvlens(Rust製、`unicode-width` クレートの既定値を
   そのまま使い、絵文字幅の追加補正を一切していない)は同じ端末・同じ
   データで完全に揃って表示されていた。つまり go-runewidth
   (および `unicode-width`)の既定判定は最初から正しく、実際にズレて
   いたのは csvless 側で入れた過剰補正だった。該当コミットを打ち消し、
   ZWJ/肌色トーンクラスタの修正(上記1)だけを残した。

## 教訓

- **1つの端末のスクリーンショットだけを根拠に幅表を拡張しない。**
  絵文字の描画幅は端末・フォントのエミュレーション実装に強く依存し、
  「公式に全角と定義された文字(East Asian Width=Wide)」以外は
  端末ごとに解釈が割れる(WSL/Windows Terminal は絵文字用カラー
  フォントへの置換で幅を広げる一方、GNOME Terminal/VTE は Unicode の
  East Asian Width に厳密)。ratatui のコミュニティ議論でも「絵文字幅を
  全端末で正しく返す公式な Unicode の定義は存在しない」と結論づけら
  れている、同種の問題。
- **既存実装と挙動が違う既製ツール(csvlens 等)がある場合は、まず
  そちらと同じ端末で直接比較して「本当にこちらが間違っているか」を
  確認してから手を入れる。** 今回、csvlens との横並び比較が無ければ
  誤った修正をそのまま残していた可能性が高い。
- 国旗ペアは以前、go-runewidth の `StringWidth` が1セルと数えるため
  フォールバックから外していた。displaywidth は2セルと数えるので、
  今はフォールバックに含めている(切り詰めでペアを分けないため)。
- **端末で幅を確かめるときは、スクリーンショットではなくカーソル位置の
  問い合わせ(`ESC[6n`)を使う。** 2026-11 の調査では、`LANG=ja_JP.UTF-8`
  のときの「…」の数え違いが本当の原因だったのに、スクリーンショットの
  目測から「Windows Terminal が 🚐 を3セルで描く」と誤って推定しかけた。
  herdr と tmux 3.4 に問い合わせると、🚐 も ☘️ も2セル、「…」は1セルだった。
- VS16 付きの絵文字を2セルと数えるのは、グラフェム単位で幅を数える端末
  (herdr、tmux 3.4、Windows Terminal)に合わせた選択。コードポイント単位で
  数える端末では、VS16 付きの絵文字を含む行が1セルずれうる(該当する端末は
  未確認)。
