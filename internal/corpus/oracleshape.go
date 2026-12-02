// Why: random programs reach a narrow code path (an argument register
// count, a tag width, a padded return) only by chance, so the miscompile
// oracle also runs programs written around such paths, each varied by a
// seed, through its four executions.
//
// What: OracleShapeKind and its forms (OracleShapeForms), GenerateOracleShape
// (one program of a kind, with some forms left out), GenerateOracleShapeForm
// (a program of one form alone), OracleShapeSet (a quick or long set's
// shape programs), OracleShapeBatches (a set's batches), and the list of
// forms with a known defect (oracleshape_known.txt: LoadOracleShapeKnown,
// ParseOracleShapeKnown).
//
// How: a program is an oracle program: export Run(k: i64): i64 folds every
// value its forms compute into h, ends "h = h *% 31 +% k", returns h once,
// uses wrapping arithmetic and indexes it bounds itself, so it traps on no
// k. The seed picks constants, sizes and declaration order; every form of
// the kind is emitted unless the caller leaves it out. Each program also
// names a plant: a text change inside one of its forms that changes Run's
// value on every k, so a planted side proves the form reaches h. A form the
// known list names on a compiled side is left out of the sets; one it names
// for the evaluator alone is left out of its kind's programs and written in
// a program of its own beside each, which the sets compare on the compiled
// sides alone. The list's test reproduces every listed form alone and fails
// once the defect is gone. A kind internal/native leaves to LLVM (become, a
// SIMD type) is batched apart from the rest, since the native side may build
// a batch's modules as one pack, and such a pack falls back whole.

package corpus

import (
	"cmp"
	_ "embed"
	"fmt"
	"slices"
	"strings"
)

// OracleShapeVersion versions the shape programs: a change to any text
// GenerateOracleShape writes bumps it.
const OracleShapeVersion = 2

// OracleShapeKind is one family of shape programs.
type OracleShapeKind uint8

const (
	ShapeSwap     OracleShapeKind = iota // a mut struct, argument reborrows and Swap at dynamic indices
	ShapePnone                           // 10 and 11 argument become tables over large-stack helpers
	ShapeEnum                            // i8 to u64 tagged enums in casts and match
	ShapeByval                           // 16, 24 and 40 byte structs by value before register arguments
	ShapeAtomic16                        // Atomic[u16] and Atomic[i16] read-modify-write beside canaries
	ShapeVecRet                          // two-f32 and padded 16 byte direct and fallible returns
	ShapeOrder                           // constructors and records whose fields have side effects
	ShapeGuard                           // a mutable match with guards over literal and range arms
	ShapeVecSimd                         // a two-lane f32 vector returned directly and through a fallible result
	nShapeKinds
)

// OracleShapeKinds is every kind, in set order.
var OracleShapeKinds = func() []OracleShapeKind {
	ks := make([]OracleShapeKind, nShapeKinds)
	for i := range ks {
		ks[i] = OracleShapeKind(i)
	}
	return ks
}()

var shapeKindNames = [nShapeKinds]string{"swap", "pnone", "enum", "byval", "atomic16", "vecret", "order", "guard", "vecsimd"}

func (k OracleShapeKind) String() string {
	if k < nShapeKinds {
		return shapeKindNames[k]
	}
	return fmt.Sprintf("shape(%d)", uint8(k))
}

// shapeKindFallback is, for a kind internal/native leaves to LLVM, the
// fallback reason its packs report: a SIMD vector type has no native
// lowering. pnone's becomes are not among them: internal/native lowers a
// tail call itself (TestOracle_Become), so its programs share the batches
// of the kinds it emits.
var shapeKindFallback = [nShapeKinds]string{ShapeVecSimd: "simd type"}

// NativeFallback is why internal/native leaves kind's programs to LLVM, as
// the native side's packs report it; "" for a kind it emits itself.
func (k OracleShapeKind) NativeFallback() string {
	if k < nShapeKinds {
		return shapeKindFallback[k]
	}
	return ""
}

