package officedoc

import (
	"archive/zip"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"path"
	"strconv"
	"strings"
)

const (
	// Excel permits ~1M rows. A sheet that big is a data dump, not a document;
	// rendering it would cost memory and produce output nobody reads. 5000 rows
	// keeps the result useful and the cost bounded — and the cut is reported.
	maxXlsxRows = 5000
	// Columns need a cap for the same reason, and more urgently: one stray cell
	// in the far right column would otherwise stretch every row to 16384 <td>s.
	maxXlsxCols = 256

	// Individual parts are XML text. The limit is a guard against a zip bomb,
	// not a real-world size.
	maxXlsxPart = 64 << 20
)

// ParseXlsx reads an .xlsx/.xlsm into a Document: one level-1 heading per sheet
// followed by that sheet's table. Sheets are separate blocks because in
// practice a workbook holds several unrelated tables, not sections of one text.
func ParseXlsx(name string) (*Document, error) {
	zr, err := zip.OpenReader(name)
	if err != nil {
		return nil, fmt.Errorf("officedoc: open %q: %w", name, err)
	}
	defer zr.Close()

	parts := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		// OOXML paths are conventionally lowercase, but a repackaging tool that
		// re-cases an entry must not turn into a parse failure.
		parts[strings.ToLower(f.Name)] = f
	}

	doc := &Document{Format: "xlsx"}
	warnf := func(format string, args ...any) {
		doc.Warnings = append(doc.Warnings, "xlsx: "+fmt.Sprintf(format, args...))
	}

	wbPath := findWorkbookPath(parts, warnf)
	wbData, err := readPart(parts, wbPath)
	if err != nil {
		return nil, fmt.Errorf("officedoc: xlsx: read %s: %w", wbPath, err)
	}
	var wb xlsxWorkbook
	if err := xml.Unmarshal(wbData, &wb); err != nil {
		return nil, fmt.Errorf("officedoc: xlsx: parse %s: %w", wbPath, err)
	}
	baseDir := path.Dir(wbPath)

	// Sheet locations come from the relationship file, never from a guessed
	// name: producers are free to call the parts anything.
	rels := xlsxRels{}
	relsPath := path.Join(baseDir, "_rels", path.Base(wbPath)+".rels")
	haveRels := false
	if data, err := readPart(parts, relsPath); err != nil {
		warnf("缺少 %s，无法把工作表 id 映射到文件，所有工作表都会被跳过", relsPath)
	} else if err := xml.Unmarshal(data, &rels); err != nil {
		warnf("解析 %s 失败: %v", relsPath, err)
	} else {
		haveRels = true
	}
	targets := make(map[string]string, len(rels.Rels))
	sharedPath := ""
	for _, r := range rels.Rels {
		if strings.EqualFold(r.Mode, "External") {
			continue
		}
		targets[r.ID] = resolveXlsxTarget(baseDir, r.Target)
		if strings.HasSuffix(strings.ToLower(r.Type), "/sharedstrings") {
			sharedPath = resolveXlsxTarget(baseDir, r.Target)
		}
	}

	var shared []string
	haveShared := false
	if sharedPath == "" {
		sharedPath = path.Join(baseDir, "sharedStrings.xml")
	}
	if data, err := readPart(parts, sharedPath); err == nil {
		var sst xlsxSST
		if err := xml.Unmarshal(data, &sst); err != nil {
			warnf("解析 %s 失败: %v", sharedPath, err)
		} else {
			shared = make([]string, len(sst.Items))
			for i, it := range sst.Items {
				shared[i] = it.text()
			}
			haveShared = true
		}
	}
	if !haveRels {
		warnf("没有可用的 workbook 关系表，共 %d 个工作表无法读取", len(wb.Sheets))
		return doc, nil
	}

	// Number formats live in styles.xml; without them every date cell renders as
	// an integer. Absent or unparsable styles only costs date fidelity.
	stylePath := ""
	for _, r := range rels.Rels {
		if strings.HasSuffix(strings.ToLower(r.Type), "/styles") {
			stylePath = resolveXlsxTarget(baseDir, r.Target)
		}
	}
	if stylePath == "" {
		stylePath = path.Join(baseDir, "styles.xml")
	}
	var dateFormats xlsxDateFormat
	if data, err := readPart(parts, stylePath); err == nil {
		dateFormats = parseXlsxStyles(data)
	}

	for _, sh := range wb.Sheets {
		sheetName := strings.TrimSpace(sh.Name)
		if sheetName == "" {
			sheetName = "Sheet"
		}
		rid := sh.relID()
		target, ok := targets[rid]
		if !ok {
			warnf("工作表 %q 的 r:id=%q 没有对应关系，已跳过", sheetName, rid)
			continue
		}
		data, err := readPart(parts, target)
		if err != nil {
			warnf("工作表 %q 的数据文件 %s 读不到，已跳过: %v", sheetName, target, err)
			continue
		}
		var ws xlsxWorksheet
		if err := xml.Unmarshal(data, &ws); err != nil {
			// One broken sheet must not cost the reader the other sheets.
			warnf("工作表 %q 的 XML 解析失败，已跳过: %v", sheetName, err)
			continue
		}
		emitXlsxSheet(doc, sheetName, &ws, shared, haveShared, dateFormats)
	}
	if len(wb.Sheets) == 0 {
		warnf("workbook 中没有任何工作表")
	}
	return doc, nil
}

