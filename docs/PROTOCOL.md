# docvision 证据包协议 v1

> 状态：草案（0.2.x）。协议名 `docvision/1`。本文件是**规范**，代码按它实现；改动必须先改这里。

## 0. 设计原则

1. **出证据，不出结论。** 模块负责把"能判断的东西"摆齐（信号、坐标、置信度、可疑清单），最终判断权在调用方或 agent。
2. **一切可追溯。** 每个块都要能回答：来自第几页、哪个引擎、什么坐标、置信度多少。
3. **确定性优先。** 同一输入 + 同一引擎 → 字节级相同的输出（模型增强页除外，会标 `engine=model:*`）。
4. **坐标只用一个空间。** 全文档统一用 **PDF 点（1/72 inch）+ 页面左下角为原点**，块/表格/单元格都给 `[x, y, w, h]`，`y` 是**底边**。
5. **保守标注。** 不确定就标出来（`⟪?…?⟫`），绝不把猜测洗成事实。

## 1. 顶层结构

```json
{
  "docvision": {
    "version": "0.2.0",
    "schema": "docvision/1",
    "elapsed_ms": 7,
    "pdf_type": "text | scanned | mixed | empty",
    "engines": {"pdf:text-layer": 3, "system-ocr": 1},
    "warnings": ["..."]
  },
  "source": {
    "path": "/abs/path.pdf",
    "name": "contract.pdf",
    "bytes": 238118,
    "pages": 4,
    "sha256": "…"
  },
  "pages": [ Page ]
}
```

`pdf_type` 是**文档级**归类；`pages[].route.decision` 才是逐页真相。两者不一致是正常的（混合文档）。

## 2. Page

| 字段 | 类型 | 说明 |
|---|---|---|
| `page` | int | 1 起 |
| `width` / `height` | float | 点；已按 `/Rotate` 换成"阅读方向"的宽高 |
| `rotate` | int | 0/90/180/270 |
| `route` | Route | 本页走了哪条路径、为什么 |
| `signals` | Signals | 路由用的原始测量值（可复核） |
| `blocks` | Block[] | 阅读顺序排列 |
| `tables` | Table[] | 与 blocks 互斥区域（同一区域不会两边都出） |
| `suspects` | Suspect[] | 可疑清单 |

### 2.1 Route

```json
{"decision": "extract | ocr_system | enhance",
 "confidence": 0.85,
 "reasons": ["text layer has 1312 chars (0.53 per 1k pt²), garbage 0.00"],
 "engine": "pdf:text-layer | pdf:ocr-layer | system-ocr | model:<name>"}
```

- `extract`：文字层可信，直接用
- `ocr_system`：走系统 OCR（macOS Vision / Windows WinRT）
- `enhance`：送模型重认（需要配置 `DOCV_MODEL_URL`）
- `confidence < 0.6` 时调用方**不应该**把结果当定论

### 2.2 Signals

| 字段 | 含义 |
|---|---|
| `chars` / `invisible_chars` | 可见字符数 / 不可见（Tr=3，双层 PDF 的 OCR 层）字符数 |
| `unmapped` | 有字形但解不出 Unicode 的码位数（字体编码损坏的强信号） |
| `text_ops` / `image_ops` / `path_ops` | 内容流里 Tj/TJ、Do、路径操作符数量 |
| `glyphs` | 解码出的字符对象数 |
| `chars_per_pt2` | `chars / (页面面积/1000)`，用于跨纸张尺寸比较 |
| `garbage_ratio` | 控制字符/U+FFFD/私有区/连排重复标点的占比 |
| `invisible_pct` | 不可见字符占全部字符比 |

### 2.3 Block

```json
{"id": "p3-b2",
 "type": "heading | paragraph | list | table | figure",
 "bbox": [72.0, 640.5, 451.2, 18.0],
 "text": "一、申请公开的政府信息",
 "level": 2,
 "confidence": 0.95,
 "engine": "pdf:text-layer",
 "lines": 1}
```