// oracleShapeForms lists each kind's forms; a form's name starts with its
// kind's.
var oracleShapeForms = [nShapeKinds][]string{
	ShapeSwap: {"swap/slice-dyn", "swap/slice-param", "swap/mem-field", "swap/reborrow", "swap/nested", "swap/same-index"},
	ShapePnone: {"pnone/table10", "pnone/table11", "pnone/direct11", "pnone/big-helper", "pnone/big-frame",
		"pnone/call-table"},
	ShapeEnum: {"enum/to-tag", "enum/widen", "enum/trunc-u8", "enum/match-variant", "enum/match-variant-neg", "enum/match-variant64",
		"enum/match-tag", "enum/cast-back", "enum/cast-back-neg"},
	ShapeByval: {"byval/16", "byval/24", "byval/40", "byval/two-structs", "byval/regs-first", "byval/table"},
	ShapeAtomic16: {"atomic16/u16-rmw", "atomic16/i16-rmw", "atomic16/cas", "atomic16/canary",
		"atomic16/adjacent"},
	ShapeVecRet: {"vecret/v2f32", "vecret/v2f32-fallible", "vecret/pad16", "vecret/pad16-fallible",
		"vecret/mixed16", "vecret/table"},
	ShapeOrder: {"order/struct", "order/record", "order/nested", "order/array", "order/args", "order/two-pass",
		"order/method"},
	ShapeGuard: {"guard/literal-vs-range", "guard/range-guard", "guard/mutating-arm", "guard/negative",
		"guard/u8", "guard/tuple"},
	ShapeVecSimd: {"vecsimd/f32x2", "vecsimd/f32x2-fallible"},
}

// OracleShapeForms is kind's forms, in the order a program writes them.
func OracleShapeForms(kind OracleShapeKind) []string {
	return slices.Clone(oracleShapeForms[kind])
}

// OracleShapeFormKind is the kind a form name belongs to.
func OracleShapeFormKind(form string) (OracleShapeKind, bool) {
	for k, forms := range oracleShapeForms {
		if slices.Contains(forms, form) {
			return OracleShapeKind(k), true
		}
	}
	return 0, false
}

// OracleShapeProgram is one shape program: an oracle program (Profile
// oracle, entry Run(k)) with the forms it emits and its plant.
type OracleShapeProgram struct {
	SoundProgram
	Kind  OracleShapeKind
	Forms []string // the forms the text holds, in OracleShapeForms order
	// Plant is a change inside one form, Plant[0] to Plant[1], that occurs
	// once in Text and changes Run's value on every k.
	Plant [2]string
	// PlantForm is the form the plant is in.
	PlantForm string
	// EvalOut: the program holds forms the known list names for the
	// evaluator alone, so a set compares it on the compiled sides alone.
	EvalOut bool
}

// shapeWriter writes one program: helper declarations, then Run's body.
type shapeWriter struct {
	rng       splitmix
	imports   map[string]bool
	decls     strings.Builder
	body      strings.Builder
	forms     map[string]bool
	without   func(string) bool
	only      []string // a form program's form and the forms it needs; nil writes every form
	plant     [2]string
	plantForm string
}

// on reports whether form is written, and records it when it is.
func (w *shapeWriter) on(form string) bool {
	if w.only != nil && !slices.Contains(w.only, form) {
		return false
	}
	if w.without != nil && w.without(form) {
		return false
	}
	w.forms[form] = true
	return true
}

// decl writes one line of helper declarations.
func (w *shapeWriter) decl(format string, args ...any) {
	fmt.Fprintf(&w.decls, format, args...)
	w.decls.WriteByte('\n')
}

// line writes one line of Run's body, indented once.
func (w *shapeWriter) line(format string, args ...any) {
	w.body.WriteString("    ")
	fmt.Fprintf(&w.body, format, args...)
	w.body.WriteByte('\n')
}

