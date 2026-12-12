# 表格模型后端（可选）

## 结论（2026-12-12 实测）

| 模型 | 体积 | TEDS（文档45 / 47） | 单页耗时 |
|---|---|---|---|
| **SLANet_plus**（PP-Structure） | **6.9 MB** | **0.972 / 0.958** | 17–18s（CPU，无竞争） |
| SLANeXt_wired（PP-Structure） | 351 MB | 0.971 / 0.958 | 33–100s |
| 我们自己的规则（lattice + 对齐） | 0 | 0.154 | 1ms |

**6.9MB 的 SLANet_plus 与 351MB 的 SLANeXt_wired 精度相同，速度更快。**

## 关键前提：必须先做版面检测

第一次实验把整页图片直接喂给表格模型（关掉 layout detection），TEDS 掉到 **0.391**——模型把整页正文当成一张表。
打开版面检测（先定位表格区域，再识别）后才是 0.97。**版面检测不是可选项。**

## 用法

```bash
megrez extract doc.pdf --md out.md --tables-model=pp
```

环境变量：
- `MEGREZ_PP_PYTHON`：python 解释器（默认 `python3`）
- `MEGREZ_PP_SCRIPT`：`platform/paddle/pp_tables.py` 路径

触发条件：页面出现 `Table N` / `表 N` 题注，或规则引擎已检测到表格。其余页面完全不走模型（保持 1ms 快路径）。

## 轻装方案（定版，2026-12-12）

不做 OCR、不用单元格检测模型，文字全部取自 PDF 文字层：

| 模型 | 体积 | 作用 |
|---|---|---|
| PP-DocLayout-M | 22.6 MB | 版面（默认） |
| PP-DocLayout-L | 124 MB | 版面（页面像有表格时用） |
| SLANet_plus | 6.9 MB | 表格结构 |
| PP-LCNet_x1_0_table_cls | 6.6 MB | 表格分类 |

合计 152 MB（完整 PP 方案 615 MB）。基准：overall **0.7719** / NID 0.8548 / TEDS 0.7296 / MHS 0.5616。

实现：`platform/paddle/pp_struct.py`（结构 tokens + 单元格多边形）→ Go `internal/table/slanet` 负责按 PDF 文字层填字并生成 HTML。

**扫描件表格**：文字层为空时单元格会是空的，此时需要系统 OCR 先出文字——这条路径已接通但未评测。

## 部署形态（待办）

- 现在是 Python 守护进程（`platform/paddle/pp_tables.py`），首次加载模型 ~40s，之后每页 15–25s（CPU）
- 生产建议：模型导出 ONNX，用 onnxruntime 在 Go 里直接推理，去掉 Python 依赖
- 模型按需下载（~7MB + 版面模型 ~5MB），不进主二进制
