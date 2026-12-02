// Why: each shape kind targets one code path the oracle's random programs
// reach only by chance; its forms are the variations of that path.
//
// What: shapeWriters, one writer per OracleShapeKind, each writing its
// forms' helper declarations and Run's lines through a shapeWriter.
//
// How: a writer draws constants, sizes and order from the writer's rng and
// writes a form only when shapeWriter.on agrees. A form left out is not
// replaced, except where another form needs its effect (a swap left out
// becomes a swap written out by hand), so the value still mixes everything
// else. Every value reaches h; nothing can trap for any k.

package corpus

import (
	"fmt"
	"strings"
)

var shapeWriters = [nShapeKinds]func(*shapeWriter){
	ShapeSwap:     writeShapeSwap,
	ShapePnone:    writeShapePnone,
	ShapeEnum:     writeShapeEnum,
	ShapeByval:    writeShapeByval,
	ShapeAtomic16: writeShapeAtomic16,
	ShapeVecRet:   writeShapeVecRet,
	ShapeOrder:    writeShapeOrder,
	ShapeGuard:    writeShapeGuard,
	ShapeVecSimd:  writeShapeVecSimd,
}

// i64s spells xs as a comma-separated list.
func i64s(xs []int64) string {
	s := make([]string, len(xs))
	for i, x := range xs {
		s[i] = fmt.Sprint(x)
	}
	return strings.Join(s, ", ")
}

// writeShapeSwap: a struct with an array field, passed as mut Sw through a
// chain of helpers that pass it on (reborrows) and swap two of its
// elements at indices computed from k.
func writeShapeSwap(w *shapeWriter) {
	n := w.pick(4, 8)
	c1 := w.pick(3, 97)
	first := make([]int64, n)
	inner := make([]int64, n)
	for i := range first {
		first[i] = int64(w.pick(100, 999))
		inner[i] = int64(w.pick(1000, 9999))
	}
	s1, s2 := w.pick(1, 20), w.pick(21, 40)
	w.decl("struct Sw {")
	w.decl("    a: [%d]i64", n)
	w.decl("    n: i64")
	w.decl("}")
	w.decl("")
	w.decl("struct SwO {")
	w.decl("    tag: i64")
	w.decl("    inner: Sw")
	w.decl("}")
	w.decl("")
	w.decl("SwStep(s: mut Sw, i: int, j: int) {")
	if w.on("swap/slice-dyn") {
		w.decl("    (mut s.a[..]).Swap(i, j)")
	} else {
		w.decl("    t := s.a[i]")
		w.decl("    s.a[i] = s.a[j]")
		w.decl("    s.a[j] = t")
	}
	w.decl("    s.n = s.n *%% %d +%% s.a[i]", c1)
	w.decl("}")
	w.decl("")
	sliceParam := w.on("swap/slice-param")
	w.decl("SwSl(xs: mut []i64, i: int, j: int) {")
	if sliceParam {
		w.decl("    xs.Swap(i, j)")
	} else {
		w.decl("    t := xs[i]")
		w.decl("    xs[i] = xs[j]")
		w.decl("    xs[j] = t")
	}
	w.decl("}")
	w.decl("")
	w.decl("SwTwice(s: mut Sw, i: int, j: int) {")
	if w.on("swap/reborrow") {
		w.decl("    SwStep(s, i, j)")
		w.decl("    SwStep(s, j, i)")
	} else {
		w.decl("    SwStep(mut *s, i, j)")
	}
	w.decl("    SwSl(mut s.a[..], j, i)")
	if w.on("swap/mem-field") {
		w.decl("    Swap(mut s.a[i], mut s.n)")
	}
	w.decl("}")
	w.line("var sw := Sw(a: [%s], n: k)", i64s(first))
	// The plant changes the first element: every element and sw.n reach h.
	// It is named after the first form written so far, swap/reborrow first.
	for _, f := range []string{"swap/reborrow", "swap/slice-dyn", "swap/slice-param", "swap/mem-field"} {
		if w.forms[f] {
			w.setPlant(f, fmt.Sprintf("var sw := Sw(a: [%d,", first[0]), fmt.Sprintf("var sw := Sw(a: [%d,", first[0]+1))
			break
		}
	}
	w.line("swi := int((k >> %d) & 63) %% %d", s1, n)
	w.line("swj := int((k >> %d) & 63) %% %d", s2, n)
	w.line("SwTwice(mut sw, swi, swj)")
	if w.on("swap/same-index") {
		w.line("SwTwice(mut sw, swj, swj)")
	}
	w.line("for v in sw.a {")
	w.line("    h = h *%% 31 +%% v")
	w.line("}")
	w.fold("sw.n")
	if w.on("swap/nested") {
		w.line("var swo := SwO(tag: k ^ %d, inner: Sw(a: [%s], n: %d))", c1, i64s(inner), c1)
		w.line("SwTwice(mut swo.inner, swj, swi)")
		w.line("for v in swo.inner.a {")
		w.line("    h = h *%% 31 +%% v")
		w.line("}")
		w.fold("swo.inner.n +% swo.tag")
	}
}

// pnArgs is "a0: i64, ..., a<n-1>: i64".
func pnParams(n int) string {
	p := make([]string, n)
	for i := range p {
		p[i] = fmt.Sprintf("a%d: i64", i)
	}
	return strings.Join(p, ", ")
}

