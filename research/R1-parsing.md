# R1 · PDF 文字层 → 结构化块：内容流解析、字符编码、表格重建、阅读顺序

> 技术笔记，面向 docvision 内核实现（Go）。所有参数值、阈值、行为描述都注明来源；凡我自己给的经验值，都标 `[经验值·未验证]`。
>
> **验证方式（重要）**：本机网络只能访问少数域名（arxiv / pypi / gitlab.freedesktop.org / readthedocs / ghostscript）。GitHub 的 raw 与 blob 内容在本环境**不可读**（`curl` 直接超时/重置），所以我是用 `pip download` 拿到源码包后**逐行阅读本地源码**来核对行号与默认值的：
>
> | 包 | 版本 | 用途 |
> |---|---|---|
> | `pdfminer.six` | 20260107 | 内容流解释器、LTChar bbox、ToUnicode 解析、TrueType cmap fallback |
> | `pdfplumber` | 0.11.11 | 表格重建（table.py 全套默认值） |
> | `camelot-py` | 2.2.0 | lattice / stream 两套策略（注意 2.x 与网上大量 0.x 文章的默认值不同） |
> | `pypdf` | 7.3.1 | 第二份独立实现，交叉验证 Tm/Td/T* 语义 |
> | `ocrmypdf` | 17.15.1 | 「页面是扫描件还是数字件」的工程判据、Tr 3/7 隐形文字层、子集化字体前缀 |
> | poppler `TextOutputDev.cc` | master（gitlab 可读） | 多栏判定、同行基线容差等**实际产品**在用常数 |
>
> 文中 `文件:行号` 均指上表版本的源码行号，链接给到对应仓库路径（GitHub blob 链接行号与本地包一致；若上游改动请以本地版本为准）。

## 目录

