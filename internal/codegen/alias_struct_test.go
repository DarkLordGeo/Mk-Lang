// Why: borrow-driven scoped alias metadata for depth-1 and depth-2 struct
// and view projections and slice headers must both unlock LLVM optimizations
// (register-hoisted slice {ptr, len} headers in VM and bump-pool loops,
// vectorization without runtime alias checks) and remain strictly sound under
// interior mutability, mut view, raw pointers, var parameters, headerHeld, and
// caller mutation before inlining.
//
// What: TestAliasStructDepth1AndDepth2IR, TestAliasStructO2NoReloadsAndVectorize,
// TestAliasStructSoundnessNegative, and TestAliasStructNativeExecution.
//
// How: builds MIR units covering &Struct, mut Struct, view struct, plain view
// struct, depth-2 reference chains, Cell/RawPtr/MutView/var/headerHeld negative
// cases, compiles through codegen and clang -O2 (checking IR and x86_64 asm),
// and executes both MIR-harness and end-to-end .mk programs natively on Windows
// at -O0 and -O2.

package codegen

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

type aliasMDInfo struct {
	defs map[string]string
}

func parseAliasMD(ll string) *aliasMDInfo {
	defs := map[string]string{}
	re := regexp.MustCompile(`(?m)^(![0-9]+) = (.*)$`)
	for _, m := range re.FindAllStringSubmatch(ll, -1) {
		defs[m[1]] = m[2]
	}
	return &aliasMDInfo{defs: defs}
}

func (m *aliasMDInfo) declLabels(fnIR string) map[string]string {
	out := map[string]string{}
	re := regexp.MustCompile(`call void @llvm\.experimental\.noalias\.scope\.decl\(metadata (![0-9]+)\)`)
	labelRe := regexp.MustCompile(`"([^"]*)"\}$`)
	for _, match := range re.FindAllStringSubmatch(fnIR, -1) {
		list := match[1]
		scopeNode := strings.TrimSuffix(strings.TrimPrefix(m.defs[list], "!{"), "}")
		if lm := labelRe.FindStringSubmatch(m.defs[scopeNode]); lm != nil {
			out[list] = lm[1]
		}
	}
	return out
}

func (m *aliasMDInfo) listMembers(list string) []string {
	raw := strings.TrimSuffix(strings.TrimPrefix(m.defs[list], "!{"), "}")
	if raw == "" {
		return nil
	}
	return strings.Split(raw, ", ")
}

func (m *aliasMDInfo) scopeName(scopeNode string) string {
	lm := regexp.MustCompile(`"([^"]*)"\}$`).FindStringSubmatch(m.defs[scopeNode])
	if lm == nil {
		return ""
	}
	return lm[1]
}

func (m *aliasMDInfo) lineHasScopeLabel(line string, ownSuffix string, wantNoalias []string, forbidNoalias []string) error {
	sm := regexp.MustCompile(`!alias\.scope (![0-9]+)`).FindStringSubmatch(line)
	if sm == nil {
		return fmt.Errorf("missing !alias.scope in line: %s", line)
	}
	ownNodes := m.listMembers(sm[1])
	if len(ownNodes) != 1 || !strings.HasSuffix(m.scopeName(ownNodes[0]), ownSuffix) {
		return fmt.Errorf("unexpected !alias.scope %v on line: %s", ownNodes, line)
	}
	nm := regexp.MustCompile(`!noalias (![0-9]+)`).FindStringSubmatch(line)
	noSet := map[string]bool{}
	if nm != nil {
		for _, node := range m.listMembers(nm[1]) {
			noSet[m.scopeName(node)] = true
		}
	}
	for _, w := range wantNoalias {
		found := false
		for name := range noSet {
			if strings.HasSuffix(name, w) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("line missing !noalias suffix %q (have %v): %s", w, noSet, line)
		}
	}
	for _, f := range forbidNoalias {
		for name := range noSet {
			if strings.HasSuffix(name, f) {
				return fmt.Errorf("line has forbidden !noalias suffix %q (have %v): %s", f, noSet, line)
			}
		}
	}
	return nil
}

