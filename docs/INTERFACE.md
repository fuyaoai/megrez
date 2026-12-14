# Interface contract

How another program talks to megrez. Three layers, in order of how much a caller
needs to know:

| Layer | Use when | Stability |
|---|---|---|
| **CLI** | anything that can spawn a process (Electron, shell, agent) | stable |
| **JSON evidence** (`megrez/1`) | you need to cite a passage or audit a decision | versioned schema |
| **Go library** | you are Go and want no process boundary | stable package API |

The Python/model backend is an implementation detail: callers never see it.

---

## 1. CLI

```sh
megrez extract <file.pdf> [flags]
```

### Output sinks

Exactly one primary result goes to stdout. Diagnostics always go to stderr, so a
pipe stays clean.

| Invocation | stdout | Files written |
|---|---|---|
| `megrez extract a.pdf` | JSON evidence | — |
| `megrez extract a.pdf --to md` | **markdown** | — |
| `megrez extract a.pdf --md out.md` | — | `out.md` |
| `megrez extract a.pdf --json out.json` | — | `out.json` |
| `megrez extract a.pdf --json out.json --to md` | **markdown** | `out.json` |
| `megrez extract --outdir dir/ *.pdf` | summary lines | `dir/<name>.md` |

`--to md` is what a product embeds: it is the drop-in equivalent of
`alkaid-extract <file>` (which prints markdown on stdout).

### Flags that change results

| Flag | Default | Effect |
|---|---|---|
| `--tables-model` | `auto`¹ | `off` rules only (9 ms/page) · `fast` escalate on suspicion (0.18 s) · `auto` every page (0.36 s) |
| `--ocr` | `auto` | `off` never OCR · `force` OCR even with a text layer |
| `--lang` | `zh-Hans,zh-Hant,en-US` | OCR languages, comma separated |
| `--scale` | `3.0` | OCR render scale (higher = slower, better on small print) |
| `--page-anchors` | off | prefix pages with `<!-- page N -->` in markdown |
| `--mark-uncertain` | off | wrap low-confidence text in `⟪?…?⟫` — for a human reading the markdown. Off by default: an agent cannot act on that token, and a scanned book produces thousands of them. The confidence is always in the JSON. |
| `--enhance` | `auto` | let the L2 backend re-read flagged regions (see §6) |
| `--max-enhance` | 64 | cap on L2 region re-reads per document; `0` disables L2 |
| `--budget` | — | `fast` (rules only) · `balanced` (models where needed) · `thorough` (also the vision endpoint) |

¹ `auto` requires the optional model backend; without it megrez silently falls
back to `off` and says so on stderr. **A caller that must not depend on Python
should pass `--tables-model=off` explicitly.**

### Exit codes

| Code | Meaning |
|---|---|
| 0 | success (a document with zero text also exits 0 — check `pages[].blocks`) |
| 1 | the file could not be opened or is not a PDF |
| 2 | bad flags |
| 3 | every page failed (corrupt content streams) |

A single unreadable page never fails the run: the page is emitted empty with
`route.reasons` explaining why. Consumers should check per-page `signals.chars`
rather than assume the process exit code covers it.

### Other subcommands

| Command | Output | Use |
|---|---|---|
| `megrez probe a.pdf` | per-page JSON signals (chars, glyphs, image_ops, …) | decide *before* extracting whether a document needs OCR |
| `megrez text a.pdf` | raw text layer | debugging |
| `megrez version` | `megrez <semver>` | capability probe |

---

## 2. JSON evidence — schema `megrez/1`

Machine-readable schema: [`schema/megrez-1.json`](../schema/megrez-1.json)
(JSON Schema 2020-12). Validate with any standard validator.

```
{ megrez, source, pages[] }
  page  = { page, width, height, rotate, route{decision,confidence,reasons,engine}, blocks[], signals }
  block = { id, type, bbox[x,y,w,h], text, level, confidence, engine, lines }
```

