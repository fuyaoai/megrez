package officedoc

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// writeXlsxZip builds a synthetic workbook on disk. Every test builds its own
// zip so the suite never depends on a file that happens to sit in the repo.
func writeXlsxZip(t *testing.T, parts map[string]string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "book.xlsx")
	f, err := os.Create(p)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	zw := zip.NewWriter(f)
	names := make([]string, 0, len(parts))
	for n := range parts {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		w, err := zw.Create(n)
		if err != nil {
			t.Fatalf("create entry %s: %v", n, err)
		}
		if _, err := w.Write([]byte(parts[n])); err != nil {
			t.Fatalf("write entry %s: %v", n, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close file: %v", err)
	}
	return p
}

const testRootRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>
</Relationships>`

// xl/workbook.xml with two sheets; the second sheet deliberately lives at a
// non-conventional part name so hardcoded "worksheets/sheetN.xml" logic fails.
const testWorkbook = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
<sheets>
<sheet name="数据表" sheetId="1" r:id="rId1"/>
<sheet name="样张" sheetId="2" r:id="rId2"/>
</sheets>
</workbook>`

const testWorkbookRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>
<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/odd-name.xml"/>
<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="sharedStrings.xml"/>
</Relationships>`

const testSharedStrings = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" count="4" uniqueCount="4">
<si><t>客户姓名</t></si>
<si><t>张三</t></si>
<si><r><t>单</t></r><r><t>价</t></r></si>
<si><t>备注</t><rPh sb="0" eb="1"><t>ビコウ</t></rPh></si>
</sst>`

func xlsxTableBlocks(d *Document) []Block {
	var out []Block
	for _, b := range d.Blocks {
		if b.Kind == "table" {
			out = append(out, b)
		}
	}
	return out
}

func TestParseXlsxTwoSheets(t *testing.T) {
	parts := map[string]string{
		"_rels/.rels":                testRootRels,
		"xl/workbook.xml":            testWorkbook,
		"xl/_rels/workbook.xml.rels": testWorkbookRels,
		"xl/sharedStrings.xml":       testSharedStrings,
		// 3 rows x 2 columns; row 1 is merged across both columns.
		"xl/worksheets/sheet1.xml": `<?xml version="1.0" encoding="UTF-8"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
<sheetData>
<row r="1"><c r="A1" t="s"><v>0</v></c></row>
<row r="2"><c r="A2" t="s"><v>1</v></c><c r="B2"><v>42</v></c></row>
<row r="3"><c r="A3" t="inlineStr"><is><t>李四</t></is></c><c r="B3"><v>3.50</v></c></row>
</sheetData>
<mergeCells count="1"><mergeCell ref="A1:B1"/></mergeCells>
</worksheet>`,
		// Values begin at C3: the two empty leading rows and columns A:B must be
		// trimmed away rather than emitted as a grid of blanks.
		"xl/worksheets/odd-name.xml": `<?xml version="1.0" encoding="UTF-8"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
<sheetData>
<row r="3"><c r="C3"><v>7</v></c><c r="D3" t="s"><v>2</v></c></row>
<row r="4"><c r="C4"><v>8</v></c><c r="D4" t="s"><v>3</v></c></row>
</sheetData>
</worksheet>`,
	}
	d, err := ParseXlsx(writeXlsxZip(t, parts))
	if err != nil {
		t.Fatalf("ParseXlsx: %v", err)
	}
	if d.Format != "xlsx" {
		t.Errorf("Format = %q, want xlsx", d.Format)
	}
	if len(d.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", d.Warnings)
	}
	if len(d.Blocks) != 4 {
		t.Fatalf("blocks = %d, want 4 (heading+table per sheet)", len(d.Blocks))
	}
	if b := d.Blocks[0]; b.Kind != "heading" || b.Level != 1 || b.Text != "数据表" {
		t.Errorf("first block = %+v, want level-1 heading 数据表", b)
	}
	if b := d.Blocks[2]; b.Kind != "heading" || b.Text != "样张" {
		t.Errorf("third block = %+v, want heading 样张", b)
	}

	tbl := xlsxTableBlocks(d)
	if len(tbl) != 2 {
		t.Fatalf("table blocks = %d, want 2", len(tbl))
	}
	first := tbl[0]
	if got, want := first.Text, "客户姓名\t\n张三\t42\n李四\t3.50"; got != want {
		t.Errorf("sheet1 text = %q, want %q", got, want)
	}
	if !strings.Contains(first.HTML, `<td colspan="2">客户姓名</td>`) {
		t.Errorf("sheet1 HTML lost the merge: %s", first.HTML)
	}
	if n := strings.Count(first.HTML, "<tr>"); n != 3 {
		t.Errorf("sheet1 HTML rows = %d, want 3: %s", n, first.HTML)
	}
	if strings.Count(first.HTML, "<td") != 5 {
		t.Errorf("covered cells must not be emitted, got %d <td>: %s",
			strings.Count(first.HTML, "<td"), first.HTML)
	}
	if first.Meta["rows"] != "3" || first.Meta["cols"] != "2" {
		t.Errorf("sheet1 meta = %v, want rows=3 cols=2", first.Meta)
	}

	second := tbl[1]
	if got, want := second.Text, "7\t单价\n8\t备注"; got != want {
		// "单价" comes from a two-run <si>, "备注" must drop its phonetic hint.
		t.Errorf("sheet2 text = %q, want %q", got, want)
	}
}

func TestParseXlsxCellTypes(t *testing.T) {
	parts := map[string]string{
		"_rels/.rels":                testRootRels,
		"xl/workbook.xml":            testWorkbook,
		"xl/_rels/workbook.xml.rels": testWorkbookRels,
		"xl/sharedStrings.xml":       testSharedStrings,
		"xl/worksheets/sheet1.xml": `<?xml version="1.0" encoding="UTF-8"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
<sheetData>
<row r="1"><c r="A1" t="b"><v>1</v></c><c r="B1" t="b"><v>0</v></c><c r="C1"><f>SUM(A2:B2)</f></c><c r="D1" t="e"><v>#DIV/0!</v></c></row>
<row r="3"><c r="A3" t="str"><v>结果</v></c><c r="B3" t="s"><v>1</v></c><c r="C3"><f>1+2</f><v>99</v></c><c r="D3" t="s"><v>77</v></c></row>
</sheetData>
</worksheet>`,
		"xl/worksheets/odd-name.xml": `<worksheet><sheetData/></worksheet>`,
	}
	d, err := ParseXlsx(writeXlsxZip(t, parts))
	if err != nil {
		t.Fatalf("ParseXlsx: %v", err)
	}
	tbl := xlsxTableBlocks(d)
	if len(tbl) != 1 {
		t.Fatalf("table blocks = %d, want 1 (the empty sheet has no table): %v", len(tbl), d.Warnings)
	}
	// Row 2 is absent from the XML but sits between filled rows: it must stay,
	// otherwise everything below it silently moves up a row.
	// Every row carries all four columns (trailing tabs included) so a consumer
	// splitting on "\t" gets a stable column index.
	if got, want := tbl[0].Text, "TRUE\tFALSE\t=SUM(A2:B2)\t#DIV/0!\n\t\t\t\n结果\t张三\t99\t"; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
	if !strings.Contains(tbl[0].Text, "\n\t\t\t\n") {
		t.Errorf("middle empty row was collapsed: %q", tbl[0].Text)
	}
	// A formula with a cached value uses the value, not the formula text.
	if !strings.Contains(tbl[0].HTML, "<td>99</td>") {
		t.Errorf("cached formula value missing: %s", tbl[0].HTML)
	}
	joined := strings.Join(d.Warnings, "\n")
	for _, want := range []string{"SUM(A2:B2)", "#DIV/0!", "超出范围"} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings missing %q: %v", want, d.Warnings)
		}
	}
	if strings.Contains(joined, "1+2") {
		t.Errorf("formula with cached value must not warn: %v", d.Warnings)
	}
}

