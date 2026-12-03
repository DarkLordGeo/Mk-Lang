// Why: an std.core.IoTable entry whose function mono did not collect has no
// instance; every way a pack emits the table must point that entry at the
// trap stub, or the pack stops with the fnRef no-instance ICE. A var
// global's value is emitted by varInit, and a pointee a var global's
// *IoTable reaches is copied by varData, each with its own relocation loop.
//
// What: TestDeadIoEntryVarGlobal: the table as var global IoVar's value and
// as the pointee of var global IoPtr: *IoTable, in dev and release.
//
// How: deadIoUnit builds IoTable{fa, fb, fc: fn(i64): i64} with fa = IoLive
// and fb, fc functions without an instance. The emitted IR's initializer of
// IoVar, or of the mk.v.<n> copy IoPtr points at, must name IoLive, then
// mk.dead.ioentry twice, the stub must be defined, and clang must compile
// the IR.

package codegen

import (
	"regexp"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// deadIoUnit is IoLive(p: i64): i64 = p + 1 and var global IoVar (the
// table) or IoPtr (a *IoTable pointing at it, viaPtr); fb and fc name
// IoDeadB and IoDeadC, which have no instance.
func deadIoUnit(e *testEnv, viaPtr bool) *Unit {
	fnT := e.tt.Fn(types.FnType{Params: []types.FnParam{{Type: types.I64}}, Result: types.I64})
	tableT := e.structIn("std.core", "IoTable", fnT, fnT, fnT)
	live := e.body(e.fn("IoLive", []types.TypeID{types.I64}, types.I64, 0))
	live.assign(place(0), bin(mir.Add, mir.Copy(place(1)), mir.Imm(types.I64, 1)), live.at(1, 1))
	live.ret(live.at(1, 1))
	deadB := e.fn("IoDeadB", []types.TypeID{types.I64}, types.I64, 0)
	deadC := e.fn("IoDeadC", []types.TypeID{types.I64}, types.I64, 0)
	table := e.consts.Intern(types.ConstValue{Type: tableT, Align: 8, Bytes: make([]byte, 24), Relocs: []types.Reloc{
		{Offset: 0, Kind: types.RelocFn, Fn: types.FnRef{Item: live.item}},
		{Offset: 8, Kind: types.RelocFn, Fn: types.FnRef{Item: deadB}},
		{Offset: 16, Kind: types.RelocFn, Fn: types.FnRef{Item: deadC}},
	}})
	var g types.ItemID
	if viaPtr {
		ptrT := e.tt.RawPtr(tableT)
		ptr := e.consts.Intern(types.ConstValue{Type: ptrT, Align: 8, Bytes: make([]byte, 8),
			Relocs: []types.Reloc{{Offset: 0, Kind: types.RelocData, Data: table}}})
		g = e.item("IoPtr", types.KindGlobal, &types.GlobalDecl{Type: ptrT, Value: ptr, HasValue: true})
	} else {
		g = e.item("IoVar", types.KindGlobal, &types.GlobalDecl{Type: tableT, Value: table, HasValue: true})
	}
	u := unitOf(e, []*mir.Body{live.b})
	u.Globals = []Global{{Item: g, Pack: 0}}
	return u
}

// deadIoInit matches a global whose initializer is the table: IoLive, then
// the stub twice. Group 1 is the global's name.
var deadIoInit = regexp.MustCompile(`(?m)^@([\w.]+) = [^\n]*<\{ ptr @mk\.main\.IoLive, ptr @mk\.dead\.ioentry, ptr @mk\.dead\.ioentry \}>`)

func TestDeadIoEntryVarGlobal(t *testing.T) {
	t.Parallel()
	for _, viaPtr := range []bool{false, true} {
		name := "var"
		if viaPtr {
			name = "var-ptr"
		}
		for _, prof := range []types.Profile{types.Dev, types.Release} {
			t.Run(name+"/"+prof.String(), func(t *testing.T) {
				e := newTestEnv()
				ll := emit(t, e, deadIoUnit(e, viaPtr), types.X86_64Windows, prof)
				m := deadIoInit.FindStringSubmatch(ll)
				if m == nil {
					t.Fatalf("no global holds { IoLive, stub, stub }:\n%s", ll)
				}
				if !regexp.MustCompile(`(?m)^define internal void @mk\.dead\.ioentry\(`).MatchString(ll) {
					t.Errorf("the stub is not defined:\n%s", ll)
				}
				for _, dead := range []string{"IoDeadB", "IoDeadC"} {
					if strings.Contains(ll, dead) {
						t.Errorf("the IR names %s, which has no instance:\n%s", dead, ll)
					}
				}
				clangC(t, types.X86_64Windows, t.TempDir(), "deadio", ll, "-O2")
				if !viaPtr {
					if m[1] != "mk.main.IoVar" {
						t.Errorf("the table is %s, want mk.main.IoVar's value:\n%s", m[1], ll)
					}
					return
				}
				// IoPtr points at a private writable copy of the table.
				if !strings.HasPrefix(m[1], "mk.v.") {
					t.Fatalf("the table is %s, want a mk.v.<n> copy:\n%s", m[1], ll)
				}
				line := ll[strings.Index(ll, "@"+m[1]+" = "):]
				line = line[:strings.IndexByte(line, '\n')]
				if !strings.Contains(line, " private ") || !strings.Contains(line, " global ") {
					t.Errorf("the copy is not a private writable global: %s", line)
				}
				if !regexp.MustCompile(`(?m)^@mk\.main\.IoPtr = [^\n]*ptr @` + regexp.QuoteMeta(m[1]) + `\b`).MatchString(ll) {
					t.Errorf("IoPtr does not point at %s:\n%s", m[1], ll)
				}
			})
		}
	}
}