// pnFold is a fold of a0..a<n-1> with distinct multipliers.
func pnFold(n int, base int) string {
	p := make([]string, n)
	for i := range p {
		p[i] = fmt.Sprintf("a%d *%% %d", i, base+2*i+1)
	}
	return strings.Join(p, " +% ")
}

// pnRotate is the next call's arguments: a0 counts down, the rest rotate,
// and the last takes extra.
func pnRotate(n int, extra string) string {
	p := []string{"a0 - 1"}
	for i := 2; i < n; i++ {
		p = append(p, fmt.Sprintf("a%d", i))
	}
	p = append(p, "a1 +% "+extra)
	return strings.Join(p, ", ")
}

// writeShapePnone: become dispatch tables of 10 and 11 i64 arguments and a
// direct become cycle of 11, whose handlers call a helper with a frame
// over 4096 bytes or hold one themselves.
func writeShapePnone(w *shapeWriter) {
	nb := w.pick(520, 640)
	mul := w.pick(3, 61)
	t10, t11, d11 := w.on("pnone/table10"), w.on("pnone/table11"), w.on("pnone/direct11")
	big := (t10 || t11 || d11) && w.on("pnone/big-helper")
	frame := (t10 || t11) && w.on("pnone/big-frame")
	viaTable := (t10 || t11) && w.on("pnone/call-table")
	if big {
		w.decl("PnBig(x: i64): i64 {")
		w.decl("    var buf: [%d]i64 = [0; %d]", nb, nb)
		w.decl("    for i in 0..%d {", nb)
		w.decl("        buf[i] = x +%% i64(i) *%% %d", mul)
		w.decl("    }")
		w.decl("    var s: i64 = 0")
		w.decl("    for v in buf {")
		w.decl("        s = s *%% 3 +%% v")
		w.decl("    }")
		w.decl("    return s")
		w.decl("}")
	}
	extra := func() string {
		if big {
			return "PnBig(a0)"
		}
		return fmt.Sprintf("(a0 *%% %d)", mul)
	}
	for _, n := range []int{10, 11} {
		if n == 10 && !t10 || n == 11 && !t11 {
			continue
		}
		fnT := "fn(" + strings.TrimSuffix(strings.Repeat("i64, ", n), ", ") + "): i64"
		w.decl("")
		w.decl("const PnT%d: [3]%s = [PnA%d, PnB%d, PnC%d]", n, fnT, n, n, n)
		for hi, h := range []string{"A", "B", "C"} {
			w.decl("")
			w.decl("Pn%s%d(%s): i64 {", h, n, pnParams(n))
			more := extra()
			w.decl("    if a0 <= 0 {")
			w.decl("        return %s", pnFold(n, 3+7*hi))
			w.decl("    }")
			if hi == 2 && frame {
				nl := w.pick(520, 600)
				w.decl("    var loc: [%d]i64 = [0; %d]", nl, nl)
				w.decl("    for i in 0..%d {", nl)
				w.decl("        loc[i] = a2 +%% i64(i)")
				w.decl("    }")
				w.decl("    got := loc[int(a0 & 255) %% %d]", nl)
				more += " +% got"
			}
			w.decl("    become PnT%d[int(a0 %% 3)](%s)", n, pnRotate(n, more))
			w.decl("}")
		}
	}
	if d11 {
		for i, h := range []string{"D", "E"} {
			next := []string{"E", "D"}[i]
			w.decl("")
			w.decl("Pn%s(%s): i64 {", h, pnParams(11))
			w.decl("    if a0 <= 0 {")
			w.decl("        return %s", pnFold(11, 5+9*i))
			w.decl("    }")
			w.decl("    become Pn%s(%s)", next, pnRotate(11, extra()))
			w.decl("}")
		}
	}
	steps := w.pick(3, 9)
	// A call's third argument is the plant: every handler's result folds
	// every argument, so a changed one changes the value on every k.
	call := func(form, callee string, n int) {
		third := w.pick(100, 999)
		p := []string{fmt.Sprintf("k & %d", steps), "k", fmt.Sprint(third)}
		for i := 3; i < n; i++ {
			p = append(p, fmt.Sprint(w.pick(1, 99)))
		}
		head := fmt.Sprintf("%s(k & %d, k, ", callee, steps)
		w.setPlant(form, fmt.Sprintf("%s%d,", head, third), fmt.Sprintf("%s%d,", head, third+1))
		w.fold(fmt.Sprintf("%s(%s)", callee, strings.Join(p, ", ")))
	}
	for _, n := range []int{10, 11} {
		form := fmt.Sprintf("pnone/table%d", n)
		if !w.forms[form] {
			continue
		}
		if viaTable {
			call(form, fmt.Sprintf("PnT%d[int(k & 1)]", n), n)
		} else {
			call(form, fmt.Sprintf("PnA%d", n), n)
		}
	}
	if w.forms["pnone/direct11"] {
		call("pnone/direct11", "PnD", 11)
	}
}

// shapeEnum is one tag type's enum: its variants by name and tag.
type shapeEnum struct {
	tag  string
	name string
	vars []struct {
		name string
		val  string // the tag's literal
		neg  bool
	}
	// lits are literal patterns of the tag type for the tag match, and a
	// range pattern of non-negative values that fits it.
	lits []string
	rng  string
}

