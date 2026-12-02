// Why: a constant variable's value must be the one C gives it, and Clang,
// which compiles the C objects a binding links with, is the authority on
// that; the macro probe already reads Clang's values for macros.
//
// What: initScan, which finds the names file-scope declarations of the
// preprocessed headers initialize; constProbe, which finds a variable's
// probe; and scalarOfLit, which reads a probe's Mk literal back as a value.
//
// How: the names join the macro probe as probe entries of their own (a
// probe line copies the variable, which Clang accepts only for a constant),
// so each value comes from the probe's LLVM IR as a macro's does; the
// emitter takes a scalar constant's literal from its probe.

package cimport

import (
	"math"
	"strconv"
	"strings"
)

// initScan reads preprocessed C text line by line and collects the
// declarators that file-scope declarations initialize, in order: `X` of
// `static const int X = 1;`, also after attributes (`X __attribute__((u))
// = 1`). A declarator in parentheses or with brackets (a function pointer,
// an array) is not collected.
type initScan struct {
	depth int // nesting of ( [ {
	// toks are the current declaration's tokens at depth 0; a bracketed
	// group stands as its opening and closing token alone.
	toks  []string
	names []string
	imps  []int
	seen  map[string]bool
}

// declAttrWords introduce a parenthesized group that may stand between a
// declarator and its initializer.
var declAttrWords = map[string]bool{
	"__attribute__": true, "__attribute": true, "__declspec": true,
	"__asm__": true, "__asm": true, "asm": true,
}

// line scans one line of import imp's preprocessed text (no directive).
func (s *initScan) line(ln string, imp int) {
	for i := 0; i < len(ln); i++ {
		c := ln[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r':
		case c == '"' || c == '\'':
			j := i + 1
			for j < len(ln) && ln[j] != c {
				if ln[j] == '\\' {
					j++
				}
				j++
			}
			i = j
			s.push("\"")
		case c >= '0' && c <= '9' || c == '.' && i+1 < len(ln) && ln[i+1] >= '0' && ln[i+1] <= '9':
			j := i + 1
			for j < len(ln) && (isIdentByte(ln[j]) || ln[j] == '.' ||
				(ln[j] == '+' || ln[j] == '-') && strings.ContainsRune("eEpP", rune(ln[j-1]))) {
				j++
			}
			i = j - 1
			s.push("0")
		case isIdentByte(c) || c == '$':
			j := i + 1
			for j < len(ln) && (isIdentByte(ln[j]) || ln[j] == '$') {
				j++
			}
			s.push(ln[i:j])
			i = j - 1
		case c == '(' || c == '[' || c == '{':
			s.push(string(c))
			s.depth++
		case c == ')' || c == ']' || c == '}':
			if s.depth > 0 {
				s.depth--
			}
			if s.depth == 0 {
				if c == '}' {
					s.toks = s.toks[:0]
				} else {
					s.push(string(c))
				}
			}
		case c == ';':
			if s.depth == 0 {
				s.toks = s.toks[:0]
			}
		case strings.IndexByte("=!<>", c) >= 0 && i+1 < len(ln) && ln[i+1] == '=':
			s.push(ln[i : i+2])
			i++
		case c == '=':
			if s.depth == 0 {
				s.initialized(imp)
			}
			s.push("=")
		default:
			s.push(string(c))
		}
	}
}

// push records token t when it is at depth 0.
func (s *initScan) push(t string) {
	if s.depth == 0 {
		s.toks = append(s.toks, t)
	}
}

// initialized records the declarator before a file-scope `=`.
func (s *initScan) initialized(imp int) {
	i := len(s.toks) - 1
	for i >= 2 && s.toks[i] == ")" && s.toks[i-1] == "(" && declAttrWords[s.toks[i-2]] {
		i -= 3
	}
	if i < 0 {
		return
	}
	name := s.toks[i]
	if !isIdentByte(name[0]) || name[0] >= '0' && name[0] <= '9' || declAttrWords[name] || strings.HasPrefix(name, "__mk_") {
		return
	}
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	if !s.seen[name] {
		s.seen[name] = true
		s.names = append(s.names, name)
		s.imps = append(s.imps, imp)
	}
}

// constProbe is the probe entry of constant variable name, or nil when the
// headers initialize no variable of that name at file scope or an
// object-like macro of the name hides it (readDefines).
func (e *emitter) constProbe(name string) *macro {
	if e.varProbes == nil {
		e.varProbes = map[string]*macro{}
		for _, m := range e.macros {
			if m.isVar {
				e.varProbes[m.name] = m
			}
		}
	}
	return e.varProbes[name]
}

// scalarOfLit reads Mk literal lit, of scalar primitive type prim, as the
// value constant expressions referring to it use.
func scalarOfLit(lit, prim string) (constScalar, bool) {
	switch {
	case prim == "bool":
		switch lit {
		case "true":
			return constScalar{u: 1}, true
		case "false":
			return constScalar{}, true
		}
	case prim == "f32" || prim == "f64":
		f, err := strconv.ParseFloat(lit, 64)
		if err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
			return constScalar{isFloat: true, f: f}, true
		}
	case lit == "-9223372036854775807 - 1":
		return constScalar{u: 1 << 63, signed: true}, true
	case strings.HasPrefix(prim, "u"):
		if u, err := strconv.ParseUint(lit, 10, 64); err == nil {
			return constScalar{u: u}, true
		}
	default:
		if n, err := strconv.ParseInt(lit, 10, 64); err == nil {
			return constScalar{u: uint64(n), signed: true}, true
		}
	}
	return constScalar{}, false
}
