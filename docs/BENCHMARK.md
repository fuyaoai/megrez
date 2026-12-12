# 外部基准：opendataloader-bench（2026-12-12）

## 口径

- 语料：200 份 PDF（英文为主，学术/出版类，来自 DP-Bench），人工 ground truth
- 指标：NID（阅读顺序，词级归一化插入删除距离）、TEDS（表格树编辑距离）、MHS（标题层级）
- 评测器：仓库自带 `src/evaluator.py`（Apache-2.0），我们用 `uv` 原样跑，未改其代码
- 我们的预测：`megrez extract --md`（纯本地，未接模型，未做任何针对该语料的调参）

## 结果

| 指标 | Megrez | 榜单区间（12 引擎） | 位置 |
|---|---|---|---|
| **NID 阅读顺序** | **0.8285** | 0.934（hybrid）～ 0.844（markitdown） | 第 12/12（仅次于 markitdown） |
| **TEDS 表格** | **0.1543** | 0.928（hybrid）～ 0.0 | 第 11/13（仅高于两个 0 分引擎） |
| **MHS 标题** | **0.4397** | 0.824（docling）～ 0.0 | 第 10/13（与 pymupdf4llm 0.412 基本并列） |
| **Overall** | **0.6758** | 0.907（hybrid）～ 0.576（liteparse） | 约第 10/12 |

速度：200 份 **约 20 秒**（中位 113ms/份）；对照 marker 53.9s/页、docling 0.76s/页、nutrient 0.008s/页。

## 结论

1. **阅读顺序已接近可用**（0.83），主要短板是**表格**（0.15 vs 榜首 0.93）和**标题**（0.41 vs 0.82）。
2. 表格差距的根因是**无边框表**：学术 PDF 的表没有矢量线，我们只做了 lattice（有线框）策略；按行带 + 列锚点的启发式写了一版（`MEGREZ_ALIGNED=1`），在本语料上未能稳定触发，暂不默认开启。
3. 双栏排版用边距众数做分栏（`MEGREZ_GUTTER=1`），在 17 份文档上提升、29 份上变差，默认关闭——分栏不是简单"切一刀"，需要按栏内行宽一致性做的更细判据。
4. 该语料不含中文、几乎全是文字层 PDF，**测不到我们的强项**（中文法律文书、扫描件路由、存疑标注）。自建评测集仍是真正的验收门。

## 实验记录（2026-12-12 第二轮）

| 改动 | NID | TEDS | MHS | Overall | 取舍 |
|---|---|---|---|---|---|
| 起始 | 0.833 | 0.154 | 0.409 | 0.671 | — |
| 板块→栏分带排序 | 0.829 | 0.154 | **0.440** | **0.676** | ✅ 默认开 |
| 无框表（行带+边缘锚点） | 0.798 | **0.301** | 0.425 | 0.665 | ❌ 吞正文，默认关（`MEGREZ_ALIGNED=1`） |
| 边距众数分栏 | 0.806 | 0.154 | 0.392 | 0.651 | ❌ 默认关（`MEGREZ_GUTTER=1`） |

分析与前三名的差距拆解见 [`ANALYSIS-TOP-ENGINES.md`](ANALYSIS-TOP-ENGINES.md)。

## 复现

```bash
# 1) 取语料与评测器
curl -L -o bench.tar.gz https://codeload.github.com/opendataloader-project/opendataloader-bench/tar.gz/refs/heads/main
tar xzf bench.tar.gz && cd opendataloader-bench-main
# 2) 用 megrez 生成预测
for f in pdfs/*.pdf; do megrez extract "$f" --md "prediction/megrez/markdown/$(basename "$f" .pdf).md"; done
# 3) 评测
uv sync && uv run src/evaluator.py --engine megrez
```

原始评测输出：`docs/benchmark-megrez-evaluation.json`。

## 自建评测集（2026-12-12 起 · 真正的验收门）

官方基准是英文文字层 PDF，**测不到我们的目标场景**（中文法律/政府文书、扫描件路由、存疑标注）。自建集放在 `eval/`：

- 15 份真实文档（文字层公文 / 判决书 / 庭审笔录 / 账本扫描 / 手写协议 / 设计排版 / 英文长文），**副本**入 `eval/samples/`，原件不动，**未针对样本调参**
- 复现：`bash eval/run.sh` → `eval/metrics.tsv` + `eval/out/*.md|json`
- 报告：`eval/report.md`（四类文档的实际表现 + 5 个真问题 + 修复顺序）

第一轮结论：文字层中文法律文书 5–28ms、结构可用；扫描件文字抓得住但**表格 0 重建、标题过判（s11 97/757 = 12.8%）**；账本类扫描输出不能用于对账。已修 1 个（`blocks` 恒为数组）。