// shapeEnums is each tag type's enum, before the seed orders it.
func shapeEnums() []shapeEnum {
	type v = struct {
		name string
		val  string
		neg  bool
	}
	return []shapeEnum{
		{tag: "i8", vars: []v{{"Min", "-128", true}, {"Neg", "-1", true}, {"Z", "0", false}, {"Max", "127", false}},
			lits: []string{"-1", "-128", "127"}, rng: "0..100"},
		{tag: "u8", vars: []v{{"Z", "0", false}, {"Mid", "128", false}, {"Max", "255", false}},
			lits: []string{"255", "128"}, rng: "1..128"},
		{tag: "i16", vars: []v{{"Min", "-32768", true}, {"Neg", "-1", true}, {"Z", "0", false}, {"B", "255", false}, {"Max", "32767", false}},
			lits: []string{"-1", "255", "-32768"}, rng: "0..255"},
		{tag: "u16", vars: []v{{"Z", "0", false}, {"B", "255", false}, {"Max", "65535", false}},
			lits: []string{"65535", "255"}, rng: "0..255"},
		{tag: "i32", vars: []v{{"Min", "-2147483648", true}, {"Neg", "-1", true}, {"Z", "0", false}, {"B", "255", false}, {"Max", "2147483647", false}},
			lits: []string{"-1", "-2147483648", "2147483647"}, rng: "0..255"},
		{tag: "u32", vars: []v{{"Z", "0", false}, {"B", "255", false}, {"Max", "4294967295", false}},
			lits: []string{"4294967295", "255"}, rng: "0..255"},
		{tag: "i64", vars: []v{{"Min", "-9223372036854775808", true}, {"Neg", "-1", true}, {"Z", "0", false}, {"B", "255", false}, {"Max", "9223372036854775807", false}},
			lits: []string{"-1", "9223372036854775807", "-9223372036854775808"}, rng: "0..255"},
		{tag: "u64", vars: []v{{"Z", "0", false}, {"B", "255", false}, {"Max", "18446744073709551615", false}},
			lits: []string{"18446744073709551615", "255"}, rng: "0..255"},
	}
}

// writeShapeEnum: an enum of every integer tag type holding its type's
// minimum, maximum, -1 and 255 where they fit; Run visits every variant,
// converts it to its tag and wider, truncates the tag to u8, matches the
// variant and the tag, and casts the tag back.
func writeShapeEnum(w *shapeWriter) {
	toTag := w.on("enum/to-tag")
	widen := w.on("enum/widen")
	trunc := w.on("enum/trunc-u8")
	match := w.on("enum/match-variant")
	matchNeg := w.on("enum/match-variant-neg")
	match64 := w.on("enum/match-variant64")
	matchTag := w.on("enum/match-tag")
	back := w.on("enum/cast-back")
	backNeg := w.on("enum/cast-back-neg")
	enums := shapeEnums()
	for ei := range enums {
		e := &enums[ei]
		e.name = "En" + strings.ToUpper(e.tag[:1]) + e.tag[1:]
		shuffle(w, e.vars)
		shuffle(w, e.lits)
	}
	for ei, e := range enums {
		w.decl("")
		w.decl("enum %s: %s {", e.name, e.tag)
		for _, v := range e.vars {
			w.decl("    %s = %s", v.name, v.val)
		}
		// The plant moves u8's 128 to 129: every k visits every variant, so
		// its tag, its truncation and its cast back all change.
		if e.tag == "u8" && toTag {
			w.setPlant("enum/to-tag", "    Mid = 128\n", "    Mid = 129\n")
		}
		w.decl("}")
		w.decl("")
		w.decl("%sAt(q: int): %s {", e.name, e.name)
		w.decl("    return match q {")
		for i, v := range e.vars {
			if i == len(e.vars)-1 {
				w.decl("        _ { %s.%s }", e.name, v.name)
			} else {
				w.decl("        %d { %s.%s }", i, e.name, v.name)
			}
		}
		w.decl("    }")
		w.decl("}")
		wide := e.tag == "i64" || e.tag == "u64"
		toI64 := func(x string) string {
			if e.tag == "u64" {
				return "Trunc[i64](" + x + ")"
			}
			return "i64(" + x + ")"
		}
		v := fmt.Sprintf("e%d", ei)
		t := fmt.Sprintf("t%d", ei)
		hasNeg := false
		for _, vr := range e.vars {
			hasNeg = hasNeg || vr.neg
		}
		w.line("for q in 0..%d {", len(e.vars))
		w.line("    %s := %sAt(q)", v, e.name)
		w.line("    %s := %s(%s)", t, e.tag, v)
		used := false // t is read
		emit := func(format string, args ...any) {
			used = true
			w.line(format, args...)
		}
		if toTag {
			emit("    h = h *%% 31 +%% %s", toI64(t))
		}
		if widen && e.tag != "u64" {
			m := w.pick(3, 99)
			// Without to-tag's plant, the first enum's multiplier is the
			// plant: every k visits every variant.
			if ei == 0 && !toTag {
				w.setPlant("enum/widen", fmt.Sprintf("+%% i64(%s) *%% %d\n", v, m), fmt.Sprintf("+%% i64(%s) *%% %d\n", v, m+2))
			}
			w.line("    h = h *%% 31 +%% i64(%s) *%% %d", v, m)
		}
		if trunc {
			emit("    h = h *%% 31 +%% i64(Trunc[u8](%s))", t)
		}
		if wide && match64 || !wide && hasNeg && matchNeg || !wide && !hasNeg && match {
			w.line("    h = h *%% 31 +%% match %s {", v)
			for i, vr := range e.vars {
				w.line("        .%s { %d }", vr.name, 11*(i+1)+ei)
			}
			w.line("    }")
		}
		if matchTag {
			emit("    h = h *%% 31 +%% match %s {", t)
			for i, l := range e.lits {
				w.line("        %s { %d }", l, 101+i)
			}
			w.line("        %s { 107 }", e.rng)
			w.line("        _ { 109 }")
			w.line("    }")
		}
		castBack := toI64(fmt.Sprintf("%s(Cast[%s](%s))", e.tag, e.name, t))
		// Without to-tag's or widen's plant, the first enum's cast back
		// adds one: every k visits its negative and its other variants.
		if ei == 0 && !toTag && !widen && (back || backNeg) {
			form := "enum/cast-back"
			if backNeg {
				form = "enum/cast-back-neg"
			}
			w.setPlant(form, "+% "+castBack+"\n", "+% "+castBack+" +% 1\n")
		}
		switch {
		case back && backNeg && hasNeg, back && !hasNeg:
			emit("    h = h *%% 31 +%% %s", castBack)
		case back:
			emit("    if %s >= 0 {", t)
			w.line("        h = h *%% 31 +%% %s", castBack)
			w.line("    }")
		case backNeg && hasNeg:
			emit("    if %s < 0 {", t)
			w.line("        h = h *%% 31 +%% %s", castBack)
			w.line("    }")
		}
		if !used {
			w.line("    _ = %s", t)
		}
		w.line("}")
	}
}

