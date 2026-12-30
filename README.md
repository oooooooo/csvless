# csvless

A fast, less-like TUI viewer and editor for massive CSV/XLSX files.

## Install

```shell
brew install oooooooo/tap/csvless
go install github.com/oooooooo/csvless/cmd/csvless@latest
```

## Usage

```shell
csvless data.csv
csvless book.xlsx
csvless a.csv b.csv
unzip -p data.zip data.csv | csvless
unzip -p data.zip data.csv | iconv -f CP932 -t UTF-8 | csvless
sqlite3 -csv -header app.db 'select * from users' | csvless
csvless -h
```

## Keys

Movement and paging follow `less`/`vi`.

| Key | Action |
| --- | --- |
| `/` `?` `n` `N` | Search (regex) |
| `&` | Filter rows (`Tab`: `>`, `<`, `=`, regex) |
| `s` | Sort: ascending → descending → off |
| `S` | Column sum/avg/min/max |
| `Esc` / `Ctrl-c` | Stop a running search, filter, sort or `S` |
| `v` | Edit cell in `$EDITOR` |
| `y` / `p` | Copy / paste (Linux: `xclip`, `xsel` or `wl-clipboard`) |
| `U` | Restore cell |
| `w` | Save |
| `gt` / `gT` / `:n` / `:p` | Next / previous sheet or file |
| `H` | All keys |

## Saving

| Opened from | Edits are written |
| --- | --- |
| CSV file | **Immediately, over the original, without confirmation** |
| `.xlsx` / `.xlsm` | On `w` (whole workbook) |
| stdin | On `w` (asks for a path) |

Edits to a CSV file made before background indexing finishes are written
when it finishes. Unedited CSV rows are written back byte-for-byte. If the file
changed on disk since csvless opened it, is read-only, or has other hard links,
the save is refused and edits are kept; `w` then asks whether to overwrite it
(which leaves the other hard links with the old contents) or save a copy.
Saving to a symlink writes the file it points at and keeps the link.

## License

[MIT](LICENSE)
