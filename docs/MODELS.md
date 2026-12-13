# Optional model backend

The rule engine needs nothing but the `megrez` binary. The model backend adds two
things it cannot do alone: accurate table structure, and heading hierarchy.

## What gets downloaded

| Model | Size | Purpose | Licence |
|---|---|---|---|
| PP-DocLayout-M | 22.6 MB | page layout (default) | Apache-2.0 |
| PP-DocLayout-L | 124 MB | page layout (pages that look tabular) | Apache-2.0 |
| SLANet_plus | 6.9 MB | table structure | Apache-2.0 |
| PP-LCNet_x1_0_table_cls | 6.6 MB | table classification | Apache-2.0 |

Total 152 MB. They are published by PaddlePaddle and downloaded on first use into
`~/.paddlex/official_models`.

Why not one bigger model: SLANeXt_wired (351 MB) scores the same as SLANet_plus
(6.9 MB) on our corpus (TEDS 0.971 vs 0.972), and PP-DocLayout-L scores the same as
-M except on pages where -M misses the table entirely.

## Setup

```sh
python3 -m venv .venv
.venv/bin/pip install paddlex pypdfium2
```

Then point megrez at it:

```sh
export MEGREZ_PP_PYTHON=$PWD/.venv/bin/python
export MEGREZ_SLANET_SCRIPT=$PWD/platform/paddle/pp_struct.py
megrez extract doc.pdf --md out.md --tables-model=auto
```

Models download on the first request (a few minutes on a slow link). The process
stays alive across documents in a batch run, so the load happens once.

## Tiers

| Flag | s/page | Overall | When |
|---|---|---|---|
| `off` (default) | 0.009 | 0.676 | bulk text extraction, previews |
| `fast` | 0.18 | 0.721 | large batches, body text only |
| `auto` | 0.36 | 0.773 | product default: tables + headings |
| `slanet-always` | 0.36 | 0.773 | alias of `auto` |

`auto` runs the layout model on every page because heading hierarchy can only come
from it (rules 0.44 vs model 0.57 MHS). `fast` skips pages that look plain, which
halves the cost and costs 0.13 MHS and 0.20 TEDS.

## Why a separate process

The models are Python-only (PaddlePaddle). Keeping them in a subprocess means the
core binary stays 15 MB with no CGO and no Python requirement; if the backend is
absent, megrez falls back to rules and says so on stderr.

An ONNX backend that removes the Python dependency is planned.
