package xlsx

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ceymard/swl-go/internal/coll"
	"github.com/ceymard/swl-go/internal/errs"
	"github.com/ceymard/swl-go/internal/handlers"
)

// Source reads Excel (.xlsx/.xlsb/.xlsm) and ODS spreadsheets.
type Source struct{}

func (Source) Source(ctx context.Context, cfg handlers.Config, raw any) (coll.Stream, error) {
	opts := raw.(SrcOpts)
	if opts.File == "" {
		return nil, errs.New("xlsx source requires a file path")
	}

	wb, err := openWorkbook(opts.File)
	if err != nil {
		return nil, err
	}

	specs, err := wb.sheetSpecs(opts)
	if err != nil {
		wb.Close()
		return nil, err
	}

	return func(yield func(coll.Collection, error) bool) {
		defer wb.Close()
		for _, spec := range specs {
			if skipSheet(spec) {
				continue
			}
			if err := ctx.Err(); err != nil {
				yield(coll.Collection{}, err)
				return
			}

			rows, cs, err := wb.readSheet(spec)
			if err != nil {
				yield(coll.Collection{}, err)
				return
			}
			emitName := collectionName(spec)
			if len(rows) == 0 {
				if cfg.Messages != nil {
					cfg.Log(2, fmt.Sprintf("%s was empty, nothing emitted", emitName))
				}
				continue
			}
			c := coll.Collection{
				Name:    emitName,
				Columns: cs,
				Rows:    coll.SliceRowBatches(rows),
			}
			if !yield(c, nil) {
				return
			}
		}
	}, nil
}

func resolveSheetSpecs(names []string, opts SrcOpts) []SheetSpec {
	if len(opts.Sheets) > 0 {
		out := make([]SheetSpec, len(opts.Sheets))
		copy(out, opts.Sheets)
		return out
	}
	out := make([]SheetSpec, 0, len(names))
	for _, name := range names {
		out = append(out, SheetSpec{
			Name:         name,
			Rename:       name,
			IgnoreErrors: opts.IgnoreErrors,
			Include:      opts.Include,
		})
	}
	return out
}

func collectionName(spec SheetSpec) string {
	if spec.Rename != "" {
		return spec.Rename
	}
	return spec.Name
}

func skipSheet(spec SheetSpec) bool {
	return strings.HasPrefix(collectionName(spec), "_")
}

func readHeaders(row []string, include bool) []string {
	var headers []string
	for _, h := range row {
		if h == "" {
			break
		}
		if strings.HasPrefix(h, "_") {
			continue
		}
		if !include && strings.HasPrefix(h, ".") {
			continue
		}
		headers = append(headers, h)
	}
	return headers
}

func headerIndexes(headerRow []string, headers []string, include bool) []int {
	indexes := make([]int, 0, len(headers))
	for i, h := range headerRow {
		if h == "" {
			break
		}
		if strings.HasPrefix(h, "_") {
			continue
		}
		if !include && strings.HasPrefix(h, ".") {
			continue
		}
		for _, want := range headers {
			if want == h {
				indexes = append(indexes, i)
				break
			}
		}
	}
	return indexes
}

func rowsFromTable(table [][]string, spec SheetSpec, colName func(int) string) ([]coll.Row, *coll.ColumnSet, error) {
	if len(table) == 0 {
		return nil, nil, nil
	}
	headers := readHeaders(table[0], spec.Include)
	if len(headers) == 0 {
		return nil, nil, nil
	}
	indexes := headerIndexes(table[0], headers, spec.Include)
	cs := coll.NewColumnSet()
	for _, h := range headers {
		cs.Index(h)
	}

	var out []coll.Row
	for line := 1; line < len(table); line++ {
		rowNum := line + 1
		values := table[line]
		row, found, err := buildRow(values, indexes, headers, spec, rowNum, colName)
		if err != nil {
			return nil, nil, err
		}
		if found {
			out = append(out, row)
		}
	}
	return out, cs, nil
}

