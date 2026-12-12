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

## 部署形态（待办）

- 现在是 Python 守护进程（`platform/paddle/pp_tables.py`），首次加载模型 ~40s，之后每页 15–25s（CPU）
- 生产建议：模型导出 ONNX，用 onnxruntime 在 Go 里直接推理，去掉 Python 依赖
- 模型按需下载（~7MB + 版面模型 ~5MB），不进主二进制