func clangEmit(t *testing.T, target types.Target, dir, name, ll string, extraArgs ...string) string {
	t.Helper()
	bin := needLLVM(t)
	src := filepath.Join(dir, name+".ll")
	if err := os.WriteFile(src, []byte(ll), 0o644); err != nil {
		t.Fatal(err)
	}
	ext := ".s"
	for _, a := range extraArgs {
		if a == "-emit-llvm" {
			ext = ".opt.ll"
		}
	}
	out := filepath.Join(dir, name+ext)
	args := []string{tool(bin, "clang"), "--target=" + target.LLVMTriple, "-S"}
	args = append(args, extraArgs...)
	args = append(args, "-Wno-override-module", "-fverify-intermediate-code", "-o", out, src)
	runTool(t, args...)
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func viewStructT(e *testEnv, name string, mutView, plainView bool, fields ...types.TypeID) types.TypeID {
	d := &types.StructDecl{View: true, MutView: mutView, PlainView: plainView}
	for i, f := range fields {
		d.Fields = append(d.Fields, types.FieldDecl{Name: e.in.Intern("f" + string(rune('a'+i))), Type: f})
	}
	id := e.item(name, types.KindStruct, d)
	e.tt.Get(e.tt.Named(id, nil))
	return e.tt.Named(id, nil)
}

func TestAliasStructDepth1AndDepth2IR(t *testing.T) {
	e := newTestEnv()
	mutI64 := e.tt.MutSlice(types.I64)
	slI64 := e.tt.Slice(types.I64)
	slU8 := e.tt.Slice(types.U8)

	// Depth-1 mut Struct with disjoint mut []i64, mut []i64, []i64, str, and scalar i64.
	twoMutS := e.structT("TwoMutS", mutI64, mutI64, slI64, types.Str, types.I64)
	mutTwoMut := e.tt.Mut(twoMutS)
	mutFieldsFn := e.body(e.fn("MutFields", []types.TypeID{mutTwoMut, types.Int}, types.Int, 0))
	{
		f := mutFieldsFn
		f.assign(derefFieldSlice(f, 1, twoMutS, 0, mutI64, types.I64, 2), use(mir.Imm(types.I64, 11)), f.at(1, 2))
		f.assign(derefFieldSlice(f, 1, twoMutS, 1, mutI64, types.I64, 2), use(mir.Imm(types.I64, 22)), f.at(2, 2))
		tRo, tTxt, tLen := f.local(types.I64), f.local(types.U8), f.local(types.Int)
		f.assign(place(tRo), use(mir.Copy(derefFieldSlice(f, 1, twoMutS, 2, slI64, types.I64, 2))), f.at(3, 2))
		f.assign(place(tTxt), use(mir.Copy(derefFieldSlice(f, 1, twoMutS, 3, types.Str, types.U8, 2))), f.at(4, 2))
		f.assign(place(tLen), mir.Rvalue{Kind: mir.RvLen, Place: f.b.Place(1,
			mir.Projection{Kind: mir.ProjDeref, Type: twoMutS},
			mir.Projection{Kind: mir.ProjField, A: 2, Type: slI64}), Type: types.Int}, f.at(5, 2))
		f.assign(f.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: twoMutS},
			mir.Projection{Kind: mir.ProjField, A: 4, Type: types.I64}), use(mir.Copy(place(tRo))), f.at(6, 2))
		f.assign(place(0), use(mir.Copy(place(tLen))), f.at(7, 2))
		f.ret(f.at(8, 2))
	}

	// view struct & plain view struct parameters.
	viewPairT := viewStructT(e, "ViewPair", false, false, mutI64, slI64, types.Str, types.I64)
	viewFn := e.body(e.fn("ViewWork", []types.TypeID{viewPairT, types.Int}, types.Int, 0))
	{
		f := viewFn
		f.assign(f.b.Place(1, mir.Projection{Kind: mir.ProjField, A: 0, Type: mutI64},
			mir.Projection{Kind: mir.ProjIndex, A: 2, Type: types.I64}), use(mir.Imm(types.I64, 33)), f.at(1, 2))
		tRo, tCh, tLen := f.local(types.I64), f.local(types.U8), f.local(types.Int)
		f.assign(place(tRo), use(mir.Copy(f.b.Place(1, mir.Projection{Kind: mir.ProjField, A: 1, Type: slI64},
			mir.Projection{Kind: mir.ProjIndex, A: 2, Type: types.I64}))), f.at(2, 2))
		f.assign(place(tCh), use(mir.Copy(f.b.Place(1, mir.Projection{Kind: mir.ProjField, A: 2, Type: types.Str},
			mir.Projection{Kind: mir.ProjIndex, A: 2, Type: types.U8}))), f.at(3, 2))
		f.assign(place(tLen), mir.Rvalue{Kind: mir.RvLen, Place: f.b.Place(1,
			mir.Projection{Kind: mir.ProjField, A: 1, Type: slI64}), Type: types.Int}, f.at(4, 2))
		f.assign(place(0), use(mir.Copy(place(tLen))), f.at(5, 2))
		f.ret(f.at(6, 2))
	}

	plainViewT := viewStructT(e, "PlainView", false, true, slI64, types.Str)
	plainViewFn := e.body(e.fn("PlainViewWork", []types.TypeID{mutI64, plainViewT, types.Int}, types.I64, 0))
	{
		f := plainViewFn
		tRo, tCh := f.local(types.I64), f.local(types.U8)
		f.assign(place(tRo), use(mir.Copy(f.b.Place(2, mir.Projection{Kind: mir.ProjField, A: 0, Type: slI64},
			mir.Projection{Kind: mir.ProjIndex, A: 3, Type: types.I64}))), f.at(1, 2))
		f.assign(place(tCh), use(mir.Copy(f.b.Place(2, mir.Projection{Kind: mir.ProjField, A: 1, Type: types.Str},
			mir.Projection{Kind: mir.ProjIndex, A: 3, Type: types.U8}))), f.at(2, 2))
		f.assign(f.b.Place(1, mir.Projection{Kind: mir.ProjIndex, A: 3, Type: types.I64}), use(mir.Copy(place(tRo))), f.at(3, 2))
		f.assign(place(0), use(mir.Copy(place(tRo))), f.at(4, 2))
		f.ret(f.at(5, 2))
	}

	// Depth-2 projections: mut Outer -> mut Inner / &Inner, view -> &Program, and &Outer sharing rule.
	innerT := e.structT("InnerD2", mutI64, slI64)
	outerT := e.structT("OuterD2", e.tt.Mut(innerT), e.tt.Mut(innerT), e.tt.Ref(innerT))
	d2Place := func(f *fnb, fi uint32, rf, sf types.TypeID, sfi uint32, st types.TypeID, idx mir.LocalID) mir.Place {
		return f.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: outerT},
			mir.Projection{Kind: mir.ProjField, A: fi, Type: rf}, mir.Projection{Kind: mir.ProjDeref, Type: innerT},
			mir.Projection{Kind: mir.ProjField, A: sfi, Type: sf}, mir.Projection{Kind: mir.ProjIndex, A: uint32(idx), Type: st})
	}
	depth2MutFn := e.body(e.fn("Depth2Mut", []types.TypeID{e.tt.Mut(outerT), types.Int}, types.I64, 0))
	{
		f := depth2MutFn
		f.assign(d2Place(f, 0, e.tt.Mut(innerT), mutI64, 0, types.I64, 2), use(mir.Imm(types.I64, 71)), f.at(1, 2))
		f.assign(d2Place(f, 1, e.tt.Mut(innerT), mutI64, 0, types.I64, 2), use(mir.Imm(types.I64, 72)), f.at(2, 2))
		tL, tR := f.local(types.I64), f.local(types.I64)
		f.assign(place(tL), use(mir.Copy(d2Place(f, 0, e.tt.Mut(innerT), slI64, 1, types.I64, 2))), f.at(3, 2))
		f.assign(place(tR), use(mir.Copy(d2Place(f, 2, e.tt.Ref(innerT), slI64, 1, types.I64, 2))), f.at(4, 2))
		f.assign(place(0), bin(mir.AddWrap, mir.Copy(place(tL)), mir.Copy(place(tR))), f.at(5, 2))
		f.ret(f.at(6, 2))
	}

	progT := e.structT("ProgD2", slU8, slI64)
	viewRefT := viewStructT(e, "ViewToProg", false, false, e.tt.Ref(progT), mutI64)
	viewToRefFn := e.body(e.fn("ViewToRef", []types.TypeID{viewRefT, types.Int}, types.I64, 0))
	{
		f := viewToRefFn
		tC, tW := f.local(types.U8), f.local(types.I64)
		f.assign(place(tC), use(mir.Copy(f.b.Place(1, mir.Projection{Kind: mir.ProjField, A: 0, Type: e.tt.Ref(progT)},
			mir.Projection{Kind: mir.ProjDeref, Type: progT}, mir.Projection{Kind: mir.ProjField, A: 0, Type: slU8},
			mir.Projection{Kind: mir.ProjIndex, A: 2, Type: types.U8}))), f.at(1, 2))
		f.assign(place(tW), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastLossless, A: mir.Copy(place(tC)), Type: types.I64}, f.at(2, 2))
		f.assign(f.b.Place(1, mir.Projection{Kind: mir.ProjField, A: 1, Type: mutI64},
			mir.Projection{Kind: mir.ProjIndex, A: 2, Type: types.I64}), use(mir.Copy(place(tW))), f.at(3, 2))
		f.assign(place(0), use(mir.Copy(place(tW))), f.at(4, 2))
		f.ret(f.at(5, 2))
	}

	// Shared &Outer containing mut Inner: &Outer downgrades Inner to shared, still disjoint from dst: mut []i64.
	refOuterFn := e.body(e.fn("RefOuter", []types.TypeID{e.tt.Ref(outerT), mutI64, types.Int}, types.I64, 0))
	{
		f := refOuterFn
		tA, tB := f.local(types.I64), f.local(types.I64)
		f.assign(place(tA), use(mir.Copy(d2Place(f, 0, e.tt.Mut(innerT), mutI64, 0, types.I64, 3))), f.at(1, 2))
		f.assign(place(tB), use(mir.Copy(d2Place(f, 2, e.tt.Ref(innerT), slI64, 1, types.I64, 3))), f.at(2, 2))
		f.assign(f.b.Place(2, mir.Projection{Kind: mir.ProjIndex, A: 3, Type: types.I64}),
			use(mir.Copy(place(tA))), f.at(3, 2))
		f.assign(place(0), bin(mir.AddWrap, mir.Copy(place(tA)), mir.Copy(place(tB))), f.at(4, 2))
		f.ret(f.at(5, 2))
	}

	u := unitOf(e, []*mir.Body{mutFieldsFn.b, viewFn.b, plainViewFn.b, depth2MutFn.b, viewToRefFn.b, refOuterFn.b})

	for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux, types.Aarch64Linux} {
		t.Run(target.Name, func(t *testing.T) {
			ll := emit(t, e, u, target, types.Release)
			md := parseAliasMD(ll)

			// 1. MutFields
			mfIR := fnText(ll, "mk.main.MutFields")
			if decls := md.declLabels(mfIR); len(decls) != 5 {
				t.Fatalf("MutFields: got %d scope decls %v, want 5:\n%s", len(decls), decls, mfIR)
			}
			lines := strings.Split(mfIR, "\n")
			checkLine := func(needle, own string, wantNo, forbidNo []string) {
				t.Helper()
				for _, ln := range lines {
					if strings.Contains(ln, needle) {
						if err := md.lineHasScopeLabel(ln, own, wantNo, forbidNo); err != nil {
							t.Errorf("%s (%q): %v", "MutFields", needle, err)
						}
						return
					}
				}
				t.Errorf("MutFields: line matching %q not found in:\n%s", needle, mfIR)
			}
			checkLine("store i64 11, ptr", "param 0.f0", []string{"param 0 header", "param 0.f1", "param 0.f2", "param 0.f3"}, nil)
			checkLine("store i64 22, ptr", "param 0.f1", []string{"param 0 header", "param 0.f0", "param 0.f2", "param 0.f3"}, nil)
			foundRo := false
			for _, ln := range lines {
				if strings.Contains(ln, "load i64, ptr %") && strings.Contains(ln, "!alias.scope") && !strings.Contains(ln, "!range") {
					if err := md.lineHasScopeLabel(ln, "param 0.f2", []string{"param 0 header", "param 0.f0", "param 0.f1"}, []string{"param 0.f3"}); err != nil {
						t.Errorf("MutFields ro load: %v", err)
					}
					foundRo = true
					break
				}
			}
			if !foundRo {
				t.Errorf("MutFields: scoped ro i64 load not found in:\n%s", mfIR)
			}
			checkLine("load i8, ptr", "param 0.f3", []string{"param 0 header", "param 0.f0", "param 0.f1"}, []string{"param 0.f2"})

			// Every slice ptr/len load from p's fields must carry "param 0 header" and !noalias the element scopes.
			ptrLoads := 0
			lenLoads := 0
			for _, ln := range lines {
				if strings.Contains(ln, "load ptr, ptr %") && strings.Contains(ln, "!nonnull") && !strings.Contains(ln, "!align ") {
					if err := md.lineHasScopeLabel(ln, "param 0 header", []string{"param 0.f0", "param 0.f1", "param 0.f2", "param 0.f3"}, nil); err != nil {
						t.Errorf("MutFields ptr load: %v", err)
					}
					ptrLoads++
				}
				if strings.Contains(ln, "load i64, ptr %") && strings.Contains(ln, "!range") {
					if err := md.lineHasScopeLabel(ln, "param 0 header", []string{"param 0.f0", "param 0.f1", "param 0.f2", "param 0.f3"}, nil); err != nil {
						t.Errorf("MutFields len load: %v", err)
					}
					lenLoads++
				}
			}
			if ptrLoads != 4 || lenLoads != 1 {
				t.Errorf("MutFields: got %d tagged ptr loads and %d len load, want 4 and 1:\n%s", ptrLoads, lenLoads, mfIR)
			}

			// 2. ViewWork & PlainViewWork
			vwIR := fnText(ll, "mk.main.ViewWork")
			if len(md.declLabels(vwIR)) != 4 {
				t.Errorf("ViewWork: expected 4 scope decls, got:\n%s", vwIR)
			}
			if !strings.Contains(vwIR, "store i64 33, ptr") || !strings.Contains(vwIR, "!alias.scope") {
				t.Errorf("ViewWork missing scoped store:\n%s", vwIR)
			}
			pvIR := fnText(ll, "mk.main.PlainViewWork")
			if len(md.declLabels(pvIR)) != 4 {
				t.Errorf("PlainViewWork: expected 4 scope decls (dst + PlainView header/ro/s), got:\n%s", pvIR)
			}

			// 3. Depth2Mut
			d2IR := fnText(ll, "mk.main.Depth2Mut")
			d2Lines := strings.Split(d2IR, "\n")
			checkD2 := func(needle, own string, want, forbid []string) {
				t.Helper()
				for _, ln := range d2Lines {
					if strings.Contains(ln, needle) {
						if err := md.lineHasScopeLabel(ln, own, want, forbid); err != nil {
							t.Errorf("Depth2Mut %q: %v", needle, err)
						}
						return
					}
				}
				t.Errorf("Depth2Mut: missing %q in:\n%s", needle, d2IR)
			}
			checkD2("store i64 71, ptr", "param 0.f0.f0", []string{"param 0 header", "param 0.f0 header", "param 0.f1 header", "param 0.f1.f0", "param 0.f2 header", "param 0.f2.f1"}, nil)
			checkD2("store i64 72, ptr", "param 0.f1.f0", []string{"param 0.f0.f0", "param 0.f0.f1", "param 0.f2.f1"}, nil)
			// Shared p.f2.f1 (&Inner.ro) must NEVER !noalias p.f0.f1, while !noalias mut fields p.f0.f0 & p.f1.f0.
			var roLoads int
			for _, ln := range d2Lines {
				if strings.Contains(ln, "load i64, ptr") && strings.Contains(ln, "!alias.scope") {
					if strings.Contains(ln, "align 8, !noundef") {
						roLoads++
					}
				}
			}
			if roLoads < 2 {
				t.Errorf("Depth2Mut: expected tagged depth-2 slice reads, got %d:\n%s", roLoads, d2IR)
			}

			// 4. ViewToRef (view -> &ProgD2(code, consts) + dst -> 5 disjoint regions)
			vrIR := fnText(ll, "mk.main.ViewToRef")
			if len(md.declLabels(vrIR)) != 5 {
				t.Errorf("ViewToRef: expected 5 scope decls, got:\n%s", vrIR)
			}
			if !strings.Contains(vrIR, "load i8, ptr") || !strings.Contains(vrIR, "!noalias") {
				t.Errorf("ViewToRef missing scoped depth-2 load:\n%s", vrIR)
			}

			// 5. RefOuter (&Outer shared root downgrades mut Inner to shared)
			roIR := fnText(ll, "mk.main.RefOuter")
			roLabels := md.declLabels(roIR)
			// Find scope of param 0.f0.f0 and verify it does NOT claim !noalias param 0.f2.f1.
			for _, ln := range strings.Split(roIR, "\n") {
				if strings.Contains(ln, "load i64, ptr") && strings.Contains(ln, "!alias.scope") {
					sm := regexp.MustCompile(`!alias\.scope (![0-9]+)`).FindStringSubmatch(ln)
					if sm != nil && strings.HasSuffix(roLabels[sm[1]], "param 0.f0.f0") {
						if err := md.lineHasScopeLabel(ln, "param 0.f0.f0", []string{"param 1"}, []string{"param 0.f2.f1", "param 0 header"}); err != nil {
							t.Errorf("RefOuter: %v", err)
						}
					}
				}
			}
		})
	}
}

