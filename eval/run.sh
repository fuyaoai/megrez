#!/usr/bin/env bash
# Megrez 自建评测集 · 一条命令复现
#   bash eval/run.sh
# 产出：eval/out/<样本>.md / .json + eval/metrics.tsv
set -u
cd "$(dirname "$0")/.."
BIN=./bin/megrez
mkdir -p eval/out
printf 'sample\tpages\ttype\tengines\telapsed_ms\tblocks\theadings\ttables\tlists\tsuspects\tempty_pages\tmd_chars\n' > eval/metrics.tsv
for f in eval/samples/*.pdf; do
  name=$(basename "$f" .pdf)
  "$BIN" extract "$f" --json "eval/out/$name.json" --md "eval/out/$name.md" >/dev/null 2>&1
  python3 - "$name" "eval/out/$name.json" "eval/out/$name.md" >> eval/metrics.tsv <<'PY'
import json,sys,os
name,jp,mp=sys.argv[1:4]
d=json.load(open(jp))
b=[];sus=0;empty=0
for p in d['pages']:
    blocks=p.get('blocks') or []
    b+=blocks
    sus+=len(p.get('suspects') or [])
    if not blocks: empty+=1
from collections import Counter
c=Counter(x['type'] for x in b)
md=open(mp).read() if os.path.exists(mp) else ''
print('\t'.join(map(str,[name,d['source']['pages'],d['megrez']['pdf_type'],
  '+'.join(d['megrez']['engines']),d['megrez']['elapsed_ms'],len(b),
  c.get('heading',0),c.get('table',0),c.get('list',0),sus,empty,len(md.strip())])))
PY
done
column -t -s $'\t' eval/metrics.tsv | sed -n '1,40p'
