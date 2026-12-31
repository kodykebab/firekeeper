#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
python3 -m venv .tmp/docs
.tmp/docs/bin/pip install mkdocs-material==9.8.3
.tmp/docs/bin/mkdocs build
