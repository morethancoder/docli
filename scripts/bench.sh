#!/usr/bin/env bash
# Run the docli benchmark (bench/README.md): the same docs questions asked
# three ways through the Antigravity CLI, then graded. It resumes: runs that
# are already saved in bench/raw/ are not repeated. Delete bench/raw/ to
# start over. BENCH_MODELS (comma separated) picks other models,
# BENCH_WAYS other ways; BENCH_RAW and BENCH_OUT move the runs and the report.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/_lib.sh

require_cli agy "install the Antigravity CLI"
require_cli docli "make install"
require_cli python3 "https://www.python.org"

step "runs (models side by side, about 20 minutes for the full set)"
python3 bench/run.py run < /dev/null
step "report"
python3 bench/run.py report > /dev/null
ok "wrote bench/RESULTS.md and bench/results.json"
