// Why: debuggers, profilers and unwinders walk through the aarch64
// support routines, hand-written assembly with no compiler-made unwind
// data, so each routine states its own.
// What: TestSupportCFIArm64Text (each routine of aarch64-linux, a
// library's aarch64-linux pack and aarch64-macos brackets itself once with
// .cfi_startproc and .cfi_endproc, every .cfi_ line inside),
// TestSupportCFIArm64 (assembled by clang for aarch64-linux, bin and
// library, and aarch64-macos: each routine has an FDE spanning exactly
// its symbol whose rule at every instruction matches its stack and saves;
// on Mach-O also a compact unwind entry, DWARF mode naming that FDE) and
// TestSupportCFIArm64Detects (a table of single wrong or missing
// directives, each of which the check reports).
// How: a small .eh_frame reader for both pointer encodings, an aarch64
// row evaluator, and a simulation of each routine's disassembly that
// tracks sp, the frame register x19 and each callee-saved register's slot;
// the table edits the module assembly of a correct pack before clang runs.

package codegen

import (
	"bytes"
	"debug/elf"
	"debug/macho"
	"encoding/binary"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"mk/internal/types"
)

// DWARF register numbers of aarch64: x0 to x30 are 0 to 30, sp is 31, and
// v0 to v31 (d0 to d31) are 64 to 95.
const (
	a64FP = 19 // the frame register mk_call_system keeps the task stack in
	a64LR = 30
	a64SP = 31
	a64V0 = 64
)

// a64Config is one aarch64 support pack and the routines it must define.
type a64Config struct {
	name     string
	cfg      Config
	routines []string
}

func a64Configs() []a64Config {
	return []a64Config{
		{"aarch64-linux", Config{Target: types.Aarch64Linux},
			[]string{symSwitch, symTaskStart, symCallSystem, symELFStart, symClone, symSigreturn}},
		{"aarch64-linux-library", Config{Target: types.Aarch64Linux, Profile: types.Release, Library: true},
			[]string{symSwitch, symTaskStart, symCallSystem, symClone, symSigreturn}},
		{"aarch64-macos", Config{Target: types.Aarch64Macos},
			[]string{symSwitch, symTaskStart, symCallSystem}},
	}
}

