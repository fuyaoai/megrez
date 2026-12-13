#!/usr/bin/env python3
"""中文评测：不依赖人工标注的弱真值（weak-GT）。

为什么不用人工标注：中文没有词间空格，字符集覆盖率本身就极可靠——PDF 文字层
里有的字，输出里必须也有；输出里多出来的字，一定是重复或幻觉。

参考实现用 pypdfium2（与 megrez 完全独立的 PDF 解析器），这样参考与被测不会
共享同一个 bug。

指标：
  cov       字符覆盖率  |ref ∩ out| / |ref|   —— 漏字
  extra     多余字符率  |out - ref| / |out|   —— 重复/幻觉
  page_min  最差页的覆盖率                    —— 整页丢失
  empty     空白页数
  garble    疑似乱码行占比（连续非文字字符、重复片段）

用法：
  python3 bench/zh_eval.py --samples eval/samples/zh --out eval/zh-report.md
"""
from __future__ import annotations

import argparse
import collections
import glob
import os
import re
import subprocess
import sys
import tempfile

import pypdfium2 as pdfium

# 只统计"有意义的字符"：中日韩统一表意文字、拉丁字母、数字。
# 标点与空白不计——它们受换行、连字、空格处理影响，噪声大。
MEANINGFUL = re.compile(r"[0-9A-Za-z\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff]")
# HTML comments carry our page anchors; they are not content
COMMENT = re.compile(r"<!--.*?-->", re.S)


def ref_text(pdf: str) -> list[str]:
    """每一页的文字层（独立实现）。"""
    doc = pdfium.PdfDocument(pdf)
    out = []
    for i in range(len(doc)):
        try:
            out.append(doc[i].get_textpage().get_text_range())
        except Exception:
            out.append("")
    return out


def page_chars(s: str) -> collections.Counter:
    return collections.Counter(MEANINGFUL.findall(s))


def split_pages(md: str, n: int) -> list[str]:
    """md 已去掉注释；这里只按锚点切分（调用方需在 strip 前调用）"""
    """把 markdown 按页切开。megrez 用 `<!-- page N -->` 分隔（若有），
    否则按字符均分——均分只用于「整页丢失」的粗判。"""
    marks = re.split(r"<!--\s*page\s+(\d+)\s*-->", md)
    if len(marks) > 1:
        pages = {}
        for i in range(1, len(marks), 2):
            pages[int(marks[i])] = marks[i + 1]
        return [pages.get(i, "") for i in range(1, n + 1)]
    return [md]


def garble_ratio(md: str) -> float:
    """疑似乱码行：极短且不含任何有意义字符，或同一片段重复出现。"""
    lines = [l.strip() for l in md.splitlines() if l.strip()]
    if not lines:
        return 0.0
    bad = 0
    seen = collections.Counter()
    for l in lines:
        core = "".join(MEANINGFUL.findall(l))
        if len(l) > 3 and not core:
            bad += 1
            continue
        if len(core) >= 6:
            seen[core] += 1
    repeated = sum(c - 1 for c in seen.values() if c > 3)
    return (bad + repeated) / max(len(lines), 1)