// fold folds expression e, an i64, into h.
func (w *shapeWriter) fold(e string) { w.line("h = h *%% 31 +%% %s", e) }

// setPlant names the plant when none is set yet: old occurs once in the
// finished text.
func (w *shapeWriter) setPlant(form, old, new string) {
	if w.plant[0] == "" {
		w.plant, w.plantForm = [2]string{old, new}, form
	}
}

// pick returns a number in [lo, hi].
func (w *shapeWriter) pick(lo, hi int) int { return lo + w.rng.intn(hi-lo+1) }

// shuffle permutes xs.
func shuffle[T any](w *shapeWriter, xs []T) {
	for i := len(xs) - 1; i > 0; i-- {
		j := w.rng.intn(i + 1)
		xs[i], xs[j] = xs[j], xs[i]
	}
}

// GenerateOracleShape returns the shape program of kind and seed, with
// every form for which without reports true left out (nil leaves none
// out). It is a pure function of (OracleShapeVersion, kind, seed, the forms
// left out).
func GenerateOracleShape(kind OracleShapeKind, seed uint64, without func(form string) bool) OracleShapeProgram {
	return generateShape(kind, seed, without, nil, "shape "+kind.String())
}

// shapeFormNeeds is, for a form that is written only beside others, the
// forms it needs: a table call needs a table, a second constructor the
// first.
var shapeFormNeeds = map[string][]string{
	"pnone/big-helper": {"pnone/table10"},
	"pnone/big-frame":  {"pnone/table10"},
	"pnone/call-table": {"pnone/table10", "pnone/table11"},
	"byval/table":      {"byval/two-structs"},
	"order/two-pass":   {"order/struct"},
}

// OracleShapeFormNeeds is the forms form is written beside (nil for most).
func OracleShapeFormNeeds(form string) []string { return slices.Clone(shapeFormNeeds[form]) }

// GenerateOracleShapeForm returns a program of form alone, with the forms
// it needs (OracleShapeFormNeeds), of its kind and seed: the reproducer of
// a defect in that form.
func GenerateOracleShapeForm(form string, seed uint64) (OracleShapeProgram, error) {
	kind, ok := OracleShapeFormKind(form)
	if !ok {
		return OracleShapeProgram{}, fmt.Errorf("no shape form %q", form)
	}
	return generateShapeForms(kind, seed, []string{form}), nil
}

// generateShapeForms is the program of kind and seed holding forms, which
// are kind's, and the forms they need, alone.
func generateShapeForms(kind OracleShapeKind, seed uint64, forms []string) OracleShapeProgram {
	var only []string
	for _, f := range forms {
		for _, g := range append(OracleShapeFormNeeds(f), f) {
			if !slices.Contains(only, g) {
				only = append(only, g)
			}
		}
	}
	what := "form " + forms[0]
	if len(forms) > 1 {
		what = "forms " + strings.Join(forms, ", ")
	}
	return generateShape(kind, seed, nil, only, what)
}

func generateShape(kind OracleShapeKind, seed uint64, without func(string) bool, only []string, what string) OracleShapeProgram {
	w := &shapeWriter{rng: splitmix{state: seed ^ 0x4f72536861706531 ^ uint64(kind)<<56}, // "OrShape1"
		imports: map[string]bool{}, forms: map[string]bool{}, without: without, only: only}
	shapeWriters[kind](w)
	var out strings.Builder
	fmt.Fprintf(&out, "// Generated by corpus.GenerateOracleShape: version %d, %s, seed %#016x.\n", OracleShapeVersion, what, seed)
	var imps []string
	for imp := range w.imports {
		imps = append(imps, imp)
	}
	slices.Sort(imps)
	if len(imps) > 0 {
		out.WriteByte('\n')
		for _, imp := range imps {
			fmt.Fprintf(&out, "import %s\n", imp)
		}
	}
	if w.decls.Len() > 0 {
		out.WriteByte('\n')
		out.WriteString(w.decls.String())
	}
	out.WriteString("\nexport Run(k: i64): i64 {\n    var h: i64 = 0\n")
	out.WriteString(w.body.String())
	out.WriteString("    h = h *% 31 +% k\n    return h\n}\n")
	text := out.String()
	p := OracleShapeProgram{Kind: kind, Plant: w.plant, PlantForm: w.plantForm,
		SoundProgram: SoundProgram{Version: GenVersion, Profile: ProfileOracle, Seed: seed, Text: text, Entry: "Run",
			Params: []string{"k"}, Lines: strings.Count(text, "\n")}}
	for _, f := range oracleShapeForms[kind] {
		if w.forms[f] {
			p.Forms = append(p.Forms, f)
		}
	}
	return p
}