// findWorkbookPath reads the package-level relationships instead of assuming
// xl/workbook.xml, so a repackaged file with a different part name still works.
func findWorkbookPath(parts map[string]*zip.File, warnf func(string, ...any)) string {
	const fallback = "xl/workbook.xml"
	data, err := readPart(parts, "_rels/.rels")
	if err != nil {
		warnf("缺少 _rels/.rels，按约定路径 %s 读取", fallback)
		return fallback
	}
	var rels xlsxRels
	if err := xml.Unmarshal(data, &rels); err != nil {
		warnf("解析 _rels/.rels 失败，按约定路径 %s 读取: %v", fallback, err)
		return fallback
	}
	for _, r := range rels.Rels {
		if strings.EqualFold(r.Mode, "External") {
			continue
		}
		if strings.HasSuffix(strings.ToLower(r.Type), "/officedocument") {
			p := resolveXlsxTarget("", r.Target)
			if _, ok := parts[strings.ToLower(p)]; ok {
				return p
			}
		}
	}
	warnf("_rels/.rels 中没有 officeDocument 关系，按约定路径 %s 读取", fallback)
	return fallback
}

// resolveXlsxTarget joins a relationship Target onto the directory of the part
// that owns the relationship. Targets are sometimes absolute (leading "/"),
// which means "from the package root", not "from baseDir".
func resolveXlsxTarget(baseDir, target string) string {
	target = strings.TrimSpace(target)
	if strings.HasPrefix(target, "/") {
		return path.Clean(strings.TrimPrefix(target, "/"))
	}
	return path.Clean(path.Join(baseDir, target))
}