def run_one(pdf: str, bin_path: str, extra: list[str]) -> dict:
    with tempfile.TemporaryDirectory() as td:
        md_path = os.path.join(td, "out.md")
        # page anchors let us score per page; they are HTML comments, so they do
        # not disturb the text comparison
        cmd = [bin_path, "extract", pdf, "--md", md_path, "--page-anchors"] + extra
        proc = subprocess.run(cmd, capture_output=True, text=True, timeout=1800)
        if proc.returncode != 0 or not os.path.exists(md_path):
            return {"error": (proc.stderr or "").strip()[:300]}
        md = open(md_path, encoding="utf-8", errors="ignore").read()

    raw_md = md
    refs = ref_text(pdf)
    ref_all = collections.Counter()
    for r in refs:
        ref_all += page_chars(r)
    md = COMMENT.sub("", raw_md)  # page anchors are not content
    out_all = page_chars(md)

    # 没有文字层的扫描件不能算覆盖率（分母是 0），要单独归类：它考的是 OCR。
    if sum(ref_all.values()) < 20:
        return {
            "pages": len(refs),
            "ref_chars": sum(ref_all.values()),
            "out_chars": sum(out_all.values()),
            "scan": True,
            "cov": None,
            "extra": None,
            "page_min": None,
            "page_mean": None,
            "empty_pages": None,
            "garble": garble_ratio(md),
        }

    inter = sum((ref_all & out_all).values())
    cov = inter / sum(ref_all.values())
    extra = max(0, sum(out_all.values()) - inter) / max(sum(out_all.values()), 1)

    # 页级：参考页有字、输出对应页没字 → 整页丢失
    out_pages = [COMMENT.sub("", p) for p in split_pages(raw_md, len(refs))]
    page_cov = []
    empty = 0
    if len(out_pages) == len(refs) and len(refs) > 1:
        for r, o in zip(refs, out_pages):
            rc = sum(page_chars(r).values())
            if rc < 20:
                continue
            oc = sum((page_chars(r) & page_chars(o)).values())
            page_cov.append(oc / rc)
            if oc / rc < 0.2:
                empty += 1

    return {
        "pages": len(refs),
        "ref_chars": sum(ref_all.values()),
        "out_chars": sum(out_all.values()),
        "scan": False,
        "cov": cov,
        "extra": extra,
        "page_min": min(page_cov) if page_cov else None,
        "page_mean": sum(page_cov) / len(page_cov) if page_cov else None,
        "empty_pages": empty,
        "garble": garble_ratio(md),
    }


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--samples", default="eval/samples/zh")
    ap.add_argument("--bin", default="bin/megrez")
    ap.add_argument("--out", default="")
    ap.add_argument("--tables-model", default="off")
    ap.add_argument("--limit", type=int, default=0)
    ap.add_argument("--redact", action="store_true",
                    help="replace file names with sample-01… in the report (for publishing)")
    args = ap.parse_args()

    pdfs = sorted(glob.glob(os.path.join(args.samples, "*.pdf")))
    if args.limit:
        pdfs = pdfs[: args.limit]
    if not pdfs:
        print(f"no pdfs in {args.samples}", file=sys.stderr)
        return 1

    extra = []
    if args.tables_model != "off":
        extra += ["--tables-model", args.tables_model]

    rows = []
    for idx, p in enumerate(pdfs):
        name = os.path.basename(p)
        if args.redact:
            name = f"sample-{idx + 1:02d}"
        try:
            r = run_one(p, args.bin, extra)
        except Exception as e:  # noqa: BLE001
            r = {"error": repr(e)[:200]}
        rows.append((name, r))
        if "error" in r:
            print(f"  {name}: ERROR {r['error'][:80]}", file=sys.stderr)
        elif r.get("scan"):
            print(f"  {name}: 页{r['pages']:>3} 扫描件（无文字层，输出 {r['out_chars']} 字）", file=sys.stderr)
        else:
            print(
                f"  {name}: 页{r['pages']:>3} 覆盖{r['cov']:.3f} 多余{r['extra']:.3f} "
                f"最差页{(r['page_min'] or 0):.3f} 空页{r['empty_pages']} 乱码{r['garble']:.3f}",
                file=sys.stderr,
            )

    ok = [(n, r) for n, r in rows if "error" not in r and not r.get("scan")]
    scans = [(n, r) for n, r in rows if "error" not in r and r.get("scan")]
    def mean(k):
        vals = [r[k] for _, r in ok if r.get(k) is not None]
        return sum(vals) / len(vals) if vals else 0.0

    lines = ["# 中文评测（弱真值）", ""]
    lines.append(
        f"样本 {len(rows)} 份：有文字层 {len(ok)} 份（算覆盖率）、扫描件 {len(scans)} 份"
        f"（无文字层，考 OCR，单列）。参照 = pypdfium2 文字层。"
    )
    lines.append("")
    lines.append("| 指标 | 均值 | 含义 |")
    lines.append("|---|---|---|")
    lines.append(f"| 字符覆盖率 | **{mean('cov'):.4f}** | 文字层里的字，输出里有多少（漏字） |")
    lines.append(f"| 多余字符率 | {mean('extra'):.4f} | 输出里多出来的字（重复/幻觉） |")
    has_pages = any(r.get("page_mean") is not None for _, r in ok)
    if has_pages:
        lines.append(f"| 页均覆盖率 | {mean('page_mean'):.4f} | 逐页算再平均（惩罚局部塌陷） |")
        lines.append(f"| 最差页覆盖率 | {min((r['page_min'] or 1) for _, r in ok):.4f} | 单页最差 |")
        lines.append(f"| 整页丢失 | {sum(r['empty_pages'] or 0 for _, r in ok)} 页 | 覆盖率 <20% 的页数 |")
    else:
        lines.append("| 页级指标 | 不可用 | 输出里没有页码标记，无法按页比对（待办） |")
    lines.append(f"| 疑似乱码 | {mean('garble'):.4f} | 无意义行占比 |")
    lines.append("")
    lines.append("| 样本 | 页 | 覆盖率 | 多余 | 最差页 | 空页 | 乱码 |")
    lines.append("|---|---|---|---|---|---|---|")
    for n, r in sorted(rows, key=lambda x: x[1].get("cov") if x[1].get("cov") is not None else 2):
        if "error" in r:
            lines.append(f"| {n} | - | ERROR | | | | {r['error'][:40]} |")
            continue
        if r.get("scan"):
            lines.append(f"| {n} | {r['pages']} | 扫描件 | 输出{r['out_chars']}字 | | | {r['garble']:.3f} |")
            continue
        pm = f"{r['page_min']:.3f}" if r.get("page_min") is not None else "-"
        ep = str(r["empty_pages"]) if r.get("empty_pages") is not None else "-"
        lines.append(
            f"| {n} | {r['pages']} | {r['cov']:.3f} | {r['extra']:.3f} | {pm} | {ep} | {r['garble']:.3f} |"
        )

    report = "\n".join(lines)
    if args.out:
        os.makedirs(os.path.dirname(args.out) or ".", exist_ok=True)
        open(args.out, "w", encoding="utf-8").write(report + "\n")
        print(f"\n报告 → {args.out}", file=sys.stderr)
    else:
        print(report)
    return 0


if __name__ == "__main__":
    sys.exit(main())