// vmExecBody builds Exec(vm: mut Vm, prog: &Program): int where
// Vm { stack: mut []i64, regs: mut []i64, ip: int, sp: int },
// Program { code: []u8, consts: []i64 }.
func vmExecBody(e *testEnv, name string) *mir.Body {
	mutI64 := e.tt.MutSlice(types.I64)
	slI64 := e.tt.Slice(types.I64)
	slU8 := e.tt.Slice(types.U8)
	vmT := e.structT("VmLoop", mutI64, mutI64, types.Int, types.Int)
	progT := e.structT("ProgLoop", slU8, slI64)

	f := e.body(e.fn(name, []types.TypeID{e.tt.Mut(vmT), e.tt.Ref(progT)}, types.Int, 0))
	ip := f.local(types.Int)
	sp := f.local(types.Int)
	codeLen := f.local(types.Int)
	stackLen := f.local(types.Int)
	constsLen := f.local(types.Int)
	regsLen := f.local(types.Int)
	cond := f.local(types.Bool)
	c2 := f.local(types.Bool)
	op8 := f.local(types.U8)
	opIdx := f.local(types.Int)
	cval := f.local(types.I64)
	rval := f.local(types.I64)
	sum := f.local(types.I64)

	hdr := f.newBlock()
	chkStack := f.newBlock()
	body := f.newBlock()
	trap := f.newBlock()
	exit := f.newBlock()

	f.term(mir.Terminator{Kind: mir.TermGoto, Target: hdr, Span: f.at(1, 2)})

	// while vm.ip < prog.code.len() && vm.sp < vm.stack.len()
	f.cur = hdr
	f.assign(place(ip), use(mir.Copy(f.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: vmT},
		mir.Projection{Kind: mir.ProjField, A: 2, Type: types.Int}))), f.at(2, 2))
	f.assign(place(codeLen), mir.Rvalue{Kind: mir.RvLen, Place: f.b.Place(2,
		mir.Projection{Kind: mir.ProjDeref, Type: progT},
		mir.Projection{Kind: mir.ProjField, A: 0, Type: slU8}), Type: types.Int}, f.at(2, 5))
	f.assign(place(cond), bin(mir.Lt, mir.Copy(place(ip)), mir.Copy(place(codeLen))), f.at(2, 8))
	f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(cond)),
		Cases:   f.b.AddCases(mir.SwitchCase{Value: 1, Target: chkStack}, mir.SwitchCase{Value: 0, Target: exit}),
		Default: mir.NoBlock, Span: f.at(2, 9)})

	f.cur = chkStack
	f.assign(place(sp), use(mir.Copy(f.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: vmT},
		mir.Projection{Kind: mir.ProjField, A: 3, Type: types.Int}))), f.at(3, 2))
	f.assign(place(stackLen), mir.Rvalue{Kind: mir.RvLen, Place: f.b.Place(1,
		mir.Projection{Kind: mir.ProjDeref, Type: vmT},
		mir.Projection{Kind: mir.ProjField, A: 0, Type: mutI64}), Type: types.Int}, f.at(3, 5))
	f.assign(place(cond), bin(mir.Lt, mir.Copy(place(sp)), mir.Copy(place(stackLen))), f.at(3, 8))
	f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(cond)),
		Cases:   f.b.AddCases(mir.SwitchCase{Value: 1, Target: body}, mir.SwitchCase{Value: 0, Target: exit}),
		Default: mir.NoBlock, Span: f.at(3, 9)})

	// Body: op := prog.code[ip]; checks op < consts.len && op < regs.len; updates vm.stack[sp], vm.regs[op], vm.ip, vm.sp
	f.cur = body
	f.assign(place(op8), use(mir.Copy(f.b.Place(2,
		mir.Projection{Kind: mir.ProjDeref, Type: progT},
		mir.Projection{Kind: mir.ProjField, A: 0, Type: slU8},
		mir.Projection{Kind: mir.ProjIndex, A: uint32(ip), Type: types.U8}))), f.at(4, 2))
	f.assign(place(opIdx), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastLossless, A: mir.Copy(place(op8)), Type: types.Int}, f.at(4, 5))
	f.assign(place(constsLen), mir.Rvalue{Kind: mir.RvLen, Place: f.b.Place(2,
		mir.Projection{Kind: mir.ProjDeref, Type: progT},
		mir.Projection{Kind: mir.ProjField, A: 1, Type: slI64}), Type: types.Int}, f.at(4, 6))
	f.assign(place(regsLen), mir.Rvalue{Kind: mir.RvLen, Place: f.b.Place(1,
		mir.Projection{Kind: mir.ProjDeref, Type: vmT},
		mir.Projection{Kind: mir.ProjField, A: 1, Type: mutI64}), Type: types.Int}, f.at(4, 7))
	f.assign(place(c2), bin(mir.Lt, mir.Copy(place(opIdx)), mir.Copy(place(constsLen))), f.at(4, 8))
	chkRegs := f.newBlock()
	inner := f.newBlock()
	f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c2)),
		Cases:   f.b.AddCases(mir.SwitchCase{Value: 1, Target: chkRegs}, mir.SwitchCase{Value: 0, Target: trap}),
		Default: mir.NoBlock, Span: f.at(4, 9)})

	f.cur = chkRegs
	f.assign(place(c2), bin(mir.Lt, mir.Copy(place(opIdx)), mir.Copy(place(regsLen))), f.at(4, 10))
	f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c2)),
		Cases:   f.b.AddCases(mir.SwitchCase{Value: 1, Target: inner}, mir.SwitchCase{Value: 0, Target: trap}),
		Default: mir.NoBlock, Span: f.at(4, 11)})

	f.cur = inner
	f.assign(place(cval), use(mir.Copy(f.b.Place(2,
		mir.Projection{Kind: mir.ProjDeref, Type: progT},
		mir.Projection{Kind: mir.ProjField, A: 1, Type: slI64},
		mir.Projection{Kind: mir.ProjIndex, A: uint32(opIdx), Type: types.I64}))), f.at(5, 2))
	f.assign(place(rval), use(mir.Copy(f.b.Place(1,
		mir.Projection{Kind: mir.ProjDeref, Type: vmT},
		mir.Projection{Kind: mir.ProjField, A: 1, Type: mutI64},
		mir.Projection{Kind: mir.ProjIndex, A: uint32(opIdx), Type: types.I64}))), f.at(5, 4))
	f.assign(place(sum), bin(mir.AddWrap, mir.Copy(place(cval)), mir.Copy(place(rval))), f.at(5, 6))
	f.assign(f.b.Place(1,
		mir.Projection{Kind: mir.ProjDeref, Type: vmT},
		mir.Projection{Kind: mir.ProjField, A: 0, Type: mutI64},
		mir.Projection{Kind: mir.ProjIndex, A: uint32(sp), Type: types.I64}),
		use(mir.Copy(place(sum))), f.at(5, 8))
	f.assign(f.b.Place(1,
		mir.Projection{Kind: mir.ProjDeref, Type: vmT},
		mir.Projection{Kind: mir.ProjField, A: 1, Type: mutI64},
		mir.Projection{Kind: mir.ProjIndex, A: uint32(opIdx), Type: types.I64}),
		bin(mir.AddWrap, mir.Copy(place(sum)), mir.Imm(types.I64, 1)), f.at(5, 10))
	f.assign(f.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: vmT},
		mir.Projection{Kind: mir.ProjField, A: 2, Type: types.Int}),
		bin(mir.AddWrap, mir.Copy(place(ip)), mir.Imm(types.Int, 1)), f.at(6, 2))
	f.assign(f.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: vmT},
		mir.Projection{Kind: mir.ProjField, A: 3, Type: types.Int}),
		bin(mir.AddWrap, mir.Copy(place(sp)), mir.Imm(types.Int, 1)), f.at(6, 4))
	f.term(mir.Terminator{Kind: mir.TermGoto, Target: hdr, Span: f.at(6, 6)})

	f.cur = trap
	f.term(mir.Terminator{Kind: mir.TermPanic, Panic: types.PanicBounds, Span: f.at(7, 2)})

	f.cur = exit
	f.assign(place(0), use(mir.Copy(place(ip))), f.at(8, 2))
	f.ret(f.at(8, 4))
	return f.b
}

