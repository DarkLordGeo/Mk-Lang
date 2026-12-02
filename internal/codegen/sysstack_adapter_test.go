// Why: one extern can be called on the system stack both for its result
// (a direct call) and with its result discarded (an s.go of a non-fallible
// extern); the two argument blocks differ by the result slot, so the two
// calls cannot share one adapter.
// What: TestSystemStackAdapterResult (IR, every target, both emission
// orders: the adapter each call names stores a result exactly when that
// call's block holds one) and TestSystemStackAdapterResultRun (x86-64: a
// task spawns BigStack, then calls it for its result, which must arrive).
// How: hand-built bodies; the run links the pack with sysHarness's
// scheduler stand-in, wrapperStub's Spawn and systemStackC.

package codegen

import (
	"regexp"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// adapterBodies: extern BigStack(n: int): int outside std, SystemStack and
// SystemStackDone in the build, and, in the order spawnFirst picks,
//
//	GoBig(io: Io) { scope s := io.Scope() { s.go BigStack(41) } }
//	CallBig(n: int): int { return BigStack(n) }
func adapterBodies(e *testEnv, spawnFirst bool) ([]*mir.Body, []types.ItemID) {
	s := newSpawnStd(e)
	sysStack := e.structIn("std.task", "SysStack", e.tt.RawPtr(types.U8), types.U64, types.U64, types.U64)
	ss := []types.ItemID{e.fnIn("std.task", "", "SystemStack", nil, e.tt.RawPtr(sysStack), false),
		e.fnIn("std.task", "", "SystemStackDone", nil, types.Void, false)}
	big := externIn(e, "main", "BigStack", []types.TypeID{types.Int}, types.Int)
	g := e.body(e.fn("GoBig", []types.TypeID{s.io}, types.Void, 0))
	sl := g.scopeLocal(s.scope)
	v := g.local(types.Int)
	g.callTo(direct(s.ioScope), place(sl), mir.NoLocal, g.at(2, 8), mir.Copy(place(1)))
	g.callTo(direct(big), place(v), sl, g.at(3, 5), mir.Imm(types.Int, 41))
	g.join(sl, false, g.at(4, 3))
	g.ret(g.at(4, 3))
	cb := e.body(e.fn("CallBig", []types.TypeID{types.Int}, types.Int, 0))
	cb.callTo(direct(big), place(0), mir.NoLocal, cb.at(6, 10), mir.Copy(place(1)))
	cb.ret(cb.at(6, 3))
	bodies := []*mir.Body{g.b, cb.b}
	if !spawnFirst {
		bodies = []*mir.Body{cb.b, g.b}
	}
	return bodies, append(append(s.bodiless, ss...), big)
}

var callSystemAdapter = regexp.MustCompile(`@mk_call_system\(ptr @([\w.]+),`)

// adapterOf is the adapter the one mk_call_system of function fn names.
func adapterOf(t *testing.T, ll, fn string) string {
	t.Helper()
	txt := fnText(ll, fn)
	ms := callSystemAdapter.FindAllStringSubmatch(txt, -1)
	if len(ms) != 1 {
		t.Fatalf("%s: want one mk_call_system, have %d:\n%s", fn, len(ms), txt)
	}
	return ms[0][1]
}

func TestSystemStackAdapterResult(t *testing.T) {
	t.Parallel()
	for _, target := range types.Targets() {
		for _, spawnFirst := range []bool{true, false} {
			name := target.Name + map[bool]string{true: "/spawn-first", false: "/call-first"}[spawnFirst]
			t.Run(name, func(t *testing.T) {
				e := newTestEnv()
				bodies, bodiless := adapterBodies(e, spawnFirst)
				ll := emit(t, e, unitOf(e, bodies, bodiless...), target, types.Dev)
				withRes := adapterOf(t, ll, "mk.main.CallBig")
				noRes := adapterOf(t, ll, "BigStack.go")
				if withRes == noRes {
					t.Fatalf("the direct call and the s.go share adapter %s, but only the direct call's block has a result slot", withRes)
				}
				if txt := fnText(ll, withRes); !strings.Contains(txt, "store i64 ") {
					t.Errorf("the direct call's adapter %s does not store the result:\n%s", withRes, txt)
				}
				if txt := fnText(ll, noRes); strings.Contains(txt, "store ") {
					t.Errorf("the s.go's adapter %s stores past its block, which has no result slot:\n%s", noRes, txt)
				}
				clangC(t, target, t.TempDir(), "pack", ll, "-O2")
			})
		}
	}
}

// adapterHarness is sysHarness with the task running GoBig (whose s.go
// thunk runs at once through wrapperStub's Spawn) and then CallBig(60),
// printing its result.
func adapterHarness(target types.Target) string {
	h := sysHarness(target)
	h = strings.Replace(h, "declare i64 @mk.main.CallBig(i64)", "declare i64 @mk.main.CallBig(i64)\ndeclare void @mk.main.GoBig("+
		map[bool]string{true: "ptr", false: "ptr, i64"}[target.OS == types.OSWindows]+")", 1)
	// wrapperStub defines h_pn.
	h = strings.Replace(h, `define internal void @h_pn(i64 %v) nounwind {
  call void @h_num(i64 %v)
  call void @h_write(ptr @s.nl, i64 1)
  ret void
}`, "", 1)
	call := "  %io = alloca [16 x i8], align 8\n  store i64 0, ptr %io, align 8\n  %io8 = getelementptr inbounds i8, ptr %io, i64 8\n  store i64 0, ptr %io8, align 8\n  call void @mk.main.GoBig(ptr %io)\n"
	if target.OS != types.OSWindows {
		call = "  call void @mk.main.GoBig(ptr null, i64 0)\n"
	}
	return strings.Replace(h, "  %r = call i64 @mk.main.CallBig(i64 41)\n", call+"  %r = call i64 @mk.main.CallBig(i64 60)\n", 1)
}

// TestSystemStackAdapterResultRun: on a 64 KiB task, the s.go of BigStack
// runs on the system stack (900) and so does CallBig(60), whose result 61
// comes back through its adapter.
func TestSystemStackAdapterResultRun(t *testing.T) {
	t.Parallel()
	for _, target := range runTargets {
		for _, spawnFirst := range []bool{true, false} {
			for _, opt := range []string{"-O0", "-O2"} {
				name := target.Name + map[bool]string{true: "/spawn-first", false: "/call-first"}[spawnFirst] + opt
				t.Run(name, func(t *testing.T) {
					if _, why := hostRunner(target); why != "" {
						skipRunner(t, why)
					}
					e := newTestEnv()
					bodies, bodiless := adapterBodies(e, spawnFirst)
					ll := emit(t, e, unitOf(e, bodies, bodiless...), target, types.Dev)
					dir := t.TempDir()
					osIR, kernel := harnessOS(target)
					objs := []string{
						clangC(t, target, dir, "support", supportLL(t, target), "-O2"),
						clangC(t, target, dir, "pack", ll, opt),
						clangC(t, target, dir, "harness", osIR+harnessRT+wrapperStub(target)+adapterHarness(target), "-O0"),
						clangC(t, target, dir, "clib", systemStackC, "-O0"),
					}
					out, code := runExe(t, target, linkExe(t, target, dir, objs, linkOpts{kernel: kernel}), "")
					want := strings.Join([]string{"2", "100", "0", "900", "300", "400", "1", "900", "61", "777"}, "\n") + "\n"
					if code != 0 || out != want {
						t.Fatalf("exit %d, output %q; want %q", code, out, want)
					}
				})
			}
		}
	}
}
