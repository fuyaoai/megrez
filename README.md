# Megrez DocVision

A PDF structure extraction kernel for desktop products — Go binary, optional local models, no Python/Java runtime required for the core.

**Chinese official documents have no heading styles.** A statute like 民法典 is 2,400 flat "Normal" paragraphs; the hierarchy lives in the text (第一编 / 第二章 / 第三节). megrez recovers it from the numbering convention, so a lawyer gets a navigable outline instead of a wall of text — 256 headings from the Civil Code, zero manual markup.

**It reads more than PDF.** `.docx`, `.xlsx`, `.pptx` are a zip of XML: the text, the heading levels and the table cells are exact and free. Rendering them to an image and running OCR would throw that away. Images (`.png`, `.jpg`, `.tif`) are wrapped into a one-page PDF and go through the OCR path.

**Why another PDF parser?** Because the ones that score well are hard to ship: docling and marker need Python + PyTorch, opendataloader needs a JVM, nutrient is a commercial SDK, and marker/mineru/pymupdf4llm are GPL/AGPL (a closed-source product cannot link them). Megrez is a single Go binary with a rule engine that runs at 9 ms/page, plus optional local models (152 MB) that raise accuracy to a competitive level.

## Results

On [opendataloader-bench](https://github.com/opendataloader-project/opendataloader-bench) (200 PDFs, 354 pages; metrics: NID reading order, TEDS table structure, MHS heading hierarchy):

| Engine | Overall | Reading Order | Table | Heading | s/page | License |
|---|---|---|---|---|---|---|
| opendataloader [hybrid] | 0.907 | 0.934 | 0.928 | 0.821 | 0.463 | Apache-2.0 |
| docling | 0.882 | 0.898 | 0.887 | 0.824 | 0.762 | MIT |
| marker | 0.861 | 0.890 | 0.808 | 0.796 | 53.9 | GPL-3.0 |
| **megrez (rules only)** | **0.667** | 0.830 | 0.071 | 0.430 | **0.008** | Apache-2.0 |
| **megrez (with models)** | **0.773** | 0.857 | 0.709 | 0.563 | **0.36** | Apache-2.0 |

Per page, megrez with models is faster than every engine above it except `nutrient` (a commercial SDK at 0.008 s/page).

Chinese documents (character coverage against pypdfium2, weak ground truth — no manual annotation needed):

| Document class | Coverage |
|---|---|
| Legal documents (Word export) | 0.997–1.000 |
| Textbooks (1,096 pages) | 0.990–1.000 |
| Annual reports (812 pages, dense tables) | 0.936–0.973 |
| Scanned (178 pages, OCR path) | OCR output |

## Design

- **Rules first, models when needed.** The rule engine runs at 9 ms/page. A table-quality self-check decides when to escalate to the model backend — the caller passes no flags.
- **Text comes from the PDF text layer.** No OCR on digital PDFs, so text is exact. Scanned pages fall back to the platform OCR (macOS Vision, Windows WinRT) with no third-party dependency.
- **Evidence, not just markdown.** Every block carries a bounding box, a confidence, and a page anchor, so a consumer can cite "this number, page 7, this region".
- **Nothing is invented.** A table that scores badly is emitted as plain text instead of a corrupted table: a wrong number is worse than a missing table.
- **Optional models.** The core binary is 15 MB with one dependency (pdfcpu). Models are a separate download and a separate process; delete them and the rule engine still works.

## Install

```sh
go install github.com/fuyaoai/megrez/cmd/megrez@latest
```

Or build from source:

```sh
git clone https://github.com/fuyaoai/megrez && cd megrez
make build          # → bin/megrez
```

## Use

```sh
# any supported format
megrez extract contract.docx  --to md
megrez extract ledger.xlsx    --to md
megrez extract deck.pptx      --to md
megrez extract scan.png       --to md   # image → OCR path

# rules only: 9 ms/page
megrez extract document.pdf --md out.md

# with local models: better tables and heading hierarchy
megrez extract document.pdf --md out.md --tables-model=auto

# batch: one model load for many documents
megrez extract --outdir out/ --tables-model=auto pdfs/*.pdf

# page anchors for citations
megrez extract document.pdf --md out.md --page-anchors
```

Output is markdown plus an optional JSON evidence file (`--json`) with per-block geometry.

## Integrate

Three surfaces, documented in [docs/INTERFACE.md](docs/INTERFACE.md):

| Surface | Use when |
|---|---|
| CLI, markdown on stdout | a product embeds it (`megrez extract a.pdf --to md`) |
| `megrez/1` JSON evidence | you need to cite a passage or audit a routing decision |
| Go packages | internal today; say so in an issue if you need them public |

```sh
megrez extract a.pdf --to md                    # markdown to stdout
megrez extract a.pdf --json ev.json --to md     # evidence + markdown
megrez probe a.pdf                              # page signals, decide before extracting
```

Every block carries `id` (`p7-b3`), `bbox`, `confidence` and `engine`, plus a
`page.route.reasons` string explaining why that page was extracted or OCR'd.
Exit codes: 0 ok, 1 unreadable file, 2 bad flags.

## Findings, not just text

Every page carries structured findings: what looks wrong, how sure we are, and
which layer could fix it.

```json
{"kind": "inconsistent", "severity": 0.79, "fixable": "L2",
 "detail": "row 4 column 2 says 3500.00 but the 2 rows above sum to 3000.00"}
```

The one that matters most needs no model: **a totals row either equals the sum of
the column above it or it does not**. A wrong digit in a financial statement is
the failure mode that hurts most, and every OCR engine can produce it silently.

| Kind | What it means | Fixable by |
|---|---|---|
| `inconsistent` | totals row ≠ sum of the column | review |
| `table_quality` | table is mis-segmented (empty cells, shifted columns) | L2 model |
| `unmapped_glyphs` | glyphs without a Unicode mapping | L1/L2 OCR |
| `garbage` | text layer is unreadable | L2 |
| `vertical_text` | vertical writing; horizontal OCR returns nothing | L2 |
| `duplicate` | the same paragraph drawn twice | — |
| `empty_page` | no text at all | L1 OCR |

Findings are inputs to routing, not just a report: `--budget fast|balanced|thorough`
sets how much escalation is allowed.

## Plug in any OCR model

When a finding says it is fixable by L2, megrez renders **only that region** and
hands it to a backend. Two ways, no code change:

```sh
export MEGREZ_ENHANCE_CMD=/path/to/my-ocr        # image path in, text out
# or
export MEGREZ_ENHANCE_URL=http://127.0.0.1:8080/v1   # OpenAI-compatible
export MEGREZ_ENHANCE_MODEL=MiniCPM-OCR
```

A backend that cannot be swapped without touching the router is not a layer, it
is a dependency. See [docs/INTERFACE.md](docs/INTERFACE.md) §6.

## Models: one runtime, your choice

The core needs no model and no Python. When you want more than the rules can
give, install a vision model and point megrez at it:

```sh
megrez models list                 # what is available, what is installed
megrez models probe paddleocr-vl   # which mirror is fastest right now
megrez models install minicpm-ocr  # ~1.7 GB, HuggingFace mirror or ModelScope
```

Both packs run on the same `llama-server` from llama.cpp, so there is exactly one
runtime to ship:

| Pack | Size | Why pick it |
|---|---|---|
| `minicpm-ocr` | 1.7 GB | 1.3B; tables, formulas, stamps, vertical CJK |
| `paddleocr-vl` | 1.8 GB | 0.9B; document layout understanding, HTML tables |

After installing, start it and point megrez at the endpoint:

```sh
llama-server -m ~/.megrez/models/minicpm-ocr/MiniCPM-OCR-1_0-Q8_0.gguf ... # printed by install
export MEGREZ_ENHANCE_URL=http://127.0.0.1:18080/v1
export MEGREZ_ENHANCE_MODEL=minicpm-ocr
megrez extract a.pdf
```

### What about the Paddle table model?

SLANet/PP-DocLayout give 0.3 s per table, four times more tables on a financial
report, and merged cells. They also need 1.2 GB of Python for 31 MB of model, and
they cannot run on llama.cpp (not an LLM architecture). They are therefore **off
by default** and only used with `--tables-model auto` (needs `MEGREZ_PP_PYTHON`).
The rule engine alone recovers 60 of an annual report's 252 tables; a vision
model covers the rest without any Python.

## Models (optional)

The model backend needs Python with `paddlex` and `pypdfium2`. See [docs/MODELS.md](docs/MODELS.md) for the download script, sizes, and licences. Without it, `--tables-model=off` (the default) uses the rule engine only.

## Status

Early but usable. The kernel is stable enough to embed; the CLI surface may still change.

Known gaps: scanned tables are not reconstructed (text layer is empty, so cells stay empty), vertical writing is untested, and the Windows renderer for the OCR path is not implemented yet.

## Docs

- [docs/BENCHMARK.md](docs/BENCHMARK.md) — every experiment, including the ones that failed
- [docs/ANALYSIS-TOP-ENGINES.md](docs/ANALYSIS-TOP-ENGINES.md) — what the top engines actually do
- [docs/TABLE-MODEL.md](docs/TABLE-MODEL.md) — table model integration notes
- [research/](research/) — source-level notes on pdfminer, pdfplumber, camelot, poppler

## License

Apache-2.0. The models downloaded by the optional backend carry their own licences (see docs/MODELS.md).