// OracleShapeSeed is the seed of the i-th program of kind in a set with
// base b.
func OracleShapeSeed(b uint64, kind OracleShapeKind, i int) uint64 {
	return splitmix64(b ^ uint64(kind+1)*0x9e3779b97f4a7c15 + uint64(i))
}

// oracleShapeEvalOutSeed is the seed of the program written beside a set's
// program of seed for the forms the known list names for the evaluator
// alone ("EvalOut").
func oracleShapeEvalOutSeed(seed uint64) uint64 { return splitmix64(seed ^ 0x4576616c4f7574) }

// OracleShapeSet is perKind programs of every kind from base b, kind by
// kind, each with every form known lists left out. Beside each, a kind with
// forms known lists for the evaluator alone (EvalOnly) has a program of
// those forms (EvalOut, with its own seed), unless a form they need is
// listed on a compiled side.
func OracleShapeSet(b uint64, perKind int, known OracleShapeKnownList) []OracleShapeProgram {
	var out []OracleShapeProgram
	for _, kind := range OracleShapeKinds {
		var evalOnly []string
		for _, f := range oracleShapeForms[kind] {
			if known.EvalOnly(f) && !slices.ContainsFunc(OracleShapeFormNeeds(f), known.Left) {
				evalOnly = append(evalOnly, f)
			}
		}
		for i := range perKind {
			seed := OracleShapeSeed(b, kind, i)
			out = append(out, GenerateOracleShape(kind, seed, known.Listed))
			if len(evalOnly) > 0 {
				p := generateShapeForms(kind, oracleShapeEvalOutSeed(seed), evalOnly)
				p.EvalOut = true
				out = append(out, p)
			}
		}
	}
	return out
}

// OracleShapeBatch is one batch of a set's shape programs: all of kinds
// internal/native emits (Native), or all of kinds it leaves to LLVM.
type OracleShapeBatch struct {
	Programs []OracleShapeProgram
	Native   bool
}

// OracleShapeBatches splits set into batches of at most OracleBatchMax
// programs, in set order, the programs of kinds internal/native emits first
// and apart from those of kinds it leaves to LLVM (NativeFallback): the
// native side may build several of a batch's modules as one pack, which
// falls back whole when one of them holds what internal/native leaves to
// LLVM.
func OracleShapeBatches(set []OracleShapeProgram) []OracleShapeBatch {
	var out []OracleShapeBatch
	for _, native := range []bool{true, false} {
		var cur []OracleShapeProgram
		for _, p := range set {
			if (p.Kind.NativeFallback() == "") != native {
				continue
			}
			if len(cur) == OracleBatchMax {
				out = append(out, OracleShapeBatch{Programs: cur, Native: native})
				cur = nil
			}
			cur = append(cur, p)
		}
		if len(cur) > 0 {
			out = append(out, OracleShapeBatch{Programs: cur, Native: native})
		}
	}
	return out
}

//go:embed oracleshape_known.txt
var oracleShapeKnownTxt string

