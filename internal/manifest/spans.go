// Why: diagnostics must point to the value as written in pkg.mk.
// What: CollectSpans and the manifest's span and bin source-index helpers.
// How: record literal field paths and retain their indices when sorting bins.

package manifest

import (
	"slices"
	"strconv"
	"strings"

	"mk/internal/ast"
	"mk/internal/source"
)

// CollectSpans records the span of every field path the initializer
// writes out: each named argument of a call (`bins`, `bins[0].root`) and
// each element of an array literal (`unsafe_modules[1]`). A computed
// value has the span of the expression that computes it.
func CollectSpans(e ast.Expr, path string, out map[string]source.Span, in *source.Interner) {
	switch x := e.(type) {
	case *ast.ParenExpr:
		CollectSpans(x.X, path, out, in)
	case *ast.CallExpr:
		for _, a := range x.Args {
			if a == nil || a.Name == nil || a.Value == nil || a.Span().IsEmpty() {
				// An argument the step supplied (an omitted field) has no text:
				// its field's diagnostics go to the call that left it out.
				continue
			}
			p := in.Str(a.Name.Name)
			if path != "" {
				p = path + "." + p
			}
			out[p] = a.Value.Span()
			CollectSpans(a.Value, p, out, in)
		}
	case *ast.ArrayLit:
		for i, el := range x.Elems {
			p := path + "[" + strconv.Itoa(i) + "]"
			out[p] = el.Span()
			CollectSpans(el, p, out, in)
		}
	}
}

// SpanOf is the span of field path p, or of the nearest enclosing path the
// source writes out.
func (m *Manifest) SpanOf(p string) source.Span {
	for {
		if sp, ok := m.Spans[p]; ok {
			return sp
		}
		i := strings.LastIndexAny(p, ".[")
		if i < 0 {
			return m.Span
		}
		p = p[:i]
	}
}

// SortBins puts Bins in name order, keeping BinSrc parallel.
func (m *Manifest) SortBins() {
	order := make([]int, len(m.Bins))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return strings.Compare(m.Bins[a].Name, m.Bins[b].Name) })
	bins, src := make([]Bin, len(order)), make([]int, len(order))
	for k, i := range order {
		bins[k], src[k] = m.Bins[i], m.BinSrc[i]
	}
	m.Bins, m.BinSrc = bins, src
}

// BinField is the field path of Bins[k] in the original value.
func (m *Manifest) BinField(k int) string { return "bins[" + strconv.Itoa(m.BinSrc[k]) + "]" }