// writeShapeByval: structs of 16, 24 and 40 bytes passed by value before,
// between and after register arguments of mixed widths, directly and
// through a const table indexed by k.
func writeShapeByval(w *shapeWriter) {
	w.decl("struct Bv16 {")
	w.decl("    a: i64")
	w.decl("    b: i64")
	w.decl("}")
	w.decl("")
	w.decl("struct Bv24 {")
	w.decl("    a: i64")
	w.decl("    b: i32")
	w.decl("    c: i64")
	w.decl("}")
	w.decl("")
	w.decl("struct Bv40 {")
	w.decl("    a: i64")
	w.decl("    b: i16")
	w.decl("    c: i64")
	w.decl("    d: i32")
	w.decl("    e: i64")
	w.decl("}")
	m := func() int { return w.pick(3, 251) | 1 }
	if w.on("byval/16") {
		w.decl("")
		w.decl("Bv16F(s: Bv16, x: i64, y: i32, z: u8, v: i64): i64 {")
		w.decl("    return s.a *%% %d +%% s.b *%% %d +%% x *%% %d +%% i64(y) *%% %d +%% i64(z) *%% %d +%% v *%% %d", m(), m(), m(), m(), m(), m())
		w.decl("}")
		c := w.pick(1, 99)
		head := fmt.Sprintf("Bv16F(Bv16(a: k, b: k >> 3), k ^ %d, ", c)
		w.setPlant("byval/16", fmt.Sprintf("%s-%d,", head, c), fmt.Sprintf("%s-%d,", head, c+1))
		w.fold(fmt.Sprintf("%s-%d, %d, k >> 7)", head, c, 200+c%50))
	}
	if w.on("byval/24") {
		w.decl("")
		w.decl("Bv24F(s: Bv24, x: i64, y: i64, z: i16, u: u32, v: i64): i64 {")
		w.decl("    return s.a *%% %d +%% i64(s.b) *%% %d +%% s.c *%% %d +%% x *%% %d +%% y *%% %d +%% i64(z) *%% %d +%% i64(u) *%% %d +%% v *%% %d", m(), m(), m(), m(), m(), m(), m(), m())
		w.decl("}")
		c := w.pick(1, 99)
		w.setPlant("byval/24", fmt.Sprintf("Bv24F(Bv24(a: k >> 1, b: -%d,", c), fmt.Sprintf("Bv24F(Bv24(a: k >> 1, b: -%d,", c+1))
		w.fold(fmt.Sprintf("Bv24F(Bv24(a: k >> 1, b: -%d, c: k), k, -k, -%d, 4294967295, k >> 9)", c, 300+c))
	}
	bv40 := w.on("byval/40")
	if bv40 {
		w.decl("")
		w.decl("Bv40F(s: Bv40, x: i64, y: i8, z: i64): i64 {")
		w.decl("    return s.a *%% %d +%% i64(s.b) *%% %d +%% s.c *%% %d +%% i64(s.d) *%% %d +%% s.e *%% %d +%% x *%% %d +%% i64(y) *%% %d +%% z *%% %d", m(), m(), m(), m(), m(), m(), m(), m())
		w.decl("}")
		c := w.pick(1, 99)
		w.fold(fmt.Sprintf("Bv40F(Bv40(a: k, b: -%d, c: k >> 5, d: -%d, e: %d), k ^ %d, -%d, k >> 2)", c, 7*c, c, c, c))
	}
	two := w.on("byval/two-structs")
	if two {
		w.decl("")
		w.decl("BvTwo(s: Bv40, t: Bv24, x: i64, y: u8, z: i64): i64 {")
		w.decl("    return s.a *%% %d +%% i64(s.b) *%% %d +%% s.e *%% %d +%% t.a *%% %d +%% i64(t.b) *%% %d +%% t.c *%% %d +%% x *%% %d +%% i64(y) *%% %d +%% z *%% %d", m(), m(), m(), m(), m(), m(), m(), m(), m())
		w.decl("}")
		w.decl("")
		w.decl("BvTwoB(s: Bv40, t: Bv24, x: i64, y: u8, z: i64): i64 {")
		w.decl("    return s.c *%% %d +%% i64(s.d) *%% %d +%% t.c *%% %d +%% x *%% %d +%% i64(y) *%% %d +%% z *%% %d", m(), m(), m(), m(), m(), m())
		w.decl("}")
	}
	if w.on("byval/regs-first") {
		w.decl("")
		w.decl("BvMid(x: i64, y: i32, s: Bv24, z: i64, f: f64, t: Bv16): i64 {")
		w.decl("    return x *%% %d +%% i64(y) *%% %d +%% s.a *%% %d +%% s.c *%% %d +%% z *%% %d +%% Trunc[i64](f.Bits()) +%% t.b *%% %d", m(), m(), m(), m(), m(), m())
		w.decl("}")
		c := w.pick(1, 99)
		w.fold(fmt.Sprintf("BvMid(k, -%d, Bv24(a: k, b: %d, c: k >> 4), k >> 11, %d.5, Bv16(a: %d, b: k))", c, c, c, c))
	}
	if two {
		if w.on("byval/table") {
			w.decl("")
			w.decl("const BvT: [2]fn(Bv40, Bv24, i64, u8, i64): i64 = [BvTwo, BvTwoB]")
			c := w.pick(1, 99)
			w.fold(fmt.Sprintf("BvT[int(k & 1)](Bv40(a: k, b: %d, c: -k, d: %d, e: k >> 1), Bv24(a: %d, b: -%d, c: k), k >> 3, %d, -%d)", c, c, c, c, 128+c, c))
		} else {
			c := w.pick(1, 99)
			w.fold(fmt.Sprintf("BvTwo(Bv40(a: k, b: %d, c: -k, d: %d, e: k >> 1), Bv24(a: %d, b: -%d, c: k), k >> 3, %d, -%d)", c, c, c, c, 128+c, c))
		}
	}
}

