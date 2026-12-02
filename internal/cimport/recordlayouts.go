// Why: Clang lays a record out once and keeps that layout. Asked at the
// record's closing brace (`-fdump-record-layouts-complete`), it lays the
// record out before an attribute written after the brace applies
// (`struct T { int a; } __attribute__((aligned(16)));`), and every later
// use, sizeof and the records that hold it included, gets that wrong
// layout. Asked once the whole unit is read, it gives the layout C code
// sees.
// What: recordLayouts, the layout of every complete record of the unit
// (and of every typedef an aligned attribute is written on,
// typedefalign.go) from one Clang run over the unit and a trailer, filed by
// dump key; layoutTrailer, that trailer.
// How: the trailer takes the size of each record through a C expression
// of its type: `struct S` for a named record, a typedef or a variable of
// it for an unnamed one, and a member of its parent, through pointers and
// arrays, for an unnamed record inside another. It first #undefs every
// name it spells, so no macro of the unit rewrites it. Clang's
// `-fdump-record-layouts` prints each layout as it computes it. A trailer
// line Clang rejects leaves its record with no layout, so only a pointer
// to it binds; an error anywhere else fails the translation. Clang prints
// an unnamed record a typedef names under the typedef's name, so that
// layout is also filed under the record's own key.

package cimport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"mk/internal/toolchain"
)

// layoutPrefix begins the names the layout trailer declares.
const layoutPrefix = "__mk_l_"

// recordLayouts runs Clang over the unit text tu followed by the layout
// trailer of u, in workDir with the base arguments, and returns every
// layout it prints, filed by dump key, and the size and alignment of each
// typedef an aligned attribute is written on, filed as "typedef <name>".
func recordLayouts(ctx context.Context, cl Clang, base []string, workDir, tu string, u *unit) (map[string]*recLayout, error) {
	head := strings.Count(tu, "\n")
	if err := os.WriteFile(filepath.Join(workDir, "layout.c"), []byte(tu+layoutTrailer(u)), 0o644); err != nil {
		return nil, err
	}
	args := append(append([]string{}, base...), "-fsyntax-only", "-Xclang", "-fdump-record-layouts", "layout.c")
	dump, stderr, err := cl.RunClang(ctx, args, workDir)
	if err != nil {
		var te *toolchain.ToolError
		_, other := failedLines(string(stderr), "layout.c", head+1)
		if !errors.As(err, &te) || !te.Started() || te.Cancelled || other != "" {
			return nil, clangError("the C import's record layouts did not compile", args, stderr, err)
		}
	}
	lay := parseLayouts(string(dump))
	typedefLayouts(u, lay)
	aliasTypedefLayouts(u, lay)
	return lay, nil
}

// layoutTrailer is C text that, after the unit, makes Clang lay out every
// complete record of u: one `typedef char __mk_l_<n>[sizeof(...) + 1];`
// line per record reached, each after the #undef lines of the names it
// spells; then the probe of each typedef an aligned attribute is written
// on (typedefalign.go).
func layoutTrailer(u *unit) string {
	lt := &trailer{undef: map[string]bool{}, seen: map[*decl]bool{}}
	unnamed := map[string]*decl{}
	for _, d := range u.decls {
		if d.kind != dRecord || !d.complete {
			continue
		}
		if d.name == "" {
			unnamed[d.dumpKey] = d
			continue
		}
		kw := "struct "
		if d.union {
			kw = "union "
		}
		lt.visit(d, "(*("+kw+d.name+" *)0)", d.name)
	}
	// of is the unnamed record the type t ends in, through pointers and
	// arrays: the one the typedef declares, or the one t spells.
	of := func(owned string, t *ctype) *decl {
		if r := u.byID[owned]; r != nil && r.kind == dRecord && r.name == "" {
			return r
		}
		if a := anonOf(t); a != "" {
			return unnamed["anon:"+normPath(a)]
		}
		return nil
	}
	for _, d := range u.decls {
		switch d.kind {
		case dTypedef:
			if r := of(d.owned, d.under); r != nil {
				e, _ := reach("(*("+d.name+" *)0)", d.under)
				lt.visit(r, e, d.name)
			}
		case dVar:
			if r := of("", d.vt); r != nil {
				e, _ := reach("("+d.name+")", d.vt)
				lt.visit(r, e, d.name)
			}
		}
	}
	lt.typedefs(u)
	return lt.b.String()
}

// trailer builds the layout trailer.
type trailer struct {
	b     strings.Builder
	undef map[string]bool
	seen  map[*decl]bool
	n     int
}

// visit adds a line taking the size of record d through the lvalue obj,
// after #undef lines for the names obj spells that no line before it
// spelled, then reaches the unnamed records d's members hold.
func (lt *trailer) visit(d *decl, obj string, names ...string) {
	if d == nil || !d.complete || lt.seen[d] {
		return
	}
	lt.seen[d] = true
	for _, n := range names {
		if !lt.undef[n] {
			lt.undef[n] = true
			lt.b.WriteString("#undef " + n + "\n")
		}
	}
	lt.b.WriteString("typedef char " + layoutPrefix + strconv.Itoa(lt.n) + "[sizeof(" + obj + ") + 1];\n")
	lt.n++
	lt.members(d, obj)
}

// members visits the unnamed records d's members reach. An anonymous
// member's record is laid out with d's, and its members are d's in C.
func (lt *trailer) members(d *decl, obj string) {
	for i := range d.fields {
		f := &d.fields[i]
		a := f.anon
		if a == nil || a.name != "" || !a.complete || lt.seen[a] {
			continue
		}
		if f.name == "" {
			lt.seen[a] = true
			lt.members(a, obj)
			continue
		}
		e, _ := reach("("+obj+")."+f.name, f.t)
		lt.visit(a, e, f.name)
	}
}

// reach is the lvalue of the type t ends in, from the lvalue e of t: one
// dereference per pointer and one first element per array.
func reach(e string, t *ctype) (string, *ctype) {
	for t != nil {
		switch t.kind {
		case tPointer:
			e = "(*" + e + ")"
		case tArray:
			e = "(" + e + ")[0]"
		default:
			return e, t
		}
		t = t.elem
	}
	return e, nil
}

// aliasTypedefLayouts files the layout Clang printed under a typedef's
// name (an unnamed record the typedef names) under the record's own dump
// key too, when that key has none.
func aliasTypedefLayouts(u *unit, lay map[string]*recLayout) {
	for _, d := range u.decls {
		if d.kind != dTypedef {
			continue
		}
		_, t := reach("", d.under)
		if t == nil || t.kind != tRecord {
			continue
		}
		r := u.byID[d.owned]
		if r == nil && t.name != "" {
			kw := "struct "
			if t.union {
				kw = "union "
			}
			r = u.tags[kw+t.name]
		}
		if r == nil || r.kind != dRecord || r.name != "" || r.dumpKey == "" || lay[r.dumpKey] != nil {
			continue
		}
		for _, n := range []string{d.name, t.name} {
			if l := lay[n]; n != "" && l != nil {
				lay[r.dumpKey] = l
				break
			}
		}
	}
}
