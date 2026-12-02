// Why: LLVM's dev objects carry line tables (a debugger, a profiler and a
// symbolized backtrace map code to source lines through them); the direct
// backend's objects must carry the same rows so neither backend loses them.
//
// What: LineRow, FuncLines, and fnEmit's lineAt, finishLines and linesAt,
// which record a function's rows while its body is lowered.
//
// How: lowering calls lineAt before each statement and terminator with its
// span; the row is the body offset where its code starts and the span's
// line and column. finishLines shifts the rows past the prologue, puts the
// function's declaration line at offset 0 (the prologue and parameter
// homing), keeps the last row of several at one offset and drops a row that
// repeats the one before. As in LLVM's line tables every row takes the file
// of the function's declaration. A spawn thunk has no declaration of its
// own: as codegen's thunk subprogram, its table (linesAt) is declared at the
// spawn that created it, and all its code is on that line. The object
// writers encode the rows (codeview.go, dwarf.go).

package native

import (
	"mk/internal/mir"
	"mk/internal/source"
)

// LineRow maps the code from Off (a byte offset in the function) up to the
// next row's Off to a 1-based source line and column.
type LineRow struct {
	Off  uint32
	Line uint32
	Col  uint32
}

// FuncLines is one function's line table: its readable name, the
// package-relative path of its file, and rows sorted by Off, the first (its
// declaration's line) at 0.
type FuncLines struct {
	Name string
	File string
	Rows []LineRow
}

// lineAt records that the code emitted from here on is span sp's.
func (fe *fnEmit) lineAt(sp mir.SpanID) {
	s := fe.spanOf(sp)
	if !s.File.IsValid() {
		return
	}
	lc := fe.pe.env.LineCol(source.Pos{File: s.File, Off: s.Start})
	fe.rows = append(fe.rows, LineRow{Off: uint32(fe.a.off()), Line: lc.Line, Col: lc.Col})
}

// finishLines is the function's line table once its prologue is prolog
// bytes long, or nil when its body has no source span.
func (fe *fnEmit) finishLines(prolog uint32) *FuncLines {
	if len(fe.b.Spans) == 0 {
		return nil
	}
	return fe.linesAt(fe.b.Spans[0], prolog)
}

// linesAt is the line table of a function declared at decl whose prologue
// is prolog bytes long, or nil when decl has no file.
func (fe *fnEmit) linesAt(decl source.Span, prolog uint32) *FuncLines {
	if !decl.File.IsValid() {
		return nil
	}
	lc := fe.pe.env.LineCol(source.Pos{File: decl.File, Off: decl.Start})
	rows := make([]LineRow, 0, len(fe.rows)+1)
	rows = append(rows, LineRow{Off: 0, Line: lc.Line, Col: lc.Col})
	for _, r := range fe.rows {
		r.Off += prolog
		last := &rows[len(rows)-1]
		switch {
		case r.Off == last.Off:
			*last = r
		case r.Line == last.Line && r.Col == last.Col:
			continue
		default:
			rows = append(rows, r)
		}
		if n := len(rows); n > 1 && rows[n-1].Line == rows[n-2].Line && rows[n-1].Col == rows[n-2].Col {
			rows = rows[:n-1]
		}
	}
	return &FuncLines{
		Name: fe.f.Key,
		File: fe.pe.env.Path(decl.File),
		Rows: rows,
	}
}
