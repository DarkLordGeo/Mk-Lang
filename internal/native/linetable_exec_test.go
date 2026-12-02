// Why: a line table is only useful if real tools turn a running program's
// return addresses into the right source lines: the OS unwinder and a PDB on
// Windows, the frame chain and DWARF on Linux, and a debugger's stack.
//
// What: TestNativeBacktraceLinesWindows (RtlCaptureStackBackTrace in the
// linked executable, symbolized through its PDB; cdb's stack at a
// breakpoint), TestNativeLineTablesELFLink (the static executable's call
// sites, PanicAt calls included, symbolize to their lines, llvm-dwarfdump
// --verify) and
// TestNativeBacktraceLinesLinux (the executable's frame-chain backtrace,
// run on Linux or under WSL with MK_LINUX=1), each for the unit in one pack
// and split in two.
//
// How: links buildLineUnit's objects with a harness whose h_trace prints the
// return addresses of its callers, symbolizes each address minus one (the
// call instruction) with llvm-symbolizer, and expects the native frames in
// order: Leaf t.mk:12, Mid u.mk:22, Big t.mk:42, Suite t.mk:31.

package native

import (
	"context"
	"debug/elf"
	"debug/pe"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mk/internal/toolchain"
	"mk/internal/types"
)

// lineFrames are the native frames of h_trace's backtrace, innermost first.
var lineFrames = []string{"Leaf t.mk:12", "Mid u.mk:22", "Big t.mk:42", "Suite t.mk:31"}

const lineTraceWinLL = `
declare i16 @RtlCaptureStackBackTrace(i32, i32, ptr, ptr) nounwind
@__ImageBase = external dso_local global i8

define void @h_trace() noinline nounwind uwtable {
entry:
  %buf = alloca [32 x i64], align 8
  %n16 = call i16 @RtlCaptureStackBackTrace(i32 0, i32 32, ptr %buf, ptr null)
  %n = zext i16 %n16 to i64
  %base = ptrtoint ptr @__ImageBase to i64
  br label %check
check:
  %i = phi i64 [0, %entry], [%i1, %body]
  %more = icmp ult i64 %i, %n
  br i1 %more, label %body, label %done
body:
  %p = getelementptr inbounds i64, ptr %buf, i64 %i
  %a = load i64, ptr %p, align 8
  %rva = sub i64 %a, %base
  call void @h_num(i64 %rva)
  call void @h_write(ptr @s.nl, i64 1)
  %i1 = add i64 %i, 1
  br label %check
done:
  ret void
}

define void @mk_start() noreturn nounwind uwtable {
  %r = call i64 @mk.main.Suite(i64 7)
  %ok = icmp eq i64 %r, 28
  %code = select i1 %ok, i32 0, i32 3
  call void @ExitProcess(i32 %code)
  unreachable
}
`

const lineTraceLinuxLL = `
declare ptr @llvm.frameaddress.p0(i32)
declare i64 @mk.main.Suite(i64)

define void @h_trace() noinline nounwind "frame-pointer"="all" {
entry:
  %fp0 = call ptr @llvm.frameaddress.p0(i32 0)
  br label %loop
loop:
  %i = phi i64 [0, %entry], [%i1, %loop]
  %fp = phi ptr [%fp0, %entry], [%next, %loop]
  %rap = getelementptr inbounds i8, ptr %fp, i64 8
  %ra = load i64, ptr %rap, align 8
  call void @h_num(i64 %ra)
  call void @h_write(ptr @s.nl, i64 1)
  %next = load ptr, ptr %fp, align 8
  %i1 = add i64 %i, 1
  %more = icmp ult i64 %i1, 4
  br i1 %more, label %loop, label %done
done:
  ret void
}

define internal void @h_main() noinline nounwind "frame-pointer"="all" {
  %r = call i64 @mk.main.Suite(i64 7)
  %ok = icmp eq i64 %r, 28
  br i1 %ok, label %good, label %bad
good:
  ret void
bad:
  call void @h_exit(i64 3)
  unreachable
}
`

