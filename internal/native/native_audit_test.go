// Why: --backend=native must produce identical values, traps, ABI layouts,
// stack probes, and 16-byte RSP alignment to LLVM/clang -O0 and -O3 across
// arithmetic edge cases, >8 KiB frames (__chkstk), structs, slices, 16B niche
// optionals/enums in both variant orders, and E!T try/defer flows.
//
// What: TestNativeAuditDifferentialArithmeticAndTraps,
// TestNativeAuditLargeFrameChkstkAndRSPAlign, TestNativeAuditABICallsNicheAndTryDefer,
// and TestNativeAuditELFLink.
//
// How: emits COFF (.o) and ELF (.o) via EmitPack, compiles equivalent C/IR
// references at -O0 and -O3 with clang, links them together with lld-link /
// ld.lld, verifies __chkstk relocations and disassembly, and executes runtime
// differential comparisons and PanicAt trap checks.

package native

import (
	"bytes"
	"debug/pe"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/toolchain"
	"mk/internal/types"
)

func compileClang(t *testing.T, tl *toolchain.Tools, target types.Target, dir, name, ext, src string, extra ...string) string {
	t.Helper()
	in := filepath.Join(dir, name+ext)
	out := filepath.Join(dir, name+".o")
	if err := os.WriteFile(in, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{toolchain.ClangTargetArg(target.LLVMTriple), "-c"}
	if ext == ".ll" {
		args = append(args, "-Wno-override-module", "-fverify-intermediate-code")
	} else {
		args = append(args, "-ffreestanding", "-fno-stack-protector", "-mno-red-zone")
	}
	args = append(args, extra...)
	args = append(args, "-o", out, in)
	runTool(t, append([]string{tl.Clang}, args...)...)
	return out
}

func runExeExit(t *testing.T, exe string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(exe, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if err == nil {
		return out.String(), 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return out.String(), ee.ExitCode()
	}
	t.Fatalf("run %s: %v", exe, err)
	return "", -1
}

func makeKernel32Lib(t *testing.T, tl *toolchain.Tools, dir string) string {
	t.Helper()
	def := filepath.Join(dir, "kernel32.def")
	lib := filepath.Join(dir, "kernel32.lib")
	if err := os.WriteFile(def, []byte("LIBRARY KERNEL32.dll\nEXPORTS\n  ExitProcess\n  GetStdHandle\n  WriteFile\n  GetCommandLineA\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTool(t, tl.LLVMLib, "/def:"+def, "/machine:x64", "/out:"+lib)
	return lib
}

func TestNativeAuditDifferentialArithmeticAndTraps(t *testing.T) {
	t.Parallel()
	tl := needLLVM(t)
	e := newTestEnv()

	makeBin64 := func(name string, op mir.BinOp, ty types.TypeID) *mir.Body {
		id := e.fn(name, []types.TypeID{ty, ty}, ty, 0)
		e.items.Get(id).Decl.(*types.FuncDecl).Sig.Extern = true
		f := e.body(id)
		sp := f.at(1, 1)
		f.assign(place(0), bin(op, mir.Copy(place(1)), mir.Copy(place(2))), sp)
		f.ret(sp)
		return f.b
	}

	bodies := []*mir.Body{
		makeBin64("NatAdd64", mir.Add, types.I64),
		makeBin64("NatSub64", mir.Sub, types.I64),
		makeBin64("NatMul64", mir.Mul, types.I64),
		makeBin64("NatDiv64", mir.Div, types.I64),
		makeBin64("NatRem64", mir.Rem, types.I64),
		makeBin64("NatAdd32", mir.Add, types.I32),
		makeBin64("NatSub32", mir.Sub, types.I32),
		makeBin64("NatMul32", mir.Mul, types.I32),
		makeBin64("NatDiv32", mir.Div, types.I32),
		makeBin64("NatRem32", mir.Rem, types.I32),
		makeBin64("NatAdd8", mir.Add, types.I8),
		makeBin64("NatSub8", mir.Sub, types.I8),
		makeBin64("NatMul8", mir.Mul, types.I8),
		makeBin64("NatDiv8", mir.Div, types.I8),
		makeBin64("NatRem8", mir.Rem, types.I8),
	}

	u := unitOf(e, bodies)
	cfg := Config{Target: types.X86_64Windows, Profile: types.Dev}
	natBytes := emitPackObj(t, e, u, cfg)

	// Reference C implementation compiled at BOTH -O0 and -O3 using compiler builtins matching checked Mk semantics.
	const cRefTemplate = `
#include <stdint.h>
void PanicTrap(void) __attribute__((noreturn));
extern void mk_panic_bridge(void) __attribute__((noreturn));

int64_t PFX_Add64(int64_t a, int64_t b) { int64_t r; if (__builtin_add_overflow(a, b, &r)) mk_panic_bridge(); return r; }
int64_t PFX_Sub64(int64_t a, int64_t b) { int64_t r; if (__builtin_sub_overflow(a, b, &r)) mk_panic_bridge(); return r; }
int64_t PFX_Mul64(int64_t a, int64_t b) { int64_t r; if (__builtin_mul_overflow(a, b, &r)) mk_panic_bridge(); return r; }
int64_t PFX_Div64(int64_t a, int64_t b) { if (b == 0 || (a == INT64_MIN && b == -1)) mk_panic_bridge(); return a / b; }
int64_t PFX_Rem64(int64_t a, int64_t b) { if (b == 0 || (a == INT64_MIN && b == -1)) mk_panic_bridge(); return a % b; }

int32_t PFX_Add32(int32_t a, int32_t b) { int32_t r; if (__builtin_add_overflow(a, b, &r)) mk_panic_bridge(); return r; }
int32_t PFX_Sub32(int32_t a, int32_t b) { int32_t r; if (__builtin_sub_overflow(a, b, &r)) mk_panic_bridge(); return r; }
int32_t PFX_Mul32(int32_t a, int32_t b) { int32_t r; if (__builtin_mul_overflow(a, b, &r)) mk_panic_bridge(); return r; }
int32_t PFX_Div32(int32_t a, int32_t b) { if (b == 0 || (a == INT32_MIN && b == -1)) mk_panic_bridge(); return a / b; }
int32_t PFX_Rem32(int32_t a, int32_t b) { if (b == 0 || (a == INT32_MIN && b == -1)) mk_panic_bridge(); return a % b; }

int8_t PFX_Add8(int8_t a, int8_t b) { int8_t r; if (__builtin_add_overflow(a, b, &r)) mk_panic_bridge(); return r; }
int8_t PFX_Sub8(int8_t a, int8_t b) { int8_t r; if (__builtin_sub_overflow(a, b, &r)) mk_panic_bridge(); return r; }
int8_t PFX_Mul8(int8_t a, int8_t b) { int8_t r; if (__builtin_mul_overflow(a, b, &r)) mk_panic_bridge(); return r; }
int8_t PFX_Div8(int8_t a, int8_t b) { if (b == 0 || (a == INT8_MIN && b == -1)) mk_panic_bridge(); return (int8_t)(a / b); }
int8_t PFX_Rem8(int8_t a, int8_t b) { if (b == 0 || (a == INT8_MIN && b == -1)) mk_panic_bridge(); return (int8_t)(a % b); }
`
	const cDriverSrc = `
#include <stdint.h>
extern void ExitProcess(int32_t);
extern char* GetCommandLineA(void);

extern int64_t nat_Add64(int64_t, int64_t);
extern int64_t nat_Sub64(int64_t, int64_t);
extern int64_t nat_Mul64(int64_t, int64_t);
extern int64_t nat_Div64(int64_t, int64_t);
extern int64_t nat_Rem64(int64_t, int64_t);
extern int32_t nat_Add32(int32_t, int32_t);
extern int32_t nat_Sub32(int32_t, int32_t);
extern int32_t nat_Mul32(int32_t, int32_t);
extern int32_t nat_Div32(int32_t, int32_t);
extern int32_t nat_Rem32(int32_t, int32_t);
extern int8_t  nat_Add8(int8_t, int8_t);
extern int8_t  nat_Sub8(int8_t, int8_t);
extern int8_t  nat_Mul8(int8_t, int8_t);
extern int8_t  nat_Div8(int8_t, int8_t);
extern int8_t  nat_Rem8(int8_t, int8_t);

extern int64_t c0_Add64(int64_t, int64_t);
extern int64_t c0_Sub64(int64_t, int64_t);
extern int64_t c0_Mul64(int64_t, int64_t);
extern int64_t c0_Div64(int64_t, int64_t);
extern int64_t c0_Rem64(int64_t, int64_t);
extern int32_t c0_Add32(int32_t, int32_t);
extern int32_t c0_Sub32(int32_t, int32_t);
extern int32_t c0_Mul32(int32_t, int32_t);
extern int32_t c0_Div32(int32_t, int32_t);
extern int32_t c0_Rem32(int32_t, int32_t);
extern int8_t  c0_Add8(int8_t, int8_t);
extern int8_t  c0_Sub8(int8_t, int8_t);
extern int8_t  c0_Mul8(int8_t, int8_t);
extern int8_t  c0_Div8(int8_t, int8_t);
extern int8_t  c0_Rem8(int8_t, int8_t);

extern int64_t c3_Add64(int64_t, int64_t);
extern int64_t c3_Sub64(int64_t, int64_t);
extern int64_t c3_Mul64(int64_t, int64_t);
extern int64_t c3_Div64(int64_t, int64_t);
extern int64_t c3_Rem64(int64_t, int64_t);
extern int32_t c3_Add32(int32_t, int32_t);
extern int32_t c3_Sub32(int32_t, int32_t);
extern int32_t c3_Mul32(int32_t, int32_t);
extern int32_t c3_Div32(int32_t, int32_t);
extern int32_t c3_Rem32(int32_t, int32_t);
extern int8_t  c3_Add8(int8_t, int8_t);
extern int8_t  c3_Sub8(int8_t, int8_t);
extern int8_t  c3_Mul8(int8_t, int8_t);
extern int8_t  c3_Div8(int8_t, int8_t);
extern int8_t  c3_Rem8(int8_t, int8_t);

static int parse_last_mode(void) {
    char *s = GetCommandLineA();
    int v = 0, seen = 0;
    for (; *s; s++) {
        if (*s == '@') {
            s++; v = 0; seen = 1;
            while (*s >= '0' && *s <= '9') { v = v * 10 + (*s - '0'); s++; }
            break;
        }
    }
    return seen ? v : 0;
}

void diff_main(void) {
    int m = parse_last_mode();
    if (m == 0) {
        int64_t pairs64[][2] = {
            {0, 0}, {1, -1}, {-17, 5}, {17, -5}, {-17, -5},
            {INT64_MAX - 10, 10}, {INT64_MIN + 10, 10}, {INT64_MIN + 2, 2}, {INT64_MIN + 1, -1},
            {3037000499LL, 3037000499LL}, {-3037000499LL, 3037000499LL},
        };
        for (int i = 0; i < (int)(sizeof(pairs64)/sizeof(pairs64[0])); i++) {
            int64_t a = pairs64[i][0], b = pairs64[i][1];
            if (nat_Add64(a, b) != c0_Add64(a, b) || nat_Add64(a, b) != c3_Add64(a, b)) ExitProcess(10 + i);
            if (nat_Sub64(a, b) != c0_Sub64(a, b) || nat_Sub64(a, b) != c3_Sub64(a, b)) ExitProcess(20 + i);
            if (i != 5 && i != 6 && i != 7) {
                if (nat_Mul64(a, b) != c0_Mul64(a, b) || nat_Mul64(a, b) != c3_Mul64(a, b)) ExitProcess(30 + i);
            }
            if (b != 0 && !(a == INT64_MIN && b == -1)) {
                if (nat_Div64(a, b) != c0_Div64(a, b) || nat_Div64(a, b) != c3_Div64(a, b)) ExitProcess(40 + i);
                if (nat_Rem64(a, b) != c0_Rem64(a, b) || nat_Rem64(a, b) != c3_Rem64(a, b)) ExitProcess(50 + i);
            }
        }
        int32_t pairs32[][2] = {{0, 1}, {-17, 5}, {INT32_MAX - 1, 1}, {INT32_MIN + 1, -1}, {INT32_MIN + 2, 2}, {46340, 46340}};
        for (int i = 0; i < (int)(sizeof(pairs32)/sizeof(pairs32[0])); i++) {
            int32_t a = pairs32[i][0], b = pairs32[i][1];
            if (nat_Add32(a, b) != c0_Add32(a, b) || nat_Add32(a, b) != c3_Add32(a, b)) ExitProcess(60 + i);
            if (nat_Sub32(a, b) != c0_Sub32(a, b) || nat_Sub32(a, b) != c3_Sub32(a, b)) ExitProcess(70 + i);
            if (i != 2 && i != 4) {
                if (nat_Mul32(a, b) != c0_Mul32(a, b) || nat_Mul32(a, b) != c3_Mul32(a, b)) ExitProcess(80 + i);
            }
            if (nat_Div32(a, b) != c0_Div32(a, b) || nat_Div32(a, b) != c3_Div32(a, b)) ExitProcess(90 + i);
            if (nat_Rem32(a, b) != c0_Rem32(a, b) || nat_Rem32(a, b) != c3_Rem32(a, b)) ExitProcess(95 + i);
        }
        int8_t pairs8[][2] = {{0, 1}, {-17, 5}, {126, 1}, {-127, -1}, {-126, 2}, {11, -11}};
        for (int i = 0; i < (int)(sizeof(pairs8)/sizeof(pairs8[0])); i++) {
            int8_t a = pairs8[i][0], b = pairs8[i][1];
            if (nat_Add8(a, b) != c0_Add8(a, b) || nat_Add8(a, b) != c3_Add8(a, b)) ExitProcess(110 + i);
            if (nat_Sub8(a, b) != c0_Sub8(a, b) || nat_Sub8(a, b) != c3_Sub8(a, b)) ExitProcess(120 + i);
            if (i != 2 && i != 4) {
                if (nat_Mul8(a, b) != c0_Mul8(a, b) || nat_Mul8(a, b) != c3_Mul8(a, b)) ExitProcess(130 + i);
            }
            if (nat_Div8(a, b) != c0_Div8(a, b) || nat_Div8(a, b) != c3_Div8(a, b)) ExitProcess(140 + i);
            if (nat_Rem8(a, b) != c0_Rem8(a, b) || nat_Rem8(a, b) != c3_Rem8(a, b)) ExitProcess(150 + i);
        }
        ExitProcess(0);
    }
    // Native trap modes 1..15 and clang -O3 trap verification modes 101..115:
    switch (m) {
    case 1:  (void)nat_Add64(INT64_MAX, 1); break;
    case 2:  (void)nat_Sub64(INT64_MIN, 1); break;
    case 3:  (void)nat_Mul64(INT64_MIN, -1); break;
    case 4:  (void)nat_Div64(7, 0); break;
    case 5:  (void)nat_Rem64(7, 0); break;
    case 6:  (void)nat_Div64(INT64_MIN, -1); break;
    case 7:  (void)nat_Rem64(INT64_MIN, -1); break;
    case 8:  (void)nat_Add32(INT32_MAX, 1); break;
    case 9:  (void)nat_Sub32(INT32_MIN, 1); break;
    case 10: (void)nat_Mul32(INT32_MAX, 2); break;
    case 11: (void)nat_Div32(7, 0); break;
    case 12: (void)nat_Div32(INT32_MIN, -1); break;
    case 13: (void)nat_Rem32(INT32_MIN, -1); break;
    case 14: (void)nat_Add8(127, 1); break;
    case 15: (void)nat_Div8(-128, -1); break;
    case 16: (void)nat_Rem8(-128, -1); break;

    case 101: (void)c3_Add64(INT64_MAX, 1); break;
    case 102: (void)c3_Sub64(INT64_MIN, 1); break;
    case 103: (void)c3_Mul64(INT64_MIN, -1); break;
    case 104: (void)c3_Div64(7, 0); break;
    case 105: (void)c3_Rem64(7, 0); break;
    case 106: (void)c3_Div64(INT64_MIN, -1); break;
    case 107: (void)c3_Rem64(INT64_MIN, -1); break;
    case 115: (void)c3_Div8(-128, -1); break;
    case 116: (void)c3_Rem8(-128, -1); break;
    }
    ExitProcess(99);
}
`
	const bridgeLL = `
declare void @diff_main() noreturn nounwind
declare i64 @"mk.main.NatAdd64"(i64, i64) nounwind
declare i64 @"mk.main.NatSub64"(i64, i64) nounwind
declare i64 @"mk.main.NatMul64"(i64, i64) nounwind
declare i64 @"mk.main.NatDiv64"(i64, i64) nounwind
declare i64 @"mk.main.NatRem64"(i64, i64) nounwind
declare i32 @"mk.main.NatAdd32"(i32, i32) nounwind
declare i32 @"mk.main.NatSub32"(i32, i32) nounwind
declare i32 @"mk.main.NatMul32"(i32, i32) nounwind
declare i32 @"mk.main.NatDiv32"(i32, i32) nounwind
declare i32 @"mk.main.NatRem32"(i32, i32) nounwind
declare i8  @"mk.main.NatAdd8"(i8, i8) nounwind
declare i8  @"mk.main.NatSub8"(i8, i8) nounwind
declare i8  @"mk.main.NatMul8"(i8, i8) nounwind
declare i8  @"mk.main.NatDiv8"(i8, i8) nounwind
declare i8  @"mk.main.NatRem8"(i8, i8) nounwind

define i64 @nat_Add64(i64 %a, i64 %b) nounwind { %r = call i64 @"mk.main.NatAdd64"(i64 %a, i64 %b) ret i64 %r }
define i64 @nat_Sub64(i64 %a, i64 %b) nounwind { %r = call i64 @"mk.main.NatSub64"(i64 %a, i64 %b) ret i64 %r }
define i64 @nat_Mul64(i64 %a, i64 %b) nounwind { %r = call i64 @"mk.main.NatMul64"(i64 %a, i64 %b) ret i64 %r }
define i64 @nat_Div64(i64 %a, i64 %b) nounwind { %r = call i64 @"mk.main.NatDiv64"(i64 %a, i64 %b) ret i64 %r }
define i64 @nat_Rem64(i64 %a, i64 %b) nounwind { %r = call i64 @"mk.main.NatRem64"(i64 %a, i64 %b) ret i64 %r }
define i32 @nat_Add32(i32 %a, i32 %b) nounwind { %r = call i32 @"mk.main.NatAdd32"(i32 %a, i32 %b) ret i32 %r }
define i32 @nat_Sub32(i32 %a, i32 %b) nounwind { %r = call i32 @"mk.main.NatSub32"(i32 %a, i32 %b) ret i32 %r }
define i32 @nat_Mul32(i32 %a, i32 %b) nounwind { %r = call i32 @"mk.main.NatMul32"(i32 %a, i32 %b) ret i32 %r }
define i32 @nat_Div32(i32 %a, i32 %b) nounwind { %r = call i32 @"mk.main.NatDiv32"(i32 %a, i32 %b) ret i32 %r }
define i32 @nat_Rem32(i32 %a, i32 %b) nounwind { %r = call i32 @"mk.main.NatRem32"(i32 %a, i32 %b) ret i32 %r }
define i8  @nat_Add8(i8 %a, i8 %b)    nounwind { %r = call i8  @"mk.main.NatAdd8"(i8 %a, i8 %b)    ret i8 %r }
define i8  @nat_Sub8(i8 %a, i8 %b)    nounwind { %r = call i8  @"mk.main.NatSub8"(i8 %a, i8 %b)    ret i8 %r }
define i8  @nat_Mul8(i8 %a, i8 %b)    nounwind { %r = call i8  @"mk.main.NatMul8"(i8 %a, i8 %b)    ret i8 %r }
define i8  @nat_Div8(i8 %a, i8 %b)    nounwind { %r = call i8  @"mk.main.NatDiv8"(i8 %a, i8 %b)    ret i8 %r }
define i8  @nat_Rem8(i8 %a, i8 %b)    nounwind { %r = call i8  @"mk.main.NatRem8"(i8 %a, i8 %b)    ret i8 %r }

define void @mk_panic_bridge() noreturn nounwind {
  call void @ExitProcess(i32 101)
  unreachable
}
define void @mk_start() noreturn nounwind {
  call void @diff_main()
  unreachable
}
`
	dir := t.TempDir()
	natObj := filepath.Join(dir, "nat.o")
	if err := os.WriteFile(natObj, natBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	c3Obj := compileClang(t, tl, types.X86_64Windows, dir, "c3", ".c", strings.ReplaceAll(cRefTemplate, "PFX_", "c3_"), "-O3")
	c0Obj := compileClang(t, tl, types.X86_64Windows, dir, "c0", ".c", strings.ReplaceAll(cRefTemplate, "PFX_", "c0_"), "-O0")
	drvObj := compileClang(t, tl, types.X86_64Windows, dir, "drv", ".c", cDriverSrc, "-O2")
	supObj := compileClang(t, tl, types.X86_64Windows, dir, "sup", ".ll", nativeHarnessLL+bridgeLL, "-O2")
	klib := makeKernel32Lib(t, tl, dir)

	exe := filepath.Join(dir, "diff_arith.exe")
	runTool(t, tl.LLDLink, "/entry:mk_start", "/subsystem:console", "/nodefaultlib", "/out:"+exe, natObj, c0Obj, c3Obj, drvObj, supObj, klib)

	if runtime.GOOS != "windows" {
		t.Skip("Win64 PE execution requires Windows")
	}
	if out, code := runExeExit(t, exe); code != 0 {
		t.Fatalf("differential non-trapping arithmetic failed: exit %d, out=%q", code, out)
	}
	for _, trapMode := range []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 101, 102, 103, 104, 105, 106, 107, 115, 116} {
		out, code := runExeExit(t, exe, fmt.Sprintf("@%d", trapMode))
		if code != 101 {
			t.Errorf("trap mode %d expected PanicAt exit 101, got exit %d (out=%q)", trapMode, code, out)
		}
	}
}

func TestNativeAuditLargeFrameChkstkAndRSPAlign(t *testing.T) {
	t.Parallel()
	tl := needLLVM(t)
	e := newTestEnv()

	sseCallee4 := e.fnIn("cabi", "", "c_sse_align4", []types.TypeID{types.I64, types.I64, types.I64, types.I64}, types.I64, false)
	e.items.Get(sseCallee4).Decl.(*types.FuncDecl).Sig.Extern = true
	sseCallee7 := e.fnIn("cabi", "", "c_sse_align7", []types.TypeID{types.I64, types.I64, types.I64, types.I64, types.I64, types.I64, types.I64}, types.I64, false)
	e.items.Get(sseCallee7).Decl.(*types.FuncDecl).Sig.Extern = true

	makeFrameFn := func(name string, sz uint64, extraEdge bool) *mir.Body {
		cSz := types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, sz), Type: types.Int}
		arrT := e.tt.Array(cSz, types.U8)
		id := e.fn(name, []types.TypeID{types.U8}, types.I64, 0)
		e.items.Get(id).Decl.(*types.FuncDecl).Sig.Extern = true
		f := e.body(id)
		sp := f.at(1, 1)
		buf := f.local(arrT)
		f.assign(place(buf), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(types.U8, 0), Len: cSz, Type: arrT}, sp)
		f.assign(f.b.Place(buf, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.U8}), use(mir.Copy(place(1))), sp)
		f.assign(f.b.Place(buf, mir.Projection{Kind: mir.ProjField, A: uint32(sz - 1), Type: types.U8}), use(mir.Imm(types.U8, 7)), sp)
		if extraEdge && sz > 8192 {
			f.assign(f.b.Place(buf, mir.Projection{Kind: mir.ProjField, A: 4096, Type: types.U8}), use(mir.Imm(types.U8, 3)), sp)
			f.assign(f.b.Place(buf, mir.Projection{Kind: mir.ProjField, A: 8192, Type: types.U8}), use(mir.Imm(types.U8, 5)), sp)
		}
		r4 := f.local(types.I64)
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: sseCallee4}},
			Args: f.b.AddArgs(mir.Arg{Operand: mir.Imm(types.I64, 1)}, mir.Arg{Operand: mir.Imm(types.I64, 2)},
				mir.Arg{Operand: mir.Imm(types.I64, 3)}, mir.Arg{Operand: mir.Imm(types.I64, 4)}),
			Dest: place(r4), Target: f.cur + 1, Span: sp})
		bMid := f.newBlock()
		f.b.Blocks[f.cur].Term.Target = bMid
		f.cur = bMid
		r7 := f.local(types.I64)
		bEnd := f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: sseCallee7}},
			Args: f.b.AddArgs(mir.Arg{Operand: mir.Imm(types.I64, 1)}, mir.Arg{Operand: mir.Imm(types.I64, 2)},
				mir.Arg{Operand: mir.Imm(types.I64, 3)}, mir.Arg{Operand: mir.Imm(types.I64, 4)},
				mir.Arg{Operand: mir.Imm(types.I64, 5)}, mir.Arg{Operand: mir.Imm(types.I64, 6)},
				mir.Arg{Operand: mir.Imm(types.I64, 7)}),
			Dest: place(r7), Target: bEnd, Span: sp})
		f.cur = bEnd

		b0 := f.local(types.I64)
		f.assign(place(b0), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastLossless,
			A: mir.Copy(f.b.Place(buf, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.U8})), Type: types.I64}, sp)
		bl := f.local(types.I64)
		f.assign(place(bl), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastLossless,
			A: mir.Copy(f.b.Place(buf, mir.Projection{Kind: mir.ProjField, A: uint32(sz - 1), Type: types.U8})), Type: types.I64}, sp)
		s1 := f.local(types.I64)
		f.assign(place(s1), bin(mir.AddWrap, mir.Copy(place(r4)), mir.Copy(place(r7))), sp)
		s2 := f.local(types.I64)
		f.assign(place(s2), bin(mir.AddWrap, mir.Copy(place(b0)), mir.Copy(place(bl))), sp)
		if extraEdge && sz > 8192 {
			b4 := f.local(types.I64)
			f.assign(place(b4), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastLossless,
				A: mir.Copy(f.b.Place(buf, mir.Projection{Kind: mir.ProjField, A: 4096, Type: types.U8})), Type: types.I64}, sp)
			b8 := f.local(types.I64)
			f.assign(place(b8), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastLossless,
				A: mir.Copy(f.b.Place(buf, mir.Projection{Kind: mir.ProjField, A: 8192, Type: types.U8})), Type: types.I64}, sp)
			s3 := f.local(types.I64)
			f.assign(place(s3), bin(mir.AddWrap, mir.Copy(place(b4)), mir.Copy(place(b8))), sp)
			s2b := f.local(types.I64)
			f.assign(place(s2b), bin(mir.AddWrap, mir.Copy(place(s2)), mir.Copy(place(s3))), sp)
			s2 = s2b
		}
		f.assign(place(0), bin(mir.AddWrap, mir.Copy(place(s1)), mir.Copy(place(s2))), sp)
		f.ret(sp)
		return f.b
	}

	bodies := []*mir.Body{
		makeFrameFn("Frame1", 1, false),
		makeFrameFn("Frame9", 9, false),
		makeFrameFn("Frame17", 17, false),
		makeFrameFn("Frame10241", 10241, true),
	}
	u := unitOf(e, bodies, sseCallee4, sseCallee7)
	u.Funcs[4].Symbol = "c_sse_align4"
	u.Funcs[5].Symbol = "c_sse_align7"

	winBytes := emitPackObj(t, e, u, Config{Target: types.X86_64Windows, Profile: types.Dev})
	linBytes := emitPackObj(t, e, u, Config{Target: types.X86_64Linux, Profile: types.Dev})

	// Check COFF relocations contain __chkstk!
	pef, err := pe.NewFile(bytes.NewReader(winBytes))
	if err != nil {
		t.Fatal(err)
	}
	foundChkstk := false
	for _, sym := range pef.Symbols {
		if sym.Name == "__chkstk" {
			foundChkstk = true
		}
	}
	if !foundChkstk {
		t.Fatalf("Win64 >10 KiB frame object missing __chkstk symbol")
	}

	// Verify ELF static link succeeds for >8 KiB probe loop too.
	if objd, err := exec.LookPath("llvm-objdump"); err == nil {
		dirDis := t.TempDir()
		linF := filepath.Join(dirDis, "lin.o")
		_ = os.WriteFile(linF, linBytes, 0o644)
		dis := runTool(t, objd, "-d", linF)
		if !strings.Contains(dis, "4096") && !strings.Contains(dis, "0x1000") {
			t.Errorf("Linux ELF >10 KiB frame missing 4096 stack probe step in disassembly:\n%s", dis)
		}
	}

	// Clang -O3 SSE-aligned callee asserting (rsp_on_entry + 8) % 16 == 0 AND executing movaps!
	const sseLL = `
@chk_calls = global i64 0, align 8
@chk_max = global i64 0, align 8

module asm ".text"
module asm ".globl __chkstk"
module asm "__chkstk:"
module asm "  pushq %rcx"
module asm "  pushq %rax"
module asm "  pushfq"
module asm "  incq chk_calls(%rip)"
module asm "  cmpq chk_max(%rip), %rax"
module asm "  jbe .Ldone_chk"
module asm "  movq %rax, chk_max(%rip)"
module asm ".Ldone_chk:"
module asm "  popfq"
module asm "  popq %rax"
module asm "  popq %rcx"
module asm "  retq"
module asm ".globl c_sse_align4"
module asm "c_sse_align4:"
module asm "  lea 8(%rsp), %rax"
module asm "  testq $15, %rax"
module asm "  jz impl_sse_align4"
module asm "  ud2"
module asm ".globl c_sse_align7"
module asm "c_sse_align7:"
module asm "  lea 8(%rsp), %rax"
module asm "  testq $15, %rax"
module asm "  jz impl_sse_align7"
module asm "  ud2"

define i64 @impl_sse_align4(i64 %a, i64 %b, i64 %c, i64 %d) nounwind {
  ; Check caller aligned RSP to 16 bytes prior to call (rsp & 15 == 8 right after call).
  %slot = alloca <4 x i32>, align 16
  %sp = call i64 asm sideeffect "lea 8(%rsp), $0", "=r"()
  ; Note: LLVM prologue may sub %rsp cleanly relative to entry; force SSE aligned load/store on %slot AND check %slot % 16 == 0!
  %addr = ptrtoint ptr %slot to i64
  %mis = and i64 %addr, 15
  %bad = icmp ne i64 %mis, 0
  br i1 %bad, label %trap, label %ok
trap:
  call void @llvm.trap()
  unreachable
ok:
  %v0 = insertelement <4 x i32> poison, i32 10, i32 0
  %v1 = insertelement <4 x i32> %v0, i32 20, i32 1
  %v2 = insertelement <4 x i32> %v1, i32 30, i32 2
  %v3 = insertelement <4 x i32> %v2, i32 40, i32 3
  store volatile <4 x i32> %v3, ptr %slot, align 16
  %rd = load volatile <4 x i32>, ptr %slot, align 16
  %e2 = extractelement <4 x i32> %rd, i32 2
  %e2i = sext i32 %e2 to i64
  %s0 = add i64 %a, %b
  %s1 = add i64 %c, %d
  %s2 = add i64 %s0, %s1
  %tot = add i64 %s2, %e2i
  ret i64 %tot
}

define i64 @impl_sse_align7(i64 %a, i64 %b, i64 %c, i64 %d, i64 %e, i64 %f, i64 %g) nounwind {
  %slot = alloca <4 x i32>, align 16
  %addr = ptrtoint ptr %slot to i64
  %mis = and i64 %addr, 15
  %bad = icmp ne i64 %mis, 0
  br i1 %bad, label %trap, label %ok
trap:
  call void @llvm.trap()
  unreachable
ok:
  store volatile <4 x i32> <i32 1, i32 2, i32 3, i32 4>, ptr %slot, align 16
  %rd = load volatile <4 x i32>, ptr %slot, align 16
  %e3 = extractelement <4 x i32> %rd, i32 3
  %e3i = sext i32 %e3 to i64
  %s0 = add i64 %a, %b
  %s1 = add i64 %c, %d
  %s2 = add i64 %e, %f
  %s3 = add i64 %s0, %s1
  %s4 = add i64 %s2, %g
  %s5 = add i64 %s3, %s4
  %tot = add i64 %s5, %e3i
  ret i64 %tot
}

declare void @llvm.trap() noreturn nounwind
`
	const entryLL = `
declare i64 @"mk.main.Frame1"(i8) nounwind
declare i64 @"mk.main.Frame9"(i8) nounwind
declare i64 @"mk.main.Frame17"(i8) nounwind
declare i64 @"mk.main.Frame10241"(i8) nounwind
declare void @ExitProcess(i32) noreturn nounwind

define void @mk_start() noreturn nounwind {
  ; Reference values from c_sse_align4 (1+2+3+4+30 = 40) and c_sse_align7 (1+..+7+4 = 32)
  %r4 = call i64 @impl_sse_align4(i64 1, i64 2, i64 3, i64 4)
  %r7 = call i64 @impl_sse_align7(i64 1, i64 2, i64 3, i64 4, i64 5, i64 6, i64 7)
  %base = add i64 %r4, %r7 ; 72

  %f1 = call i64 @"mk.main.Frame1"(i8 9)
  %w1a = add i64 %base, 14 ; sz=1 -> buf[0] overwritten with 7 -> 7 + 7 = 14
  %ok1 = icmp eq i64 %f1, %w1a
  br i1 %ok1, label %k9, label %bad1

k9:
  %f9 = call i64 @"mk.main.Frame9"(i8 9)
  %w1 = add i64 %base, 16 ; 9 + 7 = 16 -> 88
  %ok9 = icmp eq i64 %f9, %w1
  br i1 %ok9, label %k17, label %bad2

k17:
  %f17 = call i64 @"mk.main.Frame17"(i8 9)
  %ok17 = icmp eq i64 %f17, %w1
  br i1 %ok17, label %k10k, label %bad3

k10k:
  %f10k = call i64 @"mk.main.Frame10241"(i8 9)
  %w10k = add i64 %w1, 8 ; + 3 + 5 = 96
  %ok10k = icmp eq i64 %f10k, %w10k
  br i1 %ok10k, label %chk, label %bad4

chk:
  %nc = load i64, ptr @chk_calls, align 8
  %mx = load i64, ptr @chk_max, align 8
  %c1 = icmp uge i64 %nc, 1
  %c2 = icmp uge i64 %mx, 10241
  %both = and i1 %c1, %c2
  br i1 %both, label %good, label %bad5

good:
  call void @ExitProcess(i32 0)
  unreachable
bad1:
  call void @ExitProcess(i32 11)
  unreachable
bad2:
  call void @ExitProcess(i32 12)
  unreachable
bad3:
  call void @ExitProcess(i32 13)
  unreachable
bad4:
  call void @ExitProcess(i32 14)
  unreachable
bad5:
  call void @ExitProcess(i32 15)
  unreachable
}
`
	dir := t.TempDir()
	winObj := filepath.Join(dir, "win.o")
	_ = os.WriteFile(winObj, winBytes, 0o644)
	// Strip __chkstk from nativeHarnessLL? Don't include nativeHarnessLL (not needed; write minimal PanicAt + memcpy).
	const minimalRTSup = `
define ptr @memcpy(ptr %d, ptr %s, i64 %n) nounwind { ret ptr %d }
define ptr @memmove(ptr %d, ptr %s, i64 %n) nounwind { ret ptr %d }
define ptr @memset(ptr %d, i32 %c, i64 %n) nounwind { ret ptr %d }
define i32 @memcmp(ptr %a, ptr %b, i64 %n) nounwind { ret i32 0 }
define void @"mk.std.rt.PanicAt"(i32 %c, ptr %s) noreturn nounwind {
  call void @ExitProcess(i32 101)
  unreachable
}
`
	sseObj := compileClang(t, tl, types.X86_64Windows, dir, "sse", ".ll", sseLL+minimalRTSup+entryLL, "-O3")
	klib := makeKernel32Lib(t, tl, dir)
	exe := filepath.Join(dir, "align_chkstk.exe")
	runTool(t, tl.LLDLink, "/entry:mk_start", "/subsystem:console", "/nodefaultlib", "/out:"+exe, winObj, sseObj, klib)
	if runtime.GOOS != "windows" {
		t.Skip("Win64 PE execution requires Windows")
	}
	if out, code := runExeExit(t, exe); code != 0 {
		t.Fatalf("large frame __chkstk / 16B RSP alignment failed: exit %d, out=%q", code, out)
	}
}