// buildRow's cell at position j lands at row[j], which is also headers[j]'s
// ColumnSet index (cs was assigned in headers order by rowsFromTable).
func buildRow(values []string, indexes []int, headers []string, spec SheetSpec, rowNum int, colName func(int) string) (coll.Row, bool, error) {
	row := make(coll.Row, len(headers))
	found := false
	for j, colIdx := range indexes {
		head := headers[j]
		val := ""
		if colIdx < len(values) {
			val = values[colIdx]
		}
		cell, isErr, errText := classifyCell(val)
		if isErr {
			if spec.IgnoreErrors {
				cell = nil
			} else {
				ref := colName(colIdx) + itoa(rowNum)
				return nil, false, errs.New("the cell " + ref + " (" + head + ") contained an error: " + errText)
			}
		}
		row[j] = cell
		if !isEmpty(cell) {
			found = true
		}
	}
	return row, found, nil
}

func classifyCell(raw string) (any, bool, string) {
	if raw == "~" {
		return nil, false, ""
	}
	if strings.HasPrefix(raw, "#") {
		return raw, true, raw
	}
	return parseScalar(raw), false, ""
}

// parseScalar turns a cell's text into a bool, int64 or float64 only when the
// text is exactly how that number would be written back: "00123", " 42 ",
// "+33", "1.50" or a 20-digit identifier stay strings, because converting them
// would silently change the data. Numbers Excel itself stores always have this
// canonical spelling; a number formatted to show leading zeros is stored as the
// plain number, so those zeros are not in the file to recover.
func parseScalar(s string) any {
	if s == "" {
		return nil
	}
	switch strings.ToUpper(s) {
	case "TRUE":
		return true
	case "FALSE":
		return false
	}
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		if strconv.FormatInt(i, 10) == s {
			return i
		}
		return s
	}
	if canonicalFloat(s) {
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f
		}
	}
	return s
}

// canonicalFloat reports whether s is a plain decimal (optionally with an
// exponent) as a spreadsheet writes it: no spaces, no leading '+' or zeros,
// no trailing zero in the fraction, and few enough digits for a float64.
func canonicalFloat(s string) bool {
	mant, exp := s, ""
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		mant, exp = s[:i], s[i+1:]
		exp = strings.TrimLeft(exp, "+-")
		if exp == "" || strings.Trim(exp, "0123456789") != "" {
			return false
		}
	}
	mant = strings.TrimPrefix(mant, "-")
	intPart, frac, hasDot := strings.Cut(mant, ".")
	if intPart == "" || strings.Trim(intPart, "0123456789") != "" {
		return false
	}
	if len(intPart) > 1 && intPart[0] == '0' {
		return false
	}
	if hasDot {
		if frac == "" || strings.Trim(frac, "0123456789") != "" || frac[len(frac)-1] == '0' {
			return false
		}
	}
	// Excel stores at most 17 significant digits.
	digits := strings.TrimLeft(intPart+frac, "0")
	return len(digits) <= 17
}

func isEmpty(v any) bool {
	if v == nil {
		return true
	}
	if s, ok := v.(string); ok && s == "" {
		return true
	}
	return false
}

func openWorkbook(path string) (sheetReader, error) {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".ods":
		return openODS(path)
	case ".xlsb":
		return openXLSB(path)
	case ".xls":
		return nil, errs.New("legacy .xls (BIFF) is not supported; use .xlsx or .xlsb")
	default:
		return openExcelize(path)
	}
}

type sheetReader interface {
	Close() error
	sheetSpecs(opts SrcOpts) ([]SheetSpec, error)
	readSheet(spec SheetSpec) ([]coll.Row, *coll.ColumnSet, error)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func columnName(col int) string {
	const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	name := ""
	for col >= 0 {
		name = string(letters[col%26]) + name
		col = col/26 - 1
	}
	return name
}