func (c a64Config) ll(t *testing.T) string {
	t.Helper()
	var b bytes.Buffer
	if err := EmitSupport(&Unit{}, nil, c.cfg, &b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// moduleAsm is the module assembly of ll, one line each, unescaped.
func moduleAsm(ll string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`(?m)^module asm "(.*)"$`).FindAllStringSubmatch(ll, -1) {
		out = append(out, strings.TrimSpace(strings.ReplaceAll(m[1], `\09`, "\t")))
	}
	return out
}

// TestSupportCFIArm64Text: each aarch64 routine opens with .cfi_startproc
// right after its label and closes with one .cfi_endproc, with every .cfi_
// directive between the two and none outside a routine.
func TestSupportCFIArm64Text(t *testing.T) {
	t.Parallel()
	for _, c := range a64Configs() {
		t.Run(c.name, func(t *testing.T) {
			ll := c.ll(t)
			var want []string
			for _, r := range c.routines {
				want = append(want, c.sym(r))
			}
			if got := asmRoutines(ll); strings.Join(got, " ") != strings.Join(want, " ") {
				t.Fatalf("routines %v, want %v", got, want)
			}
			lines := moduleAsm(ll)
			label := map[string]int{}
			for i, l := range lines {
				for _, r := range c.routines {
					if l == c.sym(r)+":" {
						label[r] = i
					}
				}
			}
			cfi := 0
			for _, l := range lines {
				if strings.HasPrefix(l, ".cfi_") {
					cfi++
				}
			}
			inside := 0
			for _, r := range c.routines {
				i, ok := label[r]
				if !ok {
					t.Errorf("%s: no label", r)
					continue
				}
				if i+1 >= len(lines) || lines[i+1] != ".cfi_startproc" {
					t.Errorf("%s: the line after its label is not .cfi_startproc", r)
					continue
				}
				starts, ends, j := 0, 0, i+1
				for ; j < len(lines) && !strings.HasPrefix(lines[j], ".globl ") && !strings.HasPrefix(lines[j], ".size "); j++ {
					switch {
					case lines[j] == ".cfi_startproc":
						starts++
					case lines[j] == ".cfi_endproc":
						ends++
						if k := j + 1; k < len(lines) && !strings.HasPrefix(lines[k], ".size ") && !strings.HasPrefix(lines[k], ".text") {
							t.Errorf("%s: %q after .cfi_endproc", r, lines[k])
						}
					}
					if strings.HasPrefix(lines[j], ".cfi_") {
						inside++
					}
				}
				if starts != 1 || ends != 1 {
					t.Errorf("%s: %d .cfi_startproc and %d .cfi_endproc, want 1 and 1", r, starts, ends)
				}
			}
			if inside != cfi {
				t.Errorf("%d .cfi_ lines, %d of them inside a routine", cfi, inside)
			}
		})
	}
}

func (c a64Config) sym(name string) string {
	if c.cfg.Target.OS == types.OSMacos {
		return "_" + name
	}
	return name
}

// a64Row is the unwind rule at one address: CFA = reg + off; saved holds
// each register's CFA-relative slot; undef the registers marked undefined.
type a64Row struct {
	reg   int
	off   int64
	saved map[int]int64
	undef map[int]bool
}

func (r a64Row) clone() a64Row {
	c := a64Row{reg: r.reg, off: r.off, saved: map[int]int64{}, undef: map[int]bool{}}
	for k, v := range r.saved {
		c.saved[k] = v
	}
	for k := range r.undef {
		c.undef[k] = true
	}
	return c
}

// a64FDE is one frame description: [lo, hi), the CIE's initial
// instructions and the FDE's program.
type a64FDE struct {
	lo, hi    uint64
	init, cfa []byte
	caf       uint64
	daf       int64
	ra        int
}

// a64EhFrame reads the FDEs of an .eh_frame whose CIEs encode pc_begin
// as pcrel sdata4 (ELF) or pcrel absptr (Mach-O). begin resolves the
// pc_begin field at section offset off through its relocation.
func a64EhFrame(t *testing.T, b []byte, begin func(off int) uint64) []a64FDE {
	t.Helper()
	type cie struct {
		caf  uint64
		daf  int64
		ra   int
		enc  byte
		init []byte
	}
	cies := map[int]cie{}
	var out []a64FDE
	for i := 0; i+4 <= len(b); {
		start := i
		n := int(binary.LittleEndian.Uint32(b[i:]))
		if n == 0 {
			break
		}
		i += 4
		end := i + n
		id := binary.LittleEndian.Uint32(b[i:])
		if id == 0 {
			j := i + 5
			aug := ""
			for ; b[j] != 0; j++ {
				aug += string(b[j])
			}
			j++
			c := cie{caf: uleb(b, &j), daf: sleb(b, &j)}
			c.ra = int(b[j])
			j++
			if strings.HasPrefix(aug, "z") {
				al := int(uleb(b, &j))
				k := j
				for _, a := range aug[1:] {
					switch a {
					case 'R':
						c.enc = b[k]
						k++
					case 'L':
						k++
					case 'P':
						t.Fatalf("a personality in the support pack's CIE")
					}
				}
				j += al
			}
			c.init = b[j:end]
			cies[start] = c
		} else {
			c, ok := cies[i-int(id)]
			if !ok {
				t.Fatalf(".eh_frame: the FDE at %d names no CIE", start)
			}
			j := i + 4
			lo := begin(j)
			var size uint64
			switch c.enc {
			case 0x1b:
				size = uint64(binary.LittleEndian.Uint32(b[j+4:]))
				j += 8
			case 0x10:
				size = binary.LittleEndian.Uint64(b[j+8:])
				j += 16
			default:
				t.Fatalf(".eh_frame: FDE encoding %#x", c.enc)
			}
			al := int(uleb(b, &j))
			j += al
			out = append(out, a64FDE{lo: lo, hi: lo + size, init: c.init, cfa: b[j:end], caf: c.caf, daf: c.daf, ra: c.ra})
		}
		i = end
	}
	return out
}

// rowAt runs f's program up to address pc and returns the rule there.
func (f a64FDE) rowAt(t *testing.T, pc uint64) a64Row {
	t.Helper()
	row := a64Row{saved: map[int]int64{}, undef: map[int]bool{}}
	var initRow a64Row
	var stack []a64Row
	loc := f.lo
	restore := func(r int) {
		delete(row.saved, r)
		delete(row.undef, r)
		if v, ok := initRow.saved[r]; ok {
			row.saved[r] = v
		}
		if initRow.undef[r] {
			row.undef[r] = true
		}
	}
	run := func(p []byte) bool {
		for i := 0; i < len(p); {
			op := p[i]
			i++
			adv := func(d uint64) bool {
				loc += d * f.caf
				return loc > pc
			}
			switch op >> 6 {
			case 1:
				if adv(uint64(op & 0x3f)) {
					return true
				}
				continue
			case 2:
				r := int(op & 0x3f)
				row.saved[r] = int64(uleb(p, &i)) * f.daf
				delete(row.undef, r)
				continue
			case 3:
				restore(int(op & 0x3f))
				continue
			}
			switch op {
			case 0x00: // nop
			case 0x02, 0x03, 0x04: // advance_loc1, 2, 4
				w := 1 << (op - 2)
				var d uint64
				for k := 0; k < w; k++ {
					d |= uint64(p[i+k]) << (8 * k)
				}
				i += w
				if adv(d) {
					return true
				}
			case 0x05: // offset_extended
				r := int(uleb(p, &i))
				row.saved[r] = int64(uleb(p, &i)) * f.daf
				delete(row.undef, r)
			case 0x06: // restore_extended
				restore(int(uleb(p, &i)))
			case 0x07: // undefined
				r := int(uleb(p, &i))
				delete(row.saved, r)
				row.undef[r] = true
			case 0x08: // same_value
				r := int(uleb(p, &i))
				delete(row.saved, r)
				delete(row.undef, r)
			case 0x0a: // remember_state
				stack = append(stack, row.clone())
			case 0x0b: // restore_state
				if len(stack) == 0 {
					t.Fatalf(".eh_frame: restore_state with no remembered state")
				}
				row = stack[len(stack)-1]
				stack = stack[:len(stack)-1]
			case 0x0c: // def_cfa
				row.reg = int(uleb(p, &i))
				row.off = int64(uleb(p, &i))
			case 0x0d: // def_cfa_register
				row.reg = int(uleb(p, &i))
			case 0x0e: // def_cfa_offset
				row.off = int64(uleb(p, &i))
			case 0x11: // offset_extended_sf
				r := int(uleb(p, &i))
				row.saved[r] = sleb(p, &i) * f.daf
				delete(row.undef, r)
			case 0x13: // def_cfa_offset_sf
				row.off = sleb(p, &i) * f.daf
			default:
				t.Fatalf(".eh_frame: CFA op %#x not read by this test", op)
			}
		}
		return false
	}
	run(f.init)
	initRow = row.clone()
	run(f.cfa)
	return row
}

// a64Reg is the DWARF number of a general or d register, or -1.
func a64Reg(s string) int {
	s = strings.TrimSuffix(s, ",")
	switch {
	case s == "sp":
		return a64SP
	case s == "lr":
		return a64LR
	case s == "fp":
		return 29
	case len(s) > 1 && (s[0] == 'x' || s[0] == 'd'):
		n, err := strconv.Atoi(s[1:])
		if err != nil || n > 30 {
			return -1
		}
		if s[0] == 'd' {
			return a64V0 + n
		}
		return n
	}
	return -1
}

// a64CalleeSaved is AAPCS64's callee-saved set with the frame and link
// registers: x19 to x30 and d8 to d15.
func a64CalleeSaved(r int) bool {
	return r >= 19 && r <= 30 || r >= a64V0+8 && r <= a64V0+15
}

var (
	a64Imm  = regexp.MustCompile(`#(-?0x[0-9a-f]+|-?[0-9]+)`)
	a64Mem  = regexp.MustCompile(`^(stp|ldp) (\w+), (\w+), \[sp(?:, (#-?0x[0-9a-f]+))?\](!|, (#0x[0-9a-f]+))?$`)
	a64Cbnz = regexp.MustCompile(`^cbn?z \w+, 0x([0-9a-f]+)`)
)

func a64ImmOf(t *testing.T, s string) int64 {
	t.Helper()
	m := a64Imm.FindStringSubmatch(s)
	if m == nil {
		t.Fatalf("no immediate in %q", s)
	}
	v, err := strconv.ParseInt(strings.Replace(strings.TrimPrefix(m[1], "-"), "0x", "", 1), 16, 64)
	if !strings.Contains(m[1], "0x") {
		v, err = strconv.ParseInt(strings.TrimPrefix(m[1], "-"), 10, 64)
	}
	if err != nil {
		t.Fatalf("immediate %q: %v", m[1], err)
	}
	if strings.HasPrefix(m[1], "-") {
		v = -v
	}
	return v
}

// a64Simulate checks rows against one routine's instructions. The CFA is
// the entry sp: on sp it must be sp + delta, on x19 the delta x19 took
// from sp. A callee-saved register whose caller's value is no longer in
// it (overwritten, or a switch to another stack's frame) must have a rule
// naming the slot that holds that value; one still holding it may have
// such a rule only while the slot is inside the frame. undefAt says where
// the return address must be undefined (the walk ends) and no other check
// applies; elsewhere it must not be.
func a64Simulate(t *testing.T, errf func(string, ...any), name string, ins []insn, row func(uint64) a64Row, undefAt func(uint64) bool) {
	t.Helper()
	delta, spKnown := int64(0), true
	frame := map[int]int64{} // register -> the delta it took from sp
	slot := map[int]int64{}  // register -> CFA-relative slot of its caller's value
	clob := map[int]bool{}   // register no longer holds its caller's value
	for _, in := range ins {
		r := row(in.off)
		where := name + "+" + strconv.FormatUint(in.off, 16) + " " + strconv.Quote(in.text)
		if undefAt(in.off) {
			if !r.undef[a64LR] {
				errf("%s: the return address is not undefined", where)
			}
			continue
		}
		if r.undef[a64LR] {
			errf("%s: the return address is undefined", where)
		}
		switch r.reg {
		case a64SP:
			if !spKnown {
				errf("%s: CFA on sp, which is on another stack", where)
			} else if r.off != delta {
				errf("%s: CFA sp%+d, want sp%+d", where, r.off, delta)
			}
		default:
			if d, ok := frame[r.reg]; !ok || r.off != d {
				errf("%s: CFA x%d%+d; x%d holds frame %v (delta %d)", where, r.reg, r.off, r.reg, ok, d)
			}
		}
		for reg := range r.saved {
			if !a64CalleeSaved(reg) {
				errf("%s: a rule for register %d, which is not callee-saved", where, reg)
			}
		}
		for reg := 0; reg < a64V0+32; reg++ {
			if !a64CalleeSaved(reg) {
				continue
			}
			got, has := r.saved[reg]
			want, stored := slot[reg]
			live := stored && (!spKnown || -want <= delta)
			switch {
			case clob[reg] && (!has || !stored || got != want):
				errf("%s: register %d overwritten, its rule CFA%+d (%v), want CFA%+d (%v)", where, reg, got, has, want, stored)
			case !clob[reg] && has && (!live || got != want):
				errf("%s: register %d in place, its rule CFA%+d names no live slot of it", where, reg, got)
			}
		}
		f := strings.Fields(in.text)
		if len(f) == 0 {
			continue
		}
		if m := a64Mem.FindStringSubmatch(in.text); m != nil {
			off := int64(0)
			if m[4] != "" {
				off = a64ImmOf(t, m[4])
			}
			if m[5] == "!" {
				delta -= off // pre-index: sp moves first
				off = 0
			}
			for k, rs := range []string{m[2], m[3]} {
				reg := a64Reg(rs)
				at := off + int64(8*k) - delta
				if m[1] == "stp" {
					if a64CalleeSaved(reg) && !clob[reg] {
						slot[reg] = at
					}
				} else {
					delete(frame, reg)
					clob[reg] = !(a64CalleeSaved(reg) && slot[reg] == at)
				}
			}
			if m[6] != "" {
				delta -= a64ImmOf(t, m[6]) // post-index: sp moves after
			}
			continue
		}
		dst := a64Reg(strings.TrimSuffix(f[min(1, len(f)-1)], ","))
		switch {
		case f[0] == "sub" && len(f) == 4 && f[1] == "sp," && f[2] == "sp,":
			delta += a64ImmOf(t, in.text)
		case f[0] == "add" && len(f) == 4 && f[1] == "sp," && f[2] == "sp,":
			delta -= a64ImmOf(t, in.text)
		case f[0] == "mov" && f[1] == "sp,":
			src := a64Reg(f[2])
			if d, ok := frame[src]; ok {
				delta, spKnown = d, true
			} else if name == symSwitch {
				// The other context's frame, which mk_switch stored with this
				// layout: the same delta, but every register saved in it now
				// differs from the frame's slots until reloaded.
				for reg := range slot {
					clob[reg] = true
				}
			} else {
				spKnown = false
			}
		case f[0] == "mov" && len(f) == 3 && f[2] == "sp" && spKnown:
			frame[dst] = delta
			clob[dst] = true
		case f[0] == "bl" || f[0] == "blr":
			clob[a64LR] = true
		case f[0] == "ret" || f[0] == "brk" || f[0] == "svc" || f[0] == "str" || f[0] == "stp" || f[0] == "cbz" || f[0] == "cbnz" || f[0] == "msr":
			// No register written: stores through other bases, branches,
			// the system call and FPCR's write.
		default:
			if dst >= 0 && dst != a64SP {
				delete(frame, dst)
				clob[dst] = true
			}
		}
	}
	if delta != 0 && spKnown {
		errf("%s: sp%+d at the end", name, delta)
	}
}

// a64UndefAt is where each routine ends the walk: everywhere in _start,
// mk_task_start and mk_sigreturn, on mk_clone's child path, from its cbnz
// to the parent's label, and after a routine's last ret (the brk word that
// is the routine's last).
func a64UndefAt(t *testing.T, name string, ins []insn) func(uint64) bool {
	tail := ^uint64(0)
	for _, in := range ins {
		if strings.HasPrefix(in.text, "ret") {
			tail = in.off
		}
	}
	switch name {
	case symELFStart, symTaskStart, symSigreturn:
		return func(uint64) bool { return true }
	case symClone:
		for _, in := range ins {
			if m := a64Cbnz.FindStringSubmatch(in.text); m != nil {
				to, _ := strconv.ParseUint(m[1], 16, 64)
				from := in.off
				return func(pc uint64) bool { return pc > from && pc < to || tail != ^uint64(0) && pc > tail }
			}
		}
		t.Fatalf("%s: no cbnz", name)
	}
	return func(pc uint64) bool { return tail != ^uint64(0) && pc > tail }
}

// TestSupportCFIArm64: clang assembles each aarch64 support pack; every
// routine has an FDE covering exactly its symbol with the rules a64Simulate
// checks at each instruction, and on Mach-O a compact unwind entry over
// the same range whose DWARF mode the FDE backs.
func TestSupportCFIArm64(t *testing.T) {
	t.Parallel()
	bin := needLLVM(t)
	for _, c := range a64Configs() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a64Check(t, t.Errorf, bin, c, c.ll(t))
		})
	}
}