func poolLoopBody(e *testEnv, name string) *mir.Body {
	nodeT := e.structT("PoolNode", types.U32, types.U32)
	mutNodes := e.tt.MutSlice(nodeT)
	poolT := e.structT("PoolState", mutNodes, types.U32)

	f := e.body(e.fn(name, []types.TypeID{e.tt.Mut(poolT), types.Int}, types.U32, 0))
	i := f.local(types.Int)
	cond := f.local(types.Bool)
	idx32 := f.local(types.U32)
	idxInt := f.local(types.Int)
	nLen := f.local(types.Int)
	nextTop := f.local(types.U32)
	rhs32 := f.local(types.U32)

	f.assign(place(i), use(mir.Imm(types.Int, 0)), f.at(1, 2))
	hdr := f.newBlock()
	body := f.newBlock()
	write := f.newBlock()
	trap := f.newBlock()
	exit := f.newBlock()
	f.term(mir.Terminator{Kind: mir.TermGoto, Target: hdr, Span: f.at(1, 4)})

	f.cur = hdr
	f.assign(place(cond), bin(mir.Lt, mir.Copy(place(i)), mir.Copy(place(2))), f.at(2, 2))
	f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(cond)),
		Cases:   f.b.AddCases(mir.SwitchCase{Value: 1, Target: body}, mir.SwitchCase{Value: 0, Target: exit}),
		Default: mir.NoBlock, Span: f.at(2, 4)})

	f.cur = body
	f.assign(place(idx32), use(mir.Copy(f.b.Place(1,
		mir.Projection{Kind: mir.ProjDeref, Type: poolT},
		mir.Projection{Kind: mir.ProjField, A: 1, Type: types.U32}))), f.at(3, 2))
	f.assign(place(nextTop), bin(mir.AddWrap, mir.Copy(place(idx32)), mir.Imm(types.U32, 1)), f.at(3, 4))
	f.assign(f.b.Place(1,
		mir.Projection{Kind: mir.ProjDeref, Type: poolT},
		mir.Projection{Kind: mir.ProjField, A: 1, Type: types.U32}),
		use(mir.Copy(place(nextTop))), f.at(3, 6))
	f.assign(place(idxInt), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastLossless, A: mir.Copy(place(idx32)), Type: types.Int}, f.at(3, 8))
	f.assign(place(nLen), mir.Rvalue{Kind: mir.RvLen, Place: f.b.Place(1,
		mir.Projection{Kind: mir.ProjDeref, Type: poolT},
		mir.Projection{Kind: mir.ProjField, A: 0, Type: mutNodes}), Type: types.Int}, f.at(3, 10))
	f.assign(place(cond), bin(mir.Lt, mir.Copy(place(idxInt)), mir.Copy(place(nLen))), f.at(3, 12))
	f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(cond)),
		Cases:   f.b.AddCases(mir.SwitchCase{Value: 1, Target: write}, mir.SwitchCase{Value: 0, Target: trap}),
		Default: mir.NoBlock, Span: f.at(3, 14)})

	f.cur = write
	f.assign(place(rhs32), bin(mir.AddWrap, mir.Copy(place(idx32)), mir.Imm(types.U32, 7)), f.at(4, 2))
	f.assign(f.b.Place(1,
		mir.Projection{Kind: mir.ProjDeref, Type: poolT},
		mir.Projection{Kind: mir.ProjField, A: 0, Type: mutNodes},
		mir.Projection{Kind: mir.ProjIndex, A: uint32(idxInt), Type: nodeT}),
		mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Type: nodeT, Item: e.tt.Get(nodeT).Item,
			Ops: f.b.AddOperands(mir.Copy(place(idx32)), mir.Copy(place(rhs32)))}, f.at(4, 4))
	f.assign(place(i), bin(mir.AddNoWrap, mir.Copy(place(i)), mir.Imm(types.Int, 1)), f.at(4, 6))
	f.term(mir.Terminator{Kind: mir.TermGoto, Target: hdr, Span: f.at(4, 8)})

	f.cur = trap
	f.term(mir.Terminator{Kind: mir.TermPanic, Panic: types.PanicBounds, Span: f.at(5, 2)})

	f.cur = exit
	f.assign(place(0), use(mir.Copy(f.b.Place(1,
		mir.Projection{Kind: mir.ProjDeref, Type: poolT},
		mir.Projection{Kind: mir.ProjField, A: 1, Type: types.U32}))), f.at(6, 2))
	f.ret(f.at(6, 4))
	return f.b
}

