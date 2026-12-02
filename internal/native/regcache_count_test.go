// Why: a local the previous statement just stored, or a statement just
// loaded, is still in a register, and reloading it from the frame costs an
// instruction and a memory read each time; the emitted code of representative
// functions must stay at the counts the register reuse reaches.
//
// What: TestNativeRegCacheCounts and the llvm-objdump helpers regCacheDisasm
// and regCacheCount.
//
// How: emits the Rc functions of buildRegCacheUnit for x86_64-windows (COFF)
// and x86_64-linux (ELF), disassembles each object with the llvm-objdump
// beside the discovered clang (else the one on PATH), counts every function's instructions and its
// loads from memory (mov forms whose source is a memory operand), and checks
// both counts against a ceiling per function and target.

package native

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"mk/internal/types"
)

// regCacheDisasm disassembles obj with the llvm-objdump beside clang and
// returns the AT&T instruction lines of every symbol.
func regCacheDisasm(t *testing.T, obj []byte) map[string][]string {
	t.Helper()
	tl := needLLVM(t)
	objdump := filepath.Join(filepath.Dir(tl.Clang), "llvm-objdump")
	if runtime.GOOS == "windows" {
		objdump += ".exe"
	}
	if _, err := os.Stat(objdump); err != nil {
		p, lerr := exec.LookPath("llvm-objdump")
		if lerr != nil {
			t.Skipf("llvm-objdump neither beside clang nor on PATH: %v", err)
		}
		objdump = p
	}
	f := filepath.Join(t.TempDir(), "rc.o")
	if err := os.WriteFile(f, obj, 0o644); err != nil {
		t.Fatal(err)
	}
	out := runTool(t, objdump, "-d", "--no-show-raw-insn", "--x86-asm-syntax=att", f)
	syms := map[string][]string{}
	cur := ""
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimRight(ln, "\r")
		if strings.HasSuffix(ln, ">:") {
			if i := strings.Index(ln, "<"); i >= 0 {
				cur = ln[i+1 : len(ln)-2]
			}
			continue
		}
		if cur == "" {
			continue
		}
		i := strings.Index(ln, ":")
		if i < 0 || strings.TrimSpace(ln[:i]) == "" || strings.ContainsAny(strings.TrimSpace(ln[:i]), " \t") {
			continue
		}
		ins := strings.TrimSpace(ln[i+1:])
		if ins == "" {
			continue
		}
		syms[cur] = append(syms[cur], ins)
	}
	return syms
}

// regCacheCount returns the instruction count and the memory-load count of
// one function's instructions.
func regCacheCount(ins []string) (total, loads int) {
	for _, s := range ins {
		total++
		fs := strings.Fields(s)
		if len(fs) < 2 || !strings.HasPrefix(fs[0], "mov") {
			continue
		}
		ops := strings.Join(fs[1:], " ")
		if c := strings.Index(ops, ","); c > 0 && strings.Contains(ops[:c], "(") {
			loads++
		}
	}
	return total, loads
}

func TestNativeRegCacheCounts(t *testing.T) {
	t.Parallel()
	type ceiling struct{ total, loads int }
	// Ceilings per function: Windows first, then Linux.
	ceilings := map[string][2]ceiling{
		"RcLoop":        {{58, 12}, {54, 10}},
		"RcSquare":      {{46, 8}, {42, 6}},
		"RcFloat64":     {{27, 7}, {23, 5}},
		"RcSwitchBool":  {{64, 14}, {58, 10}},
		"RcNarrow8":     {{21, 4}, {17, 2}},
		"RcCallClobber": {{73, 17}, {69, 15}},
		"RcDivShift":    {{124, 22}, {120, 20}},
	}
	for ti, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
		e, u := buildRegCacheUnit()
		syms := regCacheDisasm(t, emitPackObj(t, e, u, Config{Target: target, Profile: types.Dev}))
		for fn, cs := range ceilings {
			ins, ok := syms["mk.main."+fn]
			if !ok {
				t.Fatalf("%s: no disassembly of mk.main.%s", target.Name, fn)
			}
			total, loads := regCacheCount(ins)
			c := cs[ti]
			t.Logf("%s %s: %d instructions, %d loads", target.Name, fn, total, loads)
			if total > c.total || loads > c.loads {
				t.Errorf("%s %s: %d instructions and %d loads, want at most %d and %d",
					target.Name, fn, total, loads, c.total, c.loads)
			}
		}
	}
}