// writeShapeAtomic16: Atomic[u16] and Atomic[i16] words between canary
// fields of one and two bytes, and two words side by side, through every
// read-modify-write with operands that wrap 16 bits.
func writeShapeAtomic16(w *shapeWriter) {
	w.imports["std.atomic"] = true
	w.decl("struct AtU {")
	w.decl("    c0: u8")
	w.decl("    c1: u8")
	w.decl("    a: atomic.Atomic[u16]")
	w.decl("    c2: u16")
	w.decl("    c3: u8")
	w.decl("}")
	w.decl("")
	w.decl("struct AtI {")
	w.decl("    c0: i16")
	w.decl("    a: atomic.Atomic[i16]")
	w.decl("    c1: i16")
	w.decl("}")
	w.decl("")
	w.decl("struct AtPair {")
	w.decl("    x: atomic.Atomic[u16]")
	w.decl("    y: atomic.Atomic[u16]")
	w.decl("    z: u16")
	w.decl("}")
	c0, c1, c2, c3 := w.pick(1, 255), w.pick(1, 255), w.pick(256, 65535), w.pick(1, 255)
	canary := w.on("atomic16/canary")
	w.line("au := AtU(c0: %d, c1: %d, a: atomic.Atomic[u16].New(Trunc[u16](k)), c2: %d, c3: %d)", c0, c1, c2, c3)
	w.setPlant("atomic16/canary", fmt.Sprintf("c2: %d, c3: %d)", c2, c3), fmt.Sprintf("c2: %d, c3: %d)", c2^1, c3))
	if w.on("atomic16/u16-rmw") {
		ops := []string{
			fmt.Sprintf("au.a.FetchAdd(%d, atomic.SeqCst)", 0xFFF0+w.pick(0, 15)),
			fmt.Sprintf("au.a.FetchSub(%d, atomic.AcqRel)", w.pick(0x8000, 0xFFFF)),
			fmt.Sprintf("au.a.FetchAnd(%d, atomic.Relaxed)", w.pick(0x00FF, 0xFFFF)),
			fmt.Sprintf("au.a.FetchOr(%d, atomic.Release)", w.pick(0x0100, 0xF000)),
			fmt.Sprintf("au.a.FetchXor(%d, atomic.Acquire)", w.pick(0x8001, 0xFFFF)),
			fmt.Sprintf("au.a.Swap(Trunc[u16](k >> %d), atomic.SeqCst)", w.pick(3, 40)),
		}
		shuffle(w, ops)
		for _, op := range ops {
			w.fold("i64(" + op + ")")
		}
	}
	if w.on("atomic16/cas") {
		w.line("aold := au.a.Load(atomic.Acquire)")
		w.line("ar := au.a.CompareExchange(aold, aold +%% %d, atomic.AcqRel, atomic.Acquire)", w.pick(1, 65535))
		w.fold("i64(ar.value) +% (if ar.ok { 7 } else { 3 })")
		w.line("af := au.a.CompareExchange(aold ^ 1, 0, atomic.SeqCst, atomic.Relaxed)")
		w.fold("i64(af.value) +% (if af.ok { 5 } else { 11 })")
	}
	w.fold("i64(au.a.Load(atomic.SeqCst))")
	if canary {
		w.fold("i64(au.c0) +% i64(au.c1) *% 3 +% i64(au.c2) *% 5 +% i64(au.c3) *% 7")
	} else {
		w.fold(fmt.Sprintf("i64(au.c2) *%% %d", w.pick(3, 9)))
	}
	if w.on("atomic16/i16-rmw") {
		i0, i1 := -w.pick(1, 32768), w.pick(0, 32767)
		w.line("ai := AtI(c0: %d, a: atomic.Atomic[i16].New(Trunc[i16](k >> 5)), c1: %d)", i0, i1)
		ops := []string{
			"ai.a.FetchAdd(32767, atomic.SeqCst)",
			"ai.a.FetchSub(-32768, atomic.SeqCst)",
			fmt.Sprintf("ai.a.FetchAnd(-%d, atomic.Relaxed)", w.pick(2, 32768)),
			fmt.Sprintf("ai.a.FetchOr(%d, atomic.AcqRel)", w.pick(1, 32767)),
			"ai.a.FetchXor(-1, atomic.SeqCst)",
			"ai.a.Swap(-32768, atomic.Relaxed)",
		}
		shuffle(w, ops)
		for _, op := range ops {
			w.fold("i64(" + op + ")")
		}
		w.fold("i64(ai.a.Load(atomic.Relaxed)) +% i64(ai.c0) *% 3 +% i64(ai.c1) *% 5")
	}
	if w.on("atomic16/adjacent") {
		z := w.pick(1, 65535)
		w.line("ap := AtPair(x: atomic.Atomic[u16].New(65535), y: atomic.Atomic[u16].New(Trunc[u16](k)), z: %d)", z)
		w.fold("i64(ap.x.FetchAdd(1, atomic.SeqCst))")
		w.fold("i64(ap.y.FetchSub(1, atomic.SeqCst))")
		w.fold("i64(ap.x.Load(atomic.SeqCst)) +% i64(ap.y.Load(atomic.SeqCst)) *% 3 +% i64(ap.z) *% 5")
	}
}