// a64Check assembles ll, c's support pack, and reports through errf each
// routine whose unwind data is missing or does not match its code.
func a64Check(t *testing.T, errf func(string, ...any), bin string, c a64Config, ll string) {
	t.Helper()
	obj := clangC(t, c.cfg.Target, t.TempDir(), "support", ll, "-O2")
	ins := disasm(t, bin, obj)
	var fdes []a64FDE
	var syms map[string][2]uint64 // name -> [lo, hi)
	if c.cfg.Target.OS == types.OSMacos {
		fdes, syms = a64MachO(t, errf, obj, c)
	} else {
		fdes, syms = a64ELF(t, obj)
	}
	for _, r := range c.routines {
		s, ok := syms[c.sym(r)]
		if !ok {
			errf("%s: no symbol", r)
			continue
		}
		var fd a64FDE
		n := 0
		for _, f := range fdes {
			if f.lo == s[0] {
				fd = f
				n++
			}
		}
		if n != 1 || fd.hi != s[1] {
			errf("%s [%#x, %#x): %d FDEs, the last [%#x, %#x)", r, s[0], s[1], n, fd.lo, fd.hi)
			continue
		}
		if fd.ra != a64LR || fd.caf != 1 {
			errf("%s: CIE return register %d, code alignment %d", r, fd.ra, fd.caf)
		}
		// llvm-objdump may name a Mach-O routine by the section's own
		// label at its address (ltmp0).
		code := ins[c.sym(r)]
		for name, fn := range ins {
			if len(code) == 0 && strings.HasPrefix(name, "ltmp") && len(fn) > 0 && fn[0].off == s[0] {
				code = fn
			}
		}
		if len(code) == 0 || code[0].off != s[0] || uint64(4*len(code)) != s[1]-s[0] {
			t.Fatalf("%s [%#x, %#x): %d instructions", r, s[0], s[1], len(code))
		}
		a64Simulate(t, errf, r, code, func(off uint64) a64Row { return fd.rowAt(t, off) }, a64UndefAt(t, r, code))
	}
}

