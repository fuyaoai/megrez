"""把 megrez 的 markdown 输出转成 DP-Bench 的 prediction JSON。

DP-Bench 的评测是文本级（fuzz.ratio），坐标只用于按 GT 区域过滤；
我们提交文本 + 顺序即可（Google 的提交坐标全是 0 也能上榜）。
表格用 markdown 里的 HTML <table>，DP-Bench 的 TEDS 读 html 字段。
"""
import json, os, re, sys, glob

src, out = sys.argv[1], sys.argv[2]
pred = {}
for f in sorted(glob.glob(os.path.join(src, "*.md"))):
    name = os.path.basename(f)[:-3] + ".pdf"
    md = open(f, encoding="utf-8", errors="ignore").read()
    els, i = [], 0
    # 按空行切段；<table> 单独成元素
    for chunk in re.split(r"\n\s*\n", md):
        chunk = chunk.strip()
        if not chunk:
            continue
        html = ""
        text = chunk
        cat = "paragraph"
        if "<table" in chunk:
            html = chunk
            text = ""
            cat = "table"
        els.append({
            "coordinates": [{"x": 0, "y": 0}] * 4,
            "category": cat,
            "id": i,
            "content": {"text": text, "html": html, "markdown": chunk},
        })
        i += 1
    pred[name] = {"elements": els, "time_sec": 0.0, "file_size_mb": 0.0}

json.dump(pred, open(out, "w"), ensure_ascii=False)
print(f"{len(pred)} docs -> {out}")