// OracleShapeKnown is one entry of the shape forms' known-defect list: on
// Target, the program of Form alone fails How on Side, with What in the
// failure's text.
type OracleShapeKnown struct {
	Target string
	Form   string
	Side   OracleSide
	// How is "build" (the side's build reports What), "eval" (the
	// evaluator's half fails with What) or "value" (the comparison
	// presents as What).
	How  string
	What string
	Line int // in the list
}

func (k OracleShapeKnown) String() string {
	return fmt.Sprintf("%s %s %s %s %s", k.Target, k.Form, k.Side, k.How, k.What)
}

// OracleShapeKnownList is the parsed list.
type OracleShapeKnownList struct {
	Entries []OracleShapeKnown
}

// LoadOracleShapeKnown parses the embedded oracleshape_known.txt.
func LoadOracleShapeKnown() (OracleShapeKnownList, error) {
	return ParseOracleShapeKnown(oracleShapeKnownTxt)
}

// ParseOracleShapeKnown reads list text: blank lines and lines starting
// with '#' are skipped; every other line is "<target> <form> <side> <how>
// <what>", separated by single spaces, the form one of OracleShapeForms',
// the side eval, dev, release or native, how build, eval or value (build
// for a compiled side only, eval for the evaluator only), what non-empty,
// with entries in strictly increasing order of target, form and side.
func ParseOracleShapeKnown(text string) (OracleShapeKnownList, error) {
	var l OracleShapeKnownList
	for i, line := range splitLines(text) {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		bad := func(why string) (OracleShapeKnownList, error) {
			return OracleShapeKnownList{}, fmt.Errorf("oracleshape_known.txt:%d: %s: want \"<target> <form> <side> <how> <what>\", got %q", i+1, why, line)
		}
		f := strings.SplitN(line, " ", 5)
		if len(f) != 5 || f[0] == "" || f[4] == "" || strings.TrimSpace(f[4]) != f[4] {
			return bad("five fields")
		}
		if _, ok := OracleShapeFormKind(f[1]); !ok {
			return bad("no such form")
		}
		side := slices.IndexFunc(OracleSides[:], func(s OracleSide) bool { return s.String() == f[2] })
		if side < 0 {
			return bad("side is eval, dev, release or native")
		}
		k := OracleShapeKnown{Target: f[0], Form: f[1], Side: OracleSides[side], How: f[3], What: f[4], Line: i + 1}
		switch {
		case k.How == "build" && k.Side != SideEval, k.How == "eval" && k.Side == SideEval, k.How == "value":
		default:
			return bad("how is build (a compiled side), eval (the evaluator) or value")
		}
		if n := len(l.Entries); n > 0 && shapeKnownCmp(l.Entries[n-1], k) >= 0 {
			return OracleShapeKnownList{}, fmt.Errorf("oracleshape_known.txt:%d: %s is not after %s", i+1, k, l.Entries[n-1])
		}
		l.Entries = append(l.Entries, k)
	}
	return l, nil
}

func shapeKnownCmp(a, b OracleShapeKnown) int {
	return cmp.Or(cmp.Compare(a.Target, b.Target), cmp.Compare(a.Form, b.Form), cmp.Compare(a.Side, b.Side))
}

// Listed reports whether the list names form, for any target and side:
// the sets leave it out of its kind's programs on every target, since a
// form that fails a build or the evaluator would fail the whole batch it is
// in.
func (l OracleShapeKnownList) Listed(form string) bool {
	return slices.ContainsFunc(l.Entries, func(k OracleShapeKnown) bool { return k.Form == form })
}

// Left reports whether the list names form on a compiled side (a build
// failure or a value difference out of line there): the sets leave it out
// altogether.
func (l OracleShapeKnownList) Left(form string) bool {
	return slices.ContainsFunc(l.Entries, func(k OracleShapeKnown) bool { return k.Form == form && k.Side != SideEval })
}

// EvalOnly reports whether the list names form, and only for the
// evaluator: the sets compare it on the compiled sides alone (EvalOut).
func (l OracleShapeKnownList) EvalOnly(form string) bool {
	return l.Listed(form) && !l.Left(form)
}
