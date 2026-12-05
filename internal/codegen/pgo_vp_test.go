// Why: indirect-call value profiling spans MIR VP planning, runtime VP slots,
// ProfileVPTable/ProfileVPTargets generation, and !prof !{"VP", ...} emission.
// What: TestPGOVPInstrumentation, TestPGOVPTargetsAndEmptyFold,
// TestPGOVPMetadataAndThinLTO, TestPGOVPNativeRun, and
// TestPGOVPSupportSymbolCollisions.
// How: builds multi-pack MIR units with indirect CallValue sites, tests
// --pgo-gen IR, outside-pgo-gen constant folding, --pgo VP metadata ordering,
// stale VP rejection, and native/ThinLTO execution on host targets.

package codegen

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/pgo"
	"mk/internal/types"
)

func pgoVPUnit(e *testEnv) (*Unit, map[string]*mir.Body, types.TypeID) {
	rec := e.structIn("std.rt", "ProfileRecord", types.Str,
		e.tt.Array(types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 16)}, types.U8), e.tt.Slice(types.U64))
	vpRec := e.structIn("std.rt", "ProfileVPRecord", types.U32, types.U32, e.tt.RawPtr(types.U64))
	vpTgt := e.structIn("std.rt", "ProfileVPTarget", types.U64, types.U64)
	pt := e.stdFn("std.rt", "", "ProfileTable", 0, nil, e.tt.Slice(rec))
	vpt := e.stdFn("std.rt", "", "ProfileVPTable", 0, nil, e.tt.Slice(vpRec))
	vptgt := e.stdFn("std.rt", "", "ProfileVPTargets", 0, nil, e.tt.Slice(vpTgt))

	// TargetA(x: i64): i64 { return x + 1 }
	ta := e.body(e.fn("TargetA", []types.TypeID{types.I64}, types.I64, 0))
	ta.assign(place(0), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Add,
		A: mir.Copy(place(1)), B: mir.Imm(types.I64, 1), Type: types.I64}, ta.at(1, 1))
	ta.ret(ta.at(1, 1))

	// TargetB(x: i64): i64 { return x + 100 }
	tb := e.body(e.fn("TargetB", []types.TypeID{types.I64}, types.I64, 0))
	tb.assign(place(0), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Add,
		A: mir.Copy(place(1)), B: mir.Imm(types.I64, 100), Type: types.I64}, tb.at(2, 1))
	tb.ret(tb.at(2, 1))

	fnTy := e.tt.Fn(types.FnType{Params: []types.FnParam{{Type: types.I64}}, Result: types.I64})
	// Dispatch(f: fn(i64): i64, x: i64): i64 { return f(x) }
	disp := e.body(e.fn("Dispatch", []types.TypeID{fnTy, types.I64}, types.I64, 0))
	disp.callTo(mir.Callee{Kind: mir.CallValue, Value: mir.Copy(place(1))}, place(0), mir.NoLocal, disp.at(3, 1), mir.Copy(place(2)))
	disp.ret(disp.at(3, 1))

	u := unitOf(e, []*mir.Body{ta.b, tb.b, disp.b}, pt, vpt, vptgt)
	u.Funcs[0].AddrTaken = true
	u.Funcs[1].AddrTaken = true
	// Place targets in pack 0 and caller Dispatch in pack 1 to test cross-pack VP.
	u.Packs = [][]int{{0, 1}, {2}}
	u.Funcs[2].Pack = 1

	by := map[string]*mir.Body{
		"main.TargetA":  ta.b,
		"main.TargetB":  tb.b,
		"main.Dispatch": disp.b,
	}
	return u, by, fnTy
}