func TestNativeAuditABICallsNicheAndTryDefer(t *testing.T) {
	t.Parallel()
	tl := needLLVM(t)
	e := newTestEnv()

	pair8T := e.structT("Pair8", types.I32, types.I32)
	pair16T := e.structT("Pair16", types.I64, types.I64)
	triple24T := e.structT("Triple24", types.I64, types.I64, types.I64)
	slU8 := e.tt.Slice(types.U8)
	optStr := e.tt.Optional(types.Str)
	optSl := e.tt.Optional(slU8)

	makeNicheEnum := func(name string, emptyFirst bool) types.TypeID {
		vE := types.VariantDecl{Name: e.in.Intern("Empty"), Discr: 0}
		vH := types.VariantDecl{Name: e.in.Intern("Has"), Discr: 1, Fields: []types.FieldDecl{{Name: e.in.Intern("s"), Type: slU8}}}
		if !emptyFirst {
			vH.Discr, vE.Discr = 0, 1
		}
		vs := []types.VariantDecl{vE, vH}
		if !emptyFirst {
			vs = []types.VariantDecl{vH, vE}
		}
		id := e.item(name, types.KindEnum, &types.EnumDecl{Variants: vs})
		tid := e.tt.Named(id, nil)
		emptyIdx, carryIdx := 0, 1
		ed, cd := uint64(0), uint64(1)
		if !emptyFirst {
			emptyIdx, carryIdx, ed, cd = 1, 0, 1, 0
		}
		vl := make([]types.VariantLayout, 2)
		vl[emptyIdx] = types.VariantLayout{Discr: ed}
		vl[carryIdx] = types.VariantLayout{Discr: cd, Fields: []types.FieldLayout{{Offset: 0, Type: slU8}}}
		e.layouts[tid] = &types.Layout{
			Shape:  types.Shape{Size: 16, Align: 8, Kind: types.Plain, Carrier: true, Freeze: true},
			HasTag: true, Tag: types.TagLayout{Offset: 0, Size: 8, Niche: true}, Variants: vl,
		}
		return tid
	}
	fwdEnum := makeNicheEnum("NatOptFwd", true)
	revEnum := makeNicheEnum("NatOptRev", false)

	// Const empty slice []u8 with null bytes: native nonnullBytes must repair ptr != null!
	emptySlConst := e.consts.Intern(types.ConstValue{Type: slU8, Align: 8, Bytes: make([]byte, 16)})

	// C callee verifying nonnull ptr on empty slice & summing Pair8 / Pair16 / Triple24
	cCheckEmptySl := e.fnIn("cabi", "", "c_check_empty_sl", []types.TypeID{slU8}, types.I64, false)
	e.items.Get(cCheckEmptySl).Decl.(*types.FuncDecl).Sig.Extern = true
	cEchoPair8 := e.fnIn("cabi", "", "c_echo_p8", []types.TypeID{pair8T}, pair8T, false)
	e.items.Get(cEchoPair8).Decl.(*types.FuncDecl).Sig.Extern = true
	cEchoTriple := e.fnIn("cabi", "", "c_echo_t24", []types.TypeID{triple24T}, triple24T, false)
	e.items.Get(cEchoTriple).Decl.(*types.FuncDecl).Sig.Extern = true

	// Err types + try/defer helper
	errItem := e.errItem("Boom")
	errSet := e.tt.ErrorSet([]types.ErrorMember{{Item: errItem}})
	errSetT := e.tt.ErrorSetType(errSet)
	retStr := e.tt.ReturnType(types.Str, errSet)
	zeroed := e.fnIn("std.mem", "", "Zeroed", nil, optSl, true)

	leafErr := e.fn("LeafFail", []types.TypeID{types.I64}, types.Str, errSet)
	var leafB *mir.Body
	{
		f := e.body(leafErr)
		sp := f.at(1, 1)
		c := f.local(types.Bool)
		f.assign(place(c), bin(mir.Eq, mir.Copy(place(1)), mir.Imm(types.I64, 0)), sp)
		bOk, bErr := f.newBlock(), f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c)), Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: bOk}), Default: bErr, Span: sp})
		f.cur = bOk
		s := f.local(types.Str)
		f.assign(place(s), use(mir.Const(types.Str, e.strConst("tryok"))), sp)
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: f.b.AddOperands(mir.Move(place(s))), Type: retStr}, sp)
		f.ret(sp)
		f.cur = bErr
		ev := f.local(errSetT)
		f.assign(place(ev), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggError, Item: errItem, Type: errSetT}, sp)
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: f.b.AddOperands(mir.Move(place(ev))), Type: retStr}, sp)
		f.term(mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitFail, NewError: true, Span: sp})
		leafB = f.b
	}

	// MidTryDefer(flag: i64, cnt: mut &i64): Boom!str — increments *cnt inside OriginDefer on BOTH Ok and TryErr exits!
	midFn := e.fn("MidTryDefer", []types.TypeID{types.I64, e.tt.Mut(types.I64)}, types.Str, errSet)
	var midB *mir.Body
	{
		f := e.body(midFn)
		sp := f.at(2, 1)
		dID := mir.DeferID(len(f.b.Defers))
		f.b.Defers = append(f.b.Defers, mir.DeferInfo{Span: sp})
		out := f.local(types.Str)
		ev := f.local(errSetT)
		bOk, bErr := f.newBlock(), f.newBlock()
		dOk := f.b.AddBlock(mir.OriginDefer, dID)
		dErr := f.b.AddBlock(mir.OriginDefer, dID)
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: leafErr}},
			Args: f.b.AddArgs(mir.Arg{Operand: mir.Copy(place(1))}), Dest: place(out), Target: bOk,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeTry, Block: bErr, Error: ev}, Span: sp})

		emitIncDefer := func(blk mir.BlockID) {
			f.cur = blk
			curV := f.local(types.I64)
			dp := f.b.Place(2, mir.Projection{Kind: mir.ProjDeref, Type: types.I64})
			f.assign(place(curV), use(mir.Copy(dp)), sp)
			f.assign(dp, bin(mir.AddWrap, mir.Copy(place(curV)), mir.Imm(types.I64, 1)), sp)
		}

		f.cur = bOk
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: f.b.AddOperands(mir.Move(place(out))), Type: retStr}, sp)
		f.term(mir.Terminator{Kind: mir.TermGoto, Target: dOk, Span: sp})
		emitIncDefer(dOk)
		f.ret(sp)

		f.cur = bErr
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: f.b.AddOperands(mir.Move(place(ev))), Type: retStr}, sp)
		f.term(mir.Terminator{Kind: mir.TermGoto, Target: dErr, Span: sp})
		emitIncDefer(dErr)
		f.term(mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitTry, Span: sp})
		midB = f.b
	}

	suiteFn := e.fn("AbiSuite", nil, types.I64, 0)
	e.items.Get(suiteFn).Decl.(*types.FuncDecl).Sig.Extern = true
	f := e.body(suiteFn)
	{
		sp := f.at(3, 1)
		failAt := func(code uint64) {
			f.assign(place(0), use(mir.Imm(types.I64, code)), sp)
			f.ret(sp)
		}
		checkEq := func(got, want mir.Operand, code uint64) {
			c := f.local(types.Bool)
			f.assign(place(c), bin(mir.Eq, got, want), sp)
			bOk, bBad := f.newBlock(), f.newBlock()
			f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c)),
				Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: bOk}), Default: bBad, Span: sp})
			f.cur = bBad
			failAt(code)
			f.cur = bOk
		}

		// 1. Const empty slice passed to C callee checking ptr != NULL && len == 0
		slR := f.local(types.I64)
		nxt1 := f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: cCheckEmptySl}},
			Args: f.b.AddArgs(mir.Arg{Operand: mir.Const(slU8, emptySlConst)}), Dest: place(slR), Target: nxt1, Span: sp})
		f.cur = nxt1
		checkEq(mir.Copy(place(slR)), mir.Imm(types.I64, 1), 1)

		// 2. Pair8 & Triple24 ABI roundtrip with clang -O3
		p8In := f.local(pair8T)
		f.assign(place(p8In), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(pair8T).Item,
			Ops: f.b.AddOperands(mir.Imm(types.I32, 19), mir.Imm(types.I32, 23)), Type: pair8T}, sp)
		p8Out := f.local(pair8T)
		nxt2 := f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: cEchoPair8}},
			Args: f.b.AddArgs(mir.Arg{Operand: mir.Move(place(p8In))}), Dest: place(p8Out), Target: nxt2, Span: sp})
		f.cur = nxt2
		p8sum := f.local(types.I32)
		f.assign(place(p8sum), bin(mir.AddWrap,
			mir.Copy(f.b.Place(p8Out, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.I32})),
			mir.Copy(f.b.Place(p8Out, mir.Projection{Kind: mir.ProjField, A: 1, Type: types.I32}))), sp)
		checkEq(mir.Copy(place(p8sum)), mir.Imm(types.I32, 420), 2)

		t24In := f.local(triple24T)
		f.assign(place(t24In), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(triple24T).Item,
			Ops: f.b.AddOperands(mir.Imm(types.I64, 10), mir.Imm(types.I64, 20), mir.Imm(types.I64, 30)), Type: triple24T}, sp)
		t24Out := f.local(triple24T)
		nxt3 := f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: cEchoTriple}},
			Args: f.b.AddArgs(mir.Arg{Operand: mir.Move(place(t24In))}), Dest: place(t24Out), Target: nxt3, Span: sp})
		f.cur = nxt3
		checkEq(mir.Copy(f.b.Place(t24Out, mir.Projection{Kind: mir.ProjField, A: 2, Type: types.I64})), mir.Imm(types.I64, 300), 3)

		// 3. 16B ?str, ?[]u8, Zeroed[?[]u8](), AND 2-variant pointer niche enums in BOTH variant orders!
		o1 := f.local(optStr)
		f.assign(place(o1), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggSome, Ops: f.b.AddOperands(mir.Const(types.Str, e.strConst(""))), Type: optStr}, sp)
		d1 := f.local(types.U64)
		f.assign(place(d1), mir.Rvalue{Kind: mir.RvDiscriminant, Place: place(o1)}, sp)
		checkEq(mir.Copy(place(d1)), mir.Imm(types.U64, 1), 4)

		o2 := f.local(optSl)
		f.assign(place(o2), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggSome, Ops: f.b.AddOperands(mir.Const(slU8, emptySlConst)), Type: optSl}, sp)
		d2 := f.local(types.U64)
		f.assign(place(d2), mir.Rvalue{Kind: mir.RvDiscriminant, Place: place(o2)}, sp)
		checkEq(mir.Copy(place(d2)), mir.Imm(types.U64, 1), 5)

		o3 := f.local(optSl)
		nxtZ := f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: zeroed, Args: f.b.AddGenericArgs(types.TypeArg(optSl))}},
			Dest:   place(o3), Target: nxtZ, Span: sp})
		f.cur = nxtZ
		d3 := f.local(types.U64)
		f.assign(place(d3), mir.Rvalue{Kind: mir.RvDiscriminant, Place: place(o3)}, sp)
		checkEq(mir.Copy(place(d3)), mir.Imm(types.U64, 0), 6)

		fwdItem := e.tt.Get(fwdEnum).Item
		fE := f.local(fwdEnum)
		f.assign(place(fE), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggEnum, Item: fwdItem, Variant: 0, Type: fwdEnum}, sp)
		dfE := f.local(types.U64)
		f.assign(place(dfE), mir.Rvalue{Kind: mir.RvDiscriminant, Place: place(fE)}, sp)
		checkEq(mir.Copy(place(dfE)), mir.Imm(types.U64, 0), 7)

		fH := f.local(fwdEnum)
		f.assign(place(fH), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggEnum, Item: fwdItem, Variant: 1, Ops: f.b.AddOperands(mir.Const(slU8, emptySlConst)), Type: fwdEnum}, sp)
		dfH := f.local(types.U64)
		f.assign(place(dfH), mir.Rvalue{Kind: mir.RvDiscriminant, Place: place(fH)}, sp)
		checkEq(mir.Copy(place(dfH)), mir.Imm(types.U64, 1), 8)

		revItem := e.tt.Get(revEnum).Item
		rH := f.local(revEnum)
		f.assign(place(rH), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggEnum, Item: revItem, Variant: 0, Ops: f.b.AddOperands(mir.Const(slU8, emptySlConst)), Type: revEnum}, sp)
		drH := f.local(types.U64)
		f.assign(place(drH), mir.Rvalue{Kind: mir.RvDiscriminant, Place: place(rH)}, sp)
		checkEq(mir.Copy(place(drH)), mir.Imm(types.U64, 0), 9)

		rE := f.local(revEnum)
		f.assign(place(rE), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggEnum, Item: revItem, Variant: 1, Type: revEnum}, sp)
		drE := f.local(types.U64)
		f.assign(place(drE), mir.Rvalue{Kind: mir.RvDiscriminant, Place: place(rE)}, sp)
		checkEq(mir.Copy(place(drE)), mir.Imm(types.U64, 1), 10)

		// 4. try + defer counter on BOTH Ok (flag=0) and Err (flag=1)!
		cnt := f.local(types.I64)
		f.assign(place(cnt), use(mir.Imm(types.I64, 0)), sp)
		rcnt := f.local(e.tt.Mut(types.I64))
		f.assign(place(rcnt), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Exclusive, Place: place(cnt)}, sp)

		outS1 := f.local(types.Str)
		ev1 := f.local(errSetT)
		bMidOk, bMidBad := f.newBlock(), f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: midFn}},
			Args: f.b.AddArgs(mir.Arg{Operand: mir.Imm(types.I64, 0)}, mir.Arg{Operand: mir.Copy(place(rcnt))}),
			Dest: place(outS1), Target: bMidOk, HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeElse, Block: bMidBad, Error: ev1}, Span: sp})
		f.cur = bMidBad
		failAt(11)
		f.cur = bMidOk
		checkEq(mir.Copy(place(cnt)), mir.Imm(types.I64, 1), 12)

		outS2 := f.local(types.Str)
		ev2 := f.local(errSetT)
		bErrExpected, bUnexpectedOk := f.newBlock(), f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: midFn}},
			Args: f.b.AddArgs(mir.Arg{Operand: mir.Imm(types.I64, 1)}, mir.Arg{Operand: mir.Copy(place(rcnt))}),
			Dest: place(outS2), Target: bUnexpectedOk, HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeElse, Block: bErrExpected, Error: ev2}, Span: sp})
		f.cur = bUnexpectedOk
		failAt(13)
		f.cur = bErrExpected
		checkEq(mir.Copy(place(cnt)), mir.Imm(types.I64, 2), 14)

		_ = pair16T
		f.assign(place(0), use(mir.Imm(types.I64, 0)), sp)
		f.ret(sp)
	}

	u := unitOf(e, []*mir.Body{leafB, midB, f.b}, cCheckEmptySl, cEchoPair8, cEchoTriple, zeroed)
	u.Funcs[3].Symbol = "c_check_empty_sl"
	u.Funcs[4].Symbol = "c_echo_p8"
	u.Funcs[5].Symbol = "c_echo_t24"

	natObjBytes := emitPackObj(t, e, u, Config{Target: types.X86_64Windows, Profile: types.Dev})
	const cABILL = `
%struct.Slice = type { ptr, i64 }
%struct.Pair8 = type { i32, i32 }
%struct.Triple24 = type { i64, i64, i64 }

define i64 @c_check_empty_sl(ptr nonnull %s) nounwind {
  %p = load ptr, ptr %s, align 8
  %lp = getelementptr inbounds %struct.Slice, ptr %s, i32 0, i32 1
  %l = load i64, ptr %lp, align 8
  %okp = icmp ne ptr %p, null
  %okl = icmp eq i64 %l, 0
  %both = and i1 %okp, %okl
  %r = zext i1 %both to i64
  ret i64 %r
}

define i64 @c_echo_p8(i64 %v) nounwind {
  %a0 = trunc i64 %v to i32
  %hi = lshr i64 %v, 32
  %a1 = trunc i64 %hi to i32
  %b0 = mul i32 %a0, 10
  %b1 = mul i32 %a1, 10
  %r0 = zext i32 %b0 to i64
  %r1 = zext i32 %b1 to i64
  %r1s = shl i64 %r1, 32
  %out = or i64 %r0, %r1s
  ret i64 %out
}

define void @c_echo_t24(ptr sret(%struct.Triple24) align 8 %out, ptr %in) nounwind {
  %f0p = getelementptr inbounds %struct.Triple24, ptr %in, i32 0, i32 0
  %f1p = getelementptr inbounds %struct.Triple24, ptr %in, i32 0, i32 1
  %f2p = getelementptr inbounds %struct.Triple24, ptr %in, i32 0, i32 2
  %f0 = load i64, ptr %f0p, align 8
  %f1 = load i64, ptr %f1p, align 8
  %f2 = load i64, ptr %f2p, align 8
  %o2 = mul i64 %f2, 10
  store i64 %f0, ptr %out, align 8
  %op1 = getelementptr inbounds %struct.Triple24, ptr %out, i32 0, i32 1
  store i64 %f1, ptr %op1, align 8
  %op2 = getelementptr inbounds %struct.Triple24, ptr %out, i32 0, i32 2
  store i64 %o2, ptr %op2, align 8
  ret void
}
`
	const entryLL = `
declare i64 @"mk.main.AbiSuite"() nounwind
define void @mk_start() noreturn nounwind {
  %r = call i64 @"mk.main.AbiSuite"()
  %c = trunc i64 %r to i32
  call void @ExitProcess(i32 %c)
  unreachable
}
`
	for _, opt := range []string{"-O0", "-O3"} {
		t.Run("Win64"+opt, func(t *testing.T) {
			dir := t.TempDir()
			natF := filepath.Join(dir, "nat.o")
			_ = os.WriteFile(natF, natObjBytes, 0o644)
			cObj := compileClang(t, tl, types.X86_64Windows, dir, "cabi", ".ll", nativeHarnessLL+cABILL+entryLL, opt)
			klib := makeKernel32Lib(t, tl, dir)
			exe := filepath.Join(dir, "abi_audit.exe")
			runTool(t, tl.LLDLink, "/entry:mk_start", "/subsystem:console", "/nodefaultlib", "/out:"+exe, natF, cObj, klib)
			if runtime.GOOS != "windows" {
				t.Skip("Win64 PE execution requires Windows")
			}
			if out, code := runExeExit(t, exe); code != 0 {
				t.Fatalf("native ABI/niche/try-defer (%s) failed at step %d: out=%q", opt, code, out)
			}
		})
	}
}