- [0. 一页 PDF 的解析流水线（本文四节的位置）](#0-一页-pdf-的解析流水线本文四节的位置)
- [1. PDF 内容流解析](#1-pdf-内容流解析)
  - [1.1 三套矩阵与坐标系统](#11-三套矩阵与坐标系统)
  - [1.2 文本相关操作符清单（语义 + 对坐标的影响）](#12-文本相关操作符清单语义--对坐标的影响)
  - [1.3 从内容流算出每个字形的设备坐标与 bbox](#13-从内容流算出每个字形的设备坐标与-bbox)
  - [1.4 字形 → 行 → 块 的聚类容差](#14-字形--行--块-的聚类容差)
  - [1.5 Do / XObject：图像与 Form，以及「这页是不是图片为主」](#15-do--xobject图像与-form以及这页是不是图片为主)
  - [1.6 矢量绘图操作符 → 表格线](#16-矢量绘图操作符--表格线)
- [2. 字符编码](#2-字符编码)
  - [2.1 字体类别与三条解码路径](#21-字体类别与三条解码路径)
  - [2.2 ToUnicode CMap 解析要点](#22-tounicode-cmap-解析要点)
  - [2.3 Identity-H 与 CID 字体](#23-identity-h-与-cid-字体)
  - [2.4 「有文字层但抽出来是乱码/空白」的判据与打分](#24-有文字层但抽出来是乱码空白的判据与打分)
- [3. 表格重建](#3-表格重建)
  - [3.1 pdfplumber 的实现（默认阈值逐个核对）](#31-pdfplumber-的实现默认阈值逐个核对)
  - [3.2 Camelot：lattice vs stream](#32-camelotlattice-vs-stream)
  - [3.3 我们自己的算法：线段 → 网格 → 跨行跨列](#33-我们自己的算法线段--网格--跨行跨列)
- [4. 阅读顺序](#4-阅读顺序)
  - [4.1 先有「块」：阅读顺序的输入](#41-先有块阅读顺序的输入)
  - [4.2 XY-Cut](#42-xy-cut)
  - [4.3 XY-Cut++](#43-xy-cut)
  - [4.4 多栏判定：栏数怎么估、阈值多少 pt](#44-多栏判定栏数怎么估阈值多少-pt)
  - [4.5 同一栏内按 y 排序的容差](#45-同一栏内按-y-排序的容差)
- [5. 不确定 / 未验证的地方](#5-不确定--未验证的地方)
- [6. 落地到 Go：建议的接口草图](#6-落地到-go建议的接口草图)
- [7. 来源汇总](#7-来源汇总)

---

## 0. 一页 PDF 的解析流水线（本文四节的位置）

```
PDF bytes
  │
  ├─[对象层] xref / 对象流(ObjStm) / 流解码(Flate, DCT, CCITT, JBIG2…)
  │
  ├─[内容流] 逐 token 解释 operators                    ← §1
  │     ├─ q/Q/cm → CTM 栈
  │     ├─ BT/Tm/Td/TD/T*/Tj/TJ → 字形 + 设备坐标 + bbox
  │     │      └─ 依赖字体解码: ToUnicode/Identity-H/cmap   ← §2
  │     ├─ Do → XObject(Image | Form)      → 判「图片为主」  ← §1.5
  │     └─ m/l/c/re/h/S/f → 线段/矩形      → 表格线        ← §1.6 / §3
  │
  ├─[结构] lines/rects → 单元格 → 表格 → 跨行跨列合并        ← §3
  │
  └─[顺序] 块 → XY-Cut(++) → 阅读顺序 → markdown            ← §4
```

一个前提认知（后面所有阈值都受它影响）：**PDF 里没有「行」「段落」「表格」这些概念**，只有「在这个 CTM 下画这个字形的轮廓」和「在这个 CTM 下描这条路径」。行/块/表全是启发式重建出来的，因此所有阈值都是可调参数，必须暴露在配置里。

---

## 1. PDF 内容流解析

### 1.1 三套矩阵与坐标系统

PDF 用 3×3 仿射矩阵（只存 6 个分量 `[a b c d e f]`）描述变换，行向量约定：

```
[x' y' 1] = [x y 1] · | a b 0 |
                      | c d 0 |
                      | e f 1 |
```

三层矩阵，从内到外：

1. **文本矩阵 Tm**（`Tm` 设置，`Td/TD/T*/'/ "` 修改），把「文本空间」映射到「用户空间」。
2. **CTM**（`cm` 拼接、页面初始由 MediaBox/CropBox + `/Rotate` 决定），把「用户空间」映射到「设备空间」。
3. **字体矩阵 FontMatrix**：Type1/TrueType 的 glyph 以 1/1000 em 为单位（乘 0.001），Type3 字体由 `/FontMatrix` 自定义（常见 `[0.001 0 0 0.001 0 0]`，但也可能是别的缩放）。

**渲染矩阵（text rendering matrix）**：

```
Trm = [ Tfs·Th   0    0 ]  ×  Tm  ×  CTM
      [  0     Tfs   0 ]
      [  0      0    1 ]
```

其中 `Tfs` = `Tf` 的字号，`Th` = `Tz/100`（水平缩放，默认 100 → 1.0）。pdfminer 就是这么做的：`matrix = mult_matrix(textstate.matrix, self.ctm)`（`pdfminer/pdfdevice.py:107`），字号与 Tz 在渲染循环里以标量乘进去（`pdfdevice.py:109-117`）。

- 来源：pdfplumber `pdfplumber/ctm.py:4-5` 明确写「For more details, see the PDF Reference, 6th Ed., Section 4.2.2 ("Common Transformations")」，同文件给出 `scale_x/scale_y/skew_x/skew_y` 的算法（从 a,b,c,d 反解缩放与斜切，**判断「这行字是不是歪的/旋转的」就用这套**）。
- 页面级初始 CTM 与 `/Rotate` 的处理见 pdfminer `pdfinterp.py:1364-1380`（rotate 90/180/270 各给一个矩阵），**这是唯一正确处理页面旋转的地方**，自己写解析器极易漏掉。

> 落地点：docvision 内部统一用「**上左原点、单位 pt**」的页面坐标系（pdfplumber 也是这样，见 `pdfplumber/page.py:180-190` 的 `_invert_box`），进内核时立刻翻一次 y，之后所有算法只看一种坐标系，避免反复换算出错。

### 1.2 文本相关操作符清单（语义 + 对坐标的影响）

**操作符大小写**：PDF 里是 `cm`（小写）；`CM` 不是 PDF 操作符（那是 PostScript 的设备坐标变换，容易混）。同理 `T*`、`Tj`、`TJ`、`Td`、`TD`、`Tm` 严格区分大小写，`Td`/`TD` 语义不同（`TD` 额外设 leading），`Tj`/`TJ` 语义不同（`TJ` 带字距数组）。

图形/路径操作符与坐标的关系（表格线重建要看这一段，详见 §1.6）：

| 操作符 | 语义 | 对坐标的影响 |
|---|---|---|
| `re x y w h` | 矩形子路径 | 在当前 CTM 下展开成 `m (x,y) l (x+w,y) l (x+w,y+h) l (x,y+h) h`（pdfminer `converter.py:123` 注释明确其内部转换） |
| `m x y` / `l x y` | 起子路径 / 直线 | 点坐标经 CTM 变换后成为设备坐标 |
| `c x1 y1 x2 y2 x3 y3`（及 `v`/`y`） | 三次贝塞尔（控制点） | 端点经 CTM 变换；**曲线的控制点不参与 bbox 外扩**（pdfminer 只取每段的最后两个参数，`converter.py:142-145`） |
| `h` | 闭合子路径 | 点位 = 子路径起点（`converter.py:136-138`） |
| `S`/`s`/`f`/`F`/`B`/`b` | 描边 / 填充 / 两者 | 不改变坐标，只决定**是否输出为可见线/面**（`n` = 既不描也不填，仅用于裁剪，必须丢弃） |
| `q` / `Q` | 保存 / 恢复图形状态 | CTM 入栈/出栈（**不含文本状态**） |
| `W` / `W*` | 裁剪路径 | 不产生几何对象，但会让后续 `Do`/文字被裁掉——**文字被裁掉的页面会出现「字在内容流里但看不见」，判可见性时别只看 Tr** |

**核心结论：坐标只由三个量决定**——`Tm`（当前文本矩阵）、`Tlm`（行矩阵）、当前 CTM。其余文本状态（`Tc/Tw/Tz/TL/Tf/Tr/Ts`）只影响「下一个字形往右推进多少」和「画不画」。

| 操作符 | 语义 | 对坐标的影响 | 备注 / 源码 |
|---|---|---|---|
| `q` | 保存图形状态 | CTM 入栈（**文本状态不入栈**） | `pdfinterp.py:470-472` |
| `Q` | 恢复图形状态 | 弹栈恢复 CTM | `pdfinterp.py:474-477`。⚠️ `Tc/Tw/Tz/TL/Tf/Tr/Ts/Tm` **不随 q/Q 保存恢复**，这是「文字错位」最常见的原因（很多人以为 q/Q 能回滚字号） |
| `cm a b c d e f` | 拼接 CTM | `CTM ← M × CTM` | `pdfinterp.py:479-500`（`mult_matrix(matrix, self.ctm)`，左乘） |
| `BT` | 开始文本对象 | `Tm = Tlm = I` | `pdfinterp.py:1015-1022`（`textstate.reset()`） |
| `ET` | 结束文本对象 | 无（文本对象不可嵌套） | `pdfinterp.py:1024-1025` |
| `Tc s` | 字符间距（unscaled text space） | 影响推进量 | `pdfinterp.py:1079-1093` |
| `Tw s` | 词间距 | 仅当单字节编码且 code==32 时生效 | `pdfinterp.py:1095`；`pdfdevice.py:115-116`：`if font.is_multibyte(): wordspace = 0`（多字节字体**必须**忽略 Tw，否则 CJK 全串会散开） |
| `Tz s` | 水平缩放百分比 | `Th = s/100`，只缩放水平推进 | `pdfinterp.py:1111-1124` |
| `TL s` | 行距（unscaled text space） | 供 `T*/'/"` 使用 | `pdfinterp.py:1126-1140` |
| `Tf name size` | 设字体与字号 | 决定 glyph 宽度单位与 bbox 高度 | `pdfinterp.py:1142-1163` |
| `Tr n` | 渲染模式 0–7 | **3 与 7 = 不显示**（隐形文字层！） | `pdfinterp.py:1165-1175`；工程判据见 §1.5 |
| `Ts s` | 文本抬升（上下标） | `rise`，直接加到 bbox 的 y 上 | `pdfinterp.py:1177-1190`；`layout.py:380-381` |
| `Td tx ty` | 换行到下一行起点 | `Tlm_new = translate(tx,ty) × Tlm; Tm = Tlm_new` | `pdfinterp.py:1192-1208`：`e_new = tx*a + ty*c + e; f_new = tx*b + ty*d + f` |
| `TD tx ty` | `Td` + 设 `TL = -ty` | 同上，副作用设 leading | `pdfinterp.py:1210-1231`。⚠️ 符号约定容易搞混：pdfminer 的 `do_TL` 把 leading 存成**负值**（`:1126`），`do_TD` 直接存 `ty`（`:1229`），而 `T*` 里用 `+leading`（`:1261`）——等价于规范的 `-TL`。pypdf 则是存正值、`T*` 里减（`_text_extractor.py:430-436`）。两边结果一致，别照字面抄
| `Tm a b c d e f` | 直接设置文本矩阵与行矩阵 | `Tm = Tlm = M` | `pdfinterp.py:1233-1254` |
| `T*` | 换到下一行 | `Tlm_new = translate(0, -TL) × Tlm` | `pdfinterp.py:1256-1267`：`e + leading*c, f + leading*d`（pdfminer 的 leading 已取负，故是加） |
| `Tj str` | 显示字符串 | 逐字形推进 `Tm` | `pdfinterp.py:1282-1284`（内部就是 `TJ [str]`） |
| `TJ array` | 显示字符串数组，数字是**千分之一 em 的字距调整** | 数字 `n` → 水平位移 `-n/1000 · Tfs · Th` | `pdfinterp.py:1269-1280`；`pdfdevice.py:167-169`：`x -= obj * dxscale`，`dxscale = 0.001*fontsize*scaling` |
| `' str` | `T*` 然后 `Tj` | 先换行再显示 | `pdfinterp.py:1286-1292`（`do_T_a()` 然后 `do_TJ`） |
| `" aw ac str` | 设 `Tw=aw`、`Tc=ac`，然后 `'` | 同 `'` | `pdfinterp.py:1294-1300` |
| `BI/ID/EI` | 内联图像 | 占位由 `cm` 决定（在图像空间） | `pdfinterp.py:1303-1315`；判图片为主时同样要算 |
| `Do name` | 调 XObject | Form → 递归换 CTM；Image → 占单位正方形 | 见 §1.5，`pdfinterp.py:1317-1360` |

**字形推进公式（水平书写）**，这是自己做「字宽 / 断词 / 对齐」的唯一依据：

```
w0   = glyph 宽度（字体 Widths 里，单位 1/1000 em；CID 用 /W + /DW，DW 默认 1000）
Tj   = TJ 里的数字（没有则 0）
tx   = ((w0 - Tj/1000) · Tfs + Tc + Tw·[code==32] ) · Th
Tm   ← translate(tx, 0) × Tm
```

pdfminer 的实现等价形式（`pdfdevice.py:149-193`）：`adv = w0 * fontsize * scaling`（`layout.py:369`），charespace 加在字形前，wordspace 只对 code 32 加一次。**交叉验证**：pypdf `_text_extractor.py:403-412` 的 `Td` 也是 `tm[4] += tx*tm[0] + ty*tm[2]`，两套独立实现完全一致。

### 1.3 从内容流算出每个字形的设备坐标与 bbox

pdfminer 的 `LTChar` 是业界最常被抄的实现，其 bbox 构造（`pdfminer/layout.py:347-393`）：

```
# 水平字体
descent = font.get_descent() * fontsize          # get_descent 恒为负
local_bbox = (0, descent + rise, adv, descent + rise + fontsize)
(x0,y0,x1,y1) = apply_matrix_rect(Tm × CTM, local_bbox)
normalize min/max
```

即 **bbox 高度 ≡ fontsize，基线在 `descent+rise` 处**，不是真实字形墨迹框。这会带来两个已知偏差，我们在实现时要清楚：

- 行高 = 字号，因此「相邻两行 bbox 是否重叠」等价于「行距 < 字号」；
- 实际加深/斜体伸出部分会被裁掉，表格单元格内文字判定时可能漏 ε（所以 pdfplumber 用**字形的中心点**判定归属，见 §3.1）。

伪代码（可直接翻成 Go）：

```go
// 输入：当前 text state + graphic state
func ShowString(cs *ContentState, s []byte) []Char {
    var out []Char
    matrix := MultMatrix(cs.Tm, cs.CTM)          // 文本→设备
    fs, th := cs.FontSize, cs.Tz/100.0
    dxscale := 0.001 * fs * th
    x, y := 0.0, 0.0                             // 行内偏移（对应 pdfminer 的 linematrix）
    needCharSpace := false
    for _, obj := range s {                       // 先解 TJ 数组：数字 → 位移
        if n, ok := obj.(float64); ok {
            x -= n * dxscale
            needCharSpace = true
            continue
        }
        for _, cid := range cs.Font.Decode(obj) {  // 编码 → CID/字符码  见 §2
            if needCharSpace { x += cs.CharSpace * th }
            trm := TranslateMatrix(matrix, x, y)   // Trm = translate × (Tm×CTM)
            ch := Char{
                Unicode: cs.Font.ToUnicode(cid),   // 可能失败 → 见 §2.4
                Width:   cs.Font.Width(cid) * fs * th, // adv
                BBox:    CharBBox(trm, cs.Font, fs, cs.Rise, cs.Font.Width(cid)*fs*th),
                RenderMode: cs.RenderMode,
                FontName:   cs.Font.BaseFont,
            }
            out = append(out, ch)
            x += ch.Width
            if cid == 32 && !cs.Font.IsMultibyte() { x += cs.WordSpace * th }
            needCharSpace = true
        }
    }
    cs.Tm = MultMatrix(TranslateMatrix(Identity, x, y), cs.Tm) // 或维护 linematrix 同理
    return out
}

func CharBBox(trm Matrix, f Font, fs, rise, adv float64) Rect {
    d := f.Descent() * fs
    local := Rect{0, d + rise, adv, d + rise + fs}
    return Normalize(ApplyMatrixRect(trm, local))
}
```

**竖排（`WMode 1` / Identity-V）**要先判 `font.is_vertical()`：bbox 换成 `(-vx, vy+rise+adv, -vx+fs, vy+rise)`，推进沿 y 轴（`layout.py:371-377`，`pdfdevice.py:195-239`）。中文古籍/竖排报告会遇到，建议 v1 先识别并**拒绝/降级**，不要静默出错。

### 1.4 字形 → 行 → 块 的聚类容差

三个独立来源的默认值，可直接抄：

| 参数 | 值 | 含义 | 来源 |
|---|---|---|---|
| `DEFAULT_X_TOLERANCE` | **3 pt** | 同行内两字符 x 间距 ≤ 3pt 视为同字/同词 | `pdfplumber/utils/text.py:27` |
| `DEFAULT_Y_TOLERANCE` | **3 pt** | `top` 差值 ≤ 3pt 视为同一行 | `pdfplumber/utils/text.py:28` |
| `line_overlap` | **0.5** | 两字符竖直重叠 > 0.5×min(高度) 视为同一行 | `pdfminer/layout.py:78` |
| `char_margin` | **2.0** | 间距 < 2.0×字符宽度 → 同一行 | `pdfminer/layout.py:79` |
| `word_margin` | **0.1** | 间距 > 0.1×字符宽度 → 断词（插空格） | `pdfminer/layout.py:81` |
| `line_margin` | **0.5** | 行间距 < 0.5×行高 → 同一段 | `pdfminer/layout.py:80` |
| `maxIntraLineDelta` | **0.5 × fontSize** | 同一行内两词基线差上限（上下标） | poppler `TextOutputDev.cc:122` |
| `maxLineSpacingDelta` | **1.5 × fontSize** | 同块内相邻行基线差上限 | poppler `TextOutputDev.cc:105` |

实践建议：**用「baseline（y0 + descent 校正后的基线）聚类」比用 `top` 聚类稳**，因为混排字号大小时 `top` 会漂；实现上取 `bucket = round(baseline / yTol)`，`yTol = 3pt` 起步，可按 `0.3 × 中位行高` 自适应。

### 1.5 Do / XObject：图像与 Form，以及「这页是不是图片为主」

`Do name` 按 XObject 的 `/Subtype` 分两支（`pdfminer/pdfinterp.py:1317-1360`）：

- **`/Subtype /Form`**：内容流里的小型页面。它有自己的 `/BBox`（用户空间矩形）与 `/Matrix`（默认单位矩阵），**递归解释**：`CTM' = Matrix × CTM`（`pdfinterp.py:1331-1341`）。回退兼容：老 PDF（1.2 前）Form 不含 `/Resources` 时沿用父级 resources。
- **`/Subtype /Image`**：图像占 **(0,0)-(1,1) 单位正方形**，落在当前 CTM 映射后的位置。pdfminer 的实现就是把 figure 的 bbox 设成 `(0,0,1,1)` + 单位矩阵，再用当前 CTM 变换（`pdfinterp.py:1344-1349` + `converter.py:99-106`）。所以**图像 bbox = ApplyMatrixRect(CTM, unitSquare)**，不是 MediaBox。

于是「图片 bbox」天然可得：`q … cm … /Im0 Do Q` 里的 `cm` 就是图像缩放。

**判「这页是不是图片为主」的工程判据**（照抄 OCRmyPDF，它是最成熟的先例）。OCRmyPDF 用一次内容流预扫描给每页打标（`ocrmypdf/pdfinfo/info.py:111-200`）：

```
PageInfo{ has_text, has_visible_text, has_vector, images[] }
```

- `has_vector`：出现任何路径绘制操作符 → `VectorMarker`（`_contentstream.py:68-70`）
- `has_text`：出现任何 `Tj/TJ/'/"` → `TextMarker`（`_contentstream.py:72-74`）
- `has_visible_text`：且 `Tr ∉ {3,7}`、字体不是 glyphless → `VisibleTextMarker`（`_contentstream.py:76-82`，`_INVISIBLE_TEXT_RENDER_MODES = {3,7}` 见 `:146`）
- `_GLYPHLESS_FONT_NAMES = {'glyphlessfont','occulta','occulta-regular'}`（`:150`）——OCR 引擎画隐形文字层专用无字形字体
- `_SUBSET_PREFIX = ^[A-Z]{6}\+`（`:152`）——子集化字体名前缀，6 个大写字母 + `+`

由此得到我们需要的四象限决策（**这套判据比「图像面积占比」更可靠**）：

| has_visible_text | images 覆盖 | 结论 | 动作 |
|---|---|---|---|
| 是 | 小/无 | 数字原生 PDF | 直接走文字层 + 矢量表格 |
| 否（只有 `has_text` 且全是 Tr 3/7 或 glyphless） | 大 | **扫描件 + 已存在的 OCR 文字层** | 走 OCR，但把已有文字层当 `weak prior` 对账（比对 bbox/字数，冲突时以 OCR 为准） |
| 否 | 大 | 纯扫描件 | 必须 OCR |
| 否 | 无但有 `has_vector` | 矢量图/纯线框图（如某些扫描后矢量化） | 当作图形页，OCR 兜底 |

面积比例的辅助公式（`[经验值·未验证]`，只做二次确认，不单独使用）：

```go
imageRatio := unionArea(images) / (page.W * page.H)   // 用 bbox 并集，避免多图重复计
isImageDominant := imageRatio > 0.6 && charCount < 20  // 经验阈值
```

注意：一页可能有几十张碎片图（扫描件的分条压缩），**必须用并集面积**；也常见「全页一张 JPEG + 一层隐形文字」（OCRmyPDF 产物），此时 `charCount` 可能上万但 `has_visible_text=false`，靠上表第二行识别。

### 1.6 矢量绘图操作符 → 表格线

路径构造/绘制操作符（`pdfminer/pdfinterp.py:541-716`）：

| 操作符 | 语义 |
|---|---|
| `m x y` | 起子路径（moveTo） |
| `l x y` | 直线（lineTo） |
| `c x1 y1 x2 y2 x3 y3` | 三次贝塞尔 |
| `v` / `y` | 简写贝塞尔（首/尾控制点省略） |
| `h` | 闭合子路径 |
| `re x y w h` | 矩形 = `m (x,y) l (x+w,y) l (x+w,y+h) l (x,y+h) h`（pdfminer 直接把它展开成 `mlllh`，`converter.py:123` 注释明确这点） |
| `S` / `s` | 描边 / 描边并闭合 |
| `f` / `F` / `f*` | 填充 / 兼容 / 奇偶填充 |
| `B` / `B*` / `b` / `b*` | 填充并描边 |
| `n` | 结束路径但不绘制（**裁剪用**，画表格线时常见，不要当线） |

**「一段路径到底算线、算矩形、还是算曲线」的判定规则**（照 pdfminer `converter.py:108-231`，这是最干净的参考实现）：

```
shape = 把路径各段的命令字母连成字符串，如 "mlh"、"mlllh"

if shape 中 "m" 出现多次: 按 m 切开递归处理（多子路径）
若 shape ∈ {"mlh", "ml"}            → LTLine   （单线段；"ml" 是常见畸形，兼容）
若 shape ∈ {"mlllh", "mllll"}:
     if pts[0]==pts[4] 且 坐标轴对齐（x0==x1 and y1==y2 and x2==x3 and y3==y0，或转置）
                                    → LTRect
     else                           → LTCurve
其他                                 → LTCurve
（另有优化：末尾冗余的 "lh" 且 pts[-2]==pts[0] 时把 l 去掉）
```

然后统一升格为「边（edge）」，pdfplumber 的规则（`pdfplumber/utils/geometry.py:190-262`）：

- `line` → 直接当一条边，`orientation = "h" if top==bottom else "v"`
- `rect` → **拆成 4 条边**（上/下/左/右），`object_type = "rect_edge"`（`geometry.py:208-251`）
- `curve` → **相邻点两两配对成线段**，`orientation` 由「x 相同→v / y 相同→h / 否则 None」决定（`geometry.py:190-206`）——注意：斜线 `orientation=None`，会在 `filter_edges` 里被丢掉（`geometry.py:264-288` 只接受 "v"/"h"）。**所以「用斜线画的表格」和「用曲线拟合的圆角框」在 pdfplumber 里天然失效**，我们若要支持，得自己加「近轴对齐容差」把斜率 < 容差的线拉直（参见 camelot 的 `_LINE_ORTHOGONAL_TOL = 0.5`，`camelot/image_processing.py:359`）。

**关键坑：`re` 画的白底矩形会污染表格检测**。`rect_to_edges` 会把任何 rect 拆成 4 条边，包括「行条纹背景色块」「图片占位白框」。pdfplumber 的对策是 `lines` vs `lines_strict` 两种策略（见 §3.1）——`lines_strict` 只用 `object_type=="line"` 的边（`table.py:645-650` / `681-686`）。我们实现时建议默认 `lines_strict`，另加「填充色=白 且 面积占页面 > 5% → 丢弃」的规则。

---

## 2. 字符编码

### 2.1 字体类别与三条解码路径

内容流里的字符串是**字节串**，解成 Unicode 分两步：`bytes → 字符码/CID`（编码/CMap），`→ Unicode`（ToUnicode 或预定义 CMap）。

| 字体类型 | `bytes → 码` | `码 → Unicode`（pdfminer 顺序） | 源码 |
|---|---|---|---|
| **Simple**（Type1/TrueType/Type3） | 1 字节 = 1 码（`bytearray(bytes)`） | ① 有 `ToUnicode` → 用它（**命中不了就继续往下**）② `Encoding`/`Differences` → glyph name → Unicode（`EncodingDB`）③ 全失败 → `PDFUnicodeNotDefined` | `pdffont.py:932-933`、`pdffont.py:1032-1041` |
| **CID**（Type0 + Identity-H / 预定义 CMap） | 2 字节 = 1 码（Identity-H 直接 `struct.unpack(">H")`） | ① `ToUnicode` ② `CIDSystemInfo` 是 `Adobe-Identity`/`Adobe-UCS` 且有 `FontFile2` → **解析内嵌 TrueType 的 `cmap` 表反推 Unicode** ③ `CMapDB` 查预定义 CMap（UniGB-UCS2-H、90ms-RKSJ-H 等） | `pdffont.py:1233-1238`、`pdffont.py:1138-1160`、`cmapdb.py:121-129` |
| **Type3** | 1 字节 = 1 码 | 与 Simple 同（走 `PDFSimpleFont`），但 glyph 是内容流，无 `Widths` 时宽度为 0；缩放由 `/FontMatrix` 决定（`hscale/vscale`） | `pdffont.py:1081-1100` |

三条路径的实现要点：

1. **`ToUnicode` 优先但会 miss**：`PDFSimpleFont.to_unichr` 里 `except KeyError: pass` 之后继续走 `cid2unicode`（`pdffont.py:1032-1041`）。也就是说「有 ToUnicode 但只覆盖部分 code」是合法且常见的。
2. **TrueType cmap fallback 只在 `Adobe-Identity` 成立时才用**，且**CID 必须等于 GID**（Identity-H 下成立，`pdffont.py:1147-1155`）。`FontFile3`（CFF/OpenType）**没有 cmap 可读** → 直接放弃，这是「中文 CID 字体抽出来是 `(cid:N)`」的根因。
3. **Type3 常见于公式编辑器（MathType）与老式扫描标注**：字形是矢量绘制，没有 ToUnicode 时只能靠 `Differences` 里的 glyph name（如 `/a23`）→ 基本不可读。

### 2.2 ToUnicode CMap 解析要点

`ToUnicode` 是一个 CMap 流，语法是 PostScript 子集。必须处理的关键字（pdfminer `cmapdb.py:316-500`）：

| 关键字 | 处理 | 源码 |
|---|---|---|
| `begincmap` / `endcmap` | 标记范围，外面的 token 忽略 | `cmapdb.py:350-360` |
| `usecmap` | 继承另一个 CMap（**常被漏**，漏了会静默丢一半映射） | `cmapdb.py:370-378` |
| `begincodespacerange` | 声明码的字节长度（1/2/4 字节）——决定 `bytes → code` 的切分 | `cmapdb.py:380-385`（pdfminer 这里直接 `popall()` 忽略，是它的**已知简化**） |
| `beginbfchar` … `endbfchar` | `<code> <unicode>` 成对枚举 | `cmapdb.py:477+` |
| `beginbfrange` … `endbfrange` | `<lo> <hi> <dst-or-array>`：递增映射 | `cmapdb.py:442-475` |
| `begincidrange` / `begincidchar` | CID → 码的反向表（ToUnicode 里少见） | `cmapdb.py:387-436` |

**`bfrange` 的两个分支都要实现**（`cmapdb.py:456-474`）：

```
# 分支 A：目标是数组（长度必须等于 hi-lo+1，pdfminer 只 warn 不报错）
for i, u in enumerate(array): map[lo+i] = u

# 分支 B：目标是单值 → 递增
var = dst[-4:]              # 只取最后 4 字节做自增，前缀保持不变
base = nunpack(var)
for i in range(hi-lo+1): map[lo+i] = prefix + pack(">L", base+i)[-len(var):]
```

**值 → Unicode 的最终解码是 UTF-16BE**（`cmapdb.py:182-199`）：

```python
if isinstance(code, bytes):  unichr = code.decode("UTF-16BE", "ignore")
elif isinstance(code, PSLiteral): unichr = name2unicode(code.name)   # glyph name
```

所以：**一个 code 可以映射到多个字符**（连字 `ﬁ` → "fi"，或 CJK 兼容序列），我们的 `Char` 结构必须允许 `Unicode string` 而非 `rune`。另外 pdfminer 有个真实补丁：`U+00A0` 与已存在的空格冲突时保留空格（`cmapdb.py:196-198`）。

自己实现时的建议（Go）：

```go
type ToUnicode struct {
    CodeLen int                 // 来自 codespacerange，默认 2（Identity）
    M       map[uint32]string   // code → utf8 string（允许多字符）
}
// 解析步骤：tokenize PS → 遇到 beginbfchar/beginbfrange 时把栈里的操作数按
// 2/3/3 个一组 chop；<hex> 一律按 big-endian 大整数解析，长度即字节数。
// 务必支持 usecmap 递归（上限 8 层防环）。
```

### 2.3 Identity-H 与 CID 字体

- `Encoding /Identity-H`：CMap 名，含义是「**码 = CID = GID（在 Identity-H 下三者相同）**，2 字节大端」。pdfminer 直接返回 `IdentityCMap`，`decode` 就是 `struct.unpack(">%dH")`（`cmapdb.py:121-135`）。
- 变体名映射表：`DLIdent-H/V → Identity-H/V`（`pdffont.py:167-171`，注释说明来源缺失但被广泛使用）；`OneByteIdentityH/V` 是 1 字节版（`cmapdb.py:130-140`）。
- **`/W` 数组与 `/DW`**：CID 字体宽度不在 `Widths`，而在 `/W [ c [w1 w2 …] | c1 c2 w ]`，缺省 `/DW = 1000`（`pdffont.py:1160-1180`）。**宽度错 = 所有后续字形的 x 坐标全错 = bbox 全错**，比 Unicode 错更致命且更难发现（文字能读，位置全飘）。
- **竖排 `Identity-V`**：`is_vertical()` 为真，推进走 y 轴并有 `/W2` `DW2`（默认 `[880,-1000]`，`pdffont.py:1162-1174`）。

### 2.4 「有文字层但抽出来是乱码/空白」的判据与打分

先分清五种故障，各有特征串：

| # | 现象 | 成因 | 可检测特征 | 来源 |
|---|---|---|---|---|
| 1 | 文本里出现 `(cid:123)` | CID 字体无 `ToUnicode`、非 `Adobe-Identity`、或无可用 `CMapDB` | 正则 `\(cid:\d+\)` | pdfminer `converter.py:266-268`：`handle_undefined_char` 返回 `f"(cid:{cid})"` |
| 2 | 大量 `U+FFFD` | 字体对象缺失/未识别时 pypdf 用 `"�"` 填满 0–255 编码表 | `U+FFFD` 占非空白字符比例 > **1%** | pypdf `_text_extractor.py:390`：`encoding=dict.fromkeys(range(256), "�")` |
| 3 | 控制字符一堆（U+0000–U+001F、U+007F） | 编码误判成单字节，或 ToUnicode 映射到 C0 区 | 控制符占非空白字符 > **0.5%** | `[经验值·未验证]`（实测常见于扫描仪自带 OCR 层） |
| 4 | **整页同一个字重复**（如「˛˛˛˛˛˛」） | ToUnicode 缺失 + `Differences` 全部指向同一个 glyph name | 最高频字符占比 > **40%** 且总字数 > 50 | `[经验值·未验证]` |
| 5 | 抽出为空，但页面有大量矢量/图像 | 根本没有文字层（纯扫描） | `charCount == 0 && has_vector` | 见 §1.5，`ocrmypdf/pdfinfo/info.py:181-198` |
| 6 | 中文全是「口口口」或 PUA（U+E000–U+F8FF） | 字体用私有区映射，ToUnicode 指向 PUA | PUA 占比 > **5%** | `[经验值·未验证]` |

**打分函数**（返回 `[0,1]` 的「文字层可信度」，低于阈值就转 OCR）：

```go
func TextLayerTrust(chars []Char, stats PageStats) float64 {
    if len(chars) == 0 { return 0 }
    nonSpace := 0; fffd, ctrl, pua := 0, 0, 0
    freq := map[rune]int{}
    for _, c := range chars {
        for _, r := range c.Unicode {
            if unicode.IsSpace(r) { continue }
            nonSpace++; freq[r]++
            switch {
            case r == 0xFFFD: fffd++
            case r < 0x20 && r != '\t' || r == 0x7F: ctrl++
            case r >= 0xE000 && r <= 0xF8FF: pua++
            }
        }
    }
    if nonSpace == 0 { return 0 }
    score := 1.0
    if fffd > 0      { score -= min(0.6, 8.0*float64(fffd)/float64(nonSpace)) } // 1% → -0.08
    if ctrl > 0      { score -= min(0.4, 20.0*float64(ctrl)/float64(nonSpace)) }
    if pua > 0       { score -= min(0.3, 4.0*float64(pua)/float64(nonSpace)) }
    if cidCount > 0  { score -= 0.5 }                 // 出现 "(cid:" 直接判不可信
    if maxFreq/nonSpace > 0.4 && nonSpace > 50 { score -= 0.5 }
    return clamp(score, 0, 1)
}
// 阈值建议：< 0.5 → 视为无可用文字层，强制 OCR；0.5–0.8 → OCR 但保留文字层做比对
```

补充两条**廉价但有效**的前置检查（不解析内容流就能做，放在 pipeline 最前面）：

1. 遍历所有字体字典：统计 `hasToUnicode` 比例、`Subtype` 分布（`Type0` 占比 vs `Type1`）、`BaseFont` 是否带子集前缀 `^[A-Z]{6}\+`（`ocrmypdf/pdfinfo/_contentstream.py:152` 的 `_SUBSET_PREFIX`）。若页面用到的字体 **100% 是 CID 且 0% 有 ToUnicode** → 直接判不可信，省一次全文抽取。
2. `FontFile2` != null 且 `CIDSystemInfo.Ordering == "Identity"` → 我们**自己实现 TrueType cmap 反查**（`pdffont.py:748-786`，支持 cmap format 0/2/4/6/10/12），这是唯一能救回「无 ToUnicode 的 Identity-H 中文字体」的手段。Go 侧建议用 `golang.org/x/image/font/sfnt` 的 `GlyphIndex/PostTable` 但要反查 `cmap`：需要自己读 format 4/12（`[经验值·未验证]` 该库没有直接暴露反查 API）。

---

## 3. 表格重建

### 3.1 pdfplumber 的实现（默认阈值逐个核对）

`pdfplumber/table.py` 常量（第 9–12 行，**全部核对过**）：

```python
DEFAULT_SNAP_TOLERANCE = 3          # 对齐容差
DEFAULT_JOIN_TOLERANCE = 3          # 拼接容差
DEFAULT_MIN_WORDS_VERTICAL = 3      # text 策略：竖线至少穿过 3 个词
DEFAULT_MIN_WORDS_HORIZONTAL = 1    # text 策略：横线至少盖住 1 个词
```

`TableSettings`（`table.py:486-504`）完整默认值：

| 参数 | 默认 | 作用 |
|---|---|---|
| `vertical_strategy` / `horizontal_strategy` | `"lines"` | 可选 `lines` / `lines_strict` / `text` / `explicit`（`table.py:460` 的 `TABLE_STRATEGIES`） |
| `snap_tolerance`（及 `snap_x/y_tolerance`） | **3** | 同向边「吸附」到平均位置（`snap_edges` `table.py:21-37`） |
| `join_tolerance`（及 `join_x/y_tolerance`） | **3** | 共线边「拼接」成一条（`join_edge_group` `table.py:39-66`） |
| `edge_min_length` | **3** | 最终过滤：短于 3pt 的边丢掉 |
| `edge_min_length_prefilter` | **1** | 候选阶段先滤一次（性能） |
| `min_words_vertical` / `min_words_horizontal` | **3 / 1** | 仅 `text` 策略用 |
| `intersection_tolerance`（及 `x/y`） | **3** | 判定「横线×竖线是否相交」的容差 |
| `text_settings` | `{}` | 传给 `extract_words`，其默认 `x/y_tolerance = 3`（`table.py:538-540` 显式写入 `text_settings["x_tolerance"]=3`） |

**流水线（`TableFinder.__init__`，`table.py:588-600`）**：

```
edges          = get_edges()                    # 见下
intersections  = edges_to_intersections(edges, tol=3)
cells          = intersections_to_cells(intersections)
tables         = cells_to_tables(cells)          # 只保留 cell 数 > 1 的组
```

四步的算法细节，这是我们要复刻的核心：

**① `get_edges`（`table.py:602-707`）**
- `lines` 策略：`page.edges` 全部（含 rect 拆出的边、curve 拆出的边），仅按 `min_length=1` 过滤。
- `lines_strict` 策略：只留 `object_type == "line"`（排除 rect/curve 派生的边）——**这就是 `re` 白底矩形污染的解药**。
- `text` 策略：`words_to_edges_h/v` 用词的 top/bottom/left/right/center 造「虚拟线」。
- `explicit` 策略：用户给定 x/y 坐标（少于 2 条直接 `ValueError`，`table.py:605-614`）。
- 最后统一 `merge_edges(snap=3, join=3)`，再 `filter_edges(min_length=3)`。

**② `words_to_edges_v`（`table.py:144-205`；`words_to_edges_h` 在 `:101-142`）** 值得单独说，因为它是「无线表格」的主力：
```
按 x0 / x1 / center 分别以 tolerance=1 聚类；
取词数 ≥ min_words_vertical 的簇；
每簇取 bbox → 压缩掉重叠 bbox → 得到 x 位置
输出 x0==x1 的竖边，top/bottom 取所有簇的极值（**故意拉满全表高度**）
```

**③ `edges_to_intersections`（`table.py:207-232`）**：O(V×H) 双循环，判定
```
v.top <= h.top + yTol  &&  v.bottom >= h.top - yTol  &&  v.x0 >= h.x0 - xTol  &&  v.x0 <= h.x1 + xTol
→ 交点 (v.x0, h.top)，记录该点上的 v/h 边
```

**④ `intersections_to_cells`（`table.py:234-294`）**：对每个交点找**最小的右下方闭合矩形**：
```
below = 同 x 的交点（且更靠下）；right = 同 y 的交点（且更靠右）
for below_pt in below:
  if !edge_connects(pt, below_pt) { continue }        // 两点之间真的有竖边
  for right_pt in right:
    if !edge_connects(pt, right_pt) { continue }      // 两点之间真的有横边
    bottom_right = (right_pt.x, below_pt.y)
    if bottom_right 是交点 && 四条边都存在 → 返回 cell
```
`edge_connects` 就是「比较两个交点上挂的边集合是否有公共边」（`table.py:244-264`）。这一步天然产出**所有最小单元格**，跨行跨列不在这里处理。

**⑤ `cells_to_tables`（`table.py:297-355`）**：按「**共享至少 1 个角点**」把 cells 聚成表（并查集式 BFS），最后 `len(cells) > 1` 才算表。所以**只有 1 个格子的「表」会被丢弃**——这是个可讨论的策略（单格边框在合同里很常见）。

**⑥ 跨行跨列**：**pdfplumber 不做合并**，而是用「稀疏行列表」表达：`Table.rows` 把 cells 按 `top` 分组，缺失位置填 `None`（`table.py:414-419`），`Table.extract` 里 `None → None`、空 cell → `""`（`table.py:421-459`）。取文本用**字形中心点**判定归属：`h_mid ∈ [x0,x1) && v_mid ∈ [top,bottom)`（`table.py:426-437`）。→ 输出一个 `[][]Optional[string]` 的矩形网格，跨行列信息靠 `None` 的模式隐式表达。**对我们的启示：网格化 + None 是比「合并单元格」更简单可靠的内部表示，markdown 渲染时再把连续 None 还原成 colspan/rowspan。**

### 3.2 Camelot：lattice vs stream

**注意版本**：网上大量文章讲的是 camelot 0.10 的 `flavor='lattice'/'stream'`。**camelot 2.2.0 的 Lattice 已经加了 `engine` 参数**（`raster` / `vector` / `combined`，默认 `combined`），默认 `backend="pdfium"`、`resolution=300`（`camelot/parsers/lattice.py:155-213`）。下面的默认值按 2.2.0 记录。

**Lattice（有线表格）**默认参数（`lattice.py:155-213`）：

| 参数 | 默认 | 含义 |
|---|---|---|
| `line_scale` | **15** | 结构元长度 = 图宽(或高) / 15；越小越能检测到短线，越大越抗噪（`image_processing.py:148-176`） |
| `line_tol` | **2** | 合并相邻列/行锚点坐标的容差（`lattice.py:545-580`） |
| `joint_tol` | **2** | 线段端点与网格锚点「算接上」的容差（`core.py:744-782` 的 `_find_close_point` 用 `math.isclose(abs_tol=joint_tol)`） |
| `threshold_blocksize` / `threshold_constant` | **15 / -2** | OpenCV `adaptiveThreshold` 参数 |
| `process_background` | False | 是否处理背景中的线 |
| `iterations` / `erode_iterations` | 0 / 0 | 形态学闭运算次数（补断角） |
| `shift_text` | `['l','t']` | 文字归属：优先左、上 |
| `copy_text` | None | 跨行跨列空格子从邻格复制文本的方向 |
| `line_tol`+`joint_tol` 之外的常量 | `_JOINT_TOL=2.0`、`_LINE_COALESCE_TOL=2.0`、`_LINE_ORTHOGONAL_TOL=0.5`、`_LINE_AS_THIN_RECT_TOL=1.5`、`_MIN_TABLE_AREA_FRACTION=0.0005`、`_VECTOR_ENGINE_MIN_LINES=4` | `image_processing.py:16,359,365,370,550,703` |

Lattice 流水线（`lattice.py:380-560`）：
```
渲染页面 → adaptive_threshold → find_lines(竖/横，形态学开运算)
  ├ engine=combined(默认)：再把 PDF 矢量线并进 mask（只增不减，安全）
  └ engine=vector：完全跳过渲染，直接 find_lines_from_layout
find_contours → find_joints → 得到 table_bbox + joints
_compute_table_anchors：用 line_tol=2 合并 x 坐标 → 列锚点；同理 y → 行锚点
Table(anchor).set_edges(vertical, horizontal, joint_tol=2) → 每格四边 bool
```

`set_edges` 用「区间覆盖」标记每条边落在哪些格子的哪一侧（`core.py:770-800`）：竖边 `v=(x, y_top, y_bottom)`，「x 命中某个列锚点 → 该列右侧格子 right=True、下一列左侧格子 left=True；若 x 命中最左锚点 → 只置 left」。**跨行跨列的表示**：`Cell.hspan = not left or not right`，`vspan = not top or not bottom`（`core.py:494-501`）——**缺失的边就是合并关系**，这是 lattice 侧最简洁的 merge 判据。

**Stream（无线表格）**默认参数（`stream.py:60-110`）：

| 参数 | 默认 | 含义 |
|---|---|---|
| `edge_tol` | **50** | 文本框垂直延伸容差（把同一栏的文本行串成一条虚拟竖线） |
| `row_tol` | **2** | 垂直合并文本行成「行」的容差 |
| `column_tol` | **0** | 水平合并「列」的容差（0 = 严格） |
| `split_text` | False | 跨格文字是否切分 |
| `strip_text` / `flag_size` | `''` / False | |

Stream 用 Nurminen 算法（`stream.py:92-118`，引用其硕士论文）：文本行按 `(-y0, x0)` 排序 → `TextEdges(edge_tol=50)` 生成左/中/右三组虚拟竖边 → `get_relevant()` 选与最多文本行相交的一组 → 由这些边推出表格区域 → 网格。**没有线条时，列边界来自文字对齐**，所以 `edge_tol=50` 这个「大得离谱」的容差就是为了容忍列内文字参差不齐。

**两者差异对照（决策用）**：

| 维度 | lattice | stream |
|---|---|---|
| 依赖 | 可见线条（矢量或渲染后形态学检测） | 文字的 x 对齐 |
| 失败场景 | 无框线、只有部分框线、线条被白底覆盖、细线被抗锯齿吃掉 | 列内文字不左/右对齐（居中、散排）、单元格内换行多、多栏页面被误当表 |
| 精度/召回 | 精度高、召回低 | 召回高、精度低（**会把正文当表**） |
| 计算成本 | 需渲染整页 + OpenCV（`resolution=300`），慢 | 纯文本几何，快 |
| 我们的策略 | 先线检测；线条数 ≥ 4（`_VECTOR_ENGINE_MIN_LINES`）走 lattice | 否则退回「text 策略 + 严格校验」 |

**工程上最重要的一条**：camelot 2.x 的 `combined` 引擎思路值得抄——**矢量线和渲染检测线取并集**（`lattice.py:339-370` 注释：raster 先跑，vector 只做加法，因此不会比 raster 更差）。我们离线优先、本就要解析矢量线，天然可做。

### 3.3 我们自己的算法：线段 → 网格 → 跨行跨列

把上面两家的做法融合成一套可实现的流程。输入是 §1.6 产出的 `[]Segment{X0,Y0,X1,Y1}`（已在上左坐标系，单位 pt）。

```go
// ---------- Step 0: 归一化 ----------
// 只保留近轴对齐的线段；斜率超阈值的丢弃（记 warning，不影响主流程）
const (
    OrthogonalTol   = 0.5  // pt，camelot _LINE_ORTHOGONAL_TOL
    SnapTol         = 3.0  // pt，pdfplumber snap_tolerance
    JoinTol         = 3.0  // pt，pdfplumber join_tolerance
    IntersectTol    = 3.0  // pt，pdfplumber intersection_tolerance
    MinEdgeLen      = 3.0  // pt，pdfplumber edge_min_length
    MinWordsVertical   = 3 // pdfplumber min_words_vertical
    MinWordsHorizontal = 1
    ThinRectTol     = 1.5  // pt，camelot：填充矩形窄边 ≤1.5pt 视为线
)

func Normalize(segs []Segment) (H, V []Segment) {
    for _, s := range segs {
        if math.Abs(s.Y1-s.Y0) <= OrthogonalTol && math.Abs(s.X1-s.X0) > MinEdgeLen {
            H = append(H, Segment{min(s.X0,s.X1), (s.Y0+s.Y1)/2, max(s.X0,s.X1), (s.Y0+s.Y1)/2})
        } else if math.Abs(s.X1-s.X0) <= OrthogonalTol && math.Abs(s.Y1-s.Y0) > MinEdgeLen {
            V = append(V, Segment{(s.X0+s.X1)/2, min(s.Y0,s.Y1), (s.X0+s.X1)/2, max(s.Y0,s.Y1)})
        }
    }
    // 细填充矩形（f 无 S）→ 中线   ← camelot _ruled_lines_from_layout 的做法
    // 矩形对象额外拆 4 条边                    ← pdfplumber rect_to_edges
    return SnapAndJoin(H, V)   // 见 Step 1
}

// ---------- Step 1: Snap + Join（pdfplumber 原样）----------
// Snap：同向边里，坐标相差 ≤ SnapTol 的归到平均值（抗舍入/抗抗锯齿）
//   H 按 y 吸附；V 按 x 吸附
// Join：把共线且首尾相距 ≤ JoinTol 的边连成一条
//   对 H：按 x0 排序；若 e.x0 <= last.x1 + JoinTol 则 last.x1 = max(last.x1, e.x1)
func SnapAndJoin(H, V []Segment) ([]Segment, []Segment) {
    H = snapBy(H, func(s Segment) float64 { return s.Y0 }, SnapTol)
    V = snapBy(V, func(s Segment) float64 { return s.X0 }, SnapTol)
    H = joinCoLinear(H, JoinTol, "x")
    V = joinCoLinear(V, JoinTol, "y")
    return filterMinLen(H, MinEdgeLen), filterMinLen(V, MinEdgeLen)
}

// ---------- Step 2: 交点 ----------
type Point struct{ X, Y float64 }   // 用 string/int 量化后的 key 去重：
//   key = fmt.Sprintf("%.1f:%.1f", X, Y)  ← 0.1pt 量化，避免浮点抖动
func Intersections(H, V []Segment, tol float64) map[Point][]Segment {
    pts := map[Point][]Segment{}
    for _, v := range V {
        for _, h := range H {
            if v.Y0 <= h.Y0+tol && v.Y1 >= h.Y0-tol &&
               v.X0 >= h.X0-tol && v.X0 <= h.X1+tol {
                p := Point{v.X0, h.Y0}
                pts[p] = append(pts[p], v, h)
            }
        }
    }
    return pts
}
// 优化：V 按 x 排序 + H 按 y 排序后做扫描线，或建二维桶（每 32pt 一格），
// 避免 O(V*H)。A4 单页 V,H 各几百条，O(V*H) 也就 1e4~1e5 次，Go 里 <1ms，先不优化。

// ---------- Step 3: 最小单元格（pdfplumber intersections_to_cells）----------
// 对每个交点 p：在「同 x 且更靠下」的点里找最近的能连通点 q（p→q 之间确有竖边），
// 在「同 y 且更靠右」的点里找最近的能连通点 r；若 (r.X, q.Y) 也是交点且
// 四条边都连通 → 得到一个 cell = (p.X, p.Y, r.X, q.Y)。
// 「连通」= 两点挂的边集合有交集（即两点在同一条边的两端）。
func Cells(pts map[Point][]Segment) []Rect { /* 见 §3.1 伪代码 */ }

// ---------- Step 4: 聚表 ----------
// 共享至少 1 个角点 → 同一张表（并查集）；只保留 cell 数 > 1 的组。
// 角点比较同样用 0.1pt 量化的 key。

// ---------- Step 5: 跨行跨列合并 ----------
// 输入：cells（已按左上角归一行，得到 rowAnchors/colAnchors）
// 判据（camelot 思路）：某 cell 的右边不存在（right edge missing）
// 且与右侧相邻 cell 同 top/bottom → 水平合并；竖直同理。
func MergeSpans(cells []Rect, H, V []Segment) []MergedCell {
    var out []MergedCell
    for _, c := range cells {
        if hasVerticalEdge(V, c.X1, c.Y0, c.Y1) && hasHorizontalEdge(H, c.Y0, c.X0, c.X1) {
            // 四条边齐全 → 独立格
            out = append(out, MergedCell{c, 1, 1})
            continue
        }
        // 否则向右/向下合并，直到补齐右边/下边（同时要求 top/bottom 严格一致，容差 1pt）
        rowspan, colspan := 1, 1
        for !hasVerticalEdge(V, c.X1, c.Y0, c.Y1) { c.X1 = nextColRight(c); colspan++ }
        for !hasHorizontalEdge(H, c.Y1, c.X0, c.X1) { c.Y1 = nextRowBelow(c); rowspan++ }
        out = append(out, MergedCell{c, rowspan, colspan})
    }
    return out
}
```

**默认阈值建议（可直接进配置）**：

| 项 | 建议默认 | 依据 |
|---|---|---|
| snap / join / intersection 容差 | **3 pt** | pdfplumber `table.py:9-10,501` |
| `edge_min_length` | **3 pt** | pdfplumber `table.py:497` |
| 近轴容差（斜率） | **0.5 pt** | camelot `_LINE_ORTHOGONAL_TOL` |
| 细矩形判线宽 | **≤ 1.5 pt** | camelot `_LINE_AS_THIN_RECT_TOL` |
| 单表最小 cell 数 | **2** | pdfplumber `table.py:354` (`len(t) > 1`) |
| 表最小面积占比 | **0.05%** 页面面积 | camelot `_MIN_TABLE_AREA_FRACTION=0.0005` |
| 无线表格：竖线最少穿过的词数 | **3** | pdfplumber `DEFAULT_MIN_WORDS_VERTICAL` |
| 无线表格：横线最少盖住的词数 | **1** | pdfplumber `DEFAULT_MIN_WORDS_HORIZONTAL` |
| 文字归属判定 | 用**字形中心点** | pdfplumber `table.py:426-437`（比 bbox 相交更稳，避免行高误差） |
| 图片区域内的线条 | 默认丢弃 | `[经验值·未验证]`（图片占位框会被 `re` 画出来，误检率高） |

最后一条**质量自检**（我加的，成本极低）：表内 cell 的「文本覆盖密度」（cell 内字形面积 / cell 面积）若中位数 < 5%，或空 cell 占比 > 50%，则很可能是**误检的框架框**，降级为普通文本块。

---

## 4. 阅读顺序

### 4.1 先有「块」：阅读顺序的输入

XY-Cut 的输入是「块」（bbox 集合），粒度选择直接影响效果：

- 太细（每个字形）→ 空白判定被字间距干扰，切分碎成渣；
- 太粗（整页一个块）→ 退化成一次排序。

**建议三级：字形 → 行 → 块**，块的构造复用 §1.4 参数（`yTolerance=3pt`、`line_margin=0.5×行高`）。另外**行内要先做「词 → 行」的横向合并**，否则同一行会被 3pt 的字距切成多个块，XY-Cut 会在行内再切一刀（典型错误：一栏文字被切成「左半句 / 右半句」两栏）。pdfminer 的 `char_margin=2.0`（×字符宽度）就是干这个的（`layout.py:79`）。

### 4.2 XY-Cut

原始算法：Ha, Haralick & Phillips, ICDAR 1995, *Recursive X-Y Cut using Bounding Boxes of Connected Components*（XY-Cut++ 论文的参考文献 [2]，见 §7）。核心是**递归投影切分**：

```
XYCut(blocks, region):
    if len(blocks) <= 1: emit(blocks); return

    # --- 横向投影（沿 y 方向找空白带）---
    hGaps = 找 region 内「没有任何 block 覆盖」的水平带
    if hGaps 中最宽的一条宽度 >= minGapY:
        在最大的 gap 处把 region 切成上下两部分
        切成多段（所有 gap > minGapY 都用上）更高效，也更符合「先横后竖」直觉
        for part in 上→下:                        # 顺序：上到下
            XYCut(part.blocks, part.region)
        return

    # --- 纵向投影（沿 x 方向找空白带）---
    vGaps = 找 region 内「没有任何 block 覆盖」的垂直带
    if vGaps 中最宽的一条宽度 >= minGapX:
        切成左右两部分（所有 gap > minGapX）
        for part in 左→右:                        # 顺序：左到右
            XYCut(part.blocks, part.region)
        return

    # --- 切不动了：原子区域，按 (y, x) 排序 ---
    sort blocks by (round(y/yTol), x)
    emit(blocks)
```

参数（**注意：原始论文没有给统一的 pt 阈值**，各实现自己定）：

| 参数 | 建议默认 | 依据 |
|---|---|---|
| `minGapY`（横向空白带最小高度） | `max(1.0 × 中位行高, 6pt)` | `[经验值·未验证]`；poppler 用 `maxLineSpacingDelta = 1.5×fontSize` 判「不同块」（`TextOutputDev.cc:105`） |
| `minGapX`（纵向空白带最小宽度） | `max(1.0 × 字号, 8pt)` | 对齐 poppler `minColSpacing2 = 1.0×fontSize`（`TextOutputDev.cc:133`，注释即「Minimum spacing between columns」） |
| `yTol`（同栏内排序） | **3 pt** 或 `0.5 × 中位行高` | pdfplumber `DEFAULT_Y_TOLERANCE=3`；poppler `maxIntraLineDelta=0.5×fontSize` |

**XY-Cut 的三个已知失效模式**（XY-Cut++ 论文 §1 明确指出，`arxiv.org/html/2504.10258v1` Figure 2）：

1. **跨栏的 L 形区域**（如跨两栏的标题 + 只占一栏的图）：一次纵向切分后，标题被分到某一侧，后续顺序错乱（论文称 connectivity assumption violation）。
2. **阈值刚性**：固定 pt 阈值在不同字号/版式下失效，误差会在递归中**传播放大**（"error propagation"）。
3. 大图/大表造成的「长空白带」会把版面切错。

### 4.3 XY-Cut++

来源：Liu, Li & Wei, *XY-Cut++: Advanced Layout Ordering via Hierarchical Mask Mechanism on a Novel Benchmark*, arXiv:2504.10258（2025-04）。它**不是重写 XY-Cut，而是在外面套三层**：pre-mask、multi-granularity segmentation、cross-modal matching。相关参数（论文 §3.1，全部有明确数字）：

```
β = 1.3      # 自适应长度阈值系数
θv = 0.9     # 密度比阈值，决定先横切还是先竖切
0.2          # 「居中元素」判定：中心距页面中心 ≤ 0.2 × 页面对角线
```

**Phase 1：跨版式元素检测与预掩蔽（pre-mask）**

```
Tl = β · median({li})                       # li = 每个块 bbox 的长边   β=1.3
isCross(Bi) = (li > Tl) && (#{j≠i : overlap(Bi,Bj)} >= 2)   # 跨越 ≥2 个其他块
→ 把 isCross 的块「挖掉」（mask），先不参与切分，最后再回填
```
直觉：跨栏标题/大图的长边必然显著大于全局中位数，且与多个块在位置上重叠。

**Phase 2：几何预分割（Pre-Cut）**

```
P(Bi) = (‖ci - cpage‖ / dpage <= 0.2) && (φtext(Bi) == ∞)
# 居中的、且不与任何文本块相邻的视觉元素（Figure/Table）→ 单独成区
```

**Phase 3：密度驱动的递归切分**

```
τd = Σ_k wk(Cc)·hk(Cc)  /  Σ_k wk(Cs)·hk(Cs)
     # 分子：区域 Cc 内所有块面积和；分母：整个子页 Cs 的面积
S(R) = XY-Cut  if τd > 0.9      # 内容密集 → 先横切（保多栏结构）
       YX-Cut  otherwise        # 内容稀疏 → 先竖切
```

**Phase 4：跨模态回填（cross-modal matching）**

掩蔽块按标签优先级回填：`cross-layout ≻ title ≻ vision(table/figure/seal + caption) ≻ others`；
距离函数 `D = Σ w_k·φ_k`，四项几何约束：①方向/IoU 冲突 ②边界邻近 ③垂直连续性 ④水平次序；
权重 `w_k = [max(h,w)², max(h,w), 1, max(h,w)⁻¹]`（量纲分析得出），并按标签微调（如 `title ∩ horiz → [1,0.1,0.1,1]`）。

**对我们的落地建议**：完整实现 XY-Cut++ 的成本主要在「标签」上（它用 PP-DocLayout 出 semantic label）。**离线、无模型**的前提下可以退化：

| XY-Cut++ 组件 | 我们的低成本等价物 |
|---|---|
| PP-DocLayout 标签 | 用字号（`height` 分位数，`> 1.3×中位` 判标题）+ 宽高比 + 是否含大量矢量线（表格）+ 是否 image 覆盖（图） |
| pre-mask 的 `β·median(l)` | 直接可用，纯几何 |
| Pre-Cut 的 `0.2·d_page` | 直接可用 |
| `τd > 0.9` 密度判据 | 直接可用（无需模型） |
| cross-modal matching | 只保留「垂直连续性 + 水平次序」两项（`φ3/φ4`），把权重简化成 1 |

也就是说：**Phase 1–3 全是纯几何，可以直接抄；Phase 4 在无模型时退化为「按 top 就近回填」**。

### 4.4 多栏判定：栏数怎么估、阈值多少 pt

不要用「投影空白带」直接猜栏数（容易把表格列、缩进当栏）。建议顺序：

**Step 1：用「块左边界聚类」估栏数**（比全局投影稳，不受单行缩进影响）

```
xs = 所有块的 x0 排序
用 tolerance = 1.5 × 字号（默认 12pt）做 1D 聚类      [经验值·未验证]
clusters = 每个簇 {center, count, minX0, maxX1}
保留 count >= max(3, 0.15 × 块数) 的簇                 # 稀疏散布的缩进不算栏
栏数 = 保留簇的个数（上限 6，超过则判为表格/图注，不做多栏处理）
```

**Step 2：验证 gutter 宽度**——相邻两栏的 `maxX1(左) → minX0(右)` 之间的空白必须 ≥ 阈值：

| 来源 | 值 | 语义 |
|---|---|---|
| poppler `minColSpacing2` | **1.0 × fontSize** | 「Minimum spacing between columns」，低于此值两栏会被并成一个块（`TextOutputDev.cc:133`） |
| poppler `minColSpacing1` | **0.7 × fontSize** | 「允许把词拉进当前块」的最大水平间距（`TextOutputDev.cc:129-130`） |
| 本文建议 | `max(1.5 × 中位字号, 10pt)` | `[经验值·未验证]`：正文 10pt 时 ≈15pt，A4 双栏典型 gutter 为 18–24pt，安全 |

**Step 3：验证 gutter 的垂直贯通率**——真正的栏间空白必须**大部分页高**都是空的：

```
for 每条候选 gutter x_band = [gx0, gx1]:
    covered = 所有块的 y 区间 ∩ 与 x_band 有水平重叠的块的 y 并集长度
    if covered / pageContentHeight < 0.6: 丢弃该 gutter      # [经验值·未验证]
```

**Step 4：跨栏元素识别**——任何块若横向跨过 gutter（`x0 < gx0 && x1 > gx1`），标为 `CrossColumn`，**在切分前先摘出**（这正是 XY-Cut++ pre-mask 的手工版）。判定阈值的自然来源就是 Phase 1 的 `β=1.3`：`width(block) > 1.3 × median(block widths)` 且 `crosses ≥ 1 gutter`。

**两栏 vs 三栏的实用判据**：栏宽比 ≈ 均等（变异系数 < 0.2）→ 均分栏；否则可能是「主栏 + 侧栏（脚注/图注）」，此时侧栏在正文之后读，而非交错读——这是**报纸/期刊的常见陷阱**，XY-Cut 会交错读错。处理办法：若某栏宽度 < 0.5 × 最宽栏宽度，且其顶部低于正文首行 → 延后输出。

### 4.5 同一栏内按 y 排序的容差

同一栏内不能严格按 `y0` 排序（混排字号、上下标、行内公式会让 y0 抖动），要**按「基线」量化后排序**：

```go
const yTolRatio = 0.5      // 相对行高
yTol := math.Max(3.0, yTolRatio*medianLineHeight)   // 下限 3pt
key := math.Round(baseline / yTol)
sort.SliceStable(blocks, func(i, j int) bool {
    ki, kj := keyOf(blocks[i]), keyOf(blocks[j])
    if ki != kj { return ki < kj }          // 先按量化后的行号
    return blocks[i].X0 < blocks[j].X0      // 同行内按 x
})
```

支撑数据：

| 来源 | 值 | 说明 |
|---|---|---|
| pdfplumber `DEFAULT_Y_TOLERANCE` | **3 pt** | 「top 相差 ≤3pt 视为同一行」（`utils/text.py:28`） |
| pdfminer `line_overlap` | **0.5** | 竖直重叠 > 0.5×min(高) → 同行（`layout.py:78`） |
| poppler `maxIntraLineDelta` | **0.5 × fontSize** | 同一行内两词基线差上限（上下标容忍）（`TextOutputDev.cc:122`） |
| poppler `maxLineSpacingDelta` | **1.5 × fontSize** | 同块内相邻行基线差上限（`TextOutputDev.cc:105`） |

**经验结论**：`yTol = 0.5 × 行高`（≈ 0.5 × 1.2 × 字号 ≈ 0.6 × 字号），下限 3pt。10pt 正文 → 6pt；这样 3pt 的上下标抖动被吸收，而正常行距（12pt 行高差）不会被误并。**不要用 bbox 中心排序**——`bbox` 高度 ≡ 字号（§1.3），大字号标题的中心会漂到正文行之间。

---

## 5. 不确定 / 未验证的地方

明确列出，避免误导实现：

1. **ISO 32000-1 原文未能直接访问**。本环境的 `opensource.adobe.com/.../PDF32000_2008.pdf`、`pdfa.org`、`wwwimages.adobe.com` 全部不可达（404/403/超时）。因此操作符语义我是用**两份独立开源实现交叉验证**得到的（pdfminer.six 20260107 + pypdf 7.3.1，两者在 `Td/Tm/T*/Tj/TJ` 上完全一致），并用 pypdf 源码里自带的条款号（`Table 5.2/5.5, page 398/406`）反查标准章节（§9.4.2 / §9.3.5）。**具体条款页号建议你手上有 PDF 时核对一次。**
2. **`bfrange` 的「目标为数组」分支**：pdfminer 对「数组长度 ≠ hi-lo+1」只 `warn` 并 `zip(strict=False)` 截断（`cmapdb.py:456-465`）。真实 PDF 里是否有更诡异的写法，我没有样本验证。
3. **Type3 字体的 bbox**：`FontMatrix` 的 `hscale/vscale` 参与宽度计算（`pdffont.py:1094-1099`），但**没有 `Widths` 时宽度为 0**，此时所有后续字形 x 坐标重叠。真实 Type3 文档（尤其 MathType 公式）上的表现我没实测。
4. **中文 CID 字体的 TrueType cmap 反查**：pdfminer 只在 `Adobe-Identity`/`Adobe-UCS` 且 `FontFile2` 存在时启用（`pdffont.py:1147-1155`）；`FontFile3`（CFF）没有 cmap 表，无法救。**这条 fallback 的成功率我没有实测数据**，只知道它在「Word/LaTeX 导出的中文 PDF，subtype=Type0，Identity-H，FontFile2」这类文件上应该有效。
5. **§1.5 的四象限判据阈值（imageRatio > 0.6）是我给的经验值**，OCRmyPDF 本身只用布尔标记（`has_text/has_visible_text/has_vector/images`），没有面积比例阈值。
6. **§2.4 的六个判据阈值（1% / 0.5% / 40% / 5%）和打分权重全部是 `[经验值·未验证]`**，来源只有工程直觉 + pypdf/pdfminer 的故障表征。**建议在 docvision 上先采集 50–100 个真实坏 PDF 做 ROC 标定**。
7. **§4.2 的 `minGapY/minGapX` 没有权威默认值**：原始 XY-Cut 论文（Ha/Haralick/Phillips 1995）我没能读到全文，只通过 XY-Cut++ 的引用和 poppler 的常数间接定值。
8. **XY-Cut++ 的完整复现**：论文给了公式与参数，但 **Phase 4 的权重微调是在 2.8k 文档上 grid search 的**，我不知道其训练数据构成，直接照搬权重到中文合同/报表上可能不优。另外它的 FPS/精度数字（98.8 BLEU、514 FPS）依赖 PP-DocLayout 与 GPU，与我们的离线场景不可比。
9. **camelot 版本差异**：我只核对了 2.2.0（`engine="combined"` 默认、playa 替代 pdfminer）。**0.10.x 的默认值是 `line_scale=15, line_tol=2, joint_tol=2`（与 2.2.0 一致）但无 `engine` 参数**；网上文章多基于 0.x，请不要混用。
10. **`pdfplumber` 只保留 cell 数 > 1 的表**（`table.py:354`）：这意味着「单格边框表格」不会返回。它是有意为之还是副作用，源码未说明。
11. **竖排 CJK（Identity-V）**：pdfminer 有实现（`pdfdevice.py:195-239`、`layout.py:371-377`），但我没有样本验证 bbox/推进是否正确。

---

## 6. 落地到 Go：建议的接口草图

```go
package parse

// ---- 内容流层 ----
type Matrix struct{ A, B, C, D, E, F float64 }

type TextState struct {
    Tm, Tlm        Matrix
    Font           *Font
    FontSize       float64
    CharSpace, WordSpace, Tz, Leading, Rise float64
    RenderMode     int      // 0..7；3/7 = 不可见
}

type Char struct {
    Unicode     string   // 允许多字符（bfrange 连字、CJK 兼容序列）
    BBox        Rect     // 上左原点、pt
    Baseline    float64  // bbox 底 + |descent|*fontsize
    Advance     float64
    FontName    string
    RenderMode  int
}
// 一页的原始抽取结果
type PageRaw struct {
    Chars    []Char
    Segments []Segment   // 来自 m/l/c/re/h + S/f，已按 §1.6 分类
    Images   []Rect      // 来自 Do(Image) 的 unit-square×CTM
    Forms    []Rect
    HasText, HasVisibleText, HasVector bool   // §1.5 的四象限标记
}

// ---- 编码层 ----
type Font struct {
    Subtype    string              // Type1/TrueType/Type3/Type0
    BaseFont   string
    ToUnicode  *ToUnicode          // 可能 nil
    Encoding   *EncodingTable      // 简单字体的 Encoding/Differences
    IsCID      bool
    IsVertical bool
    CodeLen    int                 // 1 or 2
    Widths     map[uint32]float64  // 简单字体：code→w0；CID：cid→w0
    DefaultWidth float64           // 简单 500/1000 视情况；CID /DW=1000
    FontMatrix Matrix              // Type3
}
func (f *Font) Decode(b []byte) []uint32              // bytes → code/CID
func (f *Font) ToUnicodeOf(cid uint32) (string, bool) // 假 = 缺失

// ---- 结构层 ----
type Segment struct{ X0, Y0, X1, Y1 float64 }

type Table struct {
    BBox  Rect
    Cells []MergedCell          // RowSpan/ColSpan 已合并
    Grid  [][]*string           // 稀疏网格（nil = 被合并掉的格子）
}
type MergedCell struct {
    BBox         Rect
    Row, Col     int
    RowSpan, ColSpan int
}

// ---- 顺序层 ----
type Block struct {
    BBox   Rect
    Lines  []Line
    Kind   BlockKind    // Text / Title / Table / Figure / CrossColumn
    Order  int
}
func ReadingOrder(blocks []Block, cfg OrderConfig) []Block
func RebuildTables(raw PageRaw, cfg TableConfig) []Table
```

配置结构体建议**逐字段对齐 §3.3 的默认值表**，并在 golden test 里固定下来（拿 pdfplumber/camelot 的输出当基准；两者都在 PyPI 可直接 `pip install`，离线测试环境里预装好即可做对拍）。

---

## 7. 来源汇总

**PDF 规范 / 内容流**

- pdfplumber `ctm.py`（引用 PDF Reference 6th Ed. §4.2.2）：https://github.com/jsvine/pdfplumber/blob/stable/pdfplumber/ctm.py
- pdfminer.six 内容流解释器（操作符实现，行号 470–1360）：https://github.com/pdfminer/pdfminer.six/blob/master/pdfminer/pdfinterp.py
- pdfminer.six 文本绘制与推进（`render_string*`，107–239）：https://github.com/pdfminer/pdfminer.six/blob/master/pdfminer/pdfdevice.py
- pdfminer.six `LTChar` bbox 与 `LAParams`：https://github.com/pdfminer/pdfminer.six/blob/master/pdfminer/layout.py
- pdfminer.six 路径 → Line/Rect/Curve 分类（`paint_path`）：https://github.com/pdfminer/pdfminer.six/blob/master/pdfminer/converter.py
- pypdf 独立实现（`Td/Tm/T*`，自注 `Table 5.5 page 406`）：https://github.com/py-pdf/pypdf/blob/main/pypdf/_text_extraction/_text_extractor.py

**字符编码**

- pdfminer.six CMap 解析（`bfchar/bfrange/usecmap`）：https://github.com/pdfminer/pdfminer.six/blob/master/pdfminer/cmapdb.py
- pdfminer.six 字体与 `to_unichr` / TrueType cmap fallback：https://github.com/pdfminer/pdfminer.six/blob/master/pdfminer/pdffont.py
- OCRmyPDF 页面内容流预扫描（Tr 3/7、glyphless 字体、子集前缀）：https://github.com/ocrmypdf/OCRmyPDF/blob/main/src/ocrmypdf/pdfinfo/_contentstream.py
- OCRmyPDF `PageInfo`（has_text / has_visible_text / has_vector / images）：https://github.com/ocrmypdf/OCRmyPDF/blob/main/src/ocrmypdf/pdfinfo/info.py

**表格重建**

- pdfplumber `table.py`（全部默认阈值、snap/join/intersections/cells/tables）：https://github.com/jsvine/pdfplumber/blob/stable/pdfplumber/table.py
- pdfplumber 边生成（rect/curve → edge）：https://github.com/jsvine/pdfplumber/blob/stable/pdfplumber/utils/geometry.py
- pdfplumber 表格文档与设置说明：https://github.com/jsvine/pdfplumber#table-extraction-settings
- pdfplumber 聚类容差默认值：https://github.com/jsvine/pdfplumber/blob/stable/pdfplumber/utils/text.py
- Camelot `lattice`：https://github.com/camelot-dev/camelot/blob/master/camelot/parsers/lattice.py
- Camelot `stream`：https://github.com/camelot-dev/camelot/blob/master/camelot/parsers/stream.py
- Camelot 图像处理（`find_lines` / 结构元 / `find_lines_from_layout`）：https://github.com/camelot-dev/camelot/blob/master/camelot/image_processing.py
- Camelot `Cell/Table/set_edges`：https://github.com/camelot-dev/camelot/blob/master/camelot/core.py
- Camelot 官方文档（flavor/advanced 参数）：https://camelot-py.readthedocs.io/en/latest/user/advanced.html
- Anssi Nurminen 硕士论文（Camelot stream 与 pdfplumber 的算法共同来源）：https://dspace.cc.tut.fi/dpub/bitstream/handle/123456789/21520/Nurminen.pdf?sequence=3

**阅读顺序**

- XY-Cut++ 论文（pre-mask / multi-granularity / cross-modal matching，含 β=1.3、θv=0.9）：https://arxiv.org/abs/2504.10258 ；HTML 全文：https://arxiv.org/html/2504.10258v1
- XY-Cut 原始出处（XY-Cut++ 参考文献 [2]）：Ha, J., Haralick, R.M., Phillips, I.T., *Recursive X-Y Cut using Bounding Boxes of Connected Components*, ICDAR 1995, pp. 952–955
- XYLayoutLM（Augmented XY-Cut，布局感知的另一种 XY-Cut 变体）：https://arxiv.org/abs/2111.12336
- poppler `TextOutputDev.cc`（多栏/基线容差常数，行号 100–145、2836、3060）：https://gitlab.freedesktop.org/poppler/poppler/-/blob/master/poppler/TextOutputDev.cc
