"""Prints what openpyxl finds to be different between two workbooks."""

import sys

import openpyxl


def describe(path):
    """All that a save could lose or change, by where it is."""
    book = openpyxl.load_workbook(path, rich_text=True)
    found = {"sheets": [(s.title, s.sheet_state) for s in book._sheets]}
    for sheet in book.chartsheets:
        found[sheet.title + " charts"] = charts(sheet)
    for sheet in book.worksheets:
        name = sheet.title
        for row in sheet.iter_rows():
            for cell in row:
                at = f"{name}!{cell.coordinate}"
                if cell.value is not None:
                    found[at] = getattr(cell.value, "text", cell.value)
                    found[at + " type"] = cell.data_type
                if cell.has_style:
                    found[at + " style"] = [
                        cell.number_format, cell.font, cell.fill, cell.border, cell.alignment, cell.protection,
                    ]
                if cell.comment:
                    found[at + " comment"] = (cell.comment.author, cell.comment.text)
                if cell.hyperlink:
                    found[at + " link"] = (cell.hyperlink.target, cell.hyperlink.location)
        for table in sheet.tables.values():
            at = f"table {table.name} "
            columns = [c.name for c in table.tableColumns]
            header = [str(c.value) for c in sheet[table.ref][0]]
            found[at + "columns"] = columns
            found[at + "range"] = (table.ref, table.tableStyleInfo.name)
            if header != columns:  # Excel refuses the file
                found[at + "is broken"] = header
        found[name + " merged"] = sorted(str(r) for r in sheet.merged_cells.ranges)
        found[name + " conditional formats"] = [(str(f.sqref), [r for r in f.rules]) for f in sheet.conditional_formatting]
        found[name + " validations"] = sheet.data_validations.dataValidation
        found[name + " widths"] = {k: (d.width, d.hidden) for k, d in sheet.column_dimensions.items()}
        found[name + " heights"] = {k: (d.height, d.hidden) for k, d in sheet.row_dimensions.items()}
        found[name + " panes"] = sheet.freeze_panes
        found[name + " charts"] = charts(sheet)
    return {at: repr(value) for at, value in found.items()}


def charts(sheet):
    return [
        (type(c).__name__, [(s.tx and s.tx.strRef.f, s.val.numRef.f) for s in c.series])
        for c in sheet._charts
    ]


def main():
    sys.stdout.reconfigure(encoding="utf-8", newline="\n")
    was, now = describe(sys.argv[1]), describe(sys.argv[2])
    for at in sorted(was.keys() | now.keys()):
        if was.get(at) != now.get(at):
            print(f"{at}: {was.get(at)} -> {now.get(at)}")


main()