// irLoopBody extracts all instructions belonging to natural loop blocks in fnIR.
func irLoopBlocks(fnIR string) []string {
	lines := strings.Split(fnIR, "\n")
	type blk struct {
		name  string
		lines []string
		succs []string
	}
	var blocks []*blk
	byName := map[string]*blk{}
	var cur *blk
	lblRe := regexp.MustCompile(`^([A-Za-z0-9_.$]+):(?:\s*;.*)?$`)
	targetRe := regexp.MustCompile(`label %([A-Za-z0-9_.$]+)`)
	for _, ln := range lines {
		if m := lblRe.FindStringSubmatch(strings.TrimSpace(ln)); m != nil {
			cur = &blk{name: m[1]}
			blocks = append(blocks, cur)
			byName[cur.name] = cur
			continue
		}
		if strings.TrimSpace(ln) == "}" {
			cur = nil
			continue
		}
		if cur != nil {
			cur.lines = append(cur.lines, ln)
			for _, tm := range targetRe.FindAllStringSubmatch(ln, -1) {
				cur.succs = append(cur.succs, tm[1])
			}
		}
	}
	order := map[string]int{}
	for i, b := range blocks {
		order[b.name] = i
	}
	var loopText []string
	inLoop := map[string]bool{}
	for _, b := range blocks {
		for _, s := range b.succs {
			if si, ok := order[s]; ok && si <= order[b.name] {
				// Mark all blocks that can reach b from s and stay <= b.
				q := []string{b.name}
				inLoop[s] = true
				inLoop[b.name] = true
				for len(q) > 0 {
					x := q[0]
					q = q[1:]
					for _, cand := range blocks {
						if inLoop[cand.name] || order[cand.name] < si {
							continue
						}
						for _, succ := range cand.succs {
							if succ == x {
								inLoop[cand.name] = true
								q = append(q, cand.name)
								break
							}
						}
					}
				}
			}
		}
	}
	for _, b := range blocks {
		if inLoop[b.name] {
			loopText = append(loopText, b.lines...)
		}
	}
	return loopText
}

func asmFuncSection(asm, sym string) string {
	idx := strings.Index(asm, sym+":")
	if idx < 0 {
		return ""
	}
	rest := asm[idx:]
	if end := strings.Index(rest, ".seh_endproc"); end >= 0 {
		return rest[:end]
	}
	return rest
}

func TestAliasStructO2NoReloadsAndVectorize(t *testing.T) {
	needLLVM(t)
	e := newTestEnv()
	execB := vmExecBody(e, "Exec")
	poolB := poolLoopBody(e, "PoolLoop")

	// Vectorizable loop over disjoint mut []i64 and []i64 inside one mut Struct.
	mutI64 := e.tt.MutSlice(types.I64)
	slI64 := e.tt.Slice(types.I64)
	pairS := e.structT("VecPair", mutI64, slI64)
	vecF := e.body(e.fn("VecStructLoop", []types.TypeID{e.tt.Mut(pairS), types.Int}, types.Void, 0))
	{
		f := vecF
		i := f.local(types.Int)
		c := f.local(types.Bool)
		v := f.local(types.I64)
		f.assign(place(i), use(mir.Imm(types.Int, 0)), f.at(1, 2))
		hdr, body, exit := f.newBlock(), f.newBlock(), f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermGoto, Target: hdr, Span: f.at(1, 4)})
		f.cur = hdr
		f.assign(place(c), bin(mir.Lt, mir.Copy(place(i)), mir.Copy(place(2))), f.at(2, 2))
		f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c)),
			Cases:   f.b.AddCases(mir.SwitchCase{Value: 1, Target: body}, mir.SwitchCase{Value: 0, Target: exit}),
			Default: mir.NoBlock, Span: f.at(2, 4)})
		f.cur = body
		f.assign(place(v), use(mir.Copy(f.b.Place(1,
			mir.Projection{Kind: mir.ProjDeref, Type: pairS},
			mir.Projection{Kind: mir.ProjField, A: 1, Type: slI64},
			mir.Projection{Kind: mir.ProjIndex, A: uint32(i), Type: types.I64}))), f.at(3, 2))
		f.assign(f.b.Place(1,
			mir.Projection{Kind: mir.ProjDeref, Type: pairS},
			mir.Projection{Kind: mir.ProjField, A: 0, Type: mutI64},
			mir.Projection{Kind: mir.ProjIndex, A: uint32(i), Type: types.I64}),
			bin(mir.AddWrap, mir.Copy(place(v)), mir.Imm(types.I64, 1)), f.at(3, 4))
		f.assign(place(i), bin(mir.AddNoWrap, mir.Copy(place(i)), mir.Imm(types.Int, 1)), f.at(3, 6))
		f.term(mir.Terminator{Kind: mir.TermGoto, Target: hdr, Span: f.at(3, 8)})
		f.cur = exit
		f.ret(f.at(4, 2))
	}

	u := unitOf(e, []*mir.Body{execB, poolB, vecF.b})
	target := types.X86_64Windows
	ll := emit(t, e, u, target, types.Release)
	dir := t.TempDir()
	optIR := clangEmit(t, target, dir, "opt", ll, "-O2", "-emit-llvm")
	asm := clangEmit(t, target, dir, "asm", ll, "-O2")

	// 1. Exec: zero ptr/len reloads inside the loop in -O2 IR and zero [rcx+...]/[rdx+...] header reloads in asm.
	execOpt := fnText(optIR, "mk.main.Exec")
	execLoop := irLoopBlocks(execOpt)
	if len(execLoop) == 0 {
		t.Fatalf("Exec -O2 IR had no loop blocks:\n%s", execOpt)
	}
	for _, ln := range execLoop {
		if strings.Contains(ln, "load ptr,") {
			t.Errorf("Exec -O2 loop reloaded a slice data ptr inside loop:\n%s\nfull opt:\n%s", ln, execOpt)
		}
		if strings.Contains(ln, "load i64, ptr %p0") || strings.Contains(ln, "load i64, ptr %p1") ||
			strings.Contains(ln, "!alias.scope") && strings.Contains(ln, "load i64, ptr %") && strings.Contains(ln, "!range") {
			t.Errorf("Exec -O2 loop reloaded a slice header len inside loop:\n%s\nfull opt:\n%s", ln, execOpt)
		}
	}
	execAsm := asmFuncSection(asm, "mk.main.Exec")
	if execAsm == "" {
		t.Fatalf("Exec assembly section missing:\n%s", asm)
	}
	// Find inner loop instructions between first loop label and backedge jump to it.
	asmLines := strings.Split(execAsm, "\n")
	backIdx := -1
	loopLbl := ""
	lblLineIdx := map[string]int{}
	for idx, ln := range asmLines {
		tr := strings.TrimSpace(ln)
		if c := strings.IndexByte(tr, '#'); c >= 0 {
			tr = strings.TrimSpace(tr[:c])
		}
		if strings.HasSuffix(tr, ":") && strings.HasPrefix(tr, ".LBB") {
			lblLineIdx[strings.TrimSuffix(tr, ":")] = idx
		}
		if bm := regexp.MustCompile(`\bj[a-z]+\s+(\.LBB[0-9_]+)`).FindStringSubmatch(tr); bm != nil {
			if li, ok := lblLineIdx[bm[1]]; ok && li < idx {
				loopLbl = bm[1]
				backIdx = idx
				break
			}
		}
	}
	if backIdx < 0 {
		t.Fatalf("Exec asm: could not locate loop backedge:\n%s", execAsm)
	}
	// Verify no reload from prog header (%rdx) or vm slice header fields (0/8/16/24(%rcx)) in the loop body.
	memReloadRe := regexp.MustCompile(`\(%rdx\)|(?:^|[^0-9])(?:8|16|24)?\(%rcx\),`)
	for _, ln := range asmLines[lblLineIdx[loopLbl]:backIdx] {
		tr := strings.TrimSpace(ln)
		if (strings.HasPrefix(tr, "mov") || strings.HasPrefix(tr, "cmp")) && memReloadRe.MatchString(tr) {
			t.Errorf("Exec x86_64 -O2 loop reloaded struct/slice header from memory: %s\nfull asm:\n%s", tr, execAsm)
		}
	}

	// 2. PoolLoop: zero reloads of p.nodes.ptr, p.nodes.len, or p.top inside -O2 loop.
	poolOpt := fnText(optIR, "mk.main.PoolLoop")
	poolLoop := irLoopBlocks(poolOpt)
	if len(poolLoop) == 0 {
		t.Fatalf("PoolLoop -O2 IR had no loop blocks:\n%s", poolOpt)
	}
	for _, ln := range poolLoop {
		if strings.Contains(ln, "load ptr,") || strings.Contains(ln, "load i32,") {
			t.Errorf("PoolLoop -O2 loop reloaded pointer or top counter inside loop: %s\nfull opt:\n%s", ln, poolOpt)
		}
		if strings.Contains(ln, "load i64, ptr %p") || (strings.Contains(ln, "load i64,") && strings.Contains(ln, "!range")) {
			t.Errorf("PoolLoop -O2 loop reloaded i64 header inside loop: %s\nfull opt:\n%s", ln, poolOpt)
		}
	}

	// 3. VecStructLoop: vectorized without vector.memcheck!
	vecOpt := fnText(optIR, "mk.main.VecStructLoop")
	if strings.Contains(vecOpt, "vector.memcheck") || strings.Contains(vecOpt, "scevcheck") {
		t.Errorf("VecStructLoop kept runtime alias check despite disjoint field scopes:\n%s", vecOpt)
	}
	if !strings.Contains(vecOpt, "vector.body") && !strings.Contains(vecOpt, "<2 x i64>") && !strings.Contains(vecOpt, "<4 x i64>") {
		t.Errorf("VecStructLoop did not vectorize at -O2:\n%s", vecOpt)
	}
}

