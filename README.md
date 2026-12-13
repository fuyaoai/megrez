# Megrez DocVision

A PDF structure extraction kernel for desktop products — Go binary, optional local models, no Python/Java runtime required for the core.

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
