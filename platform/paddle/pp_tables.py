#!/usr/bin/env python3
"""PP-Structure table backend (optional).

Protocol: one JSON object per line on stdin, one JSON object per line on stdout.
  in : {"pdf": "/path/doc.pdf", "page": 1, "scale": 2.0}
  out: {"tables": [{"bbox": [x1,y1,x2,y2], "html": "<table>…</table>"}], "sec": 1.2}
       {"error": "..."}

The bbox is in PDF points with the origin at the top-left corner.
"""
import json
import sys
import time

import pypdfium2 as pdfium
from paddleocr import TableRecognitionPipelineV2

PIPE = TableRecognitionPipelineV2(
    use_doc_orientation_classify=False,
    use_doc_unwarping=False,
    use_layout_detection=True,
    wired_table_structure_recognition_model_name="SLANet_plus",
    wireless_table_structure_recognition_model_name="SLANet_plus",
)


def _bbox(tr, scale):
    """Table bounding box in PDF points (top-left origin)."""
    pts = []
    for cell in (tr.get("cell_box_list") or []):
        try:
            pts.extend([(float(cell[0]), float(cell[1])), (float(cell[2]), float(cell[3]))])
        except Exception:
            continue
    if not pts:
        polys = (tr.get("table_ocr_pred") or {}).get("rec_polys") or []
        for poly in polys:
            for x, y in poly:
                pts.append((float(x), float(y)))
    if not pts:
        return None
    xs = [p[0] for p in pts]
    ys = [p[1] for p in pts]
    return [min(xs) / scale, min(ys) / scale, max(xs) / scale, max(ys) / scale]


def handle(req):
    pdf_path = req["pdf"]
    page_no = int(req.get("page", 1))
    scale = float(req.get("scale", 2.0))
    doc = pdfium.PdfDocument(pdf_path)
    page = doc[page_no - 1]
    img = page.render(scale=scale).to_pil()
    tmp = f"/tmp/megrez-pp-{page_no}.png"
    img.save(tmp)
    t0 = time.time()
    tables = []
    for res in PIPE.predict(tmp):
        for tr in (res.get("table_res_list") or []):
            html = tr.get("pred_html")
            if not html:
                continue
            bbox = _bbox(tr, scale)
            tables.append({"bbox": bbox, "html": html})
    return {"tables": tables, "sec": round(time.time() - t0, 2)}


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
        except Exception as exc:  # keep the daemon alive
            out = {"error": str(exc)}
        sys.stdout.write(json.dumps(out, ensure_ascii=False) + "\n")
        sys.stdout.flush()


if __name__ == "__main__":
    main()
