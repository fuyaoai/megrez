# 路由与判断规范

> 一句话：**程序判"能不能用"，方法论教 agent 判"对不对"，人只做最后拍板。**

## 1. 三层判断

| 层 | 谁执行 | 时机 | 成本 | 判什么 |
|---|---|---|---|---|
| **L1 程序判** | 本模块，确定性代码 | 每次提取 | 微秒级 | 文字层能不能用、要不要 OCR、编码是不是坏的、表格是不是空的 |
| **L2 方法论** | agent（按本文件执行） | 需要更深判断时 | 一次模型调用 | 金额与分项是否自洽、条款编号是否连贯、识别结果与另一引擎是否冲突 |
| **L3 人** | 使用方 | L1/L2 都拿不准 | 最贵 | 手写体、印章遮挡、扫描质量差 |

模块只做 L1；L2 的判据清单和提问模板由本文件提供；L3 的入口是 `suspects[]`。

## 2. L1：逐页路由

### 2.1 信号与阈值

| 信号 | 计算 | 阈值（可调） | 误报风险 |
|---|---|---|---|
| 可见字符数 `chars` | 解码出的非不可见字符 | `< 60` 视为无可用文字层 | 图表页、封面页会被判空 |
| 字密度 `chars_per_pt2` | `chars / (页面积/1000)` | `< 0.05` 视为稀疏 | 大字号设计稿会被低估 |
| 乱码率 `garbage_ratio` | 控制符/U+FFFD/私有区/连排标点 占比 | `> 0.08` 判编码损坏 | 特殊符号文档会偏高 |
| 未映射率 `unmapped/glyphs` | 有字形无 Unicode 的比例 | `> 0.35` 判编码损坏 | 纯图形字体（图标）会偏高 |
| 图像操作 `image_ops` (Do) | 内容流里 XObject 绘制次数 | 与 `chars` 联合判 | 页眉 Logo 也会计数 |
| 不可见字符 `invisible_chars` | Tr=3/7 渲染的字 | `≥ 60` 且可见=0 → 双层 PDF | 隐藏水印会少量出现 |

> 阈值都集中在 `internal/route/route.go` 的 `DefaultOptions`，改动必须同步本表。

### 2.2 决策表

```
if chars >= 60 and garbage < 0.08 and unmapped/glyphs < 0.35:
        → extract            （文字层可信）
elif chars == 0 and invisible >= 60:
        → extract (engine=pdf:ocr-layer) + suspect(embedded_ocr_layer)
elif image_ops > 0 and chars < 42:
        → ocr_system         （图像为主）
elif garbage >= 0.08 or unmapped 率高:
        → enhance（配了模型）否则 ocr_system + suspect(broken_encoding)
else:
        → ocr_system + suspect(empty_page)
```

### 2.3 双层 PDF（扫描件 + 生产者写入的 OCR 层）

这是最容易踩的坑：文件看起来"有文字层"，但那是上一家 OCR 的产物，质量未知。

- **特征**：`invisible_chars > 0` 且 `chars == 0`
- **处理**：仍然 `extract`，但挂 `suspect(embedded_ocr_layer)`，`confidence=0.6`
- **不要**直接跑 OCR：先让调用方决定，因为企业里这种文件的 OCR 层往往更好（有人工校对过）

### 2.4 混合文档

判据是**逐页**的，不是全篇平均。典型场景：合同前 2 页扫描签字页 + 后面文字层 → 前 2 页走 OCR，后面直接抽。

> 反面教材：按"全篇平均每页字符数"判断，会整篇当文字层，然后静默丢掉扫描页（摇光 v1 的真实事故）。

## 3. L2：交给 agent 的判据卡

L1 的结论不一定对；下面这些**程序做不了**，写成卡片给 agent：

### 卡 1 · 数字自洽
> 问：这一页的金额表，**分项之和等于合计吗**？把不等的那一行列出来（行号 + 两个数 + 差值）。
> 证据：`tables[].cells`、`bbox`。
> 动作：不等 → 标记该表 `review`，并建议重跑该区域的 `enhance`。

### 卡 2 · 跨引擎对照
> 问：同一页，文字层与 OCR 的**关键字段**（金额、日期、身份证号、案号）一致吗？
> 证据：两次 extract 的输出（`--ocr force` 再跑一次）。
> 动作：不一致 → 把两版并列交给人，不要自动选一个。

### 卡 3 · 结构合理性
> 问：标题层级是否单调（没有 H3 直接跳到 H1）？条款编号是否连续（第 3 条后面不该是第 5 条）？
> 动作：断裂 → 标 `suspect(review)`。

### 卡 4 · 版面对齐
> 问：同列数字右对齐吗？行高是否突变（表格被截断的信号）？
> 动作：异常 → 提示可能是表格跨页。

### 卡 5 · 存疑片段清单
> 问：`suspects[]` 里的每一条，**逐条**给出：接受原文 / 送模型重认 / 交人工。
> 禁止：一次性"全部接受"。

## 4. 模块不做什么

- 不做语义判断（"这个条款是否对甲方不利"）——那是 L3
- 不做业务字段抽取（"识别出所有被告姓名"）——上层做
- 不联网（除非显式配置云模型），不埋点，不上传

## 5. 验收口径（改路由前必跑）

用 `tests/corpus/` 下 20 份样本（含 5 份真实扫描件）：

| 指标 | 目标 |
|---|---|
| 扫描页召回（该 OCR 的页确实走了 OCR） | ≥ 95% |
| 误 OCR 率（文字层页被送 OCR） | ≤ 10% |
| 文字层字符错误率（对比人工基准） | ≤ 0.5% |
| 路由耗时 | < 1ms/页 |

## 6. 参考实现（避免闭门造车）

| 来源 | 学到什么 | 我们用在哪 |
|---|---|---|
| [OCRmyPDF `pdfinfo`](https://github.com/ocrmypdf/OCRmyPDF/blob/master/src/ocrmypdf/pdfinfo/info.py) | `has_text` 只是"出现过文本绘制操作"，不做质量判断；双层 PDF 靠 **Tr 3/7 + GlyphLessFont 字体名**识别 | 本模块用 Tr≠0 统计 `invisible_chars`（已实现）；字体名判据待补 |
| [OCRmyPDF `_contentstream.py`](https://github.com/ocrmypdf/OCRmyPDF/blob/master/src/ocrmypdf/pdfinfo/_contentstream.py) | 内容流必须递归 Form XObject，否则"文字在 Form 里"的页会被误判 | 待补（当前统计未递归 Form） |
| [pdfplumber `table.py`](https://github.com/jsvine/pdfplumber) | lattice 策略：线→网格→单元格，`snap/join tolerance=3` | `internal/table` 的默认容差 |
| [olmOCR-Bench](https://github.com/allenai/olmocr/blob/main/olmocr/bench/README.md) | 用"封闭问题"当断言，拒绝只用编辑距离 | L2 判据卡第 1 条（合计=分项和） |
| [MCP 规范](https://modelcontextprotocol.io) | 工具切分与返回体积控制 | `docs/PROTOCOL.md` §5 |

> 完整调研笔记在 `research/`（R1 解析算法、R2 路由与校验、R3 协议对比）。