- `type=table` 的块不重复输出单元格文本（表格走 `tables[]`）
- `confidence`：文字层默认 0.95；OCR 取行置信度均值；模型的块 0.75
- 低置信块正文会被包成 `⟪?原文?⟫(置信度 0.42)` —— 这是有意的：**别让下游以为是准的**

### 2.4 Table / Cell

```json
{"bbox": [33.7, 613.0, 117.7, 96.0], "rows": 4, "cols": 3, "score": 1.0,
 "cells": [{"row_span":1,"col_span":1,"bbox":[…],"text":"内容发布"}]}
```

- `score` = 有文字的单元格占比（0–1），< 0.5 的表应当人工复核
- GFM 没有合并单元格语法：`col_span > 1` 时，markdown 里只在锚点单元格写文字，其余留空

### 2.5 Suspect

```json
{"bbox": [0, 0, 595, 842], "reason": "low_confidence_ocr",
 "detail": "5 of 12 lines below 0.55 confidence",
 "suggestion": "enhance"}
```

| reason | 含义 | 建议动作 |
|---|---|---|
| `broken_encoding` | 字体编码损坏（乱码/私有区） | enhance |
| `embedded_ocr_layer` | 只有不可见 OCR 层，质量未知 | enhance |
| `low_confidence_ocr` | 系统 OCR 自己没把握 | enhance |
| `empty_ocr` | OCR 一个字都没出来 | enhance / review |
| `empty_page` | 既无文字也无图像 | review |
| `sparse_ocr` | 扫描页 OCR 只出很少字（质量太差） | enhance |
| `ocr_table_layout` | OCR 页存在疑似表格但未重建（路线图） | review |

## 3. Markdown 输出约定

- GFM 表格；标题 `#`～`######`
- 页与页之间不做强制分隔（散文连续），需要页标记时用 JSON
- 文本层硬换行按段落合并；列表项内不断行
- 存疑片段 `⟪?文字?⟫(置信度 0.42)` 原样保留，方便 grep 与人工复核

## 4. CLI 契约

```
docv extract <in.pdf> [--md out.md] [--json out.json]
                       [--ocr auto|off|force] [--enhance auto|off|force]
                       [--lang zh-Hans,en-US] [--scale 3.0] [-v]
```

| 退出码 | 含义 |
|---|---|
| 0 | 成功（即使有 suspect） |
| 1 | 输入无法解析 |
| 2 | 用法错误 |

- 不带 `--json`/`--md` 时把证据包打到 stdout
- 进度与告警一律走 stderr，stdout 只放数据（可管道）

环境变量：

| 变量 | 作用 |
|---|---|
| `DOCV_MODEL_URL` | OpenAI 兼容视觉端点（如 `http://127.0.0.1:8080/v1`），设了才启用 enhance |
| `DOCV_MODEL_NAME` / `DOCV_MODEL_KEY` | 模型名 / Bearer token |
| `DOCV_VISION` / `DOCV_WINOCR` | 覆盖平台 OCR 助手路径（调试用） |

## 5. Agent 接入（MCP 映射）

同一份能力切成三个工具，避免一次吐几十万字：

| 工具 | 入参 | 出参 | 用途 |
|---|---|---|---|
| `docv_probe` | `path` | `{pdf_type, pages:[{page, signals, route}]}` | 先看值不值得处理 |
| `docv_extract` | `path, pages?, ocr?, enhance?` | 证据包（按页分块） | 正文提取 |
| `docv_verify` | `path` 或 `extract` 的引用 | `suspects[]` + `stats` | 复核与抽查 |

约定：单次返回体积上限 200KB；超出时只给 `pages` 清单与 `suspects`，由 agent 按页拉取。

## 6. 兼容与演进

- `schema` 大版本变更（`docvision/1` → `/2`）才允许破坏式改动
- 新增字段一律可选，且必须带注释说明"什么情况下才出现"
- 删除字段至少保留一个大版本，并在 `warnings` 里提示