// writeShapeVecRet: a struct of two f32, a 16 byte struct with tail
// padding and one of an f64 and an i32 returned directly and through a
// fallible result, and a const table of returners. Every float is a small
// integer over a power of two, so exact.
func writeShapeVecRet(w *shapeWriter) {
	s1, s2 := w.pick(1, 20), w.pick(21, 40)
	w.decl("struct V2 {")
	w.decl("    x: f32")
	w.decl("    y: f32")
	w.decl("}")
	w.decl("")
	w.decl("struct P16 {")
	w.decl("    a: i64")
	w.decl("    b: u8")
	w.decl("}")
	w.decl("")
	w.decl("struct M16 {")
	w.decl("    x: f64")
	w.decl("    n: i32")
	w.decl("}")
	w.decl("")
	w.decl("error VrOdd")
	w.decl("")
	w.decl("V2Of(k: i64): V2 {")
	w.decl("    return V2(x: Cast[f32](k & 255) * 0.5, y: Cast[f32]((k >> %d) & 1023) * 0.25 - 64.0)", s1)
	w.decl("}")
	w.decl("")
	w.decl("V2Alt(k: i64): V2 {")
	w.decl("    return V2(x: Cast[f32]((k >> %d) & 511) * -0.125, y: 3.5)", s2)
	w.decl("}")
	w.decl("")
	w.decl("V2Try(k: i64): VrOdd!V2 {")
	w.decl("    if ((k >> %d) & 1) == 1 {", s2)
	w.decl("        fail VrOdd")
	w.decl("    }")
	w.decl("    return V2Of(k ^ %d)", w.pick(1, 999))
	w.decl("}")
	w.decl("")
	w.decl("P16Of(k: i64): P16 {")
	w.decl("    return P16(a: k *%% %d, b: Trunc[u8](k >> %d))", w.pick(3, 999)|1, s1)
	w.decl("}")
	w.decl("")
	w.decl("P16Try(k: i64): VrOdd!P16 {")
	w.decl("    if ((k >> %d) & 3) == 0 {", s1)
	w.decl("        fail VrOdd")
	w.decl("    }")
	w.decl("    return P16(a: k >> %d, b: Trunc[u8](k))", s2)
	w.decl("}")
	w.decl("")
	w.decl("M16Of(k: i64): M16 {")
	w.decl("    return M16(x: Cast[f64](k & 65535) * 0.0625, n: Trunc[i32](k >> %d))", s2)
	w.decl("}")
	v2 := func(e string) string {
		return fmt.Sprintf("i64(%s.x.Bits()) +%% i64(%s.y.Bits()) *%% 3", e, e)
	}
	if w.on("vecret/v2f32") {
		w.setPlant("vecret/v2f32", "* 0.25 - 64.0)", "* 0.25 - 63.0)")
		w.line("vv := V2Of(k)")
		w.fold(v2("vv"))
	}
	if w.on("vecret/v2f32-fallible") {
		w.line("vt := V2Try(k) else { V2(x: 1.5, y: -2.25) }")
		w.fold(v2("vt"))
	}
	if w.on("vecret/pad16") {
		w.setPlant("vecret/pad16", "pp := P16Of(k)", "pp := P16Of(k +% 1)")
		w.line("pp := P16Of(k)")
		w.fold("pp.a +% i64(pp.b) *% 7")
	}
	if w.on("vecret/pad16-fallible") {
		pc := w.pick(1, 255)
		w.line("pt := P16Try(k) else { P16(a: %d, b: %d) }", pc*1000, pc)
		w.fold("pt.a +% i64(pt.b) *% 11")
	}
	if w.on("vecret/mixed16") {
		w.line("mm := M16Of(k)")
		w.fold("Trunc[i64](mm.x.Bits()) +% i64(mm.n) *% 13")
	}
	if w.on("vecret/table") {
		w.decl("")
		w.decl("const VrT: [2]fn(i64): V2 = [V2Of, V2Alt]")
		w.line("vr := VrT[int((k >> %d) & 1)](k)", s1)
		w.fold(v2("vr"))
	}
}