func TestPGOVPInstrumentation(t *testing.T) {
	if !linuxRun() {
		t.Parallel()
	}
	for _, target := range runTargets {
		t.Run(target.Name, func(t *testing.T) {
			e := newTestEnv()
			u, by, _ := pgoVPUnit(e)
			cfg := Config{Target: target, Profile: types.Release, PGOGen: true, RootModule: "main"}
			var b strings.Builder
			if _, err := EmitPack(u, 1, e, cfg, &b); err != nil {
				t.Fatal(err)
			}
			ll := b.String()
			vis := "hidden"
			if target.OS == types.OSWindows {
				vis = "dso_local"
			}
			wantSlot := fmt.Sprintf("@mk.main.Dispatch.pgovp = %s global [5 x i64] zeroinitializer, align 8", vis)
			if !strings.Contains(ll, wantSlot) {
				t.Errorf("missing VP slot array %q in:\n%s", wantSlot, ll)
			}
			if !strings.Contains(ll, "@mk.pgo.vp(") {
				t.Errorf("missing @mk.pgo.vp helper call in:\n%s", ll)
			}
			if got := planVP(by["main.Dispatch"]).n; got != 1 {
				t.Errorf("planVP(Dispatch).n = %d, want 1", got)
			}

			var sb strings.Builder
			if err := EmitSupport(u, e, cfg, &sb); err != nil {
				t.Fatal(err)
			}
			sl := sb.String()
			if !strings.Contains(sl, "@mk.std.rt.ProfileVPTable(") || !strings.Contains(sl, "@mk.support.profile_vp =") {
				t.Errorf("missing ProfileVPTable in support IR")
			}
			if !strings.Contains(sl, "@mk.std.rt.ProfileVPTargets(") || !strings.Contains(sl, "@mk.support.profile_vp_targets =") {
				t.Errorf("missing ProfileVPTargets in support IR")
			}
			guidA := pgo.GUID("mk.main.TargetA")
			guidB := pgo.GUID("mk.main.TargetB")
			if !strings.Contains(sl, fmt.Sprintf("i64 %d", int64(guidA))) || !strings.Contains(sl, fmt.Sprintf("i64 %d", int64(guidB))) {
				t.Errorf("support ProfileVPTargets missing target GUIDs (%d, %d) in:\n%s", int64(guidA), int64(guidB), sl)
			}
		})
	}
}

func TestPGOVPTargetsAndEmptyFold(t *testing.T) {
	t.Parallel()
	e := newTestEnv()
	u, _, _ := pgoVPUnit(e)
	vptID, ok := e.items.ByKey(types.ItemKey("std.rt", "ProfileVPTable"))
	if !ok {
		t.Fatal("missing ProfileVPTable item")
	}
	vptgtID, ok := e.items.ByKey(types.ItemKey("std.rt", "ProfileVPTargets"))
	if !ok {
		t.Fatal("missing ProfileVPTargets item")
	}
	vptRes := e.items.Get(vptID).Decl.(*types.FuncDecl).Sig.Result
	vptgtRes := e.items.Get(vptgtID).Decl.(*types.FuncDecl).Sig.Result

	caller := e.body(e.fn("ReadTables", nil, types.Int, 0))
	t1 := caller.local(vptRes)
	t2 := caller.local(vptgtRes)
	caller.callTo(direct(vptID), place(t1), mir.NoLocal, caller.at(1, 1))
	caller.callTo(direct(vptgtID), place(t2), mir.NoLocal, caller.at(2, 1))
	caller.assign(place(0), mir.Rvalue{Kind: mir.RvUse, A: mir.Imm(types.Int, 0), Type: types.Int}, caller.at(3, 1))
	caller.ret(caller.at(3, 1))

	u.Funcs = append(u.Funcs, Func{Symbol: "mk.main.ReadTables", Key: "main.ReadTables", Item: caller.b.Item, Body: caller.b, Pack: 1})
	u.Packs[1] = append(u.Packs[1], len(u.Funcs)-1)

	var plain strings.Builder
	if _, err := EmitPack(u, 1, e, Config{Target: types.X86_64Linux, Profile: types.Release}, &plain); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain.String(), "@mk.std.rt.ProfileVPTable") || strings.Contains(plain.String(), "@mk.std.rt.ProfileVPTargets") {
		t.Errorf("ProfileVPTable/ProfileVPTargets did not fold outside --pgo-gen:\n%s", plain.String())
	}
}