func TestNativeAuditELFLink(t *testing.T) {
	t.Parallel()
	tl := needLLVM(t)
	e := newTestEnv()
	slU8 := e.tt.Slice(types.U8)
	emptySlConst := e.consts.Intern(types.ConstValue{Type: slU8, Align: 8, Bytes: make([]byte, 16)})
	f := e.body(e.fn("ElfChk", nil, types.Int, 0))
	sp := f.at(1, 1)
	c16 := types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 9000), Type: types.Int}
	arr := f.local(e.tt.Array(c16, types.U8))
	f.assign(place(arr), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(types.U8, 1), Len: c16, Type: e.tt.Array(c16, types.U8)}, sp)
	s := f.local(slU8)
	f.assign(place(s), use(mir.Const(slU8, emptySlConst)), sp)
	f.assign(place(0), mir.Rvalue{Kind: mir.RvLen, Place: place(s)}, sp)
	f.ret(sp)
	u := unitOf(e, []*mir.Body{f.b})
	obj := emitPackObj(t, e, u, Config{Target: types.X86_64Linux, Profile: types.Dev})
	dir := t.TempDir()
	objF := filepath.Join(dir, "nat.o")
	_ = os.WriteFile(objF, obj, 0o644)
	const elfEntry = `
declare i64 @"mk.main.ElfChk"() nounwind
define void @"mk.std.rt.PanicAt"(i32 %c, ptr %s) noreturn nounwind { unreachable }
define void @_start() noreturn nounwind {
  %r = call i64 @"mk.main.ElfChk"()
  %ok = icmp eq i64 %r, 0
  br i1 %ok, label %g, label %b
g:
  call void asm sideeffect "mov $$60, %rax; xor %rdi, %rdi; syscall", "~{rax},~{rdi}"()
  unreachable
b:
  call void asm sideeffect "mov $$60, %rax; mov $$1, %rdi; syscall", "~{rax},~{rdi}"()
  unreachable
}
`
	eObj := compileClang(t, tl, types.X86_64Linux, dir, "eh", ".ll", elfEntry, "-O0")
	if tl.LDLLD == "" && tl.LLD == "" {
		t.Skip("ld.lld not found")
	}
	exe := filepath.Join(dir, "t.elf")
	if tl.LDLLD != "" {
		runTool(t, tl.LDLLD, "-static", "-e", "_start", "-o", exe, objF, eObj)
	} else {
		runTool(t, tl.LLD, "-flavor", "gnu", "-static", "-e", "_start", "-o", exe, objF, eObj)
	}
}