Three fields matter for product integration:

- **`block.id`** = `p<page>-b<index>`. Stable within a document, usable as a
  citation handle: "this clause is `p7-b3`". Page anchors in markdown
  (`<!-- page 7 -->`) plus this id give a reader an exact jump target.
- **`block.confidence`** — below ~0.5 the text came from OCR or a low-quality
  text layer. A product can grey these out or route them to human review
  instead of pretending they are equal to the rest.
- **`page.route.reasons`** — human-readable strings explaining why the page was
  extracted / OCR'd / sent to the enhancer. When a customer asks "why is this
  page wrong", the answer is in the file.

### Compatibility policy

`megrez/1` is frozen: fields may be **added**, never renamed or removed. A
breaking change becomes `megrez/2` and the binary reports which one it emits in
`megrez.schema`.

---

## 3. Go library

```go
import "github.com/fuyaoai/megrez/internal/pdfdoc" // not importable outside
```

The packages are `internal/` today — deliberate, so the API can still move.
Making them public is a one-line change per package once a real external caller
exists; until then the CLI is the supported surface. If you need the library
now, say so in an issue and it gets promoted.

---

## 4. What a product integration looks like

For a desktop product that ingests documents (the 摇光 shape):

```
convert.sh <file>
  ├─ pdf  → megrez extract <file> --to md --json <tmp>/evidence.json
  │          ⇢ markdown to the vault, evidence kept for citation & review UI
  ├─ docx/xlsx/pptx → (other converters)
  └─ audio → (other converters)
```

Per-document cost: 9 ms for text-layer PDFs, 0.36 s/page with models. For a bulk
import of 500 PDFs, run `--outdir` once so the model loads once (200 docs:
2m17s instead of 13m42s).

**Concurrency**: one process per document is fine; the model backend is spawned
per process, so N parallel imports spawn N Python backends. For bulk, prefer a
single `--outdir` job.

---

## 6. L2 backend: plug any OCR model

The audit marks each finding with `fixable`. When a finding says `L2`, megrez
renders **only that region** and asks a backend to re-read it. Two ways to
configure the backend, no code change either way:

```sh
# 1. any executable: image path in, text on stdout
export MEGREZ_ENHANCE_CMD=/path/to/my-ocr

# 2. any OpenAI-compatible endpoint (llama.cpp, vLLM, a cloud OCR API)
export MEGREZ_ENHANCE_URL=http://127.0.0.1:8080/v1
export MEGREZ_ENHANCE_MODEL=MiniCPM-OCR
export MEGREZ_ENHANCE_KEY=...            # optional
export MEGREZ_ENHANCE_TIMEOUT=180s       # optional
```

`MEGREZ_ENHANCE_CMD` wins when both are set. The command receives the crop as a
PNG path and the intent in `MEGREZ_ENHANCE_HINT`.

**Why region-level.** A dubious table cell costs a crop; re-reading the page
costs an A4 render and can damage text that was already correct. The router never
touches a block that no finding pointed at.

**What the caller sees.** Every hop is recorded:

```json
"route": {"escalations": [{"layer": "L2", "backend": "model:MiniCPM-OCR", "regions": 3}]}
```

and a finding that survives escalation keeps `"unresolved": true` — the product
can grey it out. Escalation never claims success it cannot verify.

## 7. Not implemented (be explicit with callers)

| Capability | State |
|---|---|
| Windows rendering for the OCR path | not implemented (`rendering is not implemented on windows yet`) |
| Vertical writing (竖排) | OCR returns nothing — macOS Vision limitation |
| Scanned tables | cells stay empty (no text layer to place them) |
| DOCX/XLSX/PPTX | supported since 0.3: read from the zip XML, not OCR |
| Images (png/jpg/tif) | wrapped into a one-page PDF, then the OCR path |
| Audio | out of scope |
| Long-running server mode | not implemented; each call re-loads the model |