func TestParseXlsxRowLimit(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`<worksheet><sheetData>`)
	const rows = maxXlsxRows + 1
	for i := 1; i <= rows; i++ {
		fmt.Fprintf(&sb, `<row r="%d"><c r="A%d"><v>%d</v></c></row>`, i, i, i)
	}
	sb.WriteString(`</sheetData></worksheet>`)
	parts := map[string]string{
		"_rels/.rels":                testRootRels,
		"xl/workbook.xml":            testWorkbook,
		"xl/_rels/workbook.xml.rels": testWorkbookRels,
		"xl/worksheets/sheet1.xml":   sb.String(),
		"xl/worksheets/odd-name.xml": `<worksheet><sheetData/></worksheet>`,
	}
	d, err := ParseXlsx(writeXlsxZip(t, parts))
	if err != nil {
		t.Fatalf("ParseXlsx: %v", err)
	}
	tbl := xlsxTableBlocks(d)
	if len(tbl) != 1 {
		t.Fatalf("table blocks = %d, want 1", len(tbl))
	}
	if tbl[0].Meta["rows"] != fmt.Sprint(maxXlsxRows) {
		t.Errorf("rows meta = %s, want %d", tbl[0].Meta["rows"], maxXlsxRows)
	}
	if n := strings.Count(tbl[0].Text, "\n"); n != maxXlsxRows-1 {
		t.Errorf("text lines = %d, want %d", n+1, maxXlsxRows)
	}
	joined := strings.Join(d.Warnings, "\n")
	if !strings.Contains(joined, fmt.Sprint(rows)) || !strings.Contains(joined, "行上限") {
		t.Errorf("truncation not reported: %v", d.Warnings)
	}
}

func TestParseXlsxErrors(t *testing.T) {
	dir := t.TempDir()
	notZip := filepath.Join(dir, "bad.xlsx")
	if err := os.WriteFile(notZip, []byte("not a zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseXlsx(notZip); err == nil {
		t.Error("a non-zip file must be an error, not an empty document")
	}

	// A zip that is not a workbook: no xl/workbook.xml at all.
	p := writeXlsxZip(t, map[string]string{"word/document.xml": "<w/>"})
	if _, err := ParseXlsx(p); err == nil {
		t.Error("a zip without a workbook part must be an error")
	}

	if _, err := ParseXlsx(filepath.Join(dir, "missing.xlsx")); err == nil {
		t.Error("a missing file must be an error")
	}
}
