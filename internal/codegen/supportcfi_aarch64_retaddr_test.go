// Why: two aarch64 support routines are entered by a return: InitContext
// stores mk_task_start in a fresh context's return slot, and the kernel
// returns into mk_sigreturn (SA_RESTORER). An unwinder looks a return
// address up at address - 1, which lies in the routine before; aarch64
// routines are packed with no padding, so that address is covered by the
// neighbour's FDE, and its row there must end the walk too.
// What: TestSupportArm64RetAddrText (each aarch64 routine of every pack
// ends with brk #1 under an undefined return address, no clang needed),
// TestSupportArm64RetAddr (assembled by clang: for each routine but the
// section's first, the FDE covering its address - 1 marks the return
// address undefined; mk_task_start and mk_sigreturn are named so a pack
// that moves them first fails) and TestSupportArm64RetAddrDetects (a table
// of packs whose last word before a routine walks on, each reported).
// How: the .eh_frame and symbol readers and the row evaluator of
// supportcfi_aarch64_test.go, queried at an unaligned pc as unwinders do.

package codegen

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"mk/internal/types"
)

// TestSupportArm64RetAddrText: in every aarch64 pack each routine's last
// instruction is brk #1 and the return address is undefined there: the
// last .cfi_ rule on x30 before .cfi_endproc is .cfi_undefined x30.
func TestSupportArm64RetAddrText(t *testing.T) {
	t.Parallel()
	for _, c := range a64Configs() {
		t.Run(c.name, func(t *testing.T) {
			lines := moduleAsm(c.ll(t))
			for _, r := range c.routines {
				at := -1
				for i, l := range lines {
					if l == c.sym(r)+":" {
						at = i
					}
				}
				if at < 0 {
					t.Errorf("%s: no label", r)
					continue
				}
				end := -1
				for j := at; j < len(lines); j++ {
					if lines[j] == ".cfi_endproc" {
						end = j
						break
					}
				}
				if end < 0 {
					t.Errorf("%s: no .cfi_endproc", r)
					continue
				}
				last, rule := "", ""
				for j := at + 1; j < end; j++ {
					l := lines[j]
					switch {
					case strings.HasPrefix(l, ".cfi_undefined x30"), strings.HasPrefix(l, ".cfi_restore x30"),
						strings.HasPrefix(l, ".cfi_offset x30"), strings.HasPrefix(l, ".cfi_same_value x30"),
						l == ".cfi_restore_state":
						rule = l
					case !strings.HasPrefix(l, ".") && !strings.HasSuffix(l, ":"):
						last = l
					}
				}
				if last != "brk #1" {
					t.Errorf("%s: last instruction %q, want brk #1", r, last)
				}
				if rule != ".cfi_undefined x30" {
					t.Errorf("%s: last rule on the return address %q, want .cfi_undefined x30", r, rule)
				}
			}
		})
	}
}

// a64RetAddrCheck assembles ll, c's pack, and reports through errf each
// routine but the section's first whose address - 1 is not covered by
// exactly one FDE marking the return address undefined there.
func a64RetAddrCheck(t *testing.T, errf func(string, ...any), c a64Config, ll string) {
	t.Helper()
	obj := clangC(t, c.cfg.Target, t.TempDir(), "support", ll, "-O2")
	var fdes []a64FDE
	var syms map[string][2]uint64
	if c.cfg.Target.OS == types.OSMacos {
		fdes, syms = a64MachO(t, func(string, ...any) {}, obj, c)
	} else {
		fdes, syms = a64ELF(t, obj)
	}
	type routine struct {
		name string
		lo   uint64
	}
	var rs []routine
	for _, r := range c.routines {
		s, ok := syms[c.sym(r)]
		if !ok {
			errf("%s: no symbol", r)
			continue
		}
		rs = append(rs, routine{r, s[0]})
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i].lo < rs[j].lo })
	checked := map[string]bool{}
	for i, r := range rs {
		if i == 0 || r.lo == 0 {
			continue // nothing of this object before it
		}
		pc := r.lo - 1
		var cover []a64FDE
		for _, f := range fdes {
			if f.lo <= pc && pc < f.hi {
				cover = append(cover, f)
			}
		}
		if len(cover) != 1 {
			errf("%s-1 (%#x, in %s): %d FDEs cover it, want 1", r.name, pc, rs[i-1].name, len(cover))
			continue
		}
		checked[r.name] = true
		if row := cover[0].rowAt(t, pc); !row.undef[a64LR] {
			errf("%s-1 (%#x, in %s): the walk goes on (CFA x%d%+d, return address not undefined)", r.name, pc, rs[i-1].name, row.reg, row.off)
		}
	}
	// The two routines entered by a return must have been checked: each
	// needs a routine of the pack before it.
	for _, r := range c.routines {
		if (r == symTaskStart || r == symSigreturn) && !checked[r] {
			errf("%s: entered by a return, but its address - 1 was not checked", r)
		}
	}
}