// writeShapeVecSimd: a two-lane f32 vector returned directly and through a
// fallible result. Every lane is a small integer over a power of two, so
// exact.
func writeShapeVecSimd(w *shapeWriter) {
	w.imports["std.simd"] = true
	s1, s2 := w.pick(1, 20), w.pick(21, 40)
	w.decl("error VsOdd")
	w.decl("")
	w.decl("VecOf(k: i64): simd.Vec[f32, 2] {")
	w.decl("    a: [2]f32 = [Cast[f32](k & 127) * 0.5, Cast[f32]((k >> %d) & 127) * -0.75]", s1)
	w.decl("    return simd.Vec[f32, 2].FromArray(a) + simd.Vec[f32, 2].Splat(1.25)")
	w.decl("}")
	lanes := func(e string, m int) string {
		return fmt.Sprintf("i64(%s.Lane(0).Bits()) +%% i64(%s.Lane(1).Bits()) *%% %d", e, e, m)
	}
	if w.on("vecsimd/f32x2") {
		w.setPlant("vecsimd/f32x2", "Splat(1.25)", "Splat(1.5)")
		w.line("vs := VecOf(k)")
		w.fold(lanes("vs", 5))
	}
	if w.on("vecsimd/f32x2-fallible") {
		w.decl("")
		w.decl("VecTry(k: i64): VsOdd!simd.Vec[f32, 2] {")
		w.decl("    if ((k >> %d) & 1) == 1 {", s2)
		w.decl("        fail VsOdd")
		w.decl("    }")
		w.decl("    return VecOf(k ^ %d)", w.pick(1, 999))
		w.decl("}")
		// Lane 1 is never zero, on either path: a changed multiplier
		// changes the value on every k.
		w.setPlant("vecsimd/f32x2-fallible", "vt.Lane(1).Bits()) *% 7", "vt.Lane(1).Bits()) *% 9")
		w.line("vt := VecTry(k) else { simd.Vec[f32, 2].Splat(-2.25) }")
		w.fold(lanes("vt", 7))
	}
}

// writeShapeOrder: struct, record, nested and array literals, call
// arguments and a method call whose operands each advance one state:
// their values depend on the order they are evaluated in.
func writeShapeOrder(w *shapeWriter) {
	w.decl("struct Od {")
	w.decl("    a: i64")
	w.decl("    b: i64")
	w.decl("    c: i64")
	w.decl("}")
	w.decl("")
	w.decl("struct OdO {")
	w.decl("    p: Od")
	w.decl("    q: i64")
	w.decl("}")
	w.decl("")
	w.decl("struct OdAcc {")
	w.decl("    v: i64")
	w.decl("}")
	w.decl("")
	w.decl("OdAcc.Push(mut self, x: i64, y: i64) {")
	w.decl("    self.v = self.v *%% 1000003 +%% x *%% 7 +%% y")
	w.decl("}")
	w.decl("")
	w.decl("OdNext(s: mut i64, m: i64): i64 {")
	w.decl("    *s = *s *%% m +%% 1")
	w.decl("    return *s")
	w.decl("}")
	w.decl("")
	w.decl("OdArgs(a: i64, b: i64, c: i64): i64 {")
	w.decl("    return a *%% 3 +%% b *%% 5 +%% c *%% 7")
	w.decl("}")
	nx := func() string { return fmt.Sprintf("OdNext(mut st, %d)", w.pick(3, 999)|1) }
	w.line("var st: i64 = k ^ %d", w.pick(1, 99))
	if w.on("order/struct") {
		// The plant evaluates a and b's operands in the other order.
		m1 := w.pick(3, 499) | 1
		m2 := m1 + 2*w.pick(1, 200)
		a, b := fmt.Sprintf("OdNext(mut st, %d)", m1), fmt.Sprintf("OdNext(mut st, %d)", m2)
		w.setPlant("order/struct", fmt.Sprintf("od := Od(a: %s, b: %s,", a, b), fmt.Sprintf("od := Od(a: %s, b: %s,", b, a))
		w.line("od := Od(a: %s, b: %s, c: %s)", a, b, nx())
		w.fold("od.a +% od.b *% 3 +% od.c *% 5")
		if w.on("order/two-pass") {
			w.line("od2 := Od(a: od.c +%% %s, b: od.a, c: %s ^ od.b)", nx(), nx())
			w.fold("od2.a +% od2.b *% 7 +% od2.c *% 11")
		}
	}
	if w.on("order/record") {
		w.line("rc := (x: %s, y: %s)", nx(), nx())
		w.fold("rc.x +% rc.y *% 13")
	}
	if w.on("order/nested") {
		w.line("oo := OdO(p: Od(a: %s, b: %s, c: %s), q: %s)", nx(), nx(), nx(), nx())
		w.fold("oo.p.a +% oo.p.b *% 3 +% oo.p.c *% 5 +% oo.q *% 7")
	}
	if w.on("order/array") {
		w.line("oa := [%s, %s, %s]", nx(), nx(), nx())
		w.fold("oa[0] +% oa[1] *% 3 +% oa[2] *% 5")
	}
	if w.on("order/args") {
		w.fold(fmt.Sprintf("OdArgs(%s, %s, %s)", nx(), nx(), nx()))
	}
	if w.on("order/method") {
		w.line("var acc := OdAcc(v: k)")
		w.line("acc.Push(%s, %s)", nx(), nx())
		w.fold("acc.v")
	}
	w.fold("st")
}