// a64ELF reads an aarch64 ELF object's .eh_frame and its .text function
// symbols (name -> [value, value+size)).
func a64ELF(t *testing.T, obj string) ([]a64FDE, map[string][2]uint64) {
	t.Helper()
	f, err := elf.Open(obj)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	syms, _ := f.Symbols()
	out := map[string][2]uint64{}
	text := -1
	for i, s := range f.Sections {
		if s.Name == ".text" {
			text = i
		}
	}
	for _, s := range syms {
		if elf.ST_TYPE(s.Info) == elf.STT_FUNC && int(s.Section) == text {
			out[s.Name] = [2]uint64{s.Value, s.Value + s.Size}
		}
	}
	eh := f.Section(".eh_frame")
	if eh == nil {
		return nil, out
	}
	data, _ := eh.Data()
	rel := map[int]uint64{}
	if rs := f.Section(".rela.eh_frame"); rs != nil {
		rb, _ := rs.Data()
		for i := 0; i+24 <= len(rb); i += 24 {
			off := binary.LittleEndian.Uint64(rb[i:])
			info := binary.LittleEndian.Uint64(rb[i+8:])
			add := int64(binary.LittleEndian.Uint64(rb[i+16:]))
			s := syms[int(info>>32)-1]
			v := uint64(int64(s.Value) + add)
			if int(s.Section) != text {
				v |= 1 << 63 // another section: never a .text routine's address
			}
			rel[int(off)] = v
		}
	}
	return a64EhFrame(t, data, func(off int) uint64 {
		v, ok := rel[off]
		if !ok {
			t.Fatalf(".eh_frame: no relocation at %d", off)
		}
		return v
	}), out
}