func TestPGOVPMetadataAndThinLTO(t *testing.T) {
	t.Parallel()
	e := newTestEnv()
	u, by, _ := pgoVPUnit(e)
	guidA := pgo.GUID("mk.main.TargetA")
	guidB := pgo.GUID("mk.main.TargetB")
	prof := &pgo.Profile{Records: []pgo.Record{
		{
			Key:      "mk.main.Dispatch",
			Checksum: pgoChecksum(by["main.Dispatch"]),
			Counts:   []uint64{100},
			VP: []pgo.VPSite{{
				Site:  0,
				Total: 100,
				// Canonical order is ascending by GUID; IR metadata must sort descending by Count.
				Targets: func() []pgo.VPTarget {
					if guidA < guidB {
						return []pgo.VPTarget{{GUID: guidA, Count: 15}, {GUID: guidB, Count: 85}}
					}
					return []pgo.VPTarget{{GUID: guidB, Count: 85}, {GUID: guidA, Count: 15}}
				}(),
			}},
		},
		{Key: "mk.main.TargetA", Checksum: pgoChecksum(by["main.TargetA"]), Counts: []uint64{15}},
		{Key: "mk.main.TargetB", Checksum: pgoChecksum(by["main.TargetB"]), Counts: []uint64{85}},
	}}
	// Canonicalize record slice order by Key.
	if prof.Records[0].Key > prof.Records[1].Key {
		prof.Records[0], prof.Records[1] = prof.Records[1], prof.Records[0]
	}

	var b strings.Builder
	if _, err := EmitPack(u, 1, e, Config{Target: types.X86_64Linux, Profile: types.Release, PGO: prof}, &b); err != nil {
		t.Fatal(err)
	}
	ll := b.String()
	wantVP := fmt.Sprintf(`!"VP", i32 0, i64 100, i64 %d, i64 85, i64 %d, i64 15}`, guidB, guidA)
	if !strings.Contains(ll, wantVP) {
		t.Errorf("missing expected VP metadata %q in:\n%s", wantVP, ll)
	}
	def := fnText(ll, "mk.main.Dispatch")
	if !strings.Contains(def, "call noundef i64 %") || !strings.Contains(def, ", !prof !") {
		t.Errorf("Dispatch indirect call missing !prof attachment:\n%s", def)
	}

	// Out-of-range site index must be ignored safely.
	bad := &pgo.Profile{Records: []pgo.Record{{
		Key:      "mk.main.Dispatch",
		Checksum: pgoChecksum(by["main.Dispatch"]),
		Counts:   []uint64{10},
		VP:       []pgo.VPSite{{Site: 9, Total: 10, Targets: []pgo.VPTarget{{GUID: guidA, Count: 10}}}},
	}}}
	var sb strings.Builder
	if _, err := EmitPack(u, 1, e, Config{Target: types.X86_64Linux, Profile: types.Release, PGO: bad}, &sb); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sb.String(), `!"VP"`) {
		t.Errorf("out-of-range VP site still emitted metadata:\n%s", sb.String())
	}

	// Full ThinLTO link + execution with VP metadata on host targets.
	for _, target := range runTargets {
		t.Run("thinlto/"+target.Name, func(t *testing.T) {
			if _, why := hostRunner(target); why != "" {
				skipRunner(t, why)
			}
			dir := t.TempDir()
			cfg := Config{Target: target, Profile: types.Release, PGO: prof, RootModule: "main"}
			var objs []string
			for p := range u.Packs {
				var pb strings.Builder
				if _, err := EmitPack(u, p, e, cfg, &pb); err != nil {
					t.Fatal(err)
				}
				objs = append(objs, clangC(t, target, dir, fmt.Sprintf("pack%d", p), pb.String(), "-O2 -flto=thin -ffunction-sections -fdata-sections"))
			}
			var sup strings.Builder
			if err := EmitSupport(u, e, cfg, &sup); err != nil {
				t.Fatal(err)
			}
			osIR, kernel := harnessOS(target)
			h := osIR + harnessRT + `declare i64 @mk.main.TargetA(i64)
declare i64 @mk.main.TargetB(i64)
declare i64 @mk.main.Dispatch(ptr, i64)

define void @"mk.std.task.Start"(ptr %sp) noreturn nounwind {
  %a = call i64 @mk.main.Dispatch(ptr @mk.main.TargetA, i64 5)
  call void @h_num(i64 %a)
  call void @h_write(ptr @s.nl, i64 1)
  %b = call i64 @mk.main.Dispatch(ptr @mk.main.TargetB, i64 5)
  call void @h_num(i64 %b)
  call void @h_write(ptr @s.nl, i64 1)
  call void @h_exit(i32 0)
  unreachable
}
`
			objs = append(objs, clangC(t, target, dir, "support", sup.String(), "-O2"),
				clangC(t, target, dir, "harness", h, "-O0"), clangC(t, target, dir, "clib", cTag(0), "-O2"))
			cacheDir := filepath.Join(dir, "thinlto")
			if err := os.MkdirAll(cacheDir, 0o755); err != nil {
				t.Fatal(err)
			}
			out, code := runExe(t, target, linkExe(t, target, dir, objs, linkOpts{kernel: kernel, release: true, lto: true, cache: cacheDir}), "")
			if code != 0 || out != "6\n105\n" {
				t.Fatalf("ThinLTO VP run: code=%d out=%q, want 6\\n105\\n", code, out)
			}
		})
	}
}

