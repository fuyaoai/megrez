# R2 · 路由判定：extract / ocr_system / enhance_model / defer_to_agent

> 技术笔记，面向 docvision 内核实现。范围：**单页/单块的来源判定** + **无 ground truth 的结果校验**。
> 写作纪律：所有 API/行为都给了来源链接；**所有阈值都是"起点值"，不是权威数字**，必须在自有语料上校准（见 §6）。
> 本笔记不涉及版面模型选型（见 R1）、不涉及证据包 schema（见 R3）。

---

## 0. TL;DR（可直接落地的 7 条）

1. **不要用"字符数"单指标判扫描件**。OCRmyPDF 的参考实现里 `has_text` 只是"内容流里出现过文本绘制操作"——代码里是 `elif isinstance(info, TextMarker): self._has_text = True`，**没有任何最小字符数判断**（[info.py L190-193](https://github.com/ocrmypdf/OCRmyPDF/blob/master/src/ocrmypdf/pdfinfo/info.py)）。它只用于粗裁定（在 default 模式下直接 abort），不用于质量判断。必须至少 `字符数 × 文本覆盖面积 × 图像覆盖面积` 三个量一起看。
2. **双层 PDF（扫描图 + 隐形 OCR 文字层）必须靠"渲染模式 + 字体名"识别，不能靠文本量**。判据：`Tr 3`/`Tr 7`（不可见渲染模式）或字体 `GlyphLessFont`/`Occulta`（OCR 引擎专用无字形字体）。这是 OCRmyPDF 现在的实现方式（[_contentstream.py L76-95, L146-150](https://github.com/ocrmypdf/OCRmyPDF/blob/master/src/ocrmypdf/pdfinfo/_contentstream.py)），PyMuPDF 侧对应 `Page.get_texttrace()` 里 span 的 `type` 字段（[源码 L24074-24091](https://github.com/pymupdf/PyMuPDF/blob/main/src/__init__.py)）。
3. **判定分两级**：页级只做"是否需要 OCR"的粗筛；块级才是真判定，依据是**同一 bbox 上"墨水覆盖率 vs 可提取字符数"的物理矛盾**（有墨无字 → OCR；有字无墨 → 隐形/白字，要警惕）。
4. **无 GT 校验的主力是"冲突定位"而不是"整页分数"**。整页 CER 只用来决定要不要升级；真正给人/agent 的证据是"两个引擎在第 3 行第 2 列数字上不一致"这种 span 级 diff。
5. **置信度不能跨引擎比大小**：Tesseract TSV 的 `conf`（0–100）与 PaddleOCR 的 `rec_score`（字符 softmax 概率均值）语义不同；WinRT 公开 API 甚至不给 per-word confidence。要么各自校准，要么只做同引擎内部排序。
6. **"封闭问题"校验是最划算的一层**：olmOCR-Bench 的做法就是把页面事实写成可机器判定的 unit test（"这句话必须原样出现"），并明确拒绝把 edit distance 当主指标（[bench README](https://github.com/allenai/olmocr/blob/main/olmocr/bench/README.md)）。
7. **defer_to_agent 不是一个失败分支，是一个成本决策**：当"自动判定的期望错误成本 > 人工成本"时就应该交人。学理上这是 learning-to-defer（[arXiv 2006.01862](https://arxiv.org/abs/2006.01862)）。

---

## 1. 信号清单（页级）

### 1.0 测量基础设施（先决条件）

固定一套**测量接口**，所有信号从它派生，避免每处重复解析 PDF：

| 能力 | PyMuPDF | 说明 |
|---|---|---|
| 字符级 bbox | `page.get_text("rawdict")` | 每个 char 带 bbox、origin；注意 `get_text` 会做空格推断 |
| 词/行级 bbox | `page.get_text("words")` / `"dict"` | dict 结构：block(type 0 文本/1 图像) → line → span(font,size,flags,color) |
| 渲染模式（隐形判定） | `page.get_texttrace()` | span 里 `type`: 0=fill, 3=ignore（不可见）；已在源码核对 |
| 图像及其放置矩形 | `page.get_images(full=True)` + `page.get_image_rects(xref)` | 得到 bbox 后才能算覆盖率；`get_image_info()` 亦可 |
| 字体表 | `doc.get_page_fonts(pno, full=True)` | 返回 (xref, ext, type, basefont, name, encoding)；`type` 如 `Type0`/`TrueType`/`Type1`/`CIDFontType2` |
| 任意字典键 | `doc.xref_get_key(font_xref, "ToUnicode")` | 结果 `('xref','N 0 R')` 表示有，`('null','null')` 表示无；源码核对过签名 |
| 矢量图元 | `page.get_drawings()` | 用于区分"纯矢量页"和"栅格扫描页" |
| 内容流操作符 | 自己解析，或用 OCRmyPDF 那套 `_process_content_streams` 思路 | **必须递归 Form XObject**，否则"文字在 Form 里"的页会被误判成图片页 |

两个坑：
- **图像覆盖率不能用"图像数量"代替**。必须取图像在页面坐标系下的实际矩形（考虑 CTM），多张图取**并集面积**（扫描件常被切成条带图）。
- **文本覆盖率**同理：用 char bbox 的并集，不要用"最右下角 bbox 减去最左上角"——多栏文档会得到 >80% 的假覆盖率。

### 1.1 判据表（16 条，全部可程序化）

阈值列均为**起点建议**；"FP" = 误报（把 A 判成 B）风险。

| # | 信号 | 判据定义 | 计算方式 | 建议阈值（起点） | 误报风险 |
|---|---|---|---|---|---|
| S01 | `text_char_count` | 页内可提取字符数（去空白） | `len(re.sub(r'\s','',page_text))`，或 sum(len(span.text)) | `< 20` → 视为"无有效文字层"；`20–200` 为灰区 | 封面/章节扉页/纯图表页/大字海报本来就没字；页眉页脚被单独抽到也会让某页骤低 |
| S02 | `text_area_ratio` | 文本 bbox 并集 / 页面面积 | 所有 char bbox 的矩形并集（扫描线求并集面积，O(n log n)）÷ 页面面积 | `< 0.02` → 文字层可忽略；正文页通常 `> 0.15` | 标题页/发票（大量留白）；旋转文本 bbox 计算错；竖排文字 |
| S03 | `image_area_ratio` | 图像 bbox 并集 / 页面面积 | 同上，输入是 `get_image_rects()` 的矩形 | `> 0.60` → 扫描候选；`> 0.90` 且唯一大图 → 强候选 | 文字层 PDF 放整页背景图/水印；图文混排的杂志页 |
| S04 | `has_vector_content` | 是否含矢量路径（非图像） | `len(page.get_drawings()) > 0` | 与 S03 组合：大图 + 无矢量 → 扫描 | 表格线也算矢量；扫描件上又盖了印章矢量 |
| S05 | `max_image_dpi` | 最大图像的等效分辨率 | `img_width_px / (bbox_width_pt/72)`，**取最大图**不用平均 | `< 150` 低质、`< 100` 基本不可 OCR（需在证据包里标 `low_dpi`） | 多图页里 logo/缩略图拉低平均；CTM 缩放导致 dpi 失真 |
| S06 | `text_op_ratio` | 内容流里文本操作符占比 | 计数 `Tj/TJ/'/"` 与 `Do/BI…ID…EI`，递归 Form XObject；`r_t = n_text/(n_text+n_image)` | `r_t == 0 && n_image > 0` → 扫描；`r_t < 0.02` 灰区 | 文字全在 Form XObject 里（不递归则 100% 误判）；注释/表单字段里的文字不在内容流 |
| S07 | `tounicode_coverage` | 有 ToUnicode 的字体所覆盖的字符占比 | 按字符数加权：对每个 font xref 查 `xref_get_key(x,"ToUnicode")`，权重=该字体渲染的字符数 | `< 0.90` → 文字层解码不可靠（可能出乱码/缺字） | 简单字体（WinAnsi/MacRoman）无 ToUnicode 也能正确解码；子集字体靠 encoding 反推常成功 |
| S08 | `bad_glyph_ratio` | 坏码位占比 | `(U+FFFD + PUA U+E000–F8FF + 控制字符)/总字符` | `> 0.005` → 文字层不可信 | 图标字体（Wingdings）、公式字体合法使用 PUA；CJK 兼容区不是 PUA |
| S09 | `invisible_text_ratio` | 不可见文本占比 = 双层 PDF 判据 | `get_texttrace()` 中 `type∈{3,7}` 的字符数 ÷ 总字符；等价地 basefont ∈ {`GlyphLessFont`,`Occulta`} | `> 0.80` 且 S03 `> 0.5` → **双层 PDF**（见 §1.2） | 水印/隐藏注释少量不可见文字；旧 OCR 层质量可能很好（不该一律重跑） |
| S10 | `font_size_anomaly` | 字号异常占比 | size 直方图；`median_size`、`P(size<3.5pt)`、`P(size>40pt)` | `median<5pt` 或 `P(size<3pt)>0.05` → 可疑（缩放过/整页图+微字） | 脚注、法务小字、工程图标注；A0 图纸 |
| S11 | `line_count_jump` | 页级行数相对全文中位数骤降 | 全文档 `L_i`，取中位数 `med`；`L_i/med` | `< 0.20` 且前后页 ≥0.8 → 该页很可能只抽到页眉 | 扉页/插图页/故意空白页；章节末页 |
| S12 | `ocr_layer_signature` | 字体/span 形态的"OCR 层指纹" | `distinct_fonts<=2` 且 `median(span_chars)<=3` 且 单词间距方差大 | 满足 3 项 → 大概率 OCR 生成层 | 单字体正文（LaTeX）也是 1 个字体；表格里天然是短 span |
| S13 | `lexical_plausibility` | 字符类/词典可信度 | `alnum_ratio`（字母数字占比），CJK 页用 CJK 码位占比；有语言包时算词典命中率 | `alnum<0.7` 或 词典命中`<0.5` → 乱码/编码错 | 表格、代码、公式、编号页天然低；小语种无词典 |
| S14 | `image_codec_scanlike` | 扫描式编码 | 取最大图的 `/Filter` | `CCITTFaxDecode`(1-bit) 且面积>0.8 → 几乎必然扫描/传真；`DCTDecode` 全页图 → 强候选 | 工程线稿/黑白插画导出成 1-bit 图 |
| S15 | `page_ink_ratio` | 页面墨水覆盖率（需栅格化） | 200dpi 渲染 → Otsu 二值 → 黑像素占比 | `ink>0.005 && char_count<20` → 扫描且未 OCR；`ink>0.5` → 图像为主 | 渲染成本高（每页 ~0.2–0.5s）；大面积色块/深色背景会虚高 |
| S16 | `producer_hint` | 生成器元数据 | `/Producer`、`/Creator` 字符串匹配 | 命中 `ScanSnap` / `CamScanner` / `Adobe Scan` / `ABBYY` / `Tesseract` / `OCRmyPDF` → 加权（仅做 hint） | 元数据常被清洗/改写；正规排版工具也能导出扫描页 |
| B01 | `ink_vs_text`（块级） | 同 bbox 内"墨水量"与"字符数"是否矛盾 | 见 §2.3 | `ink>1% && chars==0` → 该块必须 OCR | 图表/装饰花纹有墨无字（应判为 image 块而非文字块） |
| B02 | `text_box_coverage`（块级） | 文字 bbox 是否落在图像 bbox 内 | 包含判定（IoU>0.9 或 text bbox 中心在 image bbox 内） | 落在内 + 不可见 → OCR 层；落在内 + 可见 → 图注（保留） | 图片说明文字确实叠在图上 |

> 说明：S14/B02 中的 B 编号属于块级，一并列出便于实现时统一注册。

### 1.2 「双层 PDF」怎么判（重点）

**现象**：页面是扫描图，上面盖一层隐形文字（OCR 层）。只看字符数会 100% 判成"文字层可信"，直接抽出来的文本可能是 5 年前的旧 OCR 结果，字错、顺序错、还丢了表格结构。

判定三件套（**全部都要，缺一不可**）：

1. **图像强候选**：S03 `image_area_ratio > 0.5`（或 S15 ink ratio 高）。
2. **文本不可见**：S09 `invisible_text_ratio > 0.8`。实现两条路：
   - 内容流路：OCRmyPDF 的做法——`Tr` 操作数为 `{3,7}`，或 `/BaseFont` 去掉 6 字母子集前缀后 ∈ `{glyphlessfont, occulta, occulta-regular}`。
   - PyMuPDF 路：`get_texttrace()` 逐 span 取 `type`，`type==3` 计为不可见（源码里 `jm_lineart_ignore_text` 就是 `type=3`）。
3. **形态指纹**：S12（字体数 ≤2、span 极短、间距抖动）。

命中后的策略不是"一律重跑 OCR"，而是**分层**：

| 子情形 | 判定依据 | 动作 |
|---|---|---|
| 旧 OCR 层可复用 | 层内文本 S13 通过、数字自洽通过、与系统 OCR 抽样一致性 CER<0.02 | `extract`，但对齐坐标改用图像行框做校正；证据包注明 `text_source=old_ocr_layer` |
| 旧 OCR 层可疑 | 抽样一致性 CER ∈ [0.02,0.15]、或表格结构崩 | `enhance_model`（有版面能力），并把旧层文本作为"第二证据"参与 diff |
| 双层 + 层内乱码 | S08 bad_glyph>0.5% 或 S13 失败 | `ocr_system` 起步，失败再 `enhance_model`；**不要**复用旧层 |

OCRmyPDF 在这块的选择是直接提供 `--mode skip / force / redo` 三档，`redo` 明确"剥离旧 OCR 层再重做"（[Advanced 文档](https://ocrmypdf.readthedocs.io/en/latest/advanced.html)）。我们没有人工交互，所以要把这三档做成上面的自动分档。

**旁证**：OCRmyPDF 在 `redo` 模式下会检查 `has_corrupt_text`，命中则警告 `"some text on this page cannot be mapped to characters: consider using --force-ocr"`（[_pipeline.py L517-524](https://github.com/ocrmypdf/OCRmyPDF/blob/master/src/ocrmypdf/_pipeline.py)）。也就是说"存在无法映射到字符的文本"是官方承认的失效判据——正是本笔记的 S07/S08，可以直接作为 `redo` 与 `force` 的自动分档依据。

### 1.3 页级判定的组合逻辑（先写死，再校准）

```
no_text      = S01 < 20
big_image    = S03 > 0.60 || S14 == CCITT_1BIT
invisible    = S09 > 0.80
bad_text     = S07 < 0.90 || S08 > 0.005 || S13_fail
```

- `big_image && invisible` → `double_layer`（进 §1.2 分支）
- `big_image && no_text` → 扫描件 → `ocr_system`（低 dpi 见 S05 则直接 `enhance_model`）
- `!big_image && no_text` → 空白页/纯矢量页 → `blank`，不要浪费 OCR（olmOCR 自己也栽过"空白页"问题，见其版本记录 v0.3.0 "Handle blank pages"）
- `big_image && !no_text && !invisible` → **图文混排**，页级不下结论，交块级
- 任何 `bad_text` → 文字层判为不可信，但**不直接丢**：作为第二证据参与 §3 的 diff

---

## 2. 两级判定：页级 → 块级

### 2.1 为什么必须两级

真实文档最常见的不是"整页扫描"，而是：前 2 页扫描盖章页 + 后面文字层；一页里上半是扫描的表格截图、下半是排版正文。页级阈值无论怎么调都会在这种文档上错。页级的正确职责只有两个：

1. **快筛 + 成本控制**：整页可信 → 全页 extract，不进块级。
2. **上下文供给**：把页级统计（中位行数、字体集合、dpi）传给块级做先验。

### 2.2 块级需要的中间表示（IR）

块级判定必须建立在**统一坐标系 + 统一单位**的 IR 上，否则 PDF 坐标、渲染像素、OCR 返回框三者对不齐。

```go
type PageIR struct {
    PageNo   int
    MediaBox Rect      // PDF pt
    Rotate   int
    Raster   *Gray     // 懒加载；300dpi 灰度；block 级按需裁切
    Blocks   []*Block
    PageSig  PageSignals  // S01..S16
}

type Block struct {
    ID       string
    Kind     BlockKind // Text | Image | Vector | Mixed | Unknown
    BBox     Rect      // PDF pt，已应用 CTM
    Lines    []Line
    // 文本层证据
    CharCount  int
    Chars      []Char  // r: 码位, bbox, fontXref, fontSize, renderMode, seqno
    Fonts      map[int]FontInfo
    // 栅格证据（懒算）
    InkRatio   float64 // bbox 裁切后 300dpi 二值化黑像素占比
    StrokeH    float64 // 连通域高度中位数 ≈ 字号估计
    OCRCands   []OCRCand // engine, text, conf, lineBoxes
    Verdict    Route
    Conf       float64
    Evidence   []EvidenceID // 进证据包的引用
}

type OCRCand struct {
    Engine  string      // "vision" | "winrt" | "minicpm-ocr"
    Text    string
    Conf    float64     // 引擎原生分，未校准
    Lines   []LineBox
    LatencyMS int
}
```

构建步骤（顺序重要）：

1. 取 PDF 原生块：`get_text("dict")` 的 block(type0)+`get_image_info()` 的图块，**合并成初版 Blocks**（同一 bbox IoU>0.8 的 text/image 块合并为 `Mixed`，这是双层页的典型形态）。
2. 挂文本证据：每个 block 汇总 chars、fonts、`renderMode` 分布。
3. **对齐版面模型（可选层）**：DocLayout-YOLO / PP-Structure / Docling 之类给出 `title/paragraph/table/figure/caption/header/footer` 类别，用 IoU + 中心点距离与 PDF 块做匈牙利匹配；匹配不上的模型块**新建** Block（`Kind=Unknown`，只有像素证据）。类别信息只影响 `Kind` 与后处理策略，不直接决定路由。参考：DocLayNet 的版面类别体系（[arXiv 2206.01062](https://arxiv.org/abs/2206.01062)）、PP-Structure 的版面检测模块（[文档](https://www.paddleocr.ai/latest/en/version3.x/module_usage/layout_detection.html)）。
4. 栅格化：只在需要时按 block bbox 裁切渲染（303dpi 与 PDF pt 的换算：`px = pt * 300/72`）。整页渲染一次再裁更省。

### 2.3 块级判据：**墨 vs 字**（核心）

这是整个路由里唯一"物理可信"的判据，其余都是启发式：

| ink（有墨） | chars（有字） | 可见性 | 判定 |
|---|---|---|---|
| 是 | 否 | — | **扫描/图片文字** → `ocr_system`/`enhance_model` |
| 是 | 是 | 不可见 | **双层 OCR 层** → 走 §1.2 分档 |
| 是 | 是 | 可见 | 图注/标注 或 正常文字叠在图上 → `extract` 后再做 S13 校验 |
| 否 | 是 | 可见 | 白字/极端浅色/透明 → 视为"无内容"，但要记录异常（可能是水印或反白设计） |
| 否 | 是 | 不可见 | 隐形文字但无墨 → 隐藏文字（可能是旧 OCR 残留），`extract` 但标 `hidden_text` |

块级附加判据：
- **块内行数 < 1 但有墨** → 交给整块 OCR（整块像一个图）。
- **块内存在表格网格**（`get_drawings()` 中长直线聚成 ≥3 横 ≥2 竖）→ 强制走带结构能力的引擎（`enhance_model` 或 `ocr_system`+自研表格重建），不要用纯文本抽。
- **块字号 < 4pt 且 ink 高** → 缩放过的小字，系统 OCR 通常崩，直接 `enhance_model`。

---

## 3. 无 ground truth 的质量校验

原则：**任何单一方法都不足以"证明对"**，只能"排除错"。所以设计成多个 **veto（否决）** + 一个 **score**，最后落到 `accept / flag / escalate / defer`。

### 3.1 跨引擎一致性（最强、最便宜）

**做法**：同一 block 用两个独立引擎（系统 Vision/WinRT vs MiniCPM-OCR）各跑一次，只比 block 级，不比整页。

1. **归一化**（必须做，否则一半的 CER 是排版差异）：Unicode NFKC；`\u2018\u2019\u201c\u201d` 统一成 ASCII 引号；`—–` 统一；去掉行尾连字符断词；连续空白压成单空格；全角数字转半角。
2. **指标**（定义见 jiwer，[README](https://github.com/jitsi/jiwer)）：
   - `CER = (S+D+I)/N`（按字符），`WER` 同理按 token（空白分词；CJK 用字级，无空格语言 WER≈CER）。
   - **token F1**（多集合，不要求顺序）：`P=∩/|A|, R=∩/|B|, F1`。对乱序容忍，正好补 CER 的短板。
   - **数字/金额多重集 Jaccard**：正则抽出 `[-+]?\d[\d,，.]*\d|\d+`、日期、百分比、编号，做 multiset 交集比。金额常是"必错点"，单独看。
   - **行级对齐 diff**：以行为单位做 DP 对齐（Levenshtein 回溯），输出冲突行对 → 这就是给 agent 的证据（`conflict: page=3 block=7 line=2 "1,234.00" vs "1,284.00"`）。
3. **经验分档（起点，需校准）**：

| CER | 数字多重集一致 | 处置 |
|---|---|---|
| < 0.02 | 是 | `accept` |
| 0.02–0.10 | 是 | `accept_with_flags`，冲突 span 标黄 |
| 0.10–0.40 | 部分 | `escalate`（换更强引擎） |
| > 0.40 | 否 | 引擎之一大概率整体失败 → 看 conf 与语言合理性再定；两引擎都失败 → `defer` |

**局限**：
- 两个引擎共享同一盲区（都基于同一训练分布的中文模型 → 同一生僻字一起错），一致性会**高估**正确率。缓解：选"异质"引擎（系统 OCR vs VLM）。
- 排版归一化会掩埋真实错误（比如连字符丢了真的丢字）。
- CER 对长文本的局部错误极不敏感（1 万个字符错 20 个 → CER 0.2%，但可能正是金额）。

### 3.2 置信度 + 校准

- **Tesseract**：`tesseract in.png - -l chi_sim tsv` 输出 12 列，第 11 列 `conf` 为 0–100（[Command-Line-Usage](https://github.com/tesseract-ocr/tessdoc/blob/main/Command-Line-Usage.md)）；hOCR 里是 `x_wconf`。语义是 LSTM 逐字符概率的聚合，**官方文档没有给校准曲线**，不能当概率用。
- **PaddleOCR**：`rec_postprocess.py` 里 `conf_list.append(text_prob[batch_idx][idx])`，最后 `np.mean(conf_list)` —— 即**去掉 blank/重复后的逐字符 max-softmax 概率均值**（[源码](https://github.com/PaddlePaddle/PaddleOCR/blob/main/ppocr/postprocess/rec_postprocess.py)）。所以长行会被"平均掉"，短行（2–3 字）分数方差极大；**同一阈值不能跨行长度用**。
- **系统 OCR**：Apple Vision `VNRecognizedText.confidence` 是"normalized confidence score"（[文档](https://developer.apple.com/documentation/vision/vnrecognizedtext/confidence)）；WinRT `Windows.Media.Ocr.OcrWord` 页面只见 `Text`/`BoundingRect`（[文档](https://learn.microsoft.com/en-us/uwp/api/windows.media.ocr.ocrword)），**没有 per-word confidence** → Windows 端必须靠 §3.1/§3.3 兜底。
- **用法**：不要拿原始分做绝对阈值。做**同引擎内的相对排序**（低分 block 优先送增强），或在小验证集上做 isotonic regression 校准后再当概率。
- 商业 API 的定位说明可作为设计依据：Azure Document Intelligence 明确说 confidence 0–1，"关键场景下用它决定自动接受还是转人工"（[文档](https://learn.microsoft.com/en-us/azure/ai-services/document-intelligence/concept-accuracy-confidence)）。

### 3.3 自一致性采样（对 VLM/增强模型最有效）

`enhance_model` 输出是生成式的，会**静默幻觉**（补全不存在的单元格、把空白页写出一段文字）。做法：

- 同图采样 `k=3`（`temperature≈0.7`），比较规范化后的输出：字符级多数投票；**不一致片段 = 不确定区**，比任何 conf 都准。
- 指标：`agreement = 1 - mean_pairwise_CER`。起点：`agreement>0.98` → accept；`0.9–0.98` → flag 片段；`<0.9` → escalate/defer。
- 理论依据：self-consistency（[arXiv 2203.11171](https://arxiv.org/abs/2203.11171)）。
- 局限：3× 推理成本；模型"稳定地错"时一致性高；对表格这种结构化输出，需要先做结构归一化（行列对齐）再比。

### 3.4 语言模型"封闭问题"核对

**灵感来自 olmOCR-Bench**：它把每页事实写成 unit test（"某句话必须原样出现"），并明确**拒绝 edit distance 当主指标**，理由是不同但正确的解析会被罚分、而一个字符的公式差异会被忽略（[README](https://github.com/allenai/olmocr/blob/main/olmocr/bench/README.md)；实现里 `test_avg > 0.5` 视为通过、多 repeat 投票、bootstrap CI 见 [benchmark.py](https://github.com/allenai/olmocr/blob/main/olmocr/bench/benchmark.py)）。

落地成两用：

1. **确定性断言（不用模型，直接算）**——从结构自动生成：
   - 表头列数 == 每行列数；
   - 第 1 列编号序列递增且连续（`1,2,3…`）；
   - 页眉/页脚跨页重复字符串一致；
   - 声明总页数 == 实际页数；
   - 每个日期可被解析且格式一致；
   - 每个金额可解析且小数位一致。
2. **封闭问题问模型**（只问能从图像核对的、答案空间小的）：`{"q":"该表最后一行的合计金额是多少？","a":"只输出数字或 unknown"}`。然后用确定性断言交叉验证答案（是不是真的等于分项和）。**模型答 unknown 的比例本身就是质量信号**。
   降低"自信地错"：同一问题换 2 种问法（CoVe 思路，[arXiv 2309.11495](https://arxiv.org/abs/2309.11495)），问法不一致 → flag。

局限：断言模板要**按文档类型**写（发票/合同/报表各一套）；模型只看图、不看抽出的文本，才能构成独立证据；对纯叙述性文档几乎生成不出断言。

### 3.5 数字/金额自洽（最硬的 veto）

- 表格：`sum(分项) == 合计`，容差 `max(0.01, 1e-6*|total|)`（千分位/四舍五入差异）。
- 百分比列合计 ≈ 100（容差 0.5）。
- 数量 × 单价 == 金额（逐行），行级失败率 >10% → 表格重建或 OCR 出错。
- 编号连续性、日期区间单调性、页内"共 N 项"与实际项数一致。
- 实现注意：**不要把负数括号写法、货币符号、千分位空格**当成解析失败 —— 解析失败率本身是信号，但先归一化。
- 局限：OCR 把 6 认成 8 时，"分项和≠合计"只能**告诉你错了**，不能告诉你是哪个数错 —— 需要退化为"逐个分项替换候选值求最小残差"来定位（可用：把可疑数字的 conf 排序，尝试 top-3 候选）。

### 3.6 版面对齐检查

用几何一致性兜住"文本对不对但结构崩了"（OCR 常见：整行读串、跨栏泄漏、表格错列）：

| 检查 | 算法 | 判据 |
|---|---|---|
| 行左边界聚类 | 每行 `x0` 取整到 0.5pt 做直方图 | 正文页 top-3 bin 覆盖应 >70% 行；覆盖骤降 → 行框不可信 |
| 栏检测 | 文本块 x 区间投影，找 gutter | 期望 k 列；出现"某行横跨 gutter" → 跨栏串行 |
| 行重叠 | 同一 block 内相邻行 bbox 垂直重叠 >50% | 重叠行数 >5% → 行切分错误 |
| 字距异常 | 行内 char gap 的中位数与方差 | 出现 5×中位数的 gap → 空格丢失/词粘连 |
| 表格网格 | `get_drawings()` 长直线 → 单元格矩形；比较"每单元格内数字 token 数" | 有格无字/有字跨格 → 结构错 |
| 表格结构分（有 GT 时） | GriTS：把表当矩阵比 2D 结构（[arXiv 2203.12555](https://arxiv.org/abs/2203.12555)） | 用于回归测试，不用于线上无 GT 场景 |
| 旋转/倾斜 | 行基线的角度中位数；或 OCR 行框四角 | 偏离 >2° → 送增强（或先 deskew） |

---

## 4. 参考实现盘点（可直接抄的）

| 项目 | 可抄什么 | 链接 |
|---|---|---|
| **OCRmyPDF** | `has_text` vs `has_visible_text` 的分离；不可见文本 = `Tr∈{3,7}` 或 glyphless 字体（`GlyphLessFont/Occulta`）；`--mode skip/force/redo` 三档语义；`is_corrupt` 文本框标记思路 | [info.py](https://github.com/ocrmypdf/OCRmyPDF/blob/master/src/ocrmypdf/pdfinfo/info.py)、[_contentstream.py](https://github.com/ocrmypdf/OCRmyPDF/blob/master/src/ocrmypdf/pdfinfo/_contentstream.py)、[Advanced 文档](https://ocrmypdf.readthedocs.io/en/latest/advanced.html) |
| **Tesseract** | TSV 输出列定义（含 `conf` 0–100）；hOCR `x_wconf`；`tessedit_char_whitelist` 用于数字页降低错字；PDF 渲染器写入 `GlyphLessFont` 隐形层 | [CLI 文档](https://github.com/tesseract-ocr/tessdoc/blob/main/Command-Line-Usage.md)、[ImproveQuality](https://github.com/tesseract-ocr/tessdoc/blob/main/ImproveQuality.md)、[pdfrenderer.cpp](https://github.com/tesseract-ocr/tesseract/blob/main/src/api/pdfrenderer.cpp) |
| **PaddleOCR** | `rec_score` = 字符概率均值（明确其口径，避免误用）；`use_space_char`/`drop_score` 过滤短低分行 | [rec_postprocess.py](https://github.com/PaddlePaddle/PaddleOCR/blob/main/ppocr/postprocess/rec_postprocess.py) |
| **olmOCR-Bench** | "把页面事实写成 unit test"的校验范式；多 repeat 多数投票；bootstrap CI；**明确反对用 edit distance 当主指标**；空白页处理 | [README](https://github.com/allenai/olmocr/blob/main/olmocr/bench/README.md)、[benchmark.py](https://github.com/allenai/olmocr/blob/main/olmocr/bench/benchmark.py) |
| **jiwer** | WER/CER 的标准实现与边界（空串、归一化、按词/按字符）；别自己手写 DP | [README](https://github.com/jitsi/jiwer) |
| **pdfminer.six** | 反面教材：`PDFUnicodeNotDefined` 时**直接丢弃字符**（`pass`），导致"文字层看起来没字"——所以 S07/S08 必须自己算 | [pdfdevice.py L284-289](https://github.com/pdfminer/pdfminer.six/blob/master/pdfminer/pdfdevice.py) |
| **PyMuPDF** | `get_texttrace()`（渲染模式）、`xref_get_key()`（ToUnicode）、`get_page_fonts()`、`get_image_rects()` | [源码 __init__.py](https://github.com/pymupdf/PyMuPDF/blob/main/src/__init__.py) |
| **页面级 CI 阈值参考** | olmOCR-Bench 报告带 ±CI（如 "80.0±1.0"），说明单页/小样本分数抖动很大 → 我们的阈值也应按**段落/块**统计而非单页 | 同上 |

---

## 5. 决策表伪代码

```
// 输入：页级信号 PageSig、块级 Block[]、预算 Budget{ms, 调用次数}
// 输出：每块 Route ∈ {extract, ocr_system, enhance_model, defer_to_agent}

const (
  T_CHAR_MIN        = 20      // S01
  T_TEXT_AREA_MIN   = 0.02    // S02
  T_IMAGE_AREA_SCAN = 0.60    // S03
  T_INVISIBLE       = 0.80    // S09
  T_TOUNICODE_MIN   = 0.90    // S07
  T_BAD_GLYPH_MAX   = 0.005   // S08
  T_DPI_LOW         = 150     // S05
  T_INK_TEXT_MIN    = 0.01    // S15 / B01
  T_CER_ACCEPT      = 0.02
  T_CER_FLAG        = 0.10
  T_CER_HOPELESS    = 0.40
  T_AGREE_MIN       = 0.90    // 自一致性
  T_CONF_CAL_MIN    = 0.60    // 校准后的分，仅作辅助
)

func RoutePage(p PageSig) PageRoute {
  if p.Encrypted && !p.DecryptOK          { return DEFER("encrypted") }
  if p.HasFormFields && p.InkOnFieldsOnly { return DEFER("form_fields") } // 表单值不在内容流
  if p.CharCount < T_CHAR_MIN {
      if p.ImageAreaRatio > T_IMAGE_AREA_SCAN || p.ImageCodec == CCITT {
          if p.MaxImageDPI < T_DPI_LOW       { return PAGE_OCR(ENHANCE) } // 低 dpi：系统 OCR 也救不回来
          return PAGE_OCR(SYSTEM)
      }
      if p.InkRatio < 0.001               { return PAGE_BLANK }        // 真空白，别 OCR
      return BLOCK_LEVEL("low_text_high_ink")                          // 只有少量字：可能页眉/水印
  }
  if p.InvisibleTextRatio > T_INVISIBLE && p.ImageAreaRatio > 0.5 {
      return PAGE_DOUBLE_LAYER()                                       // §1.2 分档
  }
  if p.ToUnicodeCoverage < T_TOUNICODE_MIN || p.BadGlyphRatio > T_BAD_GLYPH_MAX {
      return PAGE_OCR(SYSTEM)   // 文字层解码不可靠，但仍保留为第二证据
  }
  if p.ImageAreaRatio > T_IMAGE_AREA_SCAN && p.TextAreaRatio < 0.05 {
      return BLOCK_LEVEL("mixed")                                       // 图文混排
  }
  return PAGE_EXTRACT()
}

func RouteBlock(b *Block) Route {
  // 1) 物理矛盾优先（最硬）
  hasInk := b.InkRatio > T_INK_TEXT_MIN
  hasTxt := b.CharCount > 0
  visible := b.VisibleCharRatio > 0.5

  switch {
  case hasInk && !hasTxt:
      if b.FontSize < 4 || b.IsTable || b.IsHandwritten {
          return ENHANCE   // 小字/表格/手写：系统 OCR 结构性失败
      }
      if b.PageSig.MaxImageDPI < T_DPI_LOW { return ENHANCE }
      return SYSTEM

  case hasTxt && !visible && hasInk:
      return RouteOldOCR(b)             // 双层：先校验旧层（§1.2 表）
  case hasTxt && !visible && !hasInk:
      return EXTRACT_WITH("hidden_text")  // 隐形无墨：隐藏文字，抽但标异常
  case hasTxt && visible && !hasInk:
      return EXTRACT_WITH("white_or_light_text")
  }
  // 2) 有墨有字：默认 extract，但要求"抽出来的东西像话"
  if !LexicallyPlausible(b) || b.BadGlyphRatio > T_BAD_GLYPH_MAX {
      return SYSTEM
  }
  if b.IsTable && !TableShapeConsistent(b) { return ENHANCE }
  return EXTRACT
}

func RouteOldOCR(b *Block) Route {
  // 旧 OCR 层：先做廉价一致性抽样（同一 block 用系统 OCR 抽 30% 行）
  cer, numJaccard := SampleConsistency(b.OldText, OcrSystem.Sample(b, 0.3))
  if cer < T_CER_ACCEPT && numJaccard > 0.95 { return EXTRACT_WITH("old_ocr_layer") }
  if cer < T_CER_FLAG  { return ENHANCE }          // 旧层可用作 diff 参照
  return SYSTEM                                    // 旧层废了，从系统 OCR 重来
}

// ───── 校验（§3）: 对每个已产出的文本块跑 ─────
func Verify(blockText string, cand []OCRCand, b *Block, budget *Budget) Verdict {
  v := Verdict{}

  // V1 跨引擎一致性
  if len(cand) >= 2 {
      a, b2 := Normalize(cand[0].Text), Normalize(cand[1].Text)
      v.CER  = CharErrorRate(a, b2)          // (S+D+I)/N
      v.F1   = TokenF1(a, b2)
      v.NumJ = NumberMultisetJaccard(a, b2)
      v.Conflicts = LineLevelDiff(a, b2)     // 保留冲突行对作为证据
  }

  // V2 数字/金额自洽（veto）
  if b.IsTable {
      v.NumericOK, v.BadRows = CheckTotals(b.TableGrid)
      if !v.NumericOK && len(v.BadRows) > 0 { v.Add("numeric_mismatch", v.BadRows) }
  }

  // V3 版面对齐（veto）
  v.LayoutOK = CheckBaselineClusters(b) && !HasColumnLeak(b) && TableGridMatchesTokens(b)
  if !v.LayoutOK { v.Add("layout_broken") }

  // V4 语言合理性
  v.LexOK = LexicallyPlausible(b)

  // V5 自一致性（仅生成式引擎，预算允许时）
  if cand[0].Engine == "minicpm-ocr" && budget.Allow(3) {
      outs := SampleK(b, 3)
      v.Agreement = 1 - MeanPairwiseCER(outs)
      v.DisagreeSpans = MajorityDiff(outs)     // 直接给 agent 的定位
  }

  // V6 封闭问题（预算允许且文档类型有模板）
  if tpl := AssertionsFor(b.DocType); tpl != nil && budget.AllowModel() {
      v.Claims = AnswerClosedQuestions(tpl, b.Raster)   // 只答可核对项
      v.ClaimOK = CheckClaimsAgainstText(v.Claims, blockText)
  }

  // 汇总：任何 veto 失败 → 不能 accept
  if !v.NumericOK || !v.LayoutOK || !v.LexOK || !v.ClaimOK {
      v.Decision = FLAG_OR_ESCALATE
  }
  switch {
  case v.CER > T_CER_HOPELESS && v.NumJ < 0.8:  v.Decision = DEFER
  case v.CER > T_CER_FLAG:                      v.Decision = ESCALATE
  case v.CER > T_CER_ACCEPT:                    v.Decision = ACCEPT_FLAGGED
  default:                                      v.Decision = ACCEPT
  }
  return v
}

// ───── 升级阶梯（成本从低到高，每级都要校验）─────
func Pipeline(page PageIR) PageResult {
  r := RoutePage(page.PageSig)
  ev := Evidence{}                       // 证据包：每个候选输出都留档，不只留最终结果

  switch r.Kind {
  case PAGE_EXTRACT: out = ExtractTextLayer(page)
  case PAGE_BLANK:   return BlankPage()
  case PAGE_OCR(SYSTEM):  out = OcrSystem(page)
  case PAGE_OCR(ENHANCE): out = OcrEnhance(page)
  }

  v := Verify(out, ev.Cands, page, Budget)
  for stage := 0; stage < 3 && !v.Acceptable(); stage++ {
      if !Budget.Allow() { return Defer(page, ev, "budget_exhausted") }
      switch v.Decision {
      case ESCALATE: out, ev = Escalate(page, out, ev)      // extract→system→enhance
      case FLAG_OR_ESCALATE:
           if stage == 0 { out, ev = Escalate(...) } else { return Defer(page, ev, v.Reason) }
      case DEFER:    return Defer(page, ev, v.Reason)
      }
      v = Verify(out, ev.Cands, page, Budget)
  }
  return Result(out, v, ev)
}

// ───── 何时放弃自动判定（defer_to_agent）─────
// 触发任意一条即 defer，且必须同时交付：conflict spans、两引擎原文、页面图裁片、信号快照
//  D1 两引擎 CER ∈ (0.10, 0.40) 且数字多重集 Jaccard < 0.9   → "不一致但都不像乱码"，自动裁决没有信息增益
//  D2 数字自洽失败且残差无法用 top-3 候选修复             → 金额必错，不能猜
//  D3 版面 veto 连续两级失败（行框/表格网格）             → 结构不可信，文本再"通顺"也没用
//  D4 自一致性 agreement < T_AGREE_MIN 且冲突片段含数字/否定词 → 生成式幻觉高风险
//  D5 手写/印章/多语言混排/旋转>2°/低 dpi(<100) 且校验不全通过 → 已知能力边界外
//  D6 页面被判定为关键业务字段页（金额、签署方、日期）且未达 ACCEPT（不看 flag）→ 风险定价
//  D7 预算耗尽 或 校验所需模型不可用                     → 宁可 defer，不要静默降级
//  D8 同一文档内页级判定自相矛盾比例 > 20%（例如 30 页里 8 页判扫描 22 页判文字层）
//     → 文档级异常（拼接 PDF/替换页/加密页），值得人看一眼
```

**defer 的经济学**：不是"难就交人"，而是比较成本。设错误代价 `C_err`、人工处理代价 `C_h`、判定器在 defer 区间上的准确率 `p`，则 `defer ⟺ C_err(1-p) > C_h`。这正是 learning-to-defer / selective prediction 的形式化（[Mozannar & Sontag 2020](https://arxiv.org/abs/2006.01862)、[Geifman & El-Yaniv 2017](https://arxiv.org/abs/1705.08500)）。工程上把它简化为"关键字段页永远不跳过 ACCEPT 门槛"。

---

## 6. 阈值怎么变成"我们的"阈值（千万别照抄）

1. 建一个小验证集：**30–50 份文档 / 300–500 页**，覆盖：纯文字层、扫描件、双层、图文混排、表格、低 dpi、手写、空白页。
2. 标注粒度只标**块的来源**（`text_layer / scan / double_layer / blank`）+ **每块 1–3 个关键字段正确答案**（金额、日期、编号），不需要逐字转写。成本可控。
3. 对每个信号单独画 ROC（信号 vs 二分类），取 `TPR≥0.95` 的阈值；再跑组合逻辑看整体 precision/recall。
4. **锁定"自动化率 vs 错误率"曲线**：产品决策点是"在错误率 ≤ X% 的前提下最大化自动化率"，而不是"准确率最高"。这是 selective prediction 的标准做法。
5. 每个阈值都带版本号写进配置 + 证据包（`signals_snapshot`），否则线上排障无从下手。

---

## 7. 我不确定的地方（明确列出）

1. **所有阈值都是经验起点，我没有在本项目语料上验证过任何一条**。表格里的数字来自公开实现的语义（如"任何文本操作符算 has_text"）与常识区间，不是统计结论。必须按 §6 校准。
2. **WinRT 是否真的完全没有 confidence**：我只能确认 Microsoft Learn 的 `OcrWord` 页面列出的属性是 `Text`、`BoundingRect`（检索时点），页面可能是 JS 渲染不全。需在 Windows 真机用 `OcrResult`/`OcrWord` 反射确认；若有 per-word score，§3.2 的策略要改。
3. **Tesseract `conf` 的校准性质**：官方只说明它是 0–100 的置信度，没有校准曲线/分布保证。我对"它近似 LSTM 逐字符概率聚合"的理解来自经验，**未在源码中逐行确认**（源码里相关代码在 `src/ccmain/` 与 `src/lstm/`，待核对）。
4. **MiniCPM-OCR 的输出契约**（是否给 per-token 概率、是否支持表格/版面标签、是否支持多页）我没有核实，因此 §3.3/§3.5 对它做了"生成式模型"的一般性假设。这直接影响 `enhance_model` 能否参与 §3.1 的 diff。
5. **双层 PDF 的"旧 OCR 层质量"分布**：我不知道常见工具（ABBYY、Adobe、早期 OCRmyPDF）产出的层有多大比例仍然可用，§1.2 的抽样比例（30% 行）是拍的。
6. **CER 在本项目的可比性**：中文/日文按字符算 CER 与按词算 WER 差异巨大；混排文档（中英数）没有统一定义。我们的分档阈值（0.02/0.10/0.40）需要在真实样本上看分布后才能定。
7. **块级栅格化的性能账没算**：300dpi 裁切渲染 + 连通域分析的 CPU 成本，在 M 系列 / x86 上的实际数字我没有实测。若成本高，S15/B01 要降级为"仅对可疑页算"。
8. **DocLayNet 类别数**：我引用了论文与 PP-Structure 文档，但没有逐类核对它们当前的类别清单；IR 设计里我故意只依赖"类别标签存在"而不依赖具体类别名。
9. **"封闭问题"自动生成断言**这件事，我见过的公开实现（olmOCR-Bench）是**人工写 test**，不是自动生成。本笔记 §3.4 的"从结构自动生成断言"是我的设计提案，**没有公开先例可引**，风险是断言本身错 → 反而制造假失败。建议先只做"确定性断言"（编号/合计/页眉一致性），模型问答仅作 flag 信号，不参与 accept/deny。
10. **未验证 `page.get_image_info()` 在 PyMuPDF 的精确签名/语义**（源码中是 Page 上的方法，但文档页是 JS 渲染、我没能抓到原文），实现时以 `get_images(full=True)`+`get_image_rects(xref)` 为主，这两者我在源码里核对过。

---

## 8. 来源

**规范/官方文档**
- OCRmyPDF Advanced（`--mode skip/force/redo` 三档语义）：https://ocrmypdf.readthedocs.io/en/latest/advanced.html
- Tesseract CLI（TSV 列含 `conf`；hOCR `x_wconf`）：https://github.com/tesseract-ocr/tessdoc/blob/main/Command-Line-Usage.md
- Tesseract ImproveQuality（预处理/白名单/词典开关）：https://github.com/tesseract-ocr/tessdoc/blob/main/ImproveQuality.md
- Apple Vision `VNRecognizedText.confidence`（normalized）：https://developer.apple.com/documentation/vision/vnrecognizedtext/confidence
- WinRT `OcrWord`（只见 Text / BoundingRect）：https://learn.microsoft.com/en-us/uwp/api/windows.media.ocr.ocrword
- Azure Document Intelligence confidence 解读（0–1，用于接受 vs 转人工）：https://learn.microsoft.com/en-us/azure/ai-services/document-intelligence/concept-accuracy-confidence
- PaddleOCR 版面检测模块：https://www.paddleocr.ai/latest/en/version3.x/module_usage/layout_detection.html

**源码（已逐段核对）**
- OCRmyPDF `pdfinfo/info.py`（`has_text` / `has_visible_text` / `is_corrupt`）：https://github.com/ocrmypdf/OCRmyPDF/blob/master/src/ocrmypdf/pdfinfo/info.py
- OCRmyPDF `pdfinfo/_contentstream.py`（`Tr∈{3,7}`、glyphless 字体名、递归解析）：https://github.com/ocrmypdf/OCRmyPDF/blob/master/src/ocrmypdf/pdfinfo/_contentstream.py
- OCRmyPDF `_pipeline.py`（`is_ocr_required`、`is_vector_only_page`、skip_big）：https://github.com/ocrmypdf/OCRmyPDF/blob/master/src/ocrmypdf/_pipeline.py
- Tesseract `src/api/pdfrenderer.cpp`（写入 `/BaseFont /GlyphLessFont`）：https://github.com/tesseract-ocr/tesseract/blob/main/src/api/pdfrenderer.cpp
- PaddleOCR `ppocr/postprocess/rec_postprocess.py`（`np.mean(conf_list)`）：https://github.com/PaddlePaddle/PaddleOCR/blob/main/ppocr/postprocess/rec_postprocess.py
- PyMuPDF `src/__init__.py`（`get_texttrace` L13048、`xref_get_key` L8189、`get_page_fonts` L5136、`get_image_rects` L12488、`jm_lineart_ignore_text` 置 `type=3` L24088）：https://github.com/pymupdf/PyMuPDF/blob/main/src/__init__.py
- pdfminer.six `pdfdevice.py`（`PDFUnicodeNotDefined` → `pass`，丢字符）：https://github.com/pdfminer/pdfminer.six/blob/master/pdfminer/pdfdevice.py
- olmOCR-Bench `benchmark.py`（`test_avg > 0.5` 多数通过、bootstrap）：https://github.com/allenai/olmocr/blob/main/olmocr/bench/benchmark.py

**README / 评测实践**
- olmOCR-Bench README（unit-test 式事实断言、拒绝 edit distance 主指标、±CI）：https://github.com/allenai/olmocr/blob/main/olmocr/bench/README.md
- jiwer（WER/CER 标准实现与空串边界）：https://github.com/jitsi/jiwer

**论文**
- Learning to defer：Mozannar & Sontag, *Consistent Estimators for Learning to Defer to an Expert*, https://arxiv.org/abs/2006.01862
- Selective classification：Geifman & El-Yaniv, https://arxiv.org/abs/1705.08500
- Self-consistency：Wang et al., https://arxiv.org/abs/2203.11171
- Chain-of-Verification：Dhuliawala et al., https://arxiv.org/abs/2309.11495
- DocLayNet（版面类别体系）：https://arxiv.org/abs/2206.01062
- GriTS（表格结构相似度，矩阵级）：https://arxiv.org/abs/2203.12555