func assertNoScopedAliasMD(t *testing.T, name, fnIR string) {
	t.Helper()
	if strings.Contains(fnIR, "!alias.scope") || strings.Contains(fnIR, "!noalias") ||
		strings.Contains(fnIR, "noalias.scope.decl") || strings.Contains(fnIR, "!invariant.load") {
		t.Errorf("%s: unsound alias/invariant metadata emitted:\n%s", name, fnIR)
	}
}

func derefFieldSlice(f *fnb, param mir.LocalID, st types.TypeID, fieldIdx uint32, ft, elem types.TypeID, idx mir.LocalID) mir.Place {
	return f.b.Place(param,
		mir.Projection{Kind: mir.ProjDeref, Type: st},
		mir.Projection{Kind: mir.ProjField, A: fieldIdx, Type: ft},
		mir.Projection{Kind: mir.ProjIndex, A: uint32(idx), Type: elem})
}

func makeNegMutPairFn(e *testEnv, name string, st types.TypeID, mutField, roField uint32, mutI64, slI64 types.TypeID, imm uint64, isVar bool) *mir.Body {
	f := e.body(e.fn(name, []types.TypeID{e.tt.Mut(st), types.Int}, types.I64, 0))
	f.b.Locals[1].Var = isVar
	f.assign(derefFieldSlice(f, 1, st, mutField, mutI64, types.I64, 2), use(mir.Imm(types.I64, imm)), f.at(1, 2))
	f.assign(place(0), use(mir.Copy(derefFieldSlice(f, 1, st, roField, slI64, types.I64, 2))), f.at(2, 2))
	f.ret(f.at(3, 2))
	return f.b
}

