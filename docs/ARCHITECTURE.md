# 架构

## 为什么是 Go + 平台原生 OCR

| 选项 | 结论 | 理由 |
|---|---|---|
| Rust | 次选 | 生态好（pdf-inspector 就是 Rust），但开发/迭代慢，团队里没人能随手改 |
| Python | ❌ | 启动 100ms+、打包 100MB+，与"轻量、响应快"冲突 |
| Java | ❌ | 与 pdf-inspector/opendataloader 的老路一样，客户机多一个运行时 |
| **Go** | ✅ | 单静态二进制 8–15MB、启动 ~5ms、交叉编译一条命令出 mac/windows/linux |

OCR 本身不在 Go 里重写：**mac 用 Vision，Windows 用 WinRT**，各自一个薄适配器（Swift / PowerShell），模块只负责调度与聚合。这是"效率靠系统、精度靠模型"的落点。

## 分层

```
cmd/megrez             CLI（extract / probe / text / version）
  ├─ internal/pdfdoc     pdfcpu 封装：页、几何、解码后的内容流、字体与 ToUnicode
  ├─ internal/content    内容流解释器：字形坐标、矢量线段、矩形、渲染模式
  ├─ internal/table      矢量线 → 网格 → 单元格（lattice 策略）
  ├─ internal/layout     行聚类 → XY-Cut → 块；段落切分靠缩进/字号/章节标记
  ├─ internal/route      逐页信号 → 路由决策 + 可疑清单
  ├─ internal/ocr        系统 OCR 适配器（darwin/windows）+ 模型适配器（HTTP）
  └─ internal/emit       证据包结构 + Markdown 渲染
platform/darwin/megrez-vision.swift     PDFKit 渲染 + Vision 识别（JSON 输出）
platform/windows/megrez-winocr.ps1      WinRT 渲染 + OCR（JSON 输出）
```

## 关键设计

1. **坐标统一**：所有字形、线段、单元格最终都换算到 PDF 点（左下原点）。平台 OCR 的归一化坐标（Vision）或像素坐标（WinRT）在适配器里就换算好，上层不感知。
2. **不进内核的东西**：模型推理、HTTP、UI。内核只做确定性转换；模型走 `internal/ocr/model.go`，是可选外挂。
3. **失败可降级**：OCR 助手缺失/失败 → 退回文字层并挂 `suspect`；模型失败 → 保留系统 OCR 结果。任何一步都不应该让整份文档失败。
4. **不做的事**：不做业务字段抽取、不做知识库分块、不联网（除显式配置）。

## 性能预算（M1，14 页设计稿 + 3 页扫描件实测）

| 阶段 | 实测 | 预算 |
|---|---|---|
| 打开 + 解析对象 | 3–5ms | < 20ms |
| 逐页内容流解释 | 0.3–0.7ms/页 | < 2ms/页 |
| 表格检测 | < 1ms/页 | < 5ms/页 |
| 排版 + Markdown | 0.2ms/页 | < 2ms/页 |
| 系统 OCR（需要时） | 100–400ms/页 | < 1s/页 |
| 模型增强（需要时） | 30–60s/页（1.3B Q8，CPU） | 只对存疑页 |

纯文字 PDF：**约 1ms/页**；扫描件按 OCR 引擎成本另计。

## 已知限制（诚实清单）

1. **扫描页的表格不重建**：OCR 只给行框，表格结构需要按"对齐栅格"再推一遍，当前未做 → 挂 `suspect` 提示。
2. **竖排/旋转文本**：只处理 `/Rotate`，不识别页面内 90° 旋转的文字块。
3. **图片内的文字**（图表、印章）不识别，只按整页 OCR。
4. **Type3 字体与自定义编码**：解不出时进 `unmapped`，由路由判为编码损坏。
5. **XML/OFD/DOCX**：v0 只吃 PDF（Office 走另一条链路）。
6. **Windows 侧未在真机验证**：脚本沿用摇光 2026-11 已在 Win10/11 跑通的 WinRT 写法，但本仓库版本尚未实测（见 README 的"验证状态"）。

## 路线图

- P1 表格：跨页续表、无边框表（按对齐推断）
- P2 判断：跨引擎一致性打分进 `suspects`；块级（不是页级）判断
- P3 模型：区域级重认、模型准入实测表
- P4 接口：MCP server（`docv_probe` / `docv_extract` / `docv_verify`）