// a64MachO reads an arm64 Mach-O object's __eh_frame (pc_begin through
// its ARM64_RELOC_UNSIGNED symbol) and __text symbols, each ending at the
// next symbol's address or the section's end, and checks every routine
// has one __compact_unwind entry over the same range in DWARF mode: an
// undefined return address, d8 to d15 in a 176-byte frame and a CFA on x19
// fit no compact encoding, so each entry defers to the FDE the caller
// checks.
func a64MachO(t *testing.T, errf func(string, ...any), obj string, c a64Config) ([]a64FDE, map[string][2]uint64) {
	t.Helper()
	f, err := macho.Open(obj)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if f.Symtab == nil {
		t.Fatal("no symbol table")
	}
	text := f.Section("__text")
	if text == nil {
		t.Fatal("no __text")
	}
	textIdx := uint8(0)
	for i, s := range f.Sections {
		if s == text {
			textIdx = uint8(i + 1)
		}
	}
	var addrs []uint64
	for _, s := range f.Symtab.Syms {
		if s.Sect == textIdx {
			addrs = append(addrs, s.Value)
		}
	}
	addrs = append(addrs, text.Addr+text.Size)
	sort.Slice(addrs, func(i, j int) bool { return addrs[i] < addrs[j] })
	out := map[string][2]uint64{}
	for _, s := range f.Symtab.Syms {
		if s.Sect != textIdx || !strings.HasPrefix(s.Name, "_") {
			continue
		}
		hi := s.Value
		for _, a := range addrs {
			if a > s.Value {
				hi = a
				break
			}
		}
		out[s.Name] = [2]uint64{s.Value, hi}
	}
	cu := f.Section("__compact_unwind")
	var cud []byte
	if cu != nil {
		cud, _ = cu.Data()
	}
	for _, r := range c.routines {
		s := out[c.sym(r)]
		n := 0
		for i := 0; i+32 <= len(cud); i += 32 {
			start := binary.LittleEndian.Uint64(cud[i:])
			size := uint64(binary.LittleEndian.Uint32(cud[i+8:]))
			enc := binary.LittleEndian.Uint32(cud[i+12:])
			if start != s[0] {
				continue
			}
			n++
			if start+size != s[1] {
				errf("%s: compact unwind [%#x, %#x), symbol [%#x, %#x)", r, start, start+size, s[0], s[1])
			}
			if mode := enc & 0x0f000000; mode != 0x03000000 {
				errf("%s: compact unwind mode %#x, want DWARF (0x3000000): its rules fit no compact encoding", r, mode)
			}
		}
		if n != 1 {
			errf("%s: %d compact unwind entries, want 1", r, n)
		}
	}
	eh := f.Section("__eh_frame")
	if eh == nil {
		return nil, out
	}
	data, _ := eh.Data()
	rel := map[int]uint64{}
	for _, r := range eh.Relocs {
		if r.Extern && r.Type == 0 && int(r.Value) < len(f.Symtab.Syms) { // ARM64_RELOC_UNSIGNED
			rel[int(r.Addr)] = f.Symtab.Syms[r.Value].Value
		}
	}
	return a64EhFrame(t, data, func(off int) uint64 {
		v, ok := rel[off]
		if !ok {
			return 1 << 63 // a section-relative pc_begin: no routine's symbol
		}
		return v
	}), out
}