func TestAliasStructSoundnessNegative(t *testing.T) {
	e := newTestEnv()
	mutI64 := e.tt.MutSlice(types.I64)
	slI64 := e.tt.Slice(types.I64)

	// 1. mut view struct (even when testEnv doesn't mark noFreeze separately)
	mutViewT := viewStructT(e, "MutViewBad", true, false, mutI64, slI64)
	fMutView := e.body(e.fn("BadMutView", []types.TypeID{mutViewT, types.Int}, types.I64, 0))
	fMutView.assign(fMutView.b.Place(1, mir.Projection{Kind: mir.ProjField, A: 0, Type: mutI64},
		mir.Projection{Kind: mir.ProjIndex, A: 2, Type: types.I64}), use(mir.Imm(types.I64, 1)), fMutView.at(1, 2))
	fMutView.assign(place(0), use(mir.Copy(fMutView.b.Place(1, mir.Projection{Kind: mir.ProjField, A: 1, Type: slI64},
		mir.Projection{Kind: mir.ProjIndex, A: 2, Type: types.I64}))), fMutView.at(2, 2))
	fMutView.ret(fMutView.at(3, 2))

	// 2. Cell[i64] inline (!Freeze / Interior) inside Struct
	cellI64 := e.structT("CellI64", types.I64)
	e.noFreeze[cellI64] = true
	cellHolder := e.structT("CellHolder", cellI64, mutI64, slI64)
	fCellInline := makeNegMutPairFn(e, "BadCellInline", cellHolder, 1, 2, mutI64, slI64, 2, false)

	// 3. Raw pointer (*i64) inline inside Struct
	rawHolder := e.structT("RawHolder", e.tt.RawPtr(types.I64), mutI64, slI64)
	fRawInline := makeNegMutPairFn(e, "BadRawInline", rawHolder, 1, 2, mutI64, slI64, 3, false)

	// 4. var parameter
	twoMut := e.structT("NegTwoMut", mutI64, slI64)
	fVarParam := makeNegMutPairFn(e, "BadVarParam", twoMut, 0, 1, mutI64, slI64, 4, true)

	// 5. headerHeld via RvRef on slice field (&p.a)
	fHeldRef := e.body(e.fn("BadHeldRef", []types.TypeID{e.tt.Mut(twoMut), types.Int}, types.I64, 0))
	refSlice := fHeldRef.local(e.tt.Ref(mutI64))
	fHeldRef.assign(place(refSlice), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: fHeldRef.b.Place(1,
		mir.Projection{Kind: mir.ProjDeref, Type: twoMut},
		mir.Projection{Kind: mir.ProjField, A: 0, Type: mutI64})}, fHeldRef.at(1, 2))
	fHeldRef.assign(derefFieldSlice(fHeldRef, 1, twoMut, 0, mutI64, types.I64, 2), use(mir.Imm(types.I64, 5)), fHeldRef.at(2, 2))
	fHeldRef.assign(place(0), use(mir.Copy(derefFieldSlice(fHeldRef, 1, twoMut, 1, slI64, types.I64, 2))), fHeldRef.at(3, 2))
	fHeldRef.ret(fHeldRef.at(4, 2))

	// 6. headerHeld via field reassignment (*p.a = *p.b[..])
	fHeldAssign := e.body(e.fn("BadHeldAssign", []types.TypeID{e.tt.Mut(twoMut), mutI64, types.Int}, types.I64, 0))
	fHeldAssign.assign(fHeldAssign.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: twoMut},
		mir.Projection{Kind: mir.ProjField, A: 0, Type: mutI64}), use(mir.Copy(place(2))), fHeldAssign.at(1, 2))
	fHeldAssign.assign(derefFieldSlice(fHeldAssign, 1, twoMut, 0, mutI64, types.I64, 3), use(mir.Imm(types.I64, 6)), fHeldAssign.at(2, 2))
	fHeldAssign.assign(place(0), use(mir.Copy(derefFieldSlice(fHeldAssign, 1, twoMut, 1, slI64, types.I64, 3))), fHeldAssign.at(3, 2))
	fHeldAssign.ret(fHeldAssign.at(4, 2))

	// 7. Shared-only &Program, &Program (no mut -> zero !alias.scope / !noalias)
	progS := e.structT("NegProg", slI64, types.Str)
	fShared := e.body(e.fn("BadSharedOnly", []types.TypeID{e.tt.Ref(progS), e.tt.Ref(progS), types.Int}, types.I64, 0))
	t1, t2 := fShared.local(types.I64), fShared.local(types.I64)
	fShared.assign(place(t1), use(mir.Copy(derefFieldSlice(fShared, 1, progS, 0, slI64, types.I64, 3))), fShared.at(1, 2))
	fShared.assign(place(t2), use(mir.Copy(derefFieldSlice(fShared, 2, progS, 0, slI64, types.I64, 3))), fShared.at(2, 2))
	fShared.assign(place(0), bin(mir.AddWrap, mir.Copy(place(t1)), mir.Copy(place(t2))), fShared.at(3, 2))
	fShared.ret(fShared.at(4, 2))

	// 8. Cell behind &Ref inside Struct: buf vs ro may optimize, but *h.c access itself must carry zero alias MD!
	refCellHolder := e.structT("RefCellHolder", e.tt.Ref(cellI64), mutI64, slI64)
	fRefCell := e.body(e.fn("PartialRefCell", []types.TypeID{e.tt.Mut(refCellHolder), types.Int}, types.I64, 0))
	fRefCell.assign(derefFieldSlice(fRefCell, 1, refCellHolder, 1, mutI64, types.I64, 2), use(mir.Imm(types.I64, 9)), fRefCell.at(1, 2))
	tCellVal := fRefCell.local(types.I64)
	fRefCell.assign(place(tCellVal), use(mir.Copy(fRefCell.b.Place(1,
		mir.Projection{Kind: mir.ProjDeref, Type: refCellHolder},
		mir.Projection{Kind: mir.ProjField, A: 0, Type: e.tt.Ref(cellI64)},
		mir.Projection{Kind: mir.ProjDeref, Type: cellI64},
		mir.Projection{Kind: mir.ProjField, A: 0, Type: types.I64}))), fRefCell.at(2, 2))
	fRefCell.assign(place(0), use(mir.Copy(place(tCellVal))), fRefCell.at(3, 2))
	fRefCell.ret(fRefCell.at(4, 2))

	u := unitOf(e, []*mir.Body{
		fMutView.b, fCellInline, fRawInline, fVarParam, fHeldRef.b, fHeldAssign.b, fShared.b, fRefCell.b,
	})
	ll := emit(t, e, u, types.X86_64Windows, types.Release)
	for _, fn := range []string{"BadMutView", "BadCellInline", "BadRawInline", "BadVarParam", "BadHeldRef", "BadHeldAssign", "BadSharedOnly"} {
		assertNoScopedAliasMD(t, fn, fnText(ll, "mk.main."+fn))
	}
	rcIR := fnText(ll, "mk.main.PartialRefCell")
	if !strings.Contains(rcIR, "store i64 9, ptr") || !strings.Contains(rcIR, "!alias.scope") {
		t.Fatalf("PartialRefCell should still tag mut []i64 field:\n%s", rcIR)
	}
	// The load reading the dereferenced Cell field must stay untagged!
	for _, ln := range strings.Split(rcIR, "\n") {
		if strings.Contains(ln, "load i64, ptr") && strings.Contains(ln, "!alias.scope") {
			t.Errorf("PartialRefCell tagged dereference through &Cell:\n%s\nin:\n%s", ln, rcIR)
		}
	}
}

