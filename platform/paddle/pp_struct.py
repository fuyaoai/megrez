#!/usr/bin/env python3
"""Lightweight table structure backend: layout + SLANet_plus only.

No OCR and no cell-detection model: the structure tokens and the cell polygons
come from SLANet_plus (8 MB); the text is filled by the caller from the PDF text
layer (or system OCR). Protocol: JSON lines on stdin/stdout.

  in : {"pdf": "/path/doc.pdf", "page": 1, "scale": 2.0}
  out: {"tables": [{"bbox": [x1,y1,x2,y2], "tokens": ["<table>", ...],
                    "cells": [[x1,y1,x2,y2], ...], "score": 0.93}],
        "boxes": [{"label": "paragraph_title", "box": [x1,y1,x2,y2], "score": 0.8}],
        "sec": 0.8}
"""
import json
import sys
import time

import numpy as np
import pypdfium2 as pdfium
from paddlex import create_model

import os as _os

DEFAULT_LAYOUT = _os.environ.get("MEGREZ_LAYOUT_MODEL", "PP-DocLayout-M")
_MODELS = {}


def layout_model(name=None):
    """Layout models are created on demand: the common case only needs one."""
    name = name or DEFAULT_LAYOUT
    if name not in _MODELS:
        _MODELS[name] = create_model(model_name=name)
    return _MODELS[name]
STRUCT = create_model(model_name="SLANet_plus")


def _poly_to_box(poly, scale):
    """Accept [x1,y1,x2,y2,...] (flat) or [[x,y], ...] (pairs)."""
    flat = []
    for p in poly:
        if isinstance(p, (list, tuple, np.ndarray)):
            flat.extend([float(p[0]), float(p[1])])
        else:
            flat.append(float(p))
    xs = flat[0::2]
    ys = flat[1::2]
    return [min(xs) / scale, min(ys) / scale, max(xs) / scale, max(ys) / scale]


def handle(req):
    pdf_path = req["pdf"]
    page_no = int(req.get("page", 1))
    scale = float(req.get("scale", 2.0))
    layout_name = req.get("layout") or DEFAULT_LAYOUT
    doc = pdfium.PdfDocument(pdf_path)
    img = doc[page_no - 1].render(scale=scale).to_pil()
    arr = np.array(img)
    t0 = time.time()

    regions = []
    layout_boxes = []
    for res in layout_model(layout_name).predict(arr):
        d = res if isinstance(res, dict) else getattr(res, "json", {})
        for box in (d.get("boxes") or []):
            label = str(box.get("label") or box.get("cls_id") or "")
            coords = box.get("coordinate") or box.get("bbox")
            if not coords:
                continue
            c = [float(v) / scale for v in coords]
            layout_boxes.append({"label": label, "box": c[:4], "score": float(box.get("score") or 0)})
            if label == "table" and float(box.get("score") or 0) >= 0.5:
                regions.append([float(v) for v in coords])
    # no fallback: when the layout model finds no table, the page has no table.
    # Feeding the whole page to SLANet makes it hallucinate a one-column table
    # out of body text (measured: NID 0.83 → 0.56 on text-only pages).

    tables = []
    for r in regions:
        x1, y1, x2, y2 = [int(max(0, v)) for v in r]
        crop = arr[y1:y2, x1:x2]
        if crop.size == 0:
            continue
        for res in STRUCT.predict(crop):
            d = res if isinstance(res, dict) else getattr(res, "json", {})
            tokens = d.get("structure") or []
            cells = d.get("bbox") or []
            if not tokens:
                continue
            boxes = []
            for poly in cells:
                try:
                    b = _poly_to_box(poly, scale)
                except Exception:
                    continue
                boxes.append([b[0] + x1 / scale, b[1] + y1 / scale, b[2] + x1 / scale, b[3] + y1 / scale])
            tables.append({
                "bbox": [x1 / scale, y1 / scale, x2 / scale, y2 / scale],
                "tokens": tokens,
                "cells": boxes,
                "score": float(d.get("structure_score") or 0),
            })
    return {"tables": tables, "boxes": layout_boxes, "sec": round(time.time() - t0, 2)}


def main():
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        try:
            req = json.loads(line)
            if req.get("cmd") == "quit":
                break
            out = handle(req)
        except Exception as exc:
            out = {"error": str(exc)}
        sys.stdout.write(json.dumps(out, ensure_ascii=False) + "\n")
        sys.stdout.flush()


if __name__ == "__main__":
    main()
