package quality

import (
	"bytes"
	"encoding/csv"
	"io"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
)

// projectMatrixColumns narrows Header and each row to the listed columns (order preserved).
// Empty or all-blank columns means no projection.
func projectMatrixColumns(res *MatrixGetResult, columns []string) error {
	var normalized []string
	seen := make(map[string]struct{})
	for _, c := range columns {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if _, ok := seen[c]; ok {
			return errfmt.Errorf("duplicate column %q in --field", c)
		}
		seen[c] = struct{}{}
		normalized = append(normalized, c)
	}
	if len(normalized) == 0 {
		return nil
	}
	headerSet := make(map[string]struct{}, len(res.Header))
	for _, h := range res.Header {
		headerSet[h] = struct{}{}
	}
	for _, c := range normalized {
		if _, ok := headerSet[c]; !ok {
			return errfmt.Errorf("unknown column %q (not in CSV header)", c)
		}
	}
	res.Header = append([]string(nil), normalized...)
	for i := range res.Rows {
		row := res.Rows[i]
		newRow := make(map[string]string, len(normalized))
		for _, c := range normalized {
			newRow[c] = row[c]
		}
		res.Rows[i] = newRow
	}
	return nil
}

// MatrixGetResult is machine output for zqk matrix get.
type MatrixGetResult struct {
	MatrixName       string              `json:"matrix_name" yaml:"matrix_name"`
	CSVPath          string              `json:"csv_path" yaml:"csv_path"`
	ProfilePath      string              `json:"profile_path" yaml:"profile_path"`
	SessionRefColumn string              `json:"session_ref_column,omitempty" yaml:"session_ref_column,omitempty"`
	Header           []string            `json:"header" yaml:"header"`
	Rows             []map[string]string `json:"rows" yaml:"rows"`
	RowCount         int                 `json:"row_count" yaml:"row_count"`
}

// FormatMatrixGetResultCSV renders the filtered row set as RFC 4180 CSV (header + data rows).
func FormatMatrixGetResultCSV(res *MatrixGetResult) ([]byte, error) {
	if res == nil {
		return nil, errfmt.Errorf("matrix get result is nil")
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write(res.Header); err != nil {
		return nil, err
	}
	for _, row := range res.Rows {
		rec := make([]string, len(res.Header))
		for i, col := range res.Header {
			rec[i] = row[col]
		}
		if err := w.Write(rec); err != nil {
			return nil, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	return out, nil
}

type matrixQueryFilter struct {
	filePathIdx int
	globPat     string
	goOnly      bool
	cvs         string
	refCol      string
	refIdx      int
	filters     map[string]string
}

func newMatrixQueryFilter(colIdx map[string]int, filters map[string]string, globPattern string, goOnly bool, cvsID string, sessionRefCol string) (*matrixQueryFilter, error) {
	filePathIdx := -1
	if i, ok := colIdx[objects.FieldKeyFilePath]; ok {
		filePathIdx = i
	}
	if goOnly && filePathIdx < 0 {
		return nil, errfmt.Errorf("csv has no file_path column; cannot use --go-only")
	}

	globPat := strings.TrimSpace(globPattern)
	if globPat != "" && filePathIdx < 0 {
		return nil, errfmt.Errorf("csv has no file_path column; cannot use --glob")
	}
	cvs := strings.TrimSpace(cvsID)
	refCol := strings.TrimSpace(sessionRefCol)
	if cvs != "" && refCol == "" {
		return nil, errfmt.Errorf("--cvs-id requires a session ref column (configure session_ref_column for this matrix in matrix_registry.yaml)")
	}
	var refIdx int
	if cvs != "" {
		var ok bool
		refIdx, ok = colIdx[refCol]
		if !ok {
			return nil, errfmt.Errorf("csv has no column %q for --cvs-id", refCol)
		}
	}
	return &matrixQueryFilter{
		filePathIdx: filePathIdx,
		globPat:     globPat,
		goOnly:      goOnly,
		cvs:         cvs,
		refCol:      refCol,
		refIdx:      refIdx,
		filters:     filters,
	}, nil
}

func (f *matrixQueryFilter) matches(rec []string, row map[string]string) bool {
	if f.goOnly && f.filePathIdx >= 0 {
		fp := row[objects.FieldKeyFilePath]
		if !strings.HasSuffix(strings.ToLower(fp), ".go") {
			return false
		}
	}
	if f.globPat != "" && f.filePathIdx >= 0 {
		fp := filepath.ToSlash(row[objects.FieldKeyFilePath])
		ok, err := filepath.Match(f.globPat, fp)
		if err != nil || !ok {
			return false
		}
	}
	if f.cvs != "" {
		if f.refIdx >= len(rec) || strings.TrimSpace(rec[f.refIdx]) != f.cvs {
			return false
		}
	}
	for col, want := range f.filters {
		got, ok := row[strings.TrimSpace(col)]
		if !ok || got != strings.TrimSpace(want) {
			return false
		}
	}
	return true
}

func csvRecordToRow(header, rec []string) map[string]string {
	row := make(map[string]string, len(header))
	for i, name := range header {
		if i < len(rec) {
			row[name] = strings.TrimSpace(rec[i])
		} else {
			row[name] = ""
		}
	}
	return row
}

// QueryMatrixCSV loads the CSV and returns rows matching filters.
// filters: AND of exact column=value (after trim). Empty map applies no column filters.
// globPattern: if non-empty, applies filepath.Match to file_path column when present.
// goOnly: if true and file_path column exists, keep only rows ending in .go.
// cvsID: if non-empty, sessionRefCol must be set and rows must match that column exactly.
// limit: if > 0, stop after this many matching rows.
// columns: if non-empty (after trim), output only those CSV columns in that order; filters still apply to full row data.
func QueryMatrixCSV(csvPath, profilePath, matrixName string, filters map[string]string, globPattern string, goOnly bool, cvsID string, sessionRefCol string, limit int, columns []string) (*MatrixGetResult, error) {
	cr, err := openMatrixCSV(csvPath)
	if err != nil {
		return nil, err
	}
	defer cr.Close()

	qf, err := newMatrixQueryFilter(cr.colIdx, filters, globPattern, goOnly, cvsID, sessionRefCol)
	if err != nil {
		return nil, err
	}

	var out []map[string]string
	for {
		rec, err := cr.reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		for len(rec) < len(cr.header) {
			rec = append(rec, "")
		}
		row := csvRecordToRow(cr.header, rec)
		if !qf.matches(rec, row) {
			continue
		}
		out = append(out, row)
		if limit > 0 && len(out) >= limit {
			break
		}
	}

	res := &MatrixGetResult{
		MatrixName:       matrixName,
		CSVPath:          filepath.Clean(csvPath),
		ProfilePath:      filepath.Clean(profilePath),
		SessionRefColumn: qf.refCol,
		Header:           cr.header,
		Rows:             out,
		RowCount:         len(out),
	}
	if err := projectMatrixColumns(res, columns); err != nil {
		return nil, err
	}
	return res, nil
}
