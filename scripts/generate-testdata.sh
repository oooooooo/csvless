#!/bin/bash

set -ex

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TESTDATA="$ROOT_DIR/testdata"

mkdir -p "$TESTDATA"

faker -size 1MB -d ',' > "$TESTDATA/faker-comma.csv"
faker -size 1MB -d ';' > "$TESTDATA/faker-semicolon.csv"
faker -size 1MB -d tab > "$TESTDATA/faker-tab.csv"

cd "$TESTDATA"

python3 << 'EOF'
import pandas as pd
import pathlib as p

files = [
    ('faker-comma.csv', ','),
    ('faker-semicolon.csv', ';'),
    ('faker-tab.csv', '\t')
]

with pd.ExcelWriter('sample.xlsx') as writer:
    for file_path, sep in files:
        df = pd.read_csv(file_path, sep=sep)
        sheet_name = p.Path(file_path).stem[:31]
        df.to_excel(writer, sheet_name=sheet_name, index=False)
EOF
