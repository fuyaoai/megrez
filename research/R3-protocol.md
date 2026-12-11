# R3 · 文档识别结果输出协议（证据包）技术笔记

> 目标：给 docvision 定一份「证据包」输出协议，既能被程序稳定消费（Go struct / JSON Schema 校验），
> 也能直接喂给 agent（MCP tool 返回值），并且能回答「这个字是从哪来的、多可信、谁改过」。
> 本文所有结论附来源；不确定的地方在 §8 单列，不猜。

---

## 0. TL;DR（先看这 8 条）

1. **协议主体是扁平 block 列表 + 显式树引用**，不是嵌套 JSON。原因：agent 需要按 id 局部取块、程序需要 O(1) 定位；Docling 的 `body/groups` 树 + `self_ref` 指针就是这个思路（[concepts](https://github.com/docling-project/docling/blob/main/docs/concepts/docling_document.md)）。
2. **bbox 一律用 PDF pt、display frame、top-left origin**，页面给 `size_pt`；像素只作为「渲染事实」记录在 `page.raster`（dpi + px 尺寸），不参与主坐标。
3. **旋转页在协议层已展平**：`page.rotation_deg` 是「已应用到 bbox 的 /Rotate 值」，bbox 永远是「你眼睛看到的那个方向」的坐标。
4. **每个 block 必须有 provenance**（page_index / engine / engine_version / stage / source_kind），**confidence 可选但结构固定**（value + kind + source + calibrated）。Docling 的 `DocumentOrigin` 只记文件来源、不记引擎与模型，这是我们要补的洞（[origin.py](https://github.com/docling-project/docling-core/blob/main/docling_core/types/doc/common/origin.py)）。
5. **绝不拿 `1.0` 表示「确定」**。Docling 对数字文本层抽出的单元格直接给 `confidence=1.0`（语义是「没有模型参与」），这是最容易误导下游的写法（[page.py](https://github.com/docling-project/docling-core/blob/main/docling_core/types/doc/page.py)）。
6. **Markdown 是渲染产物，不是真相**。GFM 表格扩展只支持「单 header 行 + 分隔行 + 数据行」，没有 rowspan/colspan 语法（[GFM spec `Tables (extension)`](https://github.com/github/cmark-gfm/blob/master/test/spec.txt)）。合并单元格要么重复值、要么落回 HTML `<table>`。
7. **MCP 侧拆 5 个工具**：`probe` / `extract` / `get_blocks` / `verify` / `render_page`。合成一个「extract 全返回」的做法在 50 万字文档上必然炸上下文。
8. **大文档必须分页吐**：`max_chars` 默认 8000、硬顶 50000、cursor 分页、`mode=outline` 只给骨架。

---

## 1. 主流 schema 字段设计对比

### 1.1 Docling · `DoclingDocument`

来源：[docling_document.md](https://github.com/docling-project/docling/blob/main/docs/concepts/docling_document.md)、
[document.py](https://github.com/docling-project/docling-core/blob/main/docling_core/types/doc/document.py)、
[items/node.py](https://github.com/docling-project/docling-core/blob/main/docling_core/types/doc/items/node.py)、
[table_data.py](https://github.com/docling-project/docling-core/blob/main/docling_core/types/doc/items/table/table_data.py)、
[base.py](https://github.com/docling-project/docling-core/blob/main/docling_core/types/doc/base.py)。

```
DoclingDocument
├─ schema_name: "DoclingDocument"          # literal
├─ version: str                            # VERSION_PATTERN
├─ name: str
├─ origin: DocumentOrigin
│    ├─ mimetype / binary_hash / filename / uri
├─ body: GroupItem                          # reading order 的根，children 顺序即阅读顺序
├─ furniture: GroupItem                     # deprecated，页眉页脚等
├─ groups: [ListGroup | InlineGroup | GroupItem]
├─ texts: [TextItem | SectionHeaderItem | TitleItem | ListItem | FormulaItem]
├─ tables: [TableItem]
├─ pictures: [PictureItem]
├─ key_value_items / form_items / field_regions / field_items / tracks
└─ pages: { page_no(int) : PageItem }
     └─ PageItem { page_no, size: Size{width,height}, image: ImageRef|null }

# 共同基类
NodeItem { self_ref: "#/texts/3", parent: RefItem|null, children: [RefItem],
           content_layer: BODY|FURNITURE..., meta }
DocItem(NodeItem) { label: DocItemLabel, prov: [ProvenanceItem], comments: [FineRef] }
ProvenanceItem { page_no: int, bbox: BoundingBox, charspan: (start,end) }

BoundingBox { l, t, r, b, coord_origin: TOPLEFT(default) | BOTTOMLEFT }
Size { width, height }

TableItem(FloatingItem) {
  label: "table" | "document_index",
  data: TableData,
  captions: [RefItem], references: [RefItem], footnotes: [RefItem], image
}
TableData {
  table_cells: [TableCell],
  num_rows, num_cols,
  orientation: rot_0|rot_90|rot_180|rot_270,
  grid: [[TableCell]]          # computed_field，派生
}
TableCell {
  bbox?, row_span=1, col_span=1,
  start_row_offset_idx, end_row_offset_idx,
  start_col_offset_idx, end_col_offset_idx,
  text, column_header=false, row_header=false, row_section=false, fillable=false
}
```

关键语义：

- **`coord_origin` 是显式枚举**，默认 `TOPLEFT`，但 PDF 后端读出来是 `BOTTOMLEFT`。两者之间的换算靠 `to_top_left_origin(page_height)`（`t' = H - t`, `b' = H - b`）。这个设计值得抄：坐标系不是一个隐含假设，而是一个字段。
- **`charspan` 把 block 映回原文的字符偏移**，这是「证据」里最容易被忽略、又最有用的一维（不是所有格式都有 layout）。
- **`grid` 是计算字段**：注释写得很清楚——「跨行跨列的单元格在它覆盖的每个位置重复出现」（`table_data.py` docstring）。所以 Docling 导出 markdown 时天然是「重复值」风格。
- `DocItemLabel` 枚举很大（`text/title/section_header/list_item/table/picture/caption/footnote/page_header/page_footer/formula/code/checkbox_*/handwritten_text/form_*…`），并且带 `chart`（已弃用）这种历史包袱。

**「有了才专业」的字段**：`prov.bbox + charspan`、`row_span/col_span + start/end_offset_idx`、`column_header/row_header`、`coord_origin`、`body` vs `furniture` 分离、`origin.binary_hash`（去重/审计）。

**冗余或可省**：`schema_name`（和 `version` 重复表达身份）、`furniture`（已 deprecated）、`parent` 与 `children` 双向维护（一致性负担，落库时容易不一致）、`key_value_items/form_*`（我们短期不做表单语义）、`picture.image` 内嵌 base64（体积杀手）、`grid`（可从 `table_cells` 推出来，但当「便捷视图」保留是合理的）。

### 1.2 Unstructured · element 模型

来源：[elements.py](https://github.com/Unstructured-IO/unstructured/blob/main/unstructured/documents/elements.py)、
[coordinates.py](https://github.com/Unstructured-IO/unstructured/blob/main/unstructured/documents/coordinates.py)、
[partitioning 文档](https://docs.unstructured.io/open-source/core-functionality/partitioning)。

```
Element {
  type: str,               # == category，CamelCase 类名：NarrativeText / Title / Table / ListItem / Header / Footer / PageNumber / Formula / FigureCaption / Address / EmailAddress / CodeSnippet / CheckBox ...
  element_id: str,         # 默认 uuid4，可 id_to_hash() 变确定性哈希
  text: str,
  metadata: ElementMetadata {
    page_number: int?,
    coordinates: { points: [[x,y],...], system: "PixelSpace"|"PointSpace"|"CoordinateSystem",
                   layout_width, layout_height },      # system 与 points 必须同时存在，否则 ValueError
    languages: [str]?,
    filename / filetype / file_directory?,
    category_depth: int?,            # Title 的层级（>1 表示子标题）
    parent_id: str?,                 # 只有一层
    detection_class_prob: float?,    # 版面模型给出的类别概率
    detection_origin: str?,          # 哪个 detector 产出的
    is_continuation: bool?,          # chunk 被切断时的续接标记
    text_as_html: str?,              # Table 的 HTML 表示
    links / link_urls / link_texts / link_start_indexes,
    emphasized_text_contents / emphasized_text_tags,
    header_footer_type, page_name, orig_elements,
    image_path / image_base64 / image_url / image_mime_type,
    attached_to_filename, last_modified, ...
  }
}
```

关键语义（容易搞错的几处，我逐个核对了源码）：

- **没有 `coordinates.page` 这种字段**。页码在 `metadata.page_number`（顶层），`coordinates` 里只有 `points` / `system` / `layout_width` / `layout_height`。任务里写的 `coordinates.page/points` 中的 `page` 并不存在。
- **`type` 的实际取值是 CamelCase**（`Text.to_dict()` 里 `out["type"] = self.category`，`category = "NarrativeText"`）。想要 `narrative_text` 这种小写下划线，是下游自己转的，不是原 schema。
- **坐标空间自带语义**：`PixelSpace` 的 `orientation = SCREEN`（原点左上、y 向下），`PointSpace` 的 `orientation = CARTESIAN`（原点左下、y 向上），并且提供 `convert_coordinates_to_new_system()`。**这是这份 schema 里最专业的一处**：坐标系是数据的一部分而不是文档约定。
- 关系只有 `parent_id` 一层，**没有 children / 树**；阅读顺序靠「数组顺序」。对多栏、跨页表格不够。

**「有了才专业」的字段**：`coordinates.system`（自描述坐标空间）、`detection_class_prob`、`detection_origin`、`languages`、`is_continuation`、`text_as_html`。

**冗余或可省**：`filename/file_directory/attached_to_filename` 在每个 element 上重复（文档级信息下沉到元素级）、`image_base64` 每块重复、`embeddings` 混进 metadata（向量不该和证据同层）、`element_id` 默认 uuid4 导致不可重现（要显式用 `id_to_hash`）。

**缺的能力**：表格结构（只有 HTML 字符串，没有 grid/span 数值）、引擎版本、block 级树、reading order 的显式表达。

### 1.3 MinerU · `middle.json`

MinerU 有两代格式，都要知道，因为社区里大量的旧数据是 v1：

#### (a) 经典格式（≤ 3.4.x，`pdf_info` 路径）

来源：[output_files.md @ mineru-3.4.5-released](https://github.com/opendatalab/MinerU/blob/mineru-3.4.5-released/docs/en/reference/output_files.md)。

```
{
  "pdf_info": [
    {
      "page_idx": 0,
      "page_size": [612.0, 792.0],
      "para_blocks": [ ... ],       # 切分后的内容块，按阅读顺序
      "preproc_blocks": [ ... ],    # 切分前的中间结果
      "discarded_blocks": [ ... ],  # 被丢弃的块（可审计！）
      "images": [], "tables": [], "interline_equations": [],
      "layout_bboxes": [{ layout_bbox: [x0,y0,x1,y1], layout_label: "V", sub_layout: [] }],
      "_layout_tree": []
    }
  ],
  "_backend": "pipeline",           # pipeline | vlm | office
  "_version_name": "0.6.1"
}

# 块层级：L1 (table|image|chart) → L2 → lines → spans
L1 { type: "table"|"image"|"chart", bbox: [x0,y0,x1,y1], blocks: [L2] }
L2 { type, bbox, lines: [Line] }
Line { bbox, spans: [Span] }
Span { bbox, type: text|image|table|chart|inline_equation|interline_equation,
       content | image_path, score }
```

L2 的 `type` 取值：`text / title / index / list / interline_equation / image_body / image_caption / image_footnote / table_body / table_caption / table_footnote / chart_body / chart_caption / chart_footnote`。

**「有了才专业」**：三级 bbox（block / line / span）——这是定位到「第几分之一行」的能力；`span.score`（识别置信度，我看到的样例里数字文本是 `1.0`）；`page_size`；`discarded_blocks`（把「模型认为该扔」也留下来，事后能复查漏检）；`para_blocks` 的数组顺序即 reading order。

**冗余或可省**：`preproc_blocks` 与 `para_blocks` 大量重复、`_backend` / `_version_name` 这种下划线私有字段（而且把版本号塞进私有字段，等于没有版本协议）、`layout_bboxes` 与 `para_blocks` 双份版面信息、`_layout_tree`。

#### (b) 新协议（4.x，`docvortex.middle` 2.0）

来源：[output_files.md](https://github.com/opendatalab/MinerU/blob/master/docs/en/reference/output_files.md)、
[envelope.md](https://github.com/opendatalab/MinerU/blob/master/docs/next/middle-json/envelope.md)、
[current-medium.md](https://github.com/opendatalab/MinerU/blob/master/docs/next/middle-json/current-medium.md)。

```
{
  "schema": "docvortex.middle", "schema_version": "2.0",
  "metadata": { "file_suffix": "pdf",
                "producer": { "name": "mineru", "version": "4.0.0" } },
  "extensions": { "mineru": { "tier": "standard", "parse_mode": "txt" } },
  "is_full_document": true,
  "pages": [ { "page_idx": 0,
               "blocks": [ { "type": "text", "index": 0,
                             "bbox": [0,0,1,1],            # PDF/OFD: 归一化到 [0,1]
                             "content": [ InlineSpan... ] } ] } ]
}
```

要点：

- **`schema` + `schema_version` 双标识**，且文档明确要求读取方必须匹配两者、不能只看版本号。这是我们要抄的：`schema_version` 单独存在是不够的，命名空间变了也要能识别。
- **`producer.{name,version}` 在协议里是一等公民**，并且明确「只表达真实生成来源，加载/渲染/保存都不改写」。→ 这正是我们现在最缺的一层。
- **`is_full_document` 必填无默认**：分片解析（选中页/多窗口）时下游能立刻知道「这不是全文」。
- **`bbox` 归一化 [0,1]**（PDF/OFD 必须；其它格式可省），页面尺寸放在 `extensions.docvortex_layout` 里（`width_pt`/`height_pt`/`image_rotations`）。
- **InlineSpan 是 29 个 discriminator 的联合**（`text/equation_inline/code_inline/hyperlink/...`），文本样式固定为 `bold/italic/underline/emphasis/strikethrough/superscript/subscript` 且「样式自动去重 + 固定顺序 + 上下标互斥」。**富文本用联合类型而不是字符串标签协议**（他们明确废掉了 `<eq>/<text>/<hyperlink>` 这种内嵌标签）。
- 他们明确说：`score`、字体、bbox **不属于 InlineSpan**（放 block 级）。

### 1.4 Markdown 互操作

- **GFM 表格**：spec 定义表格 = 「单个 header 行 + 分隔行 + 零或多个数据行」，单元格之间用 `|` 分隔，分隔行只能带 `:` 表示对齐；「block 级元素不能塞进单元格」（[GFM spec `Tables (extension)`](https://github.com/github/cmark-gfm/blob/master/test/spec.txt)）。
- **合并单元格**：GFM 语法里没有 rowspan/colspan（HTML 输出示例里也从不出现这两个属性）。既有约定有三条：
  1. **重复值**：被合并覆盖的每个格子都写同一段文字（Docling 的 `grid` 就是这个语义）。
  2. **空单元格**：只有锚点格写值，其它留空——省字节，但下游无法区分「空」和「跨列」。
  3. **落回 HTML `<table>` + `rowspan/colspan`**：CommonMark/GFM 允许 raw HTML 块直通，`td` 的 `rowspan`/`colspan` 是标准 HTML 属性（[CommonMark 0.31.2 Raw HTML](https://spec.commonmark.org/0.31.2/)、[MDN `td`](https://developer.mozilla.org/en-US/docs/Web/HTML/Reference/Elements/td)）。
- **脚注**：不是 CommonMark 核心语法，GitHub 用 `[^1]` 引用 + `[^1]: 内容` 定义，且「定义位置不影响渲染位置」（[GitHub 文档 Footnotes](https://docs.github.com/en/get-started/writing-on-github/getting-started-with-writing-and-formatting-on-github/basic-writing-and-formatting-syntax#footnotes)）。wiki 里不支持。
- **我们的策略**：markdown 只做「人/agent 阅读视图」。表格默认 pipe 表 + 重复值；有 span 且调用方要求保真时输出 HTML 表；每块前后用 `<!-- b:blk_0007 -->` 注释带 block id，保证 markdown 能反查 JSON。

### 1.5 字段对比表

| 能力 | Docling | Unstructured | MinerU 经典 | MinerU 4.x | 我们（建议） |
|---|---|---|---|---|---|
| 文档级 schema 标识 | `schema_name`+`version` | 无 | `_backend`+`_version_name` | `schema`+`schema_version` | `schema_version`（单一常量） |
| 生成者版本 | ❌（`origin` 只有文件信息） | ❌ | 私有字段 | `metadata.producer.{name,version}` | `document.producer`，必填 |
| 文件指纹 | `origin.binary_hash`（uint64） | ❌ | ❌ | ❌ | `sha256` 字符串 |
| 页面尺寸 | `pages[n].size`（pt） | `coordinates.layout_width/height` | `page_size` | `extensions.docvortex_layout.*_pt` | `page.size_pt`，必填 |
| 坐标系原点 | `coord_origin` 枚举 | `coordinates.system` 枚举 | 隐式（见 §8） | 归一化 [0,1] | `bbox` 固定 top-left，`page.rotation_deg` 显式 |
| 块级 bbox | ✅ | ✅（多边形点集） | ✅ block/line/span 三级 | ✅ 归一化 | ✅ block 级 + span 级可选 |
| 字符偏移 | `charspan` | ❌ | ❌ | ❌ | `text_span`（可选，有则给） |
| 树/阅读顺序 | `body.children` 树 | 数组顺序 + `parent_id` | 数组顺序 + `index` | 数组顺序 + `index` | 扁平 `blocks[]` + `order` + `parent_id` |
| 页眉页脚分离 | `furniture` / `content_layer` | `Header`/`Footer` type | `header`/`footer` block | `header/footer` block | `type=page_header/page_footer` |
| 表格结构 | `table_cells` + span + offset + `grid` | 只有 `text_as_html` | `table_body` block（无 grid） | `table_body`（HTML/文本投影） | `table.cells[]` + span + 可选 `grid` |
| 表头标记 | `column_header`/`row_header` | ❌ | ❌ | HTML `th` | `is_header` |
| 块级置信度 | 仅 PDF cell（`confidence`+`from_ocr`） | `detection_class_prob`（分类） | `span.score`（识别） | 移到 block（span 不带） | `confidence{value,kind,source,calibrated}` |
| 引擎/模型归属 | ❌ | `detection_origin`（弱） | `_backend`（粗） | `producer` + `extensions` | `provenance.engine/version/models[]` |
| 人工修订痕迹 | `comments` 引用 | ❌ | ❌ | ❌ | `review{status,by,at}` + `corrections[]` |
| 分片/非全文标记 | ❌ | ❌ | 部分（`page_idx` 断档） | `is_full_document` | `document.is_full` + `page_range` |
| 体积控制 | `coord_prec`/`confid_prec` 序列化精度 | ❌ | ❌ | 素材外置（AssetStore） | 序列化精度 + 素材外置 + 分页下发 |

结论：**Docling 赢在结构（树 + provenance + 表格 span），MinerU 4.x 赢在协议卫生（schema 双标识 + producer + 归一化 bbox + 联合类型富文本），Unstructured 唯一值得抄的是「坐标空间自描述」。** 三家都没做好的是：引擎/模型级 provenance、置信度的语义区分、人工修订痕迹。

---

## 2. 坐标与单位约定

### 2.1 PDF 原生坐标系

- PDF 用户空间的单位是 **1/72 inch（pt）**；页面由 `MediaBox` 定义，可见区域是 `MediaBox ∩ CropBox`。
- **PDF 原生原点在左下、y 轴向上**——这是 PDF 内容流的坐标系。可核对的一手证据：pypdfium2 的 `get_bbox()` 返回 `(left, bottom, right, top)`，`get_mediabox()` 返回 `(x0, y0, x1, y1)`（[page.py](https://github.com/pypdfium2-team/pypdfium2/blob/main/src/pypdfium2/_helpers/page.py)）；Docling 后端注释直写「pypdfium2 returns (x0, y0, x1, y1) in PDF coordinate system (bottom-left origin)」（[pypdfium2_backend.py](https://github.com/docling-project/docling/blob/main/docling/backend/pypdfium2_backend.py)）。
- `/Rotate` 是**顺时针 90 的倍数**（pypdfium2 `get_rotation()` 文档：「Clockwise page rotation in degrees」），它**只影响显示，不改变内容流里的坐标**。这就是所有旋转 bug 的根源：解析器给你的是未旋转坐标系里的框，渲染出来的图是旋转后的。

### 2.2 各家实际表现（这才是落地时的坑）

| 来源 | 单位 | 原点/y 方向 | 证据 |
|---|---|---|---|
| PDF 原生 / pdfium | pt | 左下、y 上 | 见 §2.1 |
| Docling `BoundingBox` | pt | 默认 `TOPLEFT`，PDF 后端产出 `BOTTOMLEFT` | `base.py` `CoordOrigin`；`pypdfium2_backend.py` |
| pdfplumber | pt | y 从**页顶**量（`x0, top, x1, bottom`） | [README](https://github.com/jsvine/pdfplumber/blob/stable/README.md) |
| MinerU 经典 | pt（`page_size` 同单位） | 推断为左上（样例首页块 y≈62 在 792 高的页面上部） | `output_files.md` 样例；⚠️ 见 §8 |
| MinerU 4.x | 归一化 [0,1] | 文档未写明原点 | `current-medium.md`；⚠️ 见 §8 |
| Unstructured `PointSpace` | pt | 左下、y 上（`CARTESIAN`） | `coordinates.py` |
| Unstructured `PixelSpace` | px | 左上、y 下（`SCREEN`） | `coordinates.py` |
| Apple Vision `boundingBox` | 归一化 [0,1] | **左下**（"normalizes the coordinates to the dimensions of the processed image, with the origin at the lower-left corner"） | [Apple 文档](https://developer.apple.com/documentation/vision/vndetectedobjectobservation/boundingbox) |
| Windows `OcrWord.BoundingRect` | **像素** | 左上（"position and size in pixels of the recognized word from the top left corner of image when the value of TextAngle property is 0"） | [MS Learn](https://learn.microsoft.com/en-us/uwp/api/windows.media.ocr.ocrword.boundingrect) |

**这四家的单位/原点互不相同**，两个平台 OCR 再接一个 PDF 文本层，如果协议里不把坐标系写成字段，一定会错。

### 2.3 我们的统一约定（建议）

1. **主坐标一律 PDF pt，display frame，top-left origin。**
   - `bbox = {x0, y0, x1, y1}`，`x0<=x1`、`y0<=y1`，单位 pt，保留 2 位小数（序列化时 round）。
   - `page.size_pt = {width, height}` 是**旋转之后**（即 display frame）的可见页面尺寸，`CropBox` 的交集。
   - 需要原始页框时给可选 `page.crop_box_pt`（同坐标系），不常用的 `MediaBox` 不进协议。
2. **像素只作为「渲染事实」**：`page.raster = {dpi, width_px, height_px}`。换算 `pt = px * 72 / dpi`。渲染 dpi 必须落库——否则之后想从 bbox 裁图对不上。
3. **旋转在入库时算完**：`page.rotation_deg ∈ {0,90,180,270}` 记录「已应用到 bbox 的 /Rotate」。下游**永远不需要**再做旋转补偿。
4. **平台 OCR 的坐标在 adapter 层就转掉**，进协议前必须已是 pt/top-left：
   - Vision（归一化、左下）：`x_pt = x_norm * W`; `y0_pt = (1 - y1_norm) * H`; `y1_pt = (1 - y0_norm) * H`。
   - WinRT（px、左上）：`pt = px * 72 / dpi`；若 `OcrResult.TextAngle != 0`，先按角度把框转回正（微软文档明确说旋转图上时 `Left/Top` 是按旋转后图像算的）。
5. **旋转页的换算公式**（直接可抄 Docling 的 `_rect_to_display_frame`，先把框平移到可见框原点，再旋转，仍是左下原点）：

   | rotation | 未旋转 (x0,y0,x1,y1) → display (bottom-left) |
   |---|---|
   | 90 | `(y0, H - x1, y1, H - x0)` |
   | 180 | `(W - x1, H - y1, W - x0, H - y0)` |
   | 270 | `(W - y1, x0, W - y0, x1)` |
   | 0 | 不变 |

   之后再统一做 bottom-left → top-left：`t' = H - t; b' = H - b`。
   反向（display → 未旋转，回填给 PDF 库时用）公式在 Docling 里是 `_rect_to_pdf_frame`，是上表的逆运算。
   来源：[pypdfium2_backend.py](https://github.com/docling-project/docling/blob/main/docling/backend/pypdfium2_backend.py)

6. **不要存归一化 bbox 作为主坐标**。归一化会随 CropBox 变化而失真，且丢失「原始 pt 尺寸」这一物理事实；需要时由 `pt / size_pt` 现算（在 API 出参里给一个派生字段即可，见 §4 的 `bbox_norm`）。

---

## 3. Provenance 与置信度

### 3.1 块级 provenance 必须回答的 6 个问题

| 问题 | 字段 | 说明 |
|---|---|---|
| 哪一页？ | `provenance.page_index` | 0-based，与 `pages[].page_index` 对齐 |
| 哪个引擎？ | `provenance.engine` + `engine_version` | 例如 `windows_ocr` / `apple_vision` / `pdf_text_layer` / `minicpm_ocr` |
| 哪个模型？ | `provenance.models[] = {name, version, quant, task}` | 一个块可能经过 layout + ocr 两个模型，用数组 |
| 哪个阶段产出？ | `provenance.stage` | `layout` / `ocr` / `table` / `reading_order` / `normalize` / `human` |
| 来源性质？ | `provenance.source_kind` | `native_text` / `ocr` / `vlm` / `rule` / `human` |
| 哪一次运行？ | `provenance.run_id` + `at` | 便于复现和「同一次解析」内的一致性校验 |

**MinerU 4.x 的 `producer` 只到文档级**，**Docling 的 `DocumentOrigin` 连引擎都没有**（只有 mimetype/binary_hash/filename/uri）。块级 provenance 是我们相对它们的差异化，也是「证据包」这个名字的立身之本——**没有块级 provenance 就只是个排版结果**。

### 3.2 置信度：三种东西不能混

| 类型 | 含义 | 现实例子 | 能否跨引擎比较 |
|---|---|---|---|
| **layout/分类置信度** | 「这块是表格还是正文」的概率 | Unstructured `detection_class_prob`（Hi-Res 版面模型） | 同模型内可比，跨模型不可比 |
| **识别置信度** | 「这几个字认对了吗」的引擎内部分数 | MinerU span `score`、Windows OCR / Vision 的候选置信度、Docling `TextCell.confidence` | 基本不可比（各引擎定义不同、未校准） |
| **校准后的概率** | 经过校准映射、可解释为「错误率」 | 需要我们自己用标注集做 calibration | 可比，但要写清校准集和 ECE |

**反模式（真的会误导下游）**：

- **用 `1.0` 表示「没有模型参与」**。Docling 对数字文本层抽出的单元格默认 `confidence=1.0`（`page.py` 注释：「Cells read directly from digital text keep the default of 1.0; OCR backends set the recognition score reported by the OCR engine」）。下游如果按 `conf < 0.8` 挑复核对象，会把「原生文本」当成「极可靠」——但原生文本也可能抽错（乱码 CID 字体）。**正确做法：`source_kind=native_text` 时 `confidence` 置 `null`，另用 `text_layer_quality` 表达。**
- **把不同引擎的分数放进同一个阈值**。Windows OCR 的 0.9 和 MiniCPM-OCR 的 0.9 不是一回事。
- **块级置信度用「成员平均」**。一行 40 个字，39 个 0.99、1 个 0.2，平均 0.97 看不出问题。**要同时给 `min`**。

### 3.3 建议的形态

```jsonc
"confidence": {
  "value": 0.86,            // 0..1，主分数；native_text 时为 null
  "min": 0.42,              // 块内最小值（识别类必给）
  "kind": "text_recognition",   // layout_class | text_recognition | table_structure | reading_order | doc_class | calibrated_probability
  "source": "windows_ocr",      // 产出该分数的引擎标识
  "calibrated": false,          // 是否经过校准（默认 false，别撒谎）
  "raw_score": 0.86,            // 引擎原始值（原样保存）
  "raw_scale": "0_1"            // 0_1 | 0_100 | logit
}
```

规则：

- `calibrated=false` 时，**消费方只允许在同 `source` 内部做相对排序**，不允许跨 source 比较，也不要把绝对值当概率讲给用户。
- 校准只在有标注集时做，且 `confidence.calibration_id` 指向具体的校准记录（不在本文 schema 里，留给 R4 之后的评估模块）。
- 文档级 `quality` 汇总：`ocr_char_ratio`、`mean_confidence`、`low_confidence_block_ids`、`needs_review`。**`low_confidence_block_ids` 要落 id 不落数量**，agent 才能定点去 `verify`。

---

## 4. JSON Schema 草案（draft 2020-12）

设计取舍：

- **扁平 `blocks[]`**：每个块自带 `page_index` + `bbox` + `order`，树的父子用 `parent_id/children_ids` 表达。理由：agent 按 id 取块、程序按页过滤都不用遍历树；跨页表格、跨页段落也好表达。
- **`bbox` 固定 4 个数字**（不是对象套对象），因为它是最高频字段，体积敏感。
- **必填字段克制**：只有「不给就没法定位/没法追溯」的才必填。`confidence` 可选（数字文本层就该没有），`text` 对 figure 可选。
- 额外字段一律 `additionalProperties: false`，扩展走 `document.extensions`（学 MinerU 4.x）。

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "https://docvision.local/schema/evidence-pack-0.1.0.json",
  "title": "DocVisionEvidencePack",
  "type": "object",
  "additionalProperties": false,
  "required": ["schema_version", "doc_id", "document", "pages", "blocks", "quality"],
  "properties": {
    "schema_version": { "const": "0.1.0" },
    "doc_id": { "type": "string", "pattern": "^[a-f0-9]{16,64}$" },
    "document": { "$ref": "#/$defs/document" },
    "pages": { "type": "array", "minItems": 1, "items": { "$ref": "#/$defs/page" } },
    "blocks": { "type": "array", "items": { "$ref": "#/$defs/block" } },
    "reading_order": {
      "type": "array",
      "items": { "type": "string" },
      "description": "跨页阅读顺序；block 级 order 只在页内有序"
    },
    "quality": { "$ref": "#/$defs/quality" },
    "warnings": { "type": "array", "items": { "type": "string" } }
  },

  "$defs": {
    "document": {
      "type": "object",
      "additionalProperties": false,
      "required": ["source", "producer", "page_count", "created_at"],
      "properties": {
        "source": {
          "type": "object",
          "additionalProperties": false,
          "required": ["filename", "mime_type", "byte_size", "sha256"],
          "properties": {
            "filename": { "type": "string" },
            "mime_type": { "type": "string" },
            "byte_size": { "type": "integer", "minimum": 0 },
            "sha256": { "type": "string", "pattern": "^[a-f0-9]{64}$" },
            "uri": { "type": ["string", "null"] }
          }
        },
        "producer": {
          "type": "object",
          "additionalProperties": false,
          "required": ["name", "version", "route"],
          "properties": {
            "name": { "type": "string", "description": "docvision" },
            "version": { "type": "string" },
            "platform": { "type": ["string", "null"], "enum": ["macos", "windows", "linux", null] },
            "route": {
              "type": "string",
              "enum": ["native_text", "ocr", "vlm", "hybrid"],
              "description": "本次解析主路径"
            },
            "models": {
              "type": "array",
              "items": {
                "type": "object",
                "additionalProperties": false,
                "required": ["name", "task"],
                "properties": {
                  "name": { "type": "string", "description": "如 minicpm_ocr / doclayout_yolo" },
                  "version": { "type": ["string", "null"] },
                  "quant": { "type": ["string", "null"], "description": "如 q4_k_m / fp16" },
                  "task": {
                    "type": "string",
                    "enum": ["layout", "ocr", "table", "rotation", "doc_class", "other"]
                  },
                  "sha256": { "type": ["string", "null"] }
                }
              }
            }
          }
        },
        "page_count": { "type": "integer", "minimum": 1 },
        "created_at": { "type": "string", "format": "date-time" },
        "is_full": {
          "type": "boolean",
          "description": "false 表示只解析了部分页（分片/选中页）"
        },
        "languages": {
          "type": "array",
          "items": { "type": "string" },
          "description": "BCP-47，如 zh-Hans / en"
        },
        "title": { "type": ["string", "null"] },
        "extensions": { "type": "object" }
      }
    },

    "page": {
      "type": "object",
      "additionalProperties": false,
      "required": ["page_index", "size_pt", "rotation_deg", "text_layer"],
      "properties": {
        "page_index": { "type": "integer", "minimum": 0 },
        "size_pt": {
          "type": "object",
          "additionalProperties": false,
          "required": ["width", "height"],
          "properties": {
            "width": { "type": "number", "exclusiveMinimum": 0 },
            "height": { "type": "number", "exclusiveMinimum": 0 }
          },
          "description": "display frame（已应用 rotation_deg）的可见页尺寸，单位 pt"
        },
        "rotation_deg": { "type": "integer", "enum": [0, 90, 180, 270] },
        "crop_box_pt": { "$ref": "#/$defs/bbox" },
        "text_layer": { "type": "string", "enum": ["native", "ocr", "mixed", "none"] },
        "raster": {
          "type": "object",
          "additionalProperties": false,
          "required": ["dpi", "width_px", "height_px"],
          "properties": {
            "dpi": { "type": "number", "exclusiveMinimum": 0 },
            "width_px": { "type": "integer", "minimum": 1 },
            "height_px": { "type": "integer", "minimum": 1 },
            "image_ref": { "type": ["string", "null"], "description": "素材外置路径，不内嵌 base64" }
          }
        },
        "languages": { "type": "array", "items": { "type": "string" } }
      }
    },

    "bbox": {
      "type": "object",
      "additionalProperties": false,
      "required": ["x0", "y0", "x1", "y1"],
      "properties": {
        "x0": { "type": "number" },
        "y0": { "type": "number" },
        "x1": { "type": "number" },
        "y1": { "type": "number" }
      },
      "description": "pt，display frame，top-left origin；要求 x0<=x1 且 y0<=y1"
    },

    "provenance": {
      "type": "object",
      "additionalProperties": false,
      "required": ["page_index", "engine", "stage", "source_kind", "run_id"],
      "properties": {
        "page_index": { "type": "integer", "minimum": 0 },
        "engine": {
          "type": "string",
          "description": "如 pdf_text_layer / apple_vision / windows_ocr / minicpm_ocr"
        },
        "engine_version": { "type": ["string", "null"] },
        "models": {
          "type": "array",
          "items": { "type": "string" },
          "description": "形如 name@version#quant，与 document.producer.models 对齐"
        },
        "stage": {
          "type": "string",
          "enum": ["layout", "ocr", "table", "reading_order", "normalize", "human"]
        },
        "source_kind": { "type": "string", "enum": ["native_text", "ocr", "vlm", "rule", "human"] },
        "run_id": { "type": "string" },
        "at": { "type": ["string", "null"], "format": "date-time" },
        "duration_ms": { "type": ["integer", "null"], "minimum": 0 }
      }
    },

    "confidence": {
      "type": "object",
      "additionalProperties": false,
      "required": ["value", "kind", "source", "calibrated"],
      "properties": {
        "value": { "type": ["number", "null"], "minimum": 0, "maximum": 1 },
        "min": { "type": ["number", "null"], "minimum": 0, "maximum": 1 },
        "kind": {
          "type": "string",
          "enum": ["layout_class", "text_recognition", "table_structure", "reading_order", "doc_class", "calibrated_probability"]
        },
        "source": { "type": "string" },
        "calibrated": { "type": "boolean" },
        "raw_score": { "type": ["number", "null"] },
        "raw_scale": { "type": ["string", "null"], "enum": ["0_1", "0_100", "logit", null] }
      },
      "description": "native_text 时 value 必须为 null；capability 见 §3.2，禁止用 1.0 冒充确定"
    },

    "review": {
      "type": "object",
      "additionalProperties": false,
      "required": ["status"],
      "properties": {
        "status": { "type": "string", "enum": ["unreviewed", "accepted", "corrected"] },
        "by": { "type": ["string", "null"] },
        "at": { "type": ["string", "null"], "format": "date-time" },
        "note": { "type": ["string", "null"] }
      }
    },

    "span": {
      "type": "object",
      "additionalProperties": false,
      "required": ["text", "bbox"],
      "properties": {
        "span_type": {
          "type": "string",
          "enum": ["text", "equation_inline", "code_inline", "hyperlink"],
          "default": "text"
        },
        "text": { "type": "string" },
        "bbox": { "$ref": "#/$defs/bbox" },
        "style": {
          "type": "array",
          "items": {
            "type": "string",
            "enum": ["bold", "italic", "underline", "strike", "superscript", "subscript"]
          },
          "uniqueItems": true
        },
        "href": { "type": ["string", "null"] },
        "confidence": { "anyOf": [{ "$ref": "#/$defs/confidence" }, { "type": "null" }] }
      }
    },

    "cell": {
      "type": "object",
      "additionalProperties": false,
      "required": ["row", "col", "text"],
      "properties": {
        "row": { "type": "integer", "minimum": 0 },
        "col": { "type": "integer", "minimum": 0 },
        "row_span": { "type": "integer", "minimum": 1, "default": 1 },
        "col_span": { "type": "integer", "minimum": 1, "default": 1 },
        "is_header": { "type": "boolean", "default": false },
        "text": { "type": "string" },
        "bbox": { "$ref": "#/$defs/bbox" },
        "align": { "type": ["string", "null"], "enum": ["left", "center", "right", null] },
        "confidence": { "anyOf": [{ "$ref": "#/$defs/confidence" }, { "type": "null" }] }
      }
    },

    "table": {
      "type": "object",
      "additionalProperties": false,
      "required": ["n_rows", "n_cols", "cells"],
      "properties": {
        "n_rows": { "type": "integer", "minimum": 1 },
        "n_cols": { "type": "integer", "minimum": 1 },
        "cells": { "type": "array", "items": { "$ref": "#/$defs/cell" } },
        "grid": {
          "type": ["array", "null"],
          "items": { "type": "array", "items": { "type": ["string", "null"] } },
          "description": "派生视图：跨行跨列格在覆盖位置重复；仅 mode=compact 时下发"
        },
        "caption_block_ids": { "type": "array", "items": { "type": "string" } },
        "footnote_block_ids": { "type": "array", "items": { "type": "string" } },
        "html": {
          "type": ["string", "null"],
          "description": "保真渲染用（rowspan/colspan），契约外可选"
        }
      }
    },

    "block": {
      "type": "object",
      "additionalProperties": false,
      "required": ["block_id", "page_index", "type", "bbox", "order", "provenance"],
      "properties": {
        "block_id": { "type": "string", "pattern": "^b_[0-9]{4,}$" },
        "page_index": { "type": "integer", "minimum": 0 },
        "type": {
          "type": "string",
          "enum": [
            "title", "section_header", "paragraph", "list", "list_item",
            "table", "figure", "caption", "footnote", "formula", "code",
            "page_header", "page_footer", "page_number",
            "stamp", "signature", "handwriting", "key_value", "unknown"
          ]
        },
        "bbox": { "$ref": "#/$defs/bbox" },
        "order": { "type": "integer", "minimum": 0, "description": "页内阅读顺序，从 0 起连续" },
        "parent_id": { "type": ["string", "null"] },
        "children_ids": { "type": "array", "items": { "type": "string" } },
        "text": { "type": "string" },
        "level": {
          "type": ["integer", "null"],
          "minimum": 1,
          "maximum": 6,
          "description": "标题层级：title=1，section_header=2..6"
        },
        "text_span": {
          "type": ["array", "null"],
          "items": { "type": "integer", "minimum": 0 },
          "minItems": 2,
          "maxItems": 2,
          "description": "[char_start, char_end)，指向 PDF 文本层字符偏移；无文本层则 null"
        },
        "spans": { "type": "array", "items": { "$ref": "#/$defs/span" } },
        "table": { "anyOf": [{ "$ref": "#/$defs/table" }, { "type": "null" }] },
        "provenance": { "$ref": "#/$defs/provenance" },
        "confidence": { "anyOf": [{ "$ref": "#/$defs/confidence" }, { "type": "null" }] },
        "review": { "anyOf": [{ "$ref": "#/$defs/review" }, { "type": "null" }] },
        "flags": {
          "type": "array",
          "items": {
            "type": "string",
            "enum": [
              "low_confidence", "rotated", "handwritten", "stamp_overlap",
              "table_span_cross_page", "multi_column", "bbox_clipped",
              "text_truncated", "image_only", "encoding_suspect"
            ]
          },
          "uniqueItems": true
        }
      }
    },

    "quality": {
      "type": "object",
      "additionalProperties": false,
      "required": ["needs_review", "low_confidence_block_ids"],
      "properties": {
        "ocr_char_ratio": { "type": ["number", "null"], "minimum": 0, "maximum": 1 },
        "mean_confidence": { "type": ["number", "null"], "minimum": 0, "maximum": 1 },
        "low_confidence_block_ids": { "type": "array", "items": { "type": "string" } },
        "needs_review": { "type": "boolean" },
        "review_reasons": { "type": "array", "items": { "type": "string" } }
      }
    }
  }
}
```

---

## 5. 示例：中文法律文书（2 页）

下面这份示例**通过 §4 的 schema 校验**（我用 jsonschema 4.26 / Draft202012Validator 跑过）。
场景：第 1 页含页眉、标题、案号、当事人表格（含 `col_span=2` 的合并格）、脚注；
第 2 页含正文、列表、一个低置信度的 OCR 块（印章压字）以及 `needs_review`。

```json
{
  "schema_version": "0.1.0",
  "doc_id": "3f9c2a7b1d4e5f60",
  "document": {
    "source": {
      "filename": "民事判决书_2024京0105民初1234号.pdf",
      "mime_type": "application/pdf",
      "byte_size": 842137,
      "sha256": "9f2c1ab34d5e6f708192a3b4c5d6e7f809a1b2c3d4e5f60718293a4b5c6d7e8f",
      "uri": null
    },
    "producer": {
      "name": "docvision",
      "version": "0.3.0",
      "platform": "macos",
      "route": "hybrid",
      "models": [
        { "name": "doclayout_yolo", "version": "0.1", "quant": "fp16", "task": "layout", "sha256": null },
        { "name": "minicpm_ocr", "version": "2.0", "quant": "q4_k_m", "task": "ocr", "sha256": null }
      ]
    },
    "page_count": 2,
    "created_at": "2025-06-18T09:12:33Z",
    "is_full": true,
    "languages": ["zh-Hans"],
    "title": "民事判决书",
    "extensions": {}
  },

  "pages": [
    {
      "page_index": 0,
      "size_pt": { "width": 595.28, "height": 841.89 },
      "rotation_deg": 0,
      "crop_box_pt": { "x0": 0, "y0": 0, "x1": 595.28, "y1": 841.89 },
      "text_layer": "native",
      "raster": { "dpi": 200, "width_px": 1653, "height_px": 2338, "image_ref": "pages/p0000.png" },
      "languages": ["zh-Hans"]
    },
    {
      "page_index": 1,
      "size_pt": { "width": 841.89, "height": 595.28 },
      "rotation_deg": 90,
      "text_layer": "mixed",
      "raster": { "dpi": 200, "width_px": 2338, "height_px": 1653, "image_ref": "pages/p0001.png" },
      "languages": ["zh-Hans"]
    }
  ],

  "reading_order": ["b_0001", "b_0002", "b_0003", "b_0004", "b_0005", "b_0006", "b_0007", "b_0008", "b_0009", "b_0010"],

  "blocks": [
    {
      "block_id": "b_0001",
      "page_index": 0,
      "type": "page_footer",
      "bbox": { "x0": 60.0, "y0": 800.12, "x1": 300.5, "y1": 812.44 },
      "order": 0,
      "text": "第 1 页 共 2 页",
      "level": null,
      "spans": [],
      "table": null,
      "confidence": null,
      "review": null,
      "flags": [],
      "provenance": {
        "page_index": 0,
        "engine": "pdf_text_layer",
        "engine_version": "pdfium-123.0",
        "models": [],
        "stage": "layout",
        "source_kind": "native_text",
        "run_id": "run_20250618T091233Z_a71c",
        "at": "2025-06-18T09:12:34Z",
        "duration_ms": 41
      }
    },
    {
      "block_id": "b_0002",
      "page_index": 0,
      "type": "title",
      "bbox": { "x0": 210.32, "y0": 96.4, "x1": 385.02, "y1": 124.87 },
      "order": 1,
      "text": "北京市朝阳区人民法院",
      "level": 1,
      "text_span": [0, 9],
      "spans": [
        {
          "span_type": "text",
          "text": "北京市朝阳区人民法院",
          "bbox": { "x0": 210.32, "y0": 96.4, "x1": 385.02, "y1": 124.87 },
          "style": ["bold"]
        }
      ],
      "table": null,
      "confidence": null,
      "review": null,
      "flags": [],
      "provenance": {
        "page_index": 0,
        "engine": "pdf_text_layer",
        "engine_version": "pdfium-123.0",
        "models": [],
        "stage": "layout",
        "source_kind": "native_text",
        "run_id": "run_20250618T091233Z_a71c",
        "at": "2025-06-18T09:12:34Z",
        "duration_ms": 41
      }
    },
    {
      "block_id": "b_0003",
      "page_index": 0,
      "type": "section_header",
      "bbox": { "x0": 72.0, "y0": 150.2, "x1": 210.0, "y1": 168.9 },
      "order": 2,
      "text": "民事判决书",
      "level": 2,
      "spans": [],
      "table": null,
      "confidence": null,
      "review": null,
      "flags": [],
      "provenance": {
        "page_index": 0,
        "engine": "pdf_text_layer",
        "engine_version": "pdfium-123.0",
        "models": [],
        "stage": "layout",
        "source_kind": "native_text",
        "run_id": "run_20250618T091233Z_a71c",
        "at": "2025-06-18T09:12:34Z",
        "duration_ms": 41
      }
    },
    {
      "block_id": "b_0004",
      "page_index": 0,
      "type": "paragraph",
      "bbox": { "x0": 72.0, "y0": 176.3, "x1": 523.2, "y1": 192.8 },
      "order": 3,
      "text": "（2024）京0105民初1234号",
      "spans": [],
      "table": null,
      "confidence": null,
      "review": null,
      "flags": [],
      "provenance": {
        "page_index": 0,
        "engine": "pdf_text_layer",
        "engine_version": "pdfium-123.0",
        "models": [],
        "stage": "layout",
        "source_kind": "native_text",
        "run_id": "run_20250618T091233Z_a71c",
        "at": "2025-06-18T09:12:34Z",
        "duration_ms": 41
      }
    },
    {
      "block_id": "b_0005",
      "page_index": 0,
      "type": "table",
      "bbox": { "x0": 72.0, "y0": 210.0, "x1": 523.2, "y1": 300.6 },
      "order": 4,
      "text": "",
      "table": {
        "n_rows": 3,
        "n_cols": 2,
        "cells": [
          {
            "row": 0, "col": 0, "row_span": 1, "col_span": 2,
            "is_header": true, "text": "当事人信息",
            "bbox": { "x0": 72.0, "y0": 210.0, "x1": 523.2, "y1": 228.0 },
            "align": "center", "confidence": null
          },
          {
            "row": 1, "col": 0, "row_span": 1, "col_span": 1,
            "is_header": true, "text": "原告",
            "bbox": { "x0": 72.0, "y0": 228.0, "x1": 180.0, "y1": 264.3 },
            "align": "left", "confidence": null
          },
          {
            "row": 1, "col": 1, "row_span": 2, "col_span": 1,
            "is_header": false, "text": "张某，男，1985 年 3 月出生，汉族，住北京市海淀区。",
            "bbox": { "x0": 180.0, "y0": 228.0, "x1": 523.2, "y1": 300.6 },
            "align": "left", "confidence": null
          },
          {
            "row": 2, "col": 0, "row_span": 1, "col_span": 1,
            "is_header": true, "text": "被告",
            "bbox": { "x0": 72.0, "y0": 264.3, "x1": 180.0, "y1": 300.6 },
            "align": "left", "confidence": null
          }
        ],
        "grid": [
          ["当事人信息", null],
          ["原告", "张某，男，1985 年 3 月出生，汉族，住北京市海淀区。"],
          ["被告", "张某，男，1985 年 3 月出生，汉族，住北京市海淀区。"]
        ],
        "caption_block_ids": [],
        "footnote_block_ids": ["b_0006"],
        "html": null
      },
      "confidence": null,
      "review": null,
      "flags": ["table_span_cross_page"],
      "provenance": {
        "page_index": 0,
        "engine": "doclayout_yolo",
        "engine_version": "0.1",
        "models": ["doclayout_yolo@0.1#fp16"],
        "stage": "table",
        "source_kind": "rule",
        "run_id": "run_20250618T091233Z_a71c",
        "at": "2025-06-18T09:12:35Z",
        "duration_ms": 380
      }
    },
    {
      "block_id": "b_0006",
      "page_index": 0,
      "type": "footnote",
      "bbox": { "x0": 72.0, "y0": 760.5, "x1": 420.0, "y1": 772.3 },
      "order": 5,
      "parent_id": "b_0005",
      "text": "1 因涉及个人隐私，当事人姓名做化名处理。",
      "spans": [],
      "table": null,
      "confidence": null,
      "review": null,
      "flags": [],
      "provenance": {
        "page_index": 0,
        "engine": "pdf_text_layer",
        "engine_version": "pdfium-123.0",
        "models": [],
        "stage": "layout",
        "source_kind": "native_text",
        "run_id": "run_20250618T091233Z_a71c",
        "at": "2025-06-18T09:12:34Z",
        "duration_ms": 41
      }
    },
    {
      "block_id": "b_0007",
      "page_index": 1,
      "type": "paragraph",
      "bbox": { "x0": 68.0, "y0": 72.4, "x1": 780.2, "y1": 110.8 },
      "order": 0,
      "text": "本院认为，原告与被告之间的房屋租赁合同关系合法有效，双方均应依约履行。",
      "spans": [],
      "table": null,
      "confidence": {
        "value": 0.94, "min": 0.81,
        "kind": "text_recognition", "source": "minicpm_ocr",
        "calibrated": false, "raw_score": 0.94, "raw_scale": "0_1"
      },
      "review": { "status": "accepted", "by": "system", "at": "2025-06-18T09:13:10Z", "note": null },
      "flags": [],
      "provenance": {
        "page_index": 1,
        "engine": "minicpm_ocr",
        "engine_version": "2.0",
        "models": ["minicpm_ocr@2.0#q4_k_m"],
        "stage": "ocr",
        "source_kind": "ocr",
        "run_id": "run_20250618T091233Z_a71c",
        "at": "2025-06-18T09:13:02Z",
        "duration_ms": 5120
      }
    },
    {
      "block_id": "b_0008",
      "page_index": 1,
      "type": "list",
      "bbox": { "x0": 68.0, "y0": 118.0, "x1": 780.2, "y1": 196.5 },
      "order": 1,
      "text": "",
      "spans": [],
      "table": null,
      "confidence": {
        "value": 0.93, "min": 0.78,
        "kind": "text_recognition", "source": "minicpm_ocr",
        "calibrated": false, "raw_score": 0.93, "raw_scale": "0_1"
      },
      "review": null,
      "flags": [],
      "provenance": {
        "page_index": 1,
        "engine": "minicpm_ocr",
        "engine_version": "2.0",
        "models": ["minicpm_ocr@2.0#q4_k_m"],
        "stage": "ocr",
        "source_kind": "ocr",
        "run_id": "run_20250618T091233Z_a71c",
        "at": "2025-06-18T09:13:02Z",
        "duration_ms": 5120
      }
    },
    {
      "block_id": "b_0009",
      "page_index": 1,
      "type": "list_item",
      "bbox": { "x0": 80.0, "y0": 122.3, "x1": 770.0, "y1": 146.8 },
      "order": 2,
      "parent_id": "b_0008",
      "text": "一、被告应于本判决生效之日起十日内向原告支付租金人民币 48,000 元；",
      "spans": [],
      "table": null,
      "confidence": {
        "value": 0.95, "min": 0.83,
        "kind": "text_recognition", "source": "minicpm_ocr",
        "calibrated": false, "raw_score": 0.95, "raw_scale": "0_1"
      },
      "review": null,
      "flags": [],
      "provenance": {
        "page_index": 1,
        "engine": "minicpm_ocr",
        "engine_version": "2.0",
        "models": ["minicpm_ocr@2.0#q4_k_m"],
        "stage": "ocr",
        "source_kind": "ocr",
        "run_id": "run_20250618T091233Z_a71c",
        "at": "2025-06-18T09:13:02Z",
        "duration_ms": 5120
      }
    },
    {
      "block_id": "b_0010",
      "page_index": 1,
      "type": "signature",
      "bbox": { "x0": 598.0, "y0": 402.7, "x1": 720.4, "y1": 468.2 },
      "order": 3,
      "text": "审判员 李某",
      "spans": [],
      "table": null,
      "confidence": {
        "value": 0.52, "min": 0.31,
        "kind": "text_recognition", "source": "minicpm_ocr",
        "calibrated": false, "raw_score": 0.52, "raw_scale": "0_1"
      },
      "review": { "status": "unreviewed", "by": null, "at": null, "note": null },
      "flags": ["low_confidence", "handwritten", "stamp_overlap"],
      "provenance": {
        "page_index": 1,
        "engine": "minicpm_ocr",
        "engine_version": "2.0",
        "models": ["minicpm_ocr@2.0#q4_k_m"],
        "stage": "ocr",
        "source_kind": "ocr",
        "run_id": "run_20250618T091233Z_a71c",
        "at": "2025-06-18T09:13:02Z",
        "duration_ms": 5120
      }
    }
  ],

  "quality": {
    "ocr_char_ratio": 0.41,
    "mean_confidence": 0.835,
    "low_confidence_block_ids": ["b_0010"],
    "needs_review": true,
    "review_reasons": ["signature_block_low_confidence", "stamp_overlap"]
  },
  "warnings": ["page_1_rotation_90_applied"]
}
```

注意示例里几个刻意的细节：

- `b_0001` 的 `order=0` 但类型是 `page_footer`——**页眉页脚照样进 blocks**，靠 `type` 区分，不靠 `furniture` 第二棵树（简化）。
- `b_0005` 表格里 `col_span=2` 的格子在 `cells` 里只出现一次，`grid` 里按 Docling 语义重复/补空。
- `b_0007/b_0009` 是 `source_kind=ocr` 所以带 `confidence`；`b_0001~b_0006` 是 `native_text`，`confidence=null`（**不是 1.0**）。
- 第 2 页 `rotation_deg=90`，两个方向的 `size_pt` 已经互换（841.89 × 595.28 → 反过来），bbox 都是「旋转后看到的」坐标。

---

## 6. MCP 工具定义

### 6.1 为什么不是一个工具

MCP 的 tool 是 **model-controlled** 的：模型自己决定调哪个（[Tools 规范](https://github.com/modelcontextprotocol/modelcontextprotocol/blob/main/docs/specification/2025-11-25/server/tools.mdx)）。所以工具划分应按「**调用代价 + 返回体积**」来切，而不是按内部模块切：

| 工具 | 代价 | 典型返回 | 什么时候调 |
|---|---|---|---|
| `docvision_probe` | 极低（只读元数据/抽样） | < 2 KB | 先问「这文档值不值得解析、怎么解析」 |
| `docvision_extract` | 高（可能真跑 OCR） | 受 `max_chars` 限制 | 要正文 |
| `docvision_get_blocks` | 零（读缓存） | 指定几个块 | 已知 block_id，要原文/证据 |
| `docvision_verify` | 中（二次 OCR，局部） | 小 | 怀疑某块错了 |
| `docvision_render_page` | 低 | 一张 PNG | 要「眼见为实」 |

**关键点：`probe` 必须便宜且能单独用**。如果只有一个 `extract`，agent 想判断「这是不是扫描件」就得付全量 OCR 的代价——这正是当前 agent 用文档工具最贵的一类浪费。

### 6.2 体积控制（硬约束）

1. `extract` 默认 `max_chars = 8000`，硬顶 `50000`，超了就截断并返回 `next_cursor`。
2. `mode` 三档：`outline`（每块一行：`block_id/page/type/bbox/前 40 字`）、`markdown`（正文）、`json`（符合 outputSchema 的子集）。
3. `include` 白名单：`text` / `spans` / `table` / `provenance` / `confidence`。默认只给 `text + provenance(精简)`。**大字段（`spans`、`table.html`、`grid`）必须显式要。**
4. 返回里**永远带 `block_id`**：agent 之后可以用 `get_blocks` 精确回捞，不需要重跑解析。
5. 二进制（页面图）走 `ImageContent`，base64 只在必要时；更推荐返回 `resource_link`（`file:///.../p0003.png`）。
6. 规范要求：给了 `outputSchema` 就必须返回合规的 `structuredContent`，并且 **SHOULD 同时在 `TextContent` 里放序列化 JSON**（向后兼容）——我们会两条都给（[Structured Content](https://github.com/modelcontextprotocol/modelcontextprotocol/blob/main/docs/specification/2025-11-25/server/tools.mdx)）。
7. 长任务（整本 500 页）用 2025-11-25 的 `execution.taskSupport` 走 task-augmented execution，或用 progress notification 报进度，不要靠 HTTP 长连接硬等。

### 6.3 工具定义（可直接翻译成 Go）

```json
[
  {
    "name": "docvision_probe",
    "title": "探测文档可识别性",
    "description": "不跑 OCR，快速返回页数、页面尺寸/旋转、文本层覆盖率、语言、是否含表格/印章/手写，以及建议的解析路径。用于决定后续是否值得 extract。",
    "inputSchema": {
      "type": "object",
      "additionalProperties": false,
      "required": ["path"],
      "properties": {
        "path": { "type": "string", "description": "本地绝对路径（file:// 也可）" },
        "sample_pages": { "type": "integer", "minimum": 1, "maximum": 10, "default": 3 }
      }
    },
    "outputSchema": {
      "type": "object",
      "additionalProperties": false,
      "required": ["doc_id", "page_count", "text_layer_ratio", "recommended_route"],
      "properties": {
        "doc_id": { "type": "string" },
        "page_count": { "type": "integer" },
        "text_layer_ratio": { "type": "number", "minimum": 0, "maximum": 1 },
        "recommended_route": { "type": "string", "enum": ["native_text", "ocr", "vlm", "hybrid"] },
        "languages": { "type": "array", "items": { "type": "string" } },
        "pages": {
          "type": "array",
          "items": {
            "type": "object",
            "additionalProperties": false,
            "required": ["page_index", "size_pt", "rotation_deg", "text_layer"],
            "properties": {
              "page_index": { "type": "integer" },
              "size_pt": { "type": "object", "properties": { "width": { "type": "number" }, "height": { "type": "number" } } },
              "rotation_deg": { "type": "integer", "enum": [0, 90, 180, 270] },
              "text_layer": { "type": "string", "enum": ["native", "ocr", "mixed", "none"] }
            }
          }
        },
        "estimated_seconds": { "type": "number" },
        "warnings": { "type": "array", "items": { "type": "string" } }
      }
    },
    "annotations": { "readOnlyHint": true, "openWorldHint": false }
  },

  {
    "name": "docvision_extract",
    "title": "抽取结构化内容",
    "description": "解析文档并返回分页、分块的内容。默认只返回前 max_chars 个字符的 markdown + 块清单与游标；用 cursor 继续取下一页数据。不要用它一次取整本文档。",
    "inputSchema": {
      "type": "object",
      "additionalProperties": false,
      "required": ["path"],
      "properties": {
        "path": { "type": "string" },
        "doc_id": { "type": "string", "description": "已解析过则传入以命中缓存，与 path 二选一" },
        "mode": { "type": "string", "enum": ["outline", "markdown", "json"], "default": "markdown" },
        "page_range": { "type": "string", "description": "如 \"1-5,8\"，1-based 闭区间" },
        "block_types": {
          "type": "array",
          "items": {
            "type": "string",
            "enum": ["title", "section_header", "paragraph", "list", "list_item", "table",
                     "figure", "caption", "footnote", "formula", "code",
                     "page_header", "page_footer", "page_number", "stamp", "signature", "handwriting"]
          }
        },
        "include": {
          "type": "array",
          "items": { "type": "string", "enum": ["text", "spans", "table", "provenance", "confidence"] },
          "default": ["text"]
        },
        "max_chars": { "type": "integer", "minimum": 200, "maximum": 50000, "default": 8000 },
        "cursor": { "type": "string" }
      }
    },
    "outputSchema": {
      "type": "object",
      "additionalProperties": false,
      "required": ["doc_id", "blocks", "truncated"],
      "properties": {
        "doc_id": { "type": "string" },
        "markdown": { "type": "string" },
        "blocks": {
          "type": "array",
          "items": {
            "type": "object",
            "additionalProperties": false,
            "required": ["block_id", "page_index", "type"],
            "properties": {
              "block_id": { "type": "string" },
              "page_index": { "type": "integer" },
              "type": { "type": "string" },
              "bbox": { "type": "array", "items": { "type": "number" }, "minItems": 4, "maxItems": 4 },
              "text": { "type": "string" },
              "provenance": { "type": "object" },
              "confidence": { "type": ["object", "null"] }
            }
          }
        },
        "truncated": { "type": "boolean" },
        "next_cursor": { "type": ["string", "null"] },
        "stats": {
          "type": "object",
          "properties": {
            "pages_returned": { "type": "integer" },
            "blocks_total": { "type": "integer" },
            "chars_returned": { "type": "integer" }
          }
        }
      }
    },
    "annotations": { "readOnlyHint": true, "openWorldHint": false }
  },

  {
    "name": "docvision_get_blocks",
    "title": "按 block_id 回捞证据",
    "description": "从已解析结果中取指定块的完整内容（含 spans / 表格结构 / 置信度 / provenance）。一次最多 50 个块。",
    "inputSchema": {
      "type": "object",
      "additionalProperties": false,
      "required": ["doc_id", "block_ids"],
      "properties": {
        "doc_id": { "type": "string" },
        "block_ids": { "type": "array", "items": { "type": "string" }, "minItems": 1, "maxItems": 50 },
        "include": {
          "type": "array",
          "items": { "type": "string", "enum": ["text", "spans", "table", "provenance", "confidence", "review"] },
          "default": ["text", "provenance"]
        }
      }
    },
    "outputSchema": {
      "type": "object",
      "additionalProperties": false,
      "required": ["blocks", "missing_ids"],
      "properties": {
        "blocks": { "type": "array", "items": { "type": "object" } },
        "missing_ids": { "type": "array", "items": { "type": "string" } }
      }
    },
    "annotations": { "readOnlyHint": true, "openWorldHint": false }
  },

  {
    "name": "docvision_verify",
    "title": "二次识别校验",
    "description": "对指定块或指定页面区域用第二个引擎（或更高精度模式）重新识别，返回逐引擎文本、相似度与一致性判定。用于「这个字段/签名认错了吗」。",
    "inputSchema": {
      "type": "object",
      "additionalProperties": false,
      "required": ["doc_id", "targets"],
      "properties": {
        "doc_id": { "type": "string" },
        "targets": {
          "type": "array",
          "minItems": 1,
          "maxItems": 20,
          "items": {
            "type": "object",
            "additionalProperties": false,
            "properties": {
              "block_id": { "type": "string" },
              "page_index": { "type": "integer" },
              "bbox": { "type": "array", "items": { "type": "number" }, "minItems": 4, "maxItems": 4 }
            }
          }
        },
        "second_engine": {
          "type": "string",
          "enum": ["auto", "apple_vision", "windows_ocr", "minicpm_ocr"],
          "default": "auto"
        },
        "checks": {
          "type": "array",
          "items": { "type": "string", "enum": ["text", "table", "layout"] },
          "default": ["text"]
        }
      }
    },
    "outputSchema": {
      "type": "object",
      "additionalProperties": false,
      "required": ["results", "needs_human"],
      "properties": {
        "results": {
          "type": "array",
          "items": {
            "type": "object",
            "additionalProperties": false,
            "required": ["verdict", "primary_text", "secondary_text", "similarity"],
            "properties": {
              "block_id": { "type": ["string", "null"] },
              "verdict": { "type": "string", "enum": ["agree", "disagree", "uncertain"] },
              "primary_text": { "type": "string" },
              "secondary_text": { "type": "string" },
              "similarity": { "type": "number", "minimum": 0, "maximum": 1 },
              "engines": {
                "type": "array",
                "items": {
                  "type": "object",
                  "properties": {
                    "engine": { "type": "string" },
                    "text": { "type": "string" },
                    "confidence": { "type": ["number", "null"] }
                  }
                }
              }
            }
          }
        },
        "needs_human": { "type": "boolean" }
      }
    },
    "annotations": { "readOnlyHint": true, "openWorldHint": false }
  },

  {
    "name": "docvision_render_page",
    "title": "渲染页面截图",
    "description": "把某页（或某块区域）渲染成 PNG 返回，用于视觉核对（印章、手写、表格线）。当需要「看图确认」时用它，不要用 extract 抓文本猜。",
    "inputSchema": {
      "type": "object",
      "additionalProperties": false,
      "required": ["doc_id", "page_index"],
      "properties": {
        "doc_id": { "type": "string" },
        "page_index": { "type": "integer", "minimum": 0 },
        "bbox": { "type": "array", "items": { "type": "number" }, "minItems": 4, "maxItems": 4 },
        "max_px": { "type": "integer", "minimum": 200, "maximum": 4000, "default": 1600 }
      }
    },
    "outputSchema": {
      "type": "object",
      "additionalProperties": false,
      "required": ["mime_type", "width_px", "height_px"],
      "properties": {
        "mime_type": { "const": "image/png" },
        "width_px": { "type": "integer" },
        "height_px": { "type": "integer" },
        "uri": { "type": ["string", "null"] }
      }
    },
    "annotations": { "readOnlyHint": true, "openWorldHint": false }
  }
]
```

补充规范细节（2025-11-25）：

- tool name 只允许 `A-Za-z0-9_-`，长度 1~128（所以我们用下划线，不用 `docvision.extract` 也行）。
- `inputSchema` 无 `$schema` 时默认按 2020-12 解释；无参数工具应写 `{"type":"object","additionalProperties":false}`。
- 执行错误用 `isError: true` 放在 result 里（不要用 JSON-RPC error），这样模型能看到错误并自我纠正；**协议级错误才用 JSON-RPC error**。
- `annotations` 客户端不可信（安全提示原文如此），但 `readOnlyHint: true` 对我们全是只读工具是准确的。

---

## 7. Go 落地要点（一句话版）

- `BBox` 用 4 个 `float64` + `json:"x0"` 等直接铺平；不要嵌套对象（体积 ×3）。
- 可选字段用指针（`*float64` / `*Confidence`），**不要用 `omitempty` 糊弄必填**；必填字段缺值在 `Validate()` 里显式报错。
- 浮点序列化统一 `math.Round(v*100)/100`（Docling 的 `coord_prec` 是同一思路）。
- `blocks` 用 `[]Block`，但索引用 `map[string]int` 建在内存侧，不进 JSON。
- 时间统一 RFC3339 字符串，不存 unix 秒（跨平台时钟/时区审计友好）。

---

## 8. 我不确定的地方（明确标注，别当结论用）

1. **MinerU 经典 middle.json 的 bbox 原点方向**。文档只给了 `page_size` 和 `bbox` 的样例，没写原点与 y 方向。我根据样例（792 高的页面上，首个文本块 `bbox=[52, 61.9, 294, 82.9]` 落在页面上部）**推断**为 top-left origin、绝对 pt。**需要在 MinerU 源码里核实后再固化**。
2. **MinerU 4.x 归一化 bbox 的原点**。`current-medium.md` 只说「PDF/OFD 必须具有有效的 [0,1] 归一化 bbox」，`extensions.docvortex_layout` 说「sizes share the bbox orientation」，**没有明说原点在左上还是左下**。
3. **MinerU block 级 `score` 是否存在及其语义**。经典格式我确认的是 **span 级** `score`（样例里 `1.0`）；4.x 的文档说 span「不携带 score」但提到 block 侧存在 score 字段，我没看到具体类型定义（`docvortex.schema` 在私有依赖里）。
4. **Docling 的 DocItem 级置信度**。我在 `items/node.py`、`document.py` 里没找到 item 级 confidence，只在 PDF 的 `TextCell` 上看到 `confidence` + `from_ocr`。Docling pipeline 内部是否另有 layout 分数并写进 `meta`，未核实。
5. **Unstructured `text_as_html` 是否保留 rowspan/colspan**。`unstructured/partition/common/html_table.py` 这个路径 404（不在 main 分支该位置），我没有找到生成 HTML 表格的实现，因此「保留 span」的推断未验证。
6. **Unstructured `type` 的大小写**。源码里 `type = category`，取值是 CamelCase（`NarrativeText`）。但 Unstructured 的 HTTP API / 某些集成会转成 lower_snake（任务描述里的 `narrative_text` 应属此类）。跨版本对不上时以 `to_dict()` 源码为准，但要按版本核对。
7. **MCP 客户端对 `outputSchema` / `structuredContent` 的支持度**。我只核对了规范（2025-11-25 已要求服务端返回合规 `structuredContent`，客户端 SHOULD 校验），**没有验证 Claude Code 当前实现是否强制校验**。落地时按「双写 TextContent + structuredContent」最稳。
8. **Tesseract 的 `conf` 语义**我没找到一手文档（tessdoc 的 Formats 页 404），所以本文没有引用它作为「识别置信度」的例子。
9. **`page.rotation_deg` 与 OCR 引擎返回坐标系的一致性**：WinRT 文档明确 `TextAngle != 0` 时 `Left/Top` 是基于旋转后图像算的；但把它和「PDF /Rotate」叠加时的双重旋转风险，我只在原理上推断，**没有实测样例**。
10. **MCP 规范目录里存在 `2026-07-28` 版本目录**（仓库 `docs/specification/` 下），我没有读它，本文一律以 **2025-11-25** 为准。

---

## 9. 来源

以下链接均为我在本次调研中实际抓取/阅读过的（标注 ⚠️ 的为间接引用或未完整读取）。

**Docling**
- https://github.com/docling-project/docling/blob/main/docs/concepts/docling_document.md
- https://github.com/docling-project/docling-core/blob/main/docling_core/types/doc/document.py
- https://github.com/docling-project/docling-core/blob/main/docling_core/types/doc/items/node.py
- https://github.com/docling-project/docling-core/blob/main/docling_core/types/doc/base.py
- https://github.com/docling-project/docling-core/blob/main/docling_core/types/doc/page.py
- https://github.com/docling-project/docling-core/blob/main/docling_core/types/doc/common/reference.py
- https://github.com/docling-project/docling-core/blob/main/docling_core/types/doc/common/origin.py
- https://github.com/docling-project/docling-core/blob/main/docling_core/types/doc/labels.py
- https://github.com/docling-project/docling-core/blob/main/docling_core/types/doc/items/table/table.py
- https://github.com/docling-project/docling-core/blob/main/docling_core/types/doc/items/table/table_data.py
- https://github.com/docling-project/docling/blob/main/docling/backend/pypdfium2_backend.py

**Unstructured**
- https://github.com/Unstructured-IO/unstructured/blob/main/unstructured/documents/elements.py
- https://github.com/Unstructured-IO/unstructured/blob/main/unstructured/documents/coordinates.py
- https://docs.unstructured.io/open-source/core-functionality/partitioning

**MinerU**
- https://github.com/opendatalab/MinerU/blob/mineru-3.4.5-released/docs/en/reference/output_files.md
- https://github.com/opendatalab/MinerU/blob/master/docs/en/reference/output_files.md
- https://github.com/opendatalab/MinerU/blob/master/docs/next/middle-json/envelope.md
- https://github.com/opendatalab/MinerU/blob/master/docs/next/middle-json/current-medium.md
- https://github.com/opendatalab/MinerU/blob/master/docs/en/reference/migration_4.md

**Markdown**
- https://github.com/github/cmark-gfm/blob/master/test/spec.txt （`Tables (extension)`）
- https://spec.commonmark.org/0.31.2/
- https://developer.mozilla.org/en-US/docs/Web/HTML/Reference/Elements/td
- https://docs.github.com/en/get-started/writing-on-github/getting-started-with-writing-and-formatting-on-github/basic-writing-and-formatting-syntax#footnotes

**坐标与平台 OCR**
- https://github.com/pypdfium2-team/pypdfium2/blob/main/src/pypdfium2/_helpers/page.py
- https://github.com/jsvine/pdfplumber/blob/stable/README.md
- https://developer.apple.com/documentation/vision/vndetectedobjectobservation/boundingbox （原文：「The system normalizes the coordinates to the dimensions of the processed image, with the origin at the lower-left corner of the image.」）
- https://learn.microsoft.com/en-us/uwp/api/windows.media.ocr.ocrword.boundingrect （原文：「the position and size in pixels of the recognized word from the top left corner of image when the value of TextAngle property is 0 (zero)」）
- ⚠️ ISO 32000-1 / Adobe PDF Reference（`/Rotate` 语义、默认用户空间原点左下）：`https://opensource.adobe.com/dc-acrobat-sdk-docs/pdfstandards/PDF32000_2008.pdf` —— **本次只下载到约 2 MB 未能完整读取**，本文关于 PDF 原生坐标系的陈述以 pypdfium2 源码与 Docling 后端注释为准。

**MCP**
- https://github.com/modelcontextprotocol/modelcontextprotocol/blob/main/docs/specification/2025-11-25/server/tools.mdx （规范正文，本文所有工具字段以此为准）
- https://github.com/modelcontextprotocol/modelcontextprotocol/blob/main/schema/2025-06-18/schema.ts （`Tool` / `CallToolResult` / `ToolAnnotations` 的 TypeScript 定义）
- https://modelcontextprotocol.io/specification/2025-11-25/server/tools （规范站点的同一页面；本次其域名在本机网络下超时，未直接读取，仅作引用入口）