func TestPGOVPNativeRun(t *testing.T) {
	t.Parallel()
	for _, target := range runTargets {
		t.Run(target.Name, func(t *testing.T) {
			if _, why := hostRunner(target); why != "" {
				skipRunner(t, why)
			}
			e := newTestEnv()
			u, _, _ := pgoVPUnit(e)
			cfg := Config{Target: target, Profile: types.Release, PGOGen: true, RootModule: "main"}
			dir := t.TempDir()
			var objs []string
			for p := range u.Packs {
				var pb strings.Builder
				if _, err := EmitPack(u, p, e, cfg, &pb); err != nil {
					t.Fatal(err)
				}
				objs = append(objs, clangC(t, target, dir, fmt.Sprintf("pack%d", p), pb.String(), "-O0"))
			}
			var sup strings.Builder
			if err := EmitSupport(u, e, cfg, &sup); err != nil {
				t.Fatal(err)
			}
			callVPT, declVPT := harnessSliceCall(target, "mk.std.rt.ProfileVPTable")
			callTgt, declTgt := harnessSliceCall(target, "mk.std.rt.ProfileVPTargets")
			osIR, kernel := harnessOS(target)
			h := osIR + harnessRT + declVPT + declTgt + `declare i64 @mk.main.TargetA(i64)
declare i64 @mk.main.TargetB(i64)
declare i64 @mk.main.Dispatch(ptr, i64)

define internal void @h_pn(i64 %v) nounwind {
  call void @h_num(i64 %v)
  call void @h_write(ptr @s.nl, i64 1)
  ret void
}

define void @"mk.std.task.Start"(ptr %sp) noreturn nounwind {
entry:
  %a1 = call i64 @mk.main.Dispatch(ptr @mk.main.TargetA, i64 1)
  %a2 = call i64 @mk.main.Dispatch(ptr @mk.main.TargetA, i64 2)
  %a3 = call i64 @mk.main.Dispatch(ptr @mk.main.TargetA, i64 3)
  %b1 = call i64 @mk.main.Dispatch(ptr @mk.main.TargetB, i64 4)
  call void @h_pn(i64 %a1)
  call void @h_pn(i64 %b1)
` + callVPT + callTgt + `  ; Dump total, resolved count0, resolved count1 from the single VP record/site
  call void @h_pn(i64 %n1)
  %sitesp = getelementptr i8, ptr %d1, i64 4
  %sites = load i32, ptr %sitesp, align 4
  %sites64 = zext i32 %sites to i64
  call void @h_pn(i64 %sites64)
  %slotsp = getelementptr i8, ptr %d1, i64 8
  %slots = load ptr, ptr %slotsp, align 8
  %tot = load i64, ptr %slots, align 8
  call void @h_pn(i64 %tot)
  %c0p = getelementptr i8, ptr %slots, i64 16
  %c0 = load i64, ptr %c0p, align 8
  call void @h_pn(i64 %c0)
  %c1p = getelementptr i8, ptr %slots, i64 32
  %c1 = load i64, ptr %c1p, align 8
  call void @h_pn(i64 %c1)
  call void @h_pn(i64 %n2)
  call void @h_exit(i32 0)
  unreachable
}
`
			objs = append(objs, clangC(t, target, dir, "support", sup.String(), "-O2"),
				clangC(t, target, dir, "harness", h, "-O0"), clangC(t, target, dir, "clib", cTag(0), "-O2"))
			out, code := runExe(t, target, linkExe(t, target, dir, objs, linkOpts{kernel: kernel, release: false}), "")
			// Expect: a1=2, b1=104, vpTable.len=1, sites=1, total=4, c0=3, c1=1, vpTargets.len=2
			want := "2\n104\n1\n1\n4\n3\n1\n2\n"
			if code != 0 || out != want {
				t.Fatalf("VP instrumented run: code=%d out=%q, want %q", code, out, want)
			}
		})
	}
}

func harnessSliceCall(target types.Target, name string) (call, decl string) {
	suffix := "1"
	if strings.HasSuffix(name, "Targets") {
		suffix = "2"
	}
	if target.OS == types.OSWindows {
		decl = fmt.Sprintf("declare void @%s(ptr)\n", name)
		call = fmt.Sprintf("  %%out%s = alloca { ptr, i64 }, align 8\n"+
			"  call void @%s(ptr %%out%s)\n"+
			"  %%d%s = load ptr, ptr %%out%s, align 8\n"+
			"  %%np%s = getelementptr i8, ptr %%out%s, i64 8\n"+
			"  %%n%s = load i64, ptr %%np%s, align 8\n", suffix, name, suffix, suffix, suffix, suffix, suffix, suffix, suffix)
		return call, decl
	}
	decl = fmt.Sprintf("declare { ptr, i64 } @%s()\n", name)
	call = fmt.Sprintf("  %%s%s = call { ptr, i64 } @%s()\n"+
		"  %%d%s = extractvalue { ptr, i64 } %%s%s, 0\n"+
		"  %%n%s = extractvalue { ptr, i64 } %%s%s, 1\n", suffix, name, suffix, suffix, suffix, suffix)
	return call, decl
}