// symbolize runs llvm-symbolizer on exe for addrs and returns, per
// address, "<function> <file base>:<line>".
func symbolize(t *testing.T, tool, exe string, addrs []uint64) []string {
	t.Helper()
	args := []string{tool, "--obj=" + exe, "--functions=linkage", "--no-inlines"}
	for _, a := range addrs {
		args = append(args, "0x"+strconv.FormatUint(a, 16))
	}
	out := strings.ReplaceAll(runTool(t, args...), "\r\n", "\n")
	var res []string
	for _, blk := range strings.Split(strings.TrimSpace(out), "\n\n") {
		ls := strings.Split(strings.TrimSpace(blk), "\n")
		if len(ls) < 2 {
			res = append(res, "?? ??:0")
			continue
		}
		fn := ls[0]
		if i := strings.LastIndexAny(fn, ".:"); i >= 0 {
			fn = fn[i+1:]
		}
		loc := strings.ReplaceAll(ls[1], `\`, "/")
		parts := strings.Split(loc, ":")
		file, line := loc, "0"
		if len(parts) >= 3 {
			file, line = strings.Join(parts[:len(parts)-2], ":"), parts[len(parts)-2]
		}
		res = append(res, fn+" "+filepath.Base(filepath.FromSlash(file))+":"+line)
	}
	if len(res) != len(addrs) {
		t.Fatalf("llvm-symbolizer gave %d results for %d addresses:\n%s", len(res), len(addrs), out)
	}
	return res
}

// nativeFrames keeps the symbolized frames in a .mk file.
func nativeFrames(frames []string) []string {
	var out []string
	for _, f := range frames {
		if strings.Contains(f, ".mk:") {
			out = append(out, f)
		}
	}
	return out
}

// lineLayouts are buildLineUnit's pack layouts: one pack, or Leaf and Mid
// in one and Big, Suite and Unused in another (two objects, so two compile
// units and two file tables meet in one PDB or one executable).
var lineLayouts = []struct {
	name  string
	packs [][]int
}{{"one-pack", nil}, {"two-packs", [][]int{{0, 1}, {2, 3, 4}}}}

// writeLineObjs writes buildLineUnit's objects for target in the layout
// packs (nil: one pack) into dir.
func writeLineObjs(t *testing.T, dir string, target types.Target, packs [][]int) []string {
	t.Helper()
	env, u, _ := buildLineUnit()
	if packs != nil {
		u.Packs = packs
		for p, fis := range packs {
			for _, fi := range fis {
				u.Funcs[fi].Pack = p
			}
		}
	}
	var paths []string
	for p := range u.Packs {
		path := filepath.Join(dir, "pack"+strconv.Itoa(p)+".o")
		if err := os.WriteFile(path, emitLinePack(t, env, env.testEnv, u, p, target), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	return paths
}

func TestNativeBacktraceLinesWindows(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("runs a Windows executable")
	}
	tl := needLLVM(t)
	symTool := llvmTool(t, tl, "llvm-symbolizer")
	for _, lay := range lineLayouts {
		t.Run(lay.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			objs := writeLineObjs(t, dir, types.X86_64Windows, lay.packs)
			def := filepath.Join(dir, "kernel32.def")
			if err := os.WriteFile(def, []byte("LIBRARY KERNEL32.dll\nEXPORTS\n  ExitProcess\n  GetStdHandle\n  WriteFile\n  RtlCaptureStackBackTrace\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			klib := filepath.Join(dir, "kernel32.lib")
			runTool(t, tl.LLVMLib, "/def:"+def, "/machine:x64", "/out:"+klib)
			hobj := compileClang(t, tl, types.X86_64Windows, dir, "h", ".ll", nativeHarnessLL+lineTraceWinLL, "-O0")
			exe := filepath.Join(dir, "t.exe")
			link := []string{tl.LLDLink, "/entry:mk_start", "/subsystem:console", "/nodefaultlib", "/Brepro",
				"/debug:full", "/opt:ref", "/out:" + exe}
			runTool(t, append(append(link, objs...), hobj, klib)...)
			out, code := runExeExit(t, exe)
			if code != 0 {
				t.Fatalf("exit %d, want 0 (Suite(7) == 28):\n%s", code, out)
			}
			f, err := pe.Open(exe)
			if err != nil {
				t.Fatal(err)
			}
			oh := f.OptionalHeader.(*pe.OptionalHeader64)
			f.Close()
			var addrs []uint64
			for _, ln := range strings.Fields(out) {
				rva, err := strconv.ParseInt(ln, 10, 64)
				if err != nil {
					t.Fatalf("backtrace line %q: %v\n%s", ln, err, out)
				}
				if rva > 0 && uint64(rva) < uint64(oh.SizeOfImage) {
					addrs = append(addrs, oh.ImageBase+uint64(rva)-1)
				}
			}
			all := symbolize(t, symTool, exe, addrs)
			if got := nativeFrames(all); !slices.Equal(got, lineFrames) {
				t.Errorf("backtrace frames %v, want %v; all frames %v", got, lineFrames, all)
			}
			t.Run("cdb", func(t *testing.T) { cdbStackAtLeaf(t, dir, exe) })
		})
	}
}

// cdbStackAtLeaf stops exe in cdb at a breakpoint on Leaf and reads the
// stack's source lines.
func cdbStackAtLeaf(t *testing.T, dir, exe string) {
	cdb := cdbExe()
	if cdb == "" {
		t.Skip("cdb.exe (Windows Kits 10 Debuggers) is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cdb, "-y", dir, "-lines", "-c", "bp t!mk.main.Leaf; g; k; q", exe)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "_NT_SYMBOL_PATH="+dir)
	cmd.WaitDelay = 5 * time.Second
	cout, _ := cmd.CombinedOutput()
	stack := string(cout)
	var lines []string
	for _, m := range regexp.MustCompile(`main\.(\w+)(?:\+0x[0-9a-f]+)? \[[^\]]*?(\w+\.mk) @ (\d+)\]`).FindAllStringSubmatch(stack, -1) {
		lines = append(lines, m[1]+" "+m[2]+":"+m[3])
	}
	wantStack := append([]string{"Leaf t.mk:10"}, lineFrames[1:]...)
	if !slices.Equal(lines, wantStack) {
		t.Errorf("cdb stack at the breakpoint on Leaf %v, want %v:\n%s", lines, wantStack, stack)
	}
}

// cdbExe is the Windows Kits 10 x64 cdb.exe, or "".
func cdbExe() string {
	for _, root := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles")} {
		if root == "" {
			continue
		}
		p := filepath.Join(root, "Windows Kits", "10", "Debuggers", "x64", "cdb.exe")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if p, err := exec.LookPath("cdb.exe"); err == nil {
		return p
	}
	return ""
}

// linkLineELF links buildLineUnit's objects in the layout packs with the
// Linux harness into a static executable with --gc-sections.
func linkLineELF(t *testing.T, packs [][]int) string {
	t.Helper()
	tl := needLLVM(t)
	if tl.LDLLD == "" && tl.LLD == "" {
		t.Skip("ld.lld not found")
	}
	dir := t.TempDir()
	objs := writeLineObjs(t, dir, types.X86_64Linux, packs)
	hobj := compileClang(t, tl, types.X86_64Linux, dir, "h", ".ll", homeLinuxHarnessIR(t)+lineTraceLinuxLL, "-O0")
	exe := filepath.Join(dir, "t.elf")
	args := append(append([]string{"-static", "-e", "_start", "--gc-sections", "-o", exe}, objs...), hobj)
	if tl.LDLLD != "" {
		runTool(t, append([]string{tl.LDLLD}, args...)...)
	} else {
		runTool(t, append([]string{tl.LLD, "-flavor", "gnu"}, args...)...)
	}
	return exe
}

// TestNativeLineTablesELFLink: in the linked static executable each
// native call instruction symbolizes to its call's line (a trap's PanicAt
// call to its statement's), each function's first byte to its declaration
// line, and the DWARF verifies.
func TestNativeLineTablesELFLink(t *testing.T) {
	t.Parallel()
	tl := needLLVM(t)
	for _, lay := range lineLayouts {
		t.Run(lay.name, func(t *testing.T) {
			t.Parallel()
			checkELFLines(t, tl, linkLineELF(t, lay.packs))
		})
	}
}

func checkELFLines(t *testing.T, tl *toolchain.Tools, exe string) {
	if out := runTool(t, llvmTool(t, tl, "llvm-dwarfdump"), "--verify", exe); !strings.Contains(out, "No errors.") {
		t.Errorf("llvm-dwarfdump --verify:\n%s", out)
	}
	dis := runTool(t, llvmTool(t, tl, "llvm-objdump"), "-d", "--no-show-raw-insn", exe)
	callRe := regexp.MustCompile(`^\s*([0-9a-f]+):\s+call\w*\s+0x[0-9a-f]+ <(mk\.main\.\w+|h_trace|mk\.std\.rt\.PanicAt)>`)
	fnRe := regexp.MustCompile(`^[0-9a-f]+ <([^>]+)>:`)
	cur := ""
	var addrs []uint64
	var sites []string
	for _, ln := range strings.Split(dis, "\n") {
		if m := fnRe.FindStringSubmatch(ln); m != nil {
			cur = m[1]
			continue
		}
		if m := callRe.FindStringSubmatch(ln); m != nil && strings.HasPrefix(cur, "mk.main.") {
			a, _ := strconv.ParseUint(m[1], 16, 64)
			addrs = append(addrs, a)
			sites = append(sites, cur+"->"+m[2])
		}
	}
	want := map[string][]string{
		"mk.main.Leaf->h_trace":           {"Leaf t.mk:12"},
		"mk.main.Mid->mk.main.Leaf":       {"Mid u.mk:22"},
		"mk.main.Big->mk.main.Mid":        {"Big t.mk:42"},
		"mk.main.Suite->mk.main.Big":      {"Suite t.mk:31"},
		"mk.main.Leaf->mk.std.rt.PanicAt": {"Leaf t.mk:11", "Leaf t.mk:13"},
		"mk.main.Mid->mk.std.rt.PanicAt":  {"Mid u.mk:25"},
	}
	got := map[string][]string{}
	for i, s := range symbolize(t, llvmTool(t, tl, "llvm-symbolizer"), exe, addrs) {
		got[sites[i]] = append(got[sites[i]], s)
	}
	for site, w := range want {
		if !slices.Equal(got[site], w) {
			t.Errorf("calls %s symbolize to %v, want %v", site, got[site], w)
		}
	}
	for site, g := range got {
		if _, ok := want[site]; !ok {
			t.Errorf("unexpected calls %s at %v", site, g)
		}
	}
	f, err := elf.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	syms, err := f.Symbols()
	if err != nil {
		t.Fatal(err)
	}
	var starts []uint64
	var names []string
	for _, s := range syms {
		if strings.HasPrefix(s.Name, "mk.main.") {
			starts = append(starts, s.Value)
			names = append(names, s.Name)
		}
	}
	declLine := map[string]string{"mk.main.Leaf": "Leaf t.mk:10", "mk.main.Mid": "Mid u.mk:20",
		"mk.main.Big": "Big t.mk:40", "mk.main.Suite": "Suite t.mk:30"}
	for i, s := range symbolize(t, llvmTool(t, tl, "llvm-symbolizer"), exe, starts) {
		if s != declLine[names[i]] {
			t.Errorf("%s's first byte symbolizes to %q, want %q", names[i], s, declLine[names[i]])
		}
	}
	if slices.Contains(names, "mk.main.Unused") {
		t.Errorf("--gc-sections kept mk.main.Unused")
	}
}

// TestNativeBacktraceLinesLinux runs the static executable (on Linux, or
// under WSL with MK_LINUX=1 in the WSL lock) and symbolizes its frame-chain
// backtrace.
func TestNativeBacktraceLinesLinux(t *testing.T) {
	t.Parallel()
	tl := needLLVM(t)
	for _, lay := range lineLayouts {
		t.Run(lay.name, func(t *testing.T) {
			t.Parallel()
			exe := linkLineELF(t, lay.packs)
			out, code := homeRunLinux(t, exe)
			if code != 0 {
				t.Fatalf("exit %d, want 0 (Suite(7) == 28):\n%s", code, out)
			}
			var addrs []uint64
			for _, ln := range strings.Fields(out) {
				a, err := strconv.ParseUint(ln, 10, 64)
				if err != nil {
					t.Fatalf("backtrace line %q: %v\n%s", ln, err, out)
				}
				addrs = append(addrs, a-1)
			}
			if got := symbolize(t, llvmTool(t, tl, "llvm-symbolizer"), exe, addrs); !slices.Equal(got, lineFrames) {
				t.Errorf("backtrace frames %v, want %v", got, lineFrames)
			}
		})
	}
}