// TestSupportCFIArm64Detects: a64Check reports each way the routines'
// unwind data can go wrong, one change to a correct pack at a time.
func TestSupportCFIArm64Detects(t *testing.T) {
	t.Parallel()
	bin := needLLVM(t)
	linux, macos := a64Configs()[0], a64Configs()[2]
	const a = "\"\nmodule asm \"\\09" // the next line of module assembly, tab-indented
	cases := []struct {
		name     string
		c        a64Config
		old, new string
		want     string
	}{
		{"call-system-cfa-on-sp", linux, a + ".cfi_def_cfa_register x19", "", "CFA on sp, which is on another stack"},
		{"call-system-cfa-on-sp-macos", macos, a + ".cfi_def_cfa_register x19", "", "CFA on sp, which is on another stack"},
		{"call-system-x30-kept", linux, a + ".cfi_restore x30", "", "register 30 in place"},
		{"switch-frame-size", linux, ".cfi_def_cfa_offset 176", ".cfi_def_cfa_offset 160", "CFA sp+160, want sp+176"},
		{"switch-x30-slot", linux, ".cfi_offset x30, -88", ".cfi_offset x30, -80", "register 30"},
		{"switch-d8-slot", linux, ".cfi_offset d8, -80", ".cfi_offset d8, -72", "register 72"},
		{"switch-x19-slot-macos", macos, ".cfi_offset x19, -176", ".cfi_offset x19, -168", "register 19"},
		{"switch-frame-at-ret", linux, "add sp, sp, #176" + a + ".cfi_restore_state", "add sp, sp, #176", "CFA sp+176, want sp+0"},
		{"task-start-walks-on", linux, "mk_task_start:" + a + ".cfi_startproc" + a + ".cfi_undefined x30", "mk_task_start:" + a + ".cfi_startproc", "the return address is not undefined"},
		{"task-start-walks-on-macos", macos, "_mk_task_start:" + a + ".cfi_startproc" + a + ".cfi_undefined x30", "_mk_task_start:" + a + ".cfi_startproc", "mk_task_start: compact unwind mode 0x2000000"},
		{"start-walks-on", linux, "asm \"_start:" + a + ".cfi_startproc" + a + ".cfi_undefined x30", "asm \"_start:" + a + ".cfi_startproc", "the return address is not undefined"},
		{"sigreturn-walks-on", linux, "mk_sigreturn:" + a + ".cfi_startproc" + a + ".cfi_undefined x30", "mk_sigreturn:" + a + ".cfi_startproc", "the return address is not undefined"},
		{"clone-child-walks-on", linux, ".cfi_remember_state" + a + ".cfi_undefined x30" + a + "ldp x9", ".cfi_remember_state" + a + "ldp x9", "the return address is not undefined"},
		{"clone-parent-undefined", linux, "1:" + a + ".cfi_restore_state", "1:", "the return address is undefined"},
		{"sigreturn-no-fde", linux, "mk_sigreturn:" + a + ".cfi_startproc" + a + ".cfi_undefined x30" + a + "mov x8, #139" + a + "svc #0" + a + "brk #1" + a + ".cfi_endproc",
			"mk_sigreturn:" + a + "mov x8, #139" + a + "svc #0" + a + "brk #1", "mk_sigreturn [0x"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ll := tc.c.ll(t)
			if n := strings.Count(ll, tc.old); n != 1 {
				t.Fatalf("%q occurs %d times in the pack", tc.old, n)
			}
			var got []string
			a64Check(t, func(f string, args ...any) { got = append(got, fmt.Sprintf(f, args...)) }, bin, tc.c, strings.Replace(ll, tc.old, tc.new, 1))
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
