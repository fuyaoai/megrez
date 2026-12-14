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

## ONNX export: tried, blocked (2026-12-14)

Goal was to drop the 1.2 GB Python/paddle environment and ship a ~30 MB
self-contained binary. Measured result:

| Step | Outcome |
|---|---|
| `paddle2onnx` on SLANet_plus (PIR format) | exports a 7.4 MB `.onnx`, but ONNX Runtime refuses to load it: `Loop` node shape inference, `declared=0 inferred=1` |
| Same via `paddlex --paddle2onnx` (official path) | identical graph, identical error — not a usage mistake |
| Patching the Loop body's input rank 0→1 | loads and runs (0.09 s), but the decoded tokens are garbage (`<tr> rowspan="20" rowspan="20"`) |
| Old `.pdmodel` format (`ch_ppstructure_mobile_v2.0_SLANet_infer`) | fails differently: `Concat.27 axis must be in [-rank, rank-1]`, across opsets 13/16/19 |

Root cause: SLANet's structure decoder is **autoregressive** (a `while` loop that
emits one token per step). `paddle2onnx` lowers it to an ONNX `Loop`, and the
shape inference of that loop is wrong. This is an exporter limitation, not a
configuration problem.

Also note PP-DocLayout-M was never reached — SLANet was the blocker.

So the Python dependency cannot be removed this way today. Alternatives, in
order of confidence:

1. **Slim the Python instead** (~1 day, low risk): `python-build-standalone` +
   `paddlepaddle` CPU wheel only, no paddlex extras. Expect ~350 MB instead of
   1.2 GB. Still Python, still a separate process.
2. **Swap the model** for a non-autoregressive table-structure model with a
   working ONNX export (TableFormer class). Cost: re-verify TEDS on our corpus.
3. **Hand-patch the ONNX graph** to remove/reshape the Loop. High risk, not
   recommended.

The core binary stays 16 MB and needs none of this; only the table model is
affected.
