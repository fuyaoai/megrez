# Megrez DocVision

**Megrez（天权）** —— PDF → **结构化证据 + Markdown** 的本地识别内核。给知识库、给 agent、给自己用。

> 名取北斗第四星「天权」，中文本义为「衡器」：识别之外，核心是**称量可信度、指出哪里不敢信**。
> 二进制 / CLI 叫 `megrez`，短别名 `mz`。

- **轻**：一个 Go 二进制（约 15MB），无 JVM、无 Python、无 torch
- **快**：纯文字 PDF 约 1ms/页；表格用矢量线重建，不烧模型
- **准**：mac 走 Vision、Windows 走 WinRT；认不准的才升级到本地模型
- **诚实**：输出的是"证据包"（坐标、置信度、可疑清单），不是一句"识别完成"

```bash
$ mz extract 合同.pdf --md 合同.md --json 合同.json
```

## 安装

```bash
# 需要 Go 1.22+
git clone <repo> && cd megrez
make build          # -> bin/megrez
make build-all      # -> bin/megrez-{darwin-arm64,darwin-amd64,windows-amd64,linux-amd64}
```

macOS 需要 Xcode Command Line Tools（`swiftc`，首次运行会自动编译 OCR 助手）。
Windows 需要 PowerShell 5.1（Win10/11 自带）。

## 用法

```bash
megrez extract in.pdf --md out.md                  # Markdown
megrez extract in.pdf --json out.json              # 证据包
megrez extract in.pdf --ocr force                  # 强制走系统 OCR
megrez extract in.pdf --enhance force              # 强制送模型（需配置端点）
megrez probe   in.pdf                              # 只看每页信号与路由
megrez text    in.pdf                              # 只抽文字层（调试）
```

配置模型（OpenAI 兼容端点，本地或云端）：

```bash
export DOCV_MODEL_URL=http://127.0.0.1:8080/v1
export DOCV_MODEL_NAME=minicpm-ocr
megrez extract scan.pdf --enhance auto --md scan.md
```

## 它怎么判断

逐页看信号（字符数、乱码率、图像操作、不可见文字层），决定：

| 决策 | 条件 | 结果 |
|---|---|---|
| `extract` | 文字层健康 | 直接抽，带坐标 |
| `ocr_system` | 图像为主/文字层稀薄 | Vision / WinRT 识别 |
| `enhance` | 编码损坏或 OCR 置信度低，且配了模型 | 送模型重认，原文留底 |

判据细节与阈值：[`docs/ROUTING.md`](docs/ROUTING.md)。
外部调研结论的采纳/不采纳记录：[`docs/DECISIONS.md`](docs/DECISIONS.md)。
输出协议（字段、坐标、置信度、可疑清单）：[`docs/PROTOCOL.md`](docs/PROTOCOL.md)。
模型准入与接入：[`docs/MODELS.md`](docs/MODELS.md)。

## 验收状态（2026-12-12）

在 macOS 27.3 / M1 上实测：

| 样本 | 结果 |
|---|---|
| 14 页设计稿（含图片表格页） | 1.7s，5 页自动路由到 OCR，文字层 9 页 |
| 3 页政府信息公开申请书（文字层） | 7ms，段落/标题/列表结构正确 |
| 合成表格 PDF | 5ms，4×3 表格单元格文字全对 |
| 2 页手机拍摄扫描件 | 0.9s，低置信内容标 `⟪?…?⟫` 并进 suspects |

> **Windows 侧未在真机验证**（脚本沿用已在 Win10/11 跑通的 WinRT 写法）。
> 扫描页的表格重建尚未实现，会挂 `suspect(ocr_table_layout)` 提示。

## 已知限制

见 [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md#已知限制诚实清单)。要点：扫描页表格不重建、图片内文字不识别、只吃 PDF。

## 调研

实现依据的外部资料整理在 `research/`：R1 内容流/表格/阅读顺序算法，R2 路由判据与无监督校验，R3 主流 schema 对比（Docling / Unstructured / MinerU）。

## 发布前必做

首版提交的历史里含三份本机测试 PDF（个人材料，已从索引移除）。**推送到任何远端之前**必须清理历史：

```bash
git filter-repo --path tests/corpus/legal-letter.pdf --path tests/corpus/mixed-slides.pdf \
                --path tests/corpus/scanned-photos.pdf --invert-paths
```

## 许可

Apache-2.0。依赖：pdfcpu（Apache-2.0）、golang.org/x/text（BSD-3）。
系统 OCR（Apple Vision / Windows.Media.Ocr）由操作系统提供，不随本仓库分发。
