#!/usr/bin/env bash
# 对目录下所有 PDF 跑一遍 extract，输出耗时与路由分布。
# 用法: tests/bench.sh [目录] [额外参数...]
set -euo pipefail
DIR="${1:-tests/corpus}"
shift || true
BIN="${BIN:-bin/megrez}"
[ -x "$BIN" ] || { echo "build first: make build" >&2; exit 1; }
if [ ! -d "$DIR" ]; then echo "no corpus dir: $DIR" >&2; exit 1; fi
printf '%-44s %8s %8s %6s %s\n' file ms pages type engines
for f in "$DIR"/*.pdf; do
  [ -e "$f" ] || continue
  out=$("$BIN" extract "$f" --json /tmp/megrez-bench.json 2>&1 >/dev/null | tail -1 || true)
  stats=$(python3 - <<'PY' /tmp/megrez-bench.json
import json,sys
try:
    d=json.load(open(sys.argv[1]))
except Exception:
    print("0 0 err -"); raise SystemExit
m=d["megrez"]
print(f'{m["elapsed_ms"]} {d["source"]["pages"]} {m["pdf_type"]} {",".join(m["engines"].keys())}')
PY
)
  set -- $stats
  printf '%-44s %8s %8s %6s %s\n' "$(basename "$f")" "$1" "$2" "$3" "$4"
done