func TestAliasStructNativeExecution(t *testing.T) {
	needLLVM(t)

	// Part A: Execute MIR Exec(vm, prog) and PoolLoop natively via clang -O0 and -O2 on Windows.
	e := newTestEnv()
	execB := vmExecBody(e, "Exec")
	poolB := poolLoopBody(e, "PoolLoop")
	u := unitOf(e, []*mir.Body{execB, poolB})

	target := types.X86_64Windows
	if _, why := hostRunner(target); why == "" {
		ll := emit(t, e, u, target, types.Release)
		const harnessIR = `
%struct.Node = type { i32, i32 }
%struct.Pool = type { ptr, i64, i32 }
%struct.Vm = type { ptr, i64, ptr, i64, i64, i64 }
%struct.Prog = type { ptr, i64, ptr, i64 }

declare i64 @mk.main.Exec(ptr, ptr)
declare i32 @mk.main.PoolLoop(ptr, i64)

define void @"mk.std.task.Start"(ptr %sp) noreturn nounwind {
entry:
  %code = alloca [4 x i8], align 1
  store [4 x i8] c"\00\01\02\01", ptr %code, align 1
  %consts = alloca [3 x i64], align 8
  store [3 x i64] [i64 10, i64 20, i64 30], ptr %consts, align 8
  %stack = alloca [8 x i64], align 8
  call void @llvm.memset.p0.i64(ptr align 8 %stack, i8 0, i64 64, i1 false)
  %regs = alloca [4 x i64], align 8
  store [4 x i64] [i64 1, i64 2, i64 3, i64 0], ptr %regs, align 8
  %vm = alloca %struct.Vm, align 8
  store ptr %stack, ptr %vm, align 8
  %vm.slen = getelementptr inbounds %struct.Vm, ptr %vm, i32 0, i32 1
  store i64 8, ptr %vm.slen, align 8
  %vm.regs = getelementptr inbounds %struct.Vm, ptr %vm, i32 0, i32 2
  store ptr %regs, ptr %vm.regs, align 8
  %vm.rlen = getelementptr inbounds %struct.Vm, ptr %vm, i32 0, i32 3
  store i64 4, ptr %vm.rlen, align 8
  %vm.ip = getelementptr inbounds %struct.Vm, ptr %vm, i32 0, i32 4
  store i64 0, ptr %vm.ip, align 8
  %vm.sp = getelementptr inbounds %struct.Vm, ptr %vm, i32 0, i32 5
  store i64 0, ptr %vm.sp, align 8

  %prog = alloca %struct.Prog, align 8
  store ptr %code, ptr %prog, align 8
  %pr.clen = getelementptr inbounds %struct.Prog, ptr %prog, i32 0, i32 1
  store i64 4, ptr %pr.clen, align 8
  %pr.consts = getelementptr inbounds %struct.Prog, ptr %prog, i32 0, i32 2
  store ptr %consts, ptr %pr.consts, align 8
  %pr.nlen = getelementptr inbounds %struct.Prog, ptr %prog, i32 0, i32 3
  store i64 3, ptr %pr.nlen, align 8

  %ran = call i64 @mk.main.Exec(ptr %vm, ptr %prog)
  call void @pnum(i64 %ran)
  br label %pstack
pstack:
  %si = phi i64 [ 0, %entry ], [ %snext, %pstack ]
  %sp2 = getelementptr inbounds i64, ptr %stack, i64 %si
  %sv = load i64, ptr %sp2, align 8
  call void @pnum(i64 %sv)
  %snext = add nuw i64 %si, 1
  %smore = icmp ult i64 %snext, 4
  br i1 %smore, label %pstack, label %afterstack
afterstack:

  %nodes = alloca [16 x %struct.Node], align 4
  %pool = alloca %struct.Pool, align 8
  store ptr %nodes, ptr %pool, align 8
  %pl.len = getelementptr inbounds %struct.Pool, ptr %pool, i32 0, i32 1
  store i64 16, ptr %pl.len, align 8
  %pl.top = getelementptr inbounds %struct.Pool, ptr %pool, i32 0, i32 2
  store i32 1, ptr %pl.top, align 8
  %topEnd = call i32 @mk.main.PoolLoop(ptr %pool, i64 5)
  %top64 = zext i32 %topEnd to i64
  call void @pnum(i64 %top64)
  %n3 = getelementptr inbounds %struct.Node, ptr %nodes, i64 3
  %n3l = load i32, ptr %n3, align 4
  %n3rp = getelementptr inbounds %struct.Node, ptr %nodes, i64 3, i32 1
  %n3r = load i32, ptr %n3rp, align 4
  %n3l64 = zext i32 %n3l to i64
  %n3r64 = zext i32 %n3r to i64
  call void @pnum(i64 %n3l64)
  call void @pnum(i64 %n3r64)
  call void @h_exit(i32 0)
  unreachable
}
define internal void @pnum(i64 %v) nounwind {
  call void @h_num(i64 %v)
  call void @h_write(ptr @s.nl, i64 1)
  ret void
}
declare void @llvm.memset.p0.i64(ptr, i8, i64, i1)
`
		// Trace Exec:
		// step 0 (op=0): cval=10, rval=1 -> stack[0]=11, regs[0]=12
		// step 1 (op=1): cval=20, rval=2 -> stack[1]=22, regs[1]=23
		// step 2 (op=2): cval=30, rval=3 -> stack[2]=33, regs[2]=34
		// step 3 (op=1): cval=20, rval=23 -> stack[3]=43, regs[1]=44
		// PoolLoop(5) starting top=1 -> top=6, node[3]={left:3, right:10}
		want := "4\n11\n22\n33\n43\n6\n3\n10\n"
		for _, opt := range []string{"-O0", "-O2"} {
			t.Run("MIR"+opt, func(t *testing.T) {
				dir := t.TempDir()
				osIR, kernel := harnessOS(target)
				h := osIR + harnessRT + harnessIR
				objs := []string{
					clangC(t, target, dir, "support", supportLL(t, target), "-O2"),
					clangC(t, target, dir, "pack", ll, opt),
					clangC(t, target, dir, "harness", h, "-O0"),
				}
				exe := linkExe(t, target, dir, objs, linkOpts{kernel: kernel})
				out, code := runExe(t, target, exe, "")
				if code != 0 || out != want {
					t.Fatalf("%s: exit %d output %q, want %q", opt, code, out, want)
				}
			})
		}
	}

	// Part B: Full end-to-end Mk program compiled via mk run / mk run --release on Windows!
	if runtime.GOOS != "windows" {
		return
	}
	exe := simdMkExe(t)
	src := `struct Node {
    left: u32
    right: u32
}

struct Pool {
    nodes: mut []Node
    top: u32
}

struct Program {
    code: []u8
    consts: []i64
}

struct Vm {
    stack: mut []i64
    regs: mut []i64
    ip: int
    sp: int
}

struct Outer {
    prog: &Program
}

plain view struct PlainWin {
    xs: []i64
    label: str
}

mut view struct MutAliasedView {
    cell: &Cell[int]
}

Build(p: mut Pool, depth: int): u32 {
    idx := p.top
    p.top += 1
    if depth > 0 {
        l := Build(p, depth - 1)
        r := Build(p, depth - 1)
        p.nodes[int(idx)] = Node(left: l, right: r)
    } else {
        p.nodes[int(idx)] = Node(left: 0, right: 0)
    }
    return idx
}

Check(nodes: []Node, idx: u32): int {
    n := nodes[int(idx)]
    if n.left == 0 {
        return 1
    }
    return 1 + Check(nodes, n.left) + Check(nodes, n.right)
}

Exec(vm: mut Vm, prog: &Program): i64 {
    for vm.ip < prog.code.Len() && vm.sp < vm.stack.Len() {
        op := int(prog.code[vm.ip])
        c := prog.consts[op]
        vm.stack[vm.sp] = c + vm.regs[op]
        vm.regs[op] = c + vm.regs[op] + 1
        vm.ip += 1
        vm.sp += 1
    }
    return vm.stack[0] + vm.stack[vm.sp - 1]
}

SumOuterAndView(o: &Outer, w: PlainWin, out: mut []i64): i64 {
    var acc: i64 = 0
    for i in 0..o.prog.consts.Len() {
        acc += o.prog.consts[i] + w.xs[i] + i64(w.label.Byte(0))
        out[i] = acc
    }
    return out[o.prog.consts.Len() - 1]
}

BumpAliased(v: MutAliasedView, c2: &Cell[int]): int {
    v.cell.Store(10)
    c2.Store(99)
    return v.cell.Load()
}

ReadCode(p: &Program): i64 {
    var s: i64 = 0
    for i in 0..p.code.Len() {
        s += i64(p.code[i])
    }
    return s
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    nodes := try sys.arena.Slice[Node](128)
    var pool := Pool(nodes: nodes, top: 1)
    root := Build(mut pool, 4)
    tree_nodes := Check(pool.nodes[..], root)

    stack := try sys.arena.Slice[i64](8)
    regs := try sys.arena.Slice[i64](4)
    regs[0] = 1
    regs[1] = 2
    regs[2] = 3
    var code := try sys.arena.Slice[u8](4)
    code[0] = 0
    code[1] = 1
    code[2] = 2
    code[3] = 1
    var consts := try sys.arena.Slice[i64](3)
    consts[0] = 10
    consts[1] = 20
    consts[2] = 30
    prog := Program(code: code[..], consts: consts[..])
    var vm := Vm(stack: stack, regs: regs, ip: 0, sp: 0)
    vm_res := Exec(mut vm, &prog)

    outer := Outer(prog: &prog)
    var win_xs := try sys.arena.Slice[i64](3)
    win_xs[0] = 100
    win_xs[1] = 200
    win_xs[2] = 300
    win := PlainWin(xs: win_xs[..], label: "A")
    out_buf := try sys.arena.Slice[i64](4)
    view_res := SumOuterAndView(&outer, win, out_buf)

    shared_cell := Cell[int].New(5)
    mv := MutAliasedView(cell: &shared_cell)
    aliased_val := BumpAliased(mv, &shared_cell)

    var s_code1 := try sys.arena.Slice[u8](2)
    s_code1[0] = 10
    s_code1[1] = 20
    var mut_prog := Program(code: s_code1[..], consts: consts[..])
    r1 := ReadCode(&mut_prog)
    var s_code2 := try sys.arena.Slice[u8](2)
    s_code2[0] = 40
    s_code2[1] = 5
    mut_prog = Program(code: s_code2[..], consts: consts[..])
    r2 := ReadCode(&mut_prog)
    reinit_sum := r1 + r2

    var out := sys.Stdout()
    try Print(mut out, "{tree_nodes} {vm_res} {view_res} {aliased_val} {reinit_sum}\n",
        (tree_nodes: tree_nodes, vm_res: vm_res, view_res: view_res, aliased_val: aliased_val, reinit_sum: reinit_sum))
}
`
	wantOut := "31 54 855 99 75\n"
	for _, prof := range []string{"dev", "release"} {
		t.Run("Mk-"+prof, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "main.mk"), []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			args := []string{"run"}
			if prof == "release" {
				args = append(args, "--release")
			}
			cmd := exec.Command(exe, append(args, ".")...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "MK_CACHE="+filepath.Join(dir, ".mk-cache"))
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("mk %v: %v\n%s", args, err, out)
			}
			got := strings.ReplaceAll(string(out), "\r\n", "\n")
			if got != wantOut {
				t.Fatalf("mk %v output %q, want %q", args, got, wantOut)
			}
		})
	}
}