// TestSupportArm64RetAddr: in each aarch64 pack, the row at every
// routine's address - 1 ends the walk.
func TestSupportArm64RetAddr(t *testing.T) {
	t.Parallel()
	needLLVM(t)
	for _, c := range a64Configs() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a64RetAddrCheck(t, t.Errorf, c, c.ll(t))
		})
	}
}

// TestSupportArm64RetAddrDetects: a64RetAddrCheck reports a pack whose
// word before mk_task_start or mk_sigreturn lets the walk go on, one change
// to a correct pack at a time.
func TestSupportArm64RetAddrDetects(t *testing.T) {
	t.Parallel()
	needLLVM(t)
	linux, lib, macos := a64Configs()[0], a64Configs()[1], a64Configs()[2]
	const a = "\"\nmodule asm \"\\09" // the next line of module assembly, tab-indented
	switchTail := "ret" + a + ".cfi_undefined x30" + a + "brk #1" + a + ".cfi_endproc"
	cloneTail := "1:" + a + ".cfi_restore_state" + a + "ret" + a + ".cfi_undefined x30" + a + "brk #1" + a + ".cfi_endproc"
	cases := []struct {
		name     string
		c        a64Config
		old, new string
		want     string
	}{
		{"switch-tail-walks-on", linux, "add sp, sp, #176" + a + ".cfi_restore_state" + a + switchTail,
			"add sp, sp, #176" + a + ".cfi_restore_state" + a + "ret" + a + "brk #1" + a + ".cfi_endproc", "mk_task_start-1"},
		{"switch-tail-walks-on-library", lib, "add sp, sp, #176" + a + ".cfi_restore_state" + a + switchTail,
			"add sp, sp, #176" + a + ".cfi_restore_state" + a + "ret" + a + "brk #1" + a + ".cfi_endproc", "mk_task_start-1"},
		{"switch-tail-walks-on-macos", macos, "add sp, sp, #176" + a + ".cfi_restore_state" + a + switchTail,
			"add sp, sp, #176" + a + ".cfi_restore_state" + a + "ret" + a + "brk #1" + a + ".cfi_endproc", "mk_task_start-1"},
		{"switch-no-tail", linux, "add sp, sp, #176" + a + ".cfi_restore_state" + a + switchTail,
			"add sp, sp, #176" + a + ".cfi_restore_state" + a + "ret" + a + ".cfi_endproc", "mk_task_start-1"},
		{"clone-tail-walks-on", linux, cloneTail, "1:" + a + ".cfi_restore_state" + a + "ret" + a + "brk #1" + a + ".cfi_endproc", "mk_sigreturn-1"},
		{"clone-tail-walks-on-library", lib, cloneTail, "1:" + a + ".cfi_restore_state" + a + "ret" + a + "brk #1" + a + ".cfi_endproc", "mk_sigreturn-1"},
		{"clone-no-tail", linux, cloneTail, "1:" + a + ".cfi_restore_state" + a + "ret" + a + ".cfi_endproc", "mk_sigreturn-1"},
		{"call-system-tail-walks-on", linux, ".cfi_restore x30" + a + "ret" + a + ".cfi_undefined x30" + a + "brk #1",
			".cfi_restore x30" + a + "ret" + a + "brk #1", "-1"},
		// The guard word outside every FDE: the word before the next
		// routine has no rule at all.
		{"switch-tail-outside-fde", linux, "add sp, sp, #176" + a + ".cfi_restore_state" + a + switchTail,
			"add sp, sp, #176" + a + ".cfi_restore_state" + a + "ret" + a + ".cfi_endproc" + a + "brk #1", "mk_task_start-1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ll := tc.c.ll(t)
			if n := strings.Count(ll, tc.old); n != 1 {
				t.Fatalf("%q occurs %d times in the pack", tc.old, n)
			}
			var got []string
			a64RetAddrCheck(t, func(f string, args ...any) { got = append(got, fmt.Sprintf(f, args...)) }, tc.c, strings.Replace(ll, tc.old, tc.new, 1))
			found := false
			for _, g := range got {
				found = found || strings.Contains(g, tc.want)
			}
			if !found {
				t.Errorf("no report containing %q; reports %q", tc.want, got)
			}
		})
	}
}
