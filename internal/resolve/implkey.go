// Why: impl declarations with different interface arguments need separate
// item and method keys before the checker judges coherence.
// What: implIfaceText, the interface spelling in an impl key.
// How: keep the head spelling, normalize the names in each argument through
// its syntax tree, and retain the significant tokens of its type or value.

package resolve

import (
	"sort"
	"strconv"
	"strings"

	"mk/internal/ast"
	"mk/internal/types"
)

func (m *Module) implIfaceText(fs *fileState, t ast.Type, tps *ast.TypeParams) string {
	if p, ok := t.(*ast.ParenType); ok {
		return m.implIfaceText(fs, p.Type, tps)
	}
	head := m.headText(fs, t, tps)
	p, ok := t.(*ast.PathType)
	if !ok || p.Args == nil {
		return head
	}
	var b strings.Builder
	b.WriteString(head)
	b.WriteByte('[')
	for i, arg := range p.Args.Args {
		if i > 0 {
			b.WriteString(", ")
		}
		m.writeImplArg(&b, fs, arg, tps)
	}
	b.WriteByte(']')
	return b.String()
}

type implNameText struct {
	end  uint32
	text string
}

func (m *Module) writeImplArg(b *strings.Builder, fs *fileState, arg ast.TypeOrExpr, tps *ast.TypeParams) {
	if arg == nil || arg.Span().IsEmpty() {
		b.WriteByte('?')
		return
	}
	names := make(map[uint32]implNameText)
	m.implArgNames(fs, arg, tps, names)
	at := arg.Span()
	toks := fs.fi.File.Tokens
	first := sort.Search(len(toks), func(i int) bool { return toks[i].Start >= at.Start })
	text := m.s.cfg.Sources.File(at.File).Contents()
	end := at.Start
	var prev ast.TokenKind
	var last byte
	for _, tok := range toks[first:] {
		if tok.Start >= at.End {
			break
		}
		if tok.Start < end || tok.Kind.IsTrivia() {
			continue
		}
		k, s := tok.Kind, tok.Text(text)
		if n, ok := names[tok.Start]; ok {
			end, k, s = n.end, ast.TokIdent, n.text
		} else if k == ast.TokTerm {
			s = ";"
		}
		if s == "" {
			continue
		}
		if implArgSpace(prev, k, last, s[0]) {
			b.WriteByte(' ')
		}
		b.WriteString(s)
		prev, last = k, s[len(s)-1]
	}
}

// implArgSpace keeps tokens from running together when trivia is dropped.
func implArgSpace(prev, next ast.TokenKind, a, b byte) bool {
	word := func(k ast.TokenKind) bool {
		return k == ast.TokIdent || k == ast.TokUnderscore || k.IsKeyword() || k.IsLiteral()
	}
	const ops = ".&|<>=+-*/%^!:"
	return prev == ast.TokComma || prev == ast.TokMut || word(prev) && word(next) ||
		strings.ContainsRune(ops, rune(a)) && strings.ContainsRune(ops, rune(b)) ||
		a == '.' && next.IsLiteral() || prev.IsLiteral() && b == '.'
}

// implArgNames recurses through both readings of a bracket argument.
// Field and parameter labels and flow paths are not type or const names.
func (m *Module) implArgNames(fs *fileState, n ast.Node, tps *ast.TypeParams, out map[uint32]implNameText) {
	if n == nil {
		return
	}
	walk := func(child ast.Node) { m.implArgNames(fs, child, tps, out) }
	var path []*ast.Ident
	switch n := n.(type) {
	case *ast.Ident:
		path = []*ast.Ident{n}
	case *ast.Path:
		path = n.Names
	case *ast.FieldExpr:
		path = implFieldPath(n)
		if len(path) == 0 {
			walk(n.X)
		}
	case *ast.Field:
		walk(n.Type)
	case *ast.RecField:
		if n.Value == nil && n.Name != nil {
			walk(n.Name)
			return
		}
		walk(n.Value)
	case *ast.FnParam:
		walk(n.Type)
	case ast.Flow:
	case *ast.Arg:
		walk(n.Value)
	default:
		ast.EachChild(n, walk)
	}
	if len(path) > 0 && path[0] != nil && !path[0].Span().IsEmpty() {
		s, last := m.implPathText(fs, path, tps)
		out[path[0].Span().Start] = implNameText{end: path[last].Span().End, text: s}
	}
}

func implFieldPath(x ast.Expr) []*ast.Ident {
	switch x := x.(type) {
	case *ast.Ident:
		return []*ast.Ident{x}
	case *ast.FieldExpr:
		if path := implFieldPath(x.X); len(path) > 0 && x.Name != nil {
			return append(path, x.Name)
		}
	}
	return nil
}

// implPathText spells the name prefix and returns the last segment it
// consumed. Any field steps after an item key are written as tokens.
func (m *Module) implPathText(fs *fileState, path []*ast.Ident, tps *ast.TypeParams) (string, int) {
	first := path[0]
	o := fs.origins[first.Span().Start]
	if o.Kind == NamePinnedItem && o.Item != types.NoItem {
		return m.s.cfg.Items.Get(o.Item).Key.String(), 0
	}
	last := 0
	if len(path) > 1 && path[1] != nil && !path[1].Span().IsEmpty() {
		last = 1
		if o.Kind == NamePinnedModule {
			if rec := m.recordOf(o.Module); rec != nil {
				if id, ok := rec.names.Get(path[1].Name); ok {
					return m.s.cfg.Items.Get(id).Key.String(), last
				}
			}
		}
	}
	if tps != nil {
		i := 0
		for _, p := range tps.Params {
			if p == nil || p.Name == nil {
				continue
			}
			if p.Name.Name == first.Name {
				return "$" + strconv.Itoa(i), 0
			}
			i++
		}
	}
	if last == 0 && o.Kind == NameLiteral {
		if id, ok := m.preludeName(first.Name); ok {
			return m.s.cfg.Items.Get(id).Key.String(), 0
		}
		return m.str(first.Name), 0
	}
	p := &ast.PathType{Path: &ast.Path{Names: path[:last+1]}}
	return m.headText(fs, p, tps), last
}