// TestPGOVPSupportSymbolCollisions verifies that --pgo-gen support-pack
// emission handles AddrTaken export extern functions whose C symbols coincide
// with support-pack weak hooks (MkPanicHook, MkThreadYield), weak aliases
// (__udivti3), module-assembly routines (mk_switch), or support globals
// (_fltused), across all targets, without colliding with AddFunction or
// Declare and while keeping the weak defaults intact.
func TestPGOVPSupportSymbolCollisions(t *testing.T) {
	t.Parallel()
	for _, target := range types.Targets() {
		t.Run(target.Name, func(t *testing.T) {
			e := newTestEnv()
			u, _, _ := pgoVPUnit(e)
			// Add std.rt.CallPanicHook and std.rt.FuncTable so hostedPanicHook
			// and funcTable both run in EmitSupport.
			site := e.structIn("std.rt", "Site", types.Str, types.U32, types.U32)
			callHook := e.stdFn("std.rt", "", "CallPanicHook", 0,
				[]types.TypeID{types.U32, e.tt.RawPtr(site), types.Str, types.Str, types.Str}, types.Void)
			funcRow := e.structIn("std.rt", "FuncRow", e.tt.RawPtr(types.U8), e.tt.RawPtr(types.U8), types.U32)
			funcTbl := e.stdFn("std.rt", "", "FuncTable", 0, nil, e.tt.Slice(funcRow))
			u.Funcs = append(u.Funcs,
				Func{Symbol: "mk.std.rt.CallPanicHook", Key: "std.rt.CallPanicHook", Item: callHook, Pack: -1},
				Func{Symbol: "mk.std.rt.FuncTable", Key: "std.rt.FuncTable", Item: funcTbl, Pack: -1},
			)

			addExportExtern := func(name string, params []types.TypeID, ret types.TypeID) {
				id := e.fn(name, params, ret, 0)
				it := e.items.Get(id)
				it.Exported = true
				it.Decl.(*types.FuncDecl).Sig.Extern = true
				b := e.body(id)
				if ret != types.Void {
					b.assign(place(0), mir.Rvalue{Kind: mir.RvUse, A: mir.Imm(ret, 0), Type: ret}, b.at(1, 1))
				}
				b.ret(b.at(1, 1))
				fi := len(u.Funcs)
				u.Funcs = append(u.Funcs, Func{Symbol: name, Key: "main." + name, Item: id, Body: b.b, AddrTaken: true, Pack: 0})
				u.Packs[0] = append(u.Packs[0], fi)
			}
			addExportExtern(symPanicHook, []types.TypeID{e.tt.RawPtr(types.U8)}, types.Void)
			addExportExtern(symThreadYield, nil, types.Void)
			addExportExtern(symUdivti3, []types.TypeID{types.I64, types.I64}, types.I64)
			addExportExtern(symSwitch, []types.TypeID{types.I64}, types.Void)
			if target.OS == types.OSWindows {
				addExportExtern(symFltused, nil, types.Void)
			}

			cfg := Config{Target: target, Profile: types.Release, PGOGen: true, RootModule: "main"}
			var sb strings.Builder
			if err := EmitSupport(u, e, cfg, &sb); err != nil {
				t.Fatalf("EmitSupport failed: %v", err)
			}
			sl := sb.String()
			if !strings.Contains(sl, "define weak dso_local void @MkPanicHook(") {
				t.Errorf("support pack missing weak default @MkPanicHook:\n%s", sl)
			}
			if strings.Contains(sl, "declare dso_local void @MkPanicHook(") || strings.Contains(sl, "declare void @MkPanicHook(") {
				t.Errorf("support pack emitted duplicate declaration for @MkPanicHook:\n%s", sl)
			}
			for _, sym := range []string{symPanicHook, symThreadYield, symUdivti3, symSwitch} {
				wantGUID := fmt.Sprintf("i64 %d", int64(pgo.GUID(sym)))
				if !strings.Contains(sl, wantGUID) {
					t.Errorf("ProfileVPTargets missing GUID for %s (%s)", sym, wantGUID)
				}
			}
			clangC(t, target, t.TempDir(), "support", sl, "-O2")
		})
	}
}