// writeShapeGuard: a loop over a match of a mutated var whose arms are
// literals and ranges, guarded by conditions the arms themselves change;
// a negative i64, a u8 with 255 and a two-value match.
func writeShapeGuard(w *shapeWriter) {
	l1 := w.pick(1, 7)
	lo, hi := w.pick(0, 3), w.pick(9, 20)
	steps := w.pick(5, 12)
	m := w.pick(17, 97)
	w.line("var gx := int(k & 31)")
	w.line("var gc := 0")
	w.setPlant("guard/literal-vs-range", "var gc := 0", "var gc := 1")
	w.line("for q in 0..%d {", steps)
	w.line("    match gx {")
	if w.on("guard/literal-vs-range") {
		w.line("        %d if gc %% 2 == 0 {", l1)
		w.line("            gx += %d", w.pick(2, 9))
		w.line("            gc += 1")
		w.line("        }")
	}
	if w.on("guard/range-guard") {
		w.line("        %d..%d if gx %% 2 == 0 {", lo, hi)
		w.line("            gx = (gx * 3 + 1) %% %d", m)
		w.line("        }")
	}
	if w.on("guard/mutating-arm") {
		w.line("        %d..%d {", lo, hi)
		w.line("            gx -= 1")
		w.line("            gc += 2")
		w.line("        }")
	}
	w.line("        _ {")
	w.line("            gx = (gx + q + gc) %% %d", m)
	w.line("        }")
	w.line("    }")
	w.line("    h = h *%% 31 +%% i64(gx) +%% i64(gc) *%% 7")
	w.line("}")
	if w.on("guard/negative") {
		w.line("var gn: i64 = ((k >> %d) & 63) - 32", w.pick(3, 40))
		w.line("for q in 0..%d {", w.pick(3, 8))
		w.line("    match gn {")
		w.line("        -1 if q %% 2 == 0 {")
		w.line("            gn = -%d", w.pick(2, 30))
		w.line("        }")
		w.line("        ..0 if gn %% 3 == 0 {")
		w.line("            gn += %d", w.pick(1, 9))
		w.line("        }")
		w.line("        ..0 {")
		w.line("            gn = -gn")
		w.line("        }")
		w.line("        0 {")
		w.line("            gn = -1")
		w.line("        }")
		w.line("        _ {")
		w.line("            gn -= %d", w.pick(1, 40))
		w.line("        }")
		w.line("    }")
		w.line("    h = h *%% 31 +%% gn")
		w.line("}")
	}
	u8 := w.on("guard/u8")
	if u8 || w.on("guard/tuple") {
		w.line("var gb: u8 = Trunc[u8](k >> %d)", w.pick(3, 40))
	}
	if u8 {
		w.line("for q in 0..%d {", w.pick(3, 8))
		w.line("    match gb {")
		w.line("        255 if q > 0 {")
		w.line("            gb = 0")
		w.line("        }")
		w.line("        128.. if gb %% 2 == 1 {")
		w.line("            gb = gb +%% %d", w.pick(1, 127))
		w.line("        }")
		w.line("        128.. {")
		w.line("            gb = 255")
		w.line("        }")
		w.line("        ..128 {")
		w.line("            gb = gb *%% 3 +%% %d", w.pick(1, 9))
		w.line("        }")
		w.line("    }")
		w.line("    h = h *%% 31 +%% i64(gb)")
		w.line("}")
	}
	if w.on("guard/tuple") {
		w.line("h = h *%% 31 +%% match gx, gb {")
		w.line("    %d, 255 if gc > 0 { 3 }", l1)
		w.line("    _, 0..%d if gx > %d { 5 }", w.pick(10, 100), lo)
		w.line("    _, 0..%d { 7 }", w.pick(101, 200))
		w.line("    _, _ { 11 }")
		w.line("}")
	}
}