func readPart(parts map[string]*zip.File, name string) ([]byte, error) {
	f, ok := parts[strings.ToLower(name)]
	if !ok {
		return nil, fmt.Errorf("part %q not in archive", name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxXlsxPart+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxXlsxPart {
		return nil, fmt.Errorf("part %q larger than %d bytes", name, maxXlsxPart)
	}
	return data, nil
}

// ---- workbook / relations / shared strings ----

type xlsxWorkbook struct {
	Sheets []xlsxSheetRef `xml:"sheets>sheet"`
}

type xlsxSheetRef struct {
	Name string `xml:"name,attr"`
	// The r:id attribute lives in the relationships namespace. Producers differ
	// in which namespace URI they use, and encoding/xml matches attributes by
	// namespace, so the id is picked out of the unmatched attributes instead of
	// being pinned to one URI.
	Attrs []xml.Attr `xml:",any,attr"`
}

func (s xlsxSheetRef) relID() string {
	for _, a := range s.Attrs {
		if strings.EqualFold(a.Name.Local, "id") {
			return strings.TrimSpace(a.Value)
		}
	}
	return ""
}

type xlsxRel struct {
	ID     string `xml:"Id,attr"`
	Type   string `xml:"Type,attr"`
	Target string `xml:"Target,attr"`
	Mode   string `xml:"TargetMode,attr"`
}

type xlsxRels struct {
	Rels []xlsxRel `xml:"Relationship"`
}

type xlsxSST struct {
	Items []xlsxText `xml:"si"`
}

// xlsxText is a string item that may be split into runs. Phonetic hints
// (<rPh>) also carry <t> elements; they are deliberately not captured because
// they are pronunciation annotations, not the cell's text.
type xlsxText struct {
	T string        `xml:"t"`
	R []xlsxTextRun `xml:"r"`
}

type xlsxTextRun struct {
	T string `xml:"t"`
}

func (t xlsxText) text() string {
	if len(t.R) == 0 {
		return t.T
	}
	var b strings.Builder
	b.WriteString(t.T)
	for _, r := range t.R {
		b.WriteString(r.T)
	}
	return b.String()
}

// ---- worksheet ----

type xlsxWorksheet struct {
	SheetData struct {
		Rows []xlsxRow `xml:"row"`
	} `xml:"sheetData"`
	Merges []xlsxMerge `xml:"mergeCells>mergeCell"`
}

type xlsxRow struct {
	R     string     `xml:"r,attr"`
	Cells []xlsxCell `xml:"c"`
}

type xlsxCell struct {
	R  string       `xml:"r,attr"`
	S  int          `xml:"s,attr"`
	T  string       `xml:"t,attr"`
	V  string       `xml:"v"`
	IS *xlsxText    `xml:"is"`
	F  *xlsxFormula `xml:"f"`
}

type xlsxFormula struct {
	Text string `xml:",chardata"`
	T    string `xml:"t,attr"`
	Si   string `xml:"si,attr"`
}

type xlsxMerge struct {
	Ref string `xml:"ref,attr"`
}

type xlsxSpan struct {
	cols int
	rows int
}

// emitXlsxSheet turns one worksheet into a heading block plus a table block.
func emitXlsxSheet(doc *Document, sheetName string, ws *xlsxWorksheet, shared []string, haveShared bool, dates xlsxDateFormat) {
	warnf := func(format string, args ...any) {
		doc.Warnings = append(doc.Warnings,
			fmt.Sprintf("xlsx: sheet %q: ", sheetName)+fmt.Sprintf(format, args...))
	}
	doc.Blocks = append(doc.Blocks, Block{
		Kind:  "heading",
		Level: 1,
		Text:  sheetName,
		Meta:  map[string]string{"sheet": sheetName},
	})

	// Cells are kept sparse: a sheet whose only value sits at XFD1048576 would
	// otherwise allocate the whole grid.
	cells := map[int]map[int]string{}
	var minRow, minCol, maxRow, maxCol int
	var grow func(row, col int)
	setCell := func(row, col int, v string) {
		if cells[row] == nil {
			cells[row] = map[int]string{}
		}
		cells[row][col] = v
		// Only cells that actually carry something define the table's extent.
		// Excel writes a <c> element for every styled cell, so a column that was
		// formatted and then emptied would otherwise stretch the table to
		// hundreds of blank rows.
		if strings.TrimSpace(v) == "" {
			return
		}
		grow(row, col)
	}
	grow = func(row, col int) {
		if minRow == 0 || row < minRow {
			minRow = row
		}
		if minCol == 0 || col < minCol {
			minCol = col
		}
		if row > maxRow {
			maxRow = row
		}
		if col > maxCol {
			maxCol = col
		}
	}

	sharedMissingWarned := false
	cellText := func(c xlsxCell) string {
		raw := strings.TrimSpace(c.V)
		if raw == "" && c.IS == nil {
			// No cached value. A formula cell still carries meaning: print the
			// formula so the reader sees what was meant, and say that the
			// computed value was never stored.
			if f := c.F; f != nil {
				if txt := strings.TrimSpace(f.Text); txt != "" {
					warnf("公式 %q 没有缓存值，已输出公式本身而不是结果", txt)
					return "=" + txt
				}
				if strings.EqualFold(f.T, "shared") {
					warnf("共享公式（si=%s）没有缓存值，且本条不含公式文本，单元格留空", f.Si)
				}
			}
			return ""
		}
		switch strings.ToLower(strings.TrimSpace(c.T)) {
		case "s":
			if !haveShared {
				if !sharedMissingWarned {
					warnf("单元格引用了共享字符串表，但 sharedStrings.xml 不可用")
					sharedMissingWarned = true
				}
				return ""
			}
			idx, err := strconv.Atoi(raw)
			if err != nil || idx < 0 || idx >= len(shared) {
				warnf("共享字符串索引 %q 超出范围（共 %d 条）", raw, len(shared))
				return ""
			}
			return shared[idx]
		case "inlinestr":
			if c.IS != nil {
				return c.IS.text()
			}
			return raw
		case "b":
			switch strings.ToLower(raw) {
			case "1", "true":
				return "TRUE"
			case "0", "false":
				return "FALSE"
			case "":
				return ""
			}
			warnf("布尔单元格值 %q 无法识别，原样输出", raw)
			return raw
		case "e":
			if raw != "" {
				warnf("单元格是错误值 %q", raw)
			}
			return raw
		case "str", "d":
			return raw
		}
		// A styled numeric cell may be a date; the serial alone is meaningless to
		// a reader. Only an explicit date format converts — a count stays a count.
		if c.S >= 0 && c.S < len(dates) && dates[c.S] != "" {
			if f, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil {
				if out, ok := formatXlsxDate(f, dates[c.S]); ok {
					return out
				}
			}
		}
		// No t attribute means a number. The cached <v> is already the decimal
		// text Excel shows; converting through float would lose digits and could
		// turn 42 into "42.0" or 1e21 into "1e+21".
		return raw
	}

	rowIdx := 0
	for _, row := range ws.SheetData.Rows {
		rowIdx++
		r := rowIdx
		if s := strings.TrimSpace(row.R); s != "" {
			if n, err := strconv.Atoi(s); err == nil && n > 0 {
				r = n
			} else {
				warnf("行号 %q 无法解析，按第 %d 行处理", row.R, rowIdx)
			}
		}
		colIdx := 0
		for _, c := range row.Cells {
			colIdx++
			cr, cc := r, colIdx
			if s := strings.TrimSpace(c.R); s != "" {
				if p, ok := parseXlsxCellRef(s); ok {
					cr, cc = p.row, p.col
				} else {
					warnf("单元格坐标 %q 无法解析，按第 %d 行第 %d 列处理", c.R, r, colIdx)
				}
			}
			setCell(cr, cc, cellText(c))
		}
	}

	covered := map[int]map[int]bool{}
	spans := map[int]map[int]xlsxSpan{}
	for _, m := range ws.Merges {
		parts := strings.SplitN(strings.TrimSpace(m.Ref), ":", 2)
		if len(parts) != 2 {
			warnf("合并单元格区域 %q 无法解析", m.Ref)
			continue
		}
		a, okA := parseXlsxCellRef(strings.TrimSpace(parts[0]))
		b, okB := parseXlsxCellRef(strings.TrimSpace(parts[1]))
		if !okA || !okB {
			warnf("合并单元格区域 %q 无法解析", m.Ref)
			continue
		}
		r1, r2 := a.row, b.row
		if r1 > r2 {
			r1, r2 = r2, r1
		}
		c1, c2 := a.col, b.col
		if c1 > c2 {
			c1, c2 = c2, c1
		}
		if r1 == r2 && c1 == c2 {
			continue
		}
		// A merge rectangle is attacker-controlled (one attribute can claim the
		// whole grid), so clamp it to the table window before expanding: an
		// unclamped A1:XFD1048576 would iterate 16 billion cells.
		if r2 > r1+maxXlsxRows-1 {
			r2 = r1 + maxXlsxRows - 1
		}
		if c2 > c1+maxXlsxCols-1 {
			c2 = c1 + maxXlsxCols - 1
		}
		// The anchor must exist even when it holds no text: an empty merged
		// header still occupies its columns, and dropping it shifts every
		// following cell one column to the left.
		setCell(r1, c1, cells[r1][c1])
		if spans[r1] == nil {
			spans[r1] = map[int]xlsxSpan{}
		}
		spans[r1][c1] = xlsxSpan{cols: c2 - c1 + 1, rows: r2 - r1 + 1}
		grow(r1, c1)
		grow(r2, c2)
		for r := r1; r <= r2; r++ {
			for c := c1; c <= c2; c++ {
				if r == r1 && c == c1 {
					continue
				}
				if v, ok := cells[r][c]; ok && strings.TrimSpace(v) != "" {
					warnf("合并区域 %s 覆盖了有内容的单元格 %s，该内容未输出",
						m.Ref, xlsxCellName(r, c))
				}
				if covered[r] == nil {
					covered[r] = map[int]bool{}
				}
				covered[r][c] = true
			}
		}
	}

	if minRow == 0 {
		warnf("工作表没有任何有内容的单元格")
		return
	}

	lastRow, lastCol := maxRow, maxCol
	if n := maxRow - minRow + 1; n > maxXlsxRows {
		lastRow = minRow + maxXlsxRows - 1
		warnf("工作表共 %d 行，超过 %d 行上限，只输出前 %d 行", n, maxXlsxRows, maxXlsxRows)
	}
	if n := maxCol - minCol + 1; n > maxXlsxCols {
		lastCol = minCol + maxXlsxCols - 1
		warnf("工作表共 %d 列，超过 %d 列上限，只输出前 %d 列", n, maxXlsxCols, maxXlsxCols)
	}

	width := lastCol - minCol + 1
	var text strings.Builder
	var markup strings.Builder
	markup.WriteString("<table>\n")
	for r := minRow; r <= lastRow; r++ {
		rowText := make([]string, 0, width)
		markup.WriteString("<tr>")
		for c := minCol; c <= lastCol; c++ {
			if covered[r][c] {
				// Emitting a placeholder keeps the tab-separated fallback
				// aligned with the columns either side.
				rowText = append(rowText, "")
				continue
			}
			v := cells[r][c]
			rowText = append(rowText, cleanXlsxCellText(v))
			colspan, rowspan := 1, 1
			if sp, ok := spans[r][c]; ok {
				if sp.cols < lastCol-c+1 {
					colspan = sp.cols
				} else {
					colspan = lastCol - c + 1
				}
				if sp.rows < lastRow-r+1 {
					rowspan = sp.rows
				} else {
					rowspan = lastRow - r + 1
				}
			}
			markup.WriteString("<td")
			if colspan > 1 {
				fmt.Fprintf(&markup, " colspan=\"%d\"", colspan)
			}
			if rowspan > 1 {
				fmt.Fprintf(&markup, " rowspan=\"%d\"", rowspan)
			}
			markup.WriteString(">")
			markup.WriteString(html.EscapeString(v))
			markup.WriteString("</td>")
		}
		markup.WriteString("</tr>\n")
		// Keep the trailing tabs: a consumer that splits on "\t" needs every row
		// to have the same column count, or a rowspan makes columns shift left.
		text.WriteString(strings.Join(rowText, "\t"))
		text.WriteString("\n")
	}
	markup.WriteString("</table>")

	doc.Blocks = append(doc.Blocks, Block{
		Kind: "table",
		Text: strings.TrimRight(text.String(), "\n"),
		HTML: markup.String(),
		Meta: map[string]string{
			"sheet": sheetName,
			"rows":  strconv.Itoa(lastRow - minRow + 1),
			"cols":  strconv.Itoa(width),
		},
	})
}

// cleanXlsxCellText keeps the tab/newline separated Text fallback unambiguous:
// a newline inside a cell would otherwise read as a row break.
func cleanXlsxCellText(v string) string {
	if !strings.ContainsAny(v, "\r\n") {
		return v
	}
	v = strings.ReplaceAll(v, "\r\n", " ")
	v = strings.ReplaceAll(v, "\n", " ")
	return strings.ReplaceAll(v, "\r", " ")
}

type xlsxCellPos struct {
	row int
	col int
}

// parseXlsxCellRef turns a coordinate like "B3" into 1-based row/column.
func parseXlsxCellRef(ref string) (xlsxCellPos, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return xlsxCellPos{}, false
	}
	col := 0
	i := 0
	for i < len(ref) {
		ch := ref[i]
		switch {
		case ch >= 'A' && ch <= 'Z':
			col = col*26 + int(ch-'A') + 1
		case ch >= 'a' && ch <= 'z':
			col = col*26 + int(ch-'a') + 1
		default:
			goto digits
		}
		i++
	}
digits:
	if i == 0 || i >= len(ref) {
		return xlsxCellPos{}, false
	}
	row, err := strconv.Atoi(ref[i:])
	if err != nil || row <= 0 || col <= 0 {
		return xlsxCellPos{}, false
	}
	return xlsxCellPos{row: row, col: col}, true
}

func xlsxColName(col int) string {
	if col < 1 {
		return "?"
	}
	var out []byte
	for col > 0 {
		col--
		out = append([]byte{byte('A' + col%26)}, out...)
		col /= 26
	}
	return string(out)
}

func xlsxCellName(row, col int) string {
	return xlsxColName(col) + strconv.Itoa(row)
}
