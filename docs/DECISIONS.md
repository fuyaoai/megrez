# 决策记录（外部调研 → 采纳/不采纳）

来源：`research/R1-parsing.md`、`R2-routing.md`、`R3-protocol.md`（2026-12-12，源码级核对）。

## 采纳

| 结论 | 来源 | 落地位置 |
|---|---|---|
| 双层 PDF 判据是 **Tr∈{3,7}**（不是"文字少"） | OCRmyPDF `_contentstream.py` | `internal/content/interp.go` 的 `render==3||7` |
| 字符数单独不可用来判扫描件，需与图像/覆盖率/编码健康联合 | OCRmyPDF `info.py` | `route.Decide` 的多信号决策 |
| 表格 lattice：`snap/join tolerance=3`、`edge_min_length=3` | pdfplumber `table.py` | `internal/table` 常数 |
| GFM 无合并单元格：只在锚点写文字 | Markdown 约定 | `layout.Table.Markdown` |
| 置信度**不可跨引擎比**，且必须标来源 | PaddleOCR/Tesseract/Vision 口径不同 | `docs/PROTOCOL.md` §2.3 |
| **WinRT 不提供逐词置信度** | OpenCvSharp/WinRT 接口 | Windows 适配器改 `conf:-1`；Go 侧按"未测量=0.75"处理，不伪装成 0.95 |
| 无 GT 校验优先"冲突定位"（span 级 diff），不是整页分数 | olmOCR-Bench | `docs/ROUTING.md` L2 判据卡 |
| defer 是成本决策（可形式化） | learning-to-defer | L1/L2/L3 分层 |

## 未采纳（本轮不做，留痕）

| 建议 | 原因 |
|---|---|
| 坐标改 **top-left display frame**（R3 建议） | 与 PDF 原生一致、无损、实现简单；转换只需 `y' = page.h - y - h`。已在协议里写死 `origin=bottom-left`，需要时由调用方转。将来若做标注 UI 再加 `display_bbox` 字段 |
| 置信度拆成 `layout_class / text_recognition / calibrated` 三类 | 当前只输出一种（识别置信度），拆三类是 v2；现在拆会给出并不存在的校准值 |
| MCP 拆 5 个工具（probe/extract/get_blocks/verify/render_page） | v1 先 3 个（probe/extract/verify）；`get_blocks`（分页拉取）与 `render_page`（给 agent 看图）在 `docs/PROTOCOL.md` §5 标为 v2 |
| 扁平 blocks + 树引用（放弃嵌套） | 已经就是扁平的（`pages[].blocks[]`），无 conflict |
| XY-Cut++ 完整四阶段（pre-mask/pre-cut/密度驱动/跨模态回填） | 依赖版面模型；当前是无模型退化版（纯 XY-Cut + 行聚类）。论文参数（β=1.3、θ_v=0.9）记在 `research/R1` §4.4 |

## 待办（来自调研的"未验证"项）

1. 阈值全部是起点值，需 30–100 份真实文档标定（ROUTING §5 已给流程）
2. `GlyphLessFont`/`Occulta` 字体名判据未实现（只在 Tr 上有判据）
3. 内容流未递归 **Form XObject**：文字藏在 Form 里的页可能被误判为图片页（多跑一次 OCR，不出错）
4. `pymupdf` 侧证据（`get_texttrace`）仅作参考，本实现不依赖 PyMuPDF
5. WinRT 真机行为（无 conf、`MaxImageDimension`）未在真机复核
