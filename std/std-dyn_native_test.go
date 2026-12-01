// Why: gen dyn.Of's output dispatches through a type key, which must reach
// the right implementation and stop a forged mix.
// What: TestSTDDYN_KernelRuns and TestSTDDYN_ForgedMixPanics.
// How: built and run natively, dev and release, with the real type key
// std.dyn.erased.Key[T], which codegen and the evaluator fold.

package std

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// dynBuild builds src as main.mk over a copy of std and its own cache, and
// returns the executable, mk's output and its status.
func dynBuild(t *testing.T, src string, flags ...string) (string, string, int) {
	t.Helper()
	r := newDynRoot(t, nil)
	r.write(t, "main.mk", src)
	exe := filepath.Join(r.dir, "main")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	args := append([]string{"build"}, flags...)
	out, status := r.mk(t, append(args, "-o", exe, "main.mk")...)
	if status != 0 && strings.Contains(out, "no usable LLVM") {
		t.Skipf("needs the LLVM toolchain: %s", out)
	}
	return exe, out, status
}

// dynRun builds and runs src and checks the run's exit code and stdout, and
// that stderr holds stderrHas.
func dynRun(t *testing.T, src string, code int, stdout, stderrHas string, flags ...string) {
	t.Helper()
	exe, out, status := dynBuild(t, src, flags...)
	if status != 0 {
		t.Fatalf("mk build: exit %d\n%s", status, out)
	}
	r := runNative(t, exe, "")
	wantRun(t, r, code, stdout)
	if !strings.Contains(r.stderr, stderrHas) {
		t.Errorf("stderr lacks %q:\n%s", stderrHas, r.stderr)
	}
}

// kernelMain runs the hosted kernel (kernelHosted): Boot's two writes and
// its refused syscall through Kernel's DeviceDyn, two implementations
// through one array, and a DeviceDyn passed as T: Device. The Uart's bytes
// are summed, so the output shows every write reached it in order.
const kernelMain = `
Fan(u: mut Uart, z: mut Null): int {
    var ds := [DeviceDyn.Of(u), DeviceDyn.Of(z)]
    var total := 0
    for d in mut ds {
        total += d.Write("ab".AsBytes())
    }
    return total
}

Drive[T: Device](d: mut T): int {
    return d.Write("x".AsBytes())
}

Twice(u: mut Uart): int {
    var d := DeviceDyn.Of(u)
    return Drive(mut d)
}

export Main(sys: &System): WriteError!void {
    var out := sys.Stdout()
    var u := Uart(buf: [0; 64], n: 0)
    var z := Null(dropped: 0)
    boot := Boot(mut u)
    fan := Fan(mut u, mut z)
    twice := Twice(mut u)
    n := u.n
    dropped := z.dropped
    var sum := 0
    var mix := 0
    for i in 0..n {
        b := Cast[int](u.buf[i])
        sum += b
        mix = (mix * 31 + b) % 1000000007
    }
    try Print(mut out, "{boot} {fan} {twice} {n} {dropped} {sum} {mix}\n", (boot, fan, twice, n, dropped, sum, mix))
}
`

// kernelWant is kernelMain's line: Boot 5 + 7 bytes and 2 writes; Fan 2
// (the Null returns 0) with 2 dropped; Twice 1; 15 bytes of
// "hello kernelabx".
func kernelWant() string {
	text := "hello kernelabx"
	sum, mix := 0, 0
	for i := 0; i < len(text); i++ {
		sum += int(text[i])
		mix = (mix*31 + int(text[i])) % 1000000007
	}
	return "14 2 1 15 2 " + itoaDyn(sum) + " " + itoaDyn(mix) + "\n"
}

func itoaDyn(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// TestSTDDYN_KernelRuns: the hosted kernel of doc/examples.md runs and every
// call reaches the object it was boxed from, dev and release.
func TestSTDDYN_KernelRuns(t *testing.T) {
	t.Parallel()
	for _, flags := range [][]string{nil, {"--release"}} {
		name := "dev"
		if flags != nil {
			name = "release"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dynRun(t, kernelHosted+kernelMain, 0, kernelWant(), "", flags...)
		})
	}
}

// TestSTDDYN_ForgedMixPanics: handwritten code in the user's module may
// build a DeviceDyn by struct literal (generated code has the user's
// privileges), here pairing a Null's Ref with a Uart's table. The
// call does not reach the Null as a Uart: Ref.Mut finds the key of another
// type and panics with code 8 (exit 101), in dev and in release, where
// Ref.Mut is inlined into the adapter and keeps the key test.
func TestSTDDYN_ForgedMixPanics(t *testing.T) {
	t.Parallel()
	src := kernelDevice + "\n" + uartDecl + `
Forge(u: mut Uart, z: mut Null): int {
    a := DeviceDyn.Of(u)
    var bad := DeviceDyn(obj: dyn.Ref.Of(z), table: a.table)
    return bad.Write("boom".AsBytes())
}

export Main(sys: &System): WriteError!void {
    var out := sys.Stdout()
    var u := Uart(buf: [0; 64], n: 0)
    var z := Null(dropped: 0)
    try out.Str("start\n")
    k := Forge(mut u, mut z)
    try Print(mut out, "unreachable {k}\n", (k: k))
}
`
	for _, flags := range [][]string{nil, {"--release"}} {
		name := "dev"
		if flags != nil {
			name = "release"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dynRun(t, src, 101, "start\n", "dyn: an erased object recovered as a type it was not made from", flags...)
		})
	}
}

// TestSTDDYN_SharedRuns: gen dyn.OfShared dispatches &self methods across
// multiple implementations (including zero-size types and carrier/fallible
// results), copies plain-view handles while concurrent reads of the backing
// values continue, passes through T: I generics, and runs at compile time.
func TestSTDDYN_SharedRuns(t *testing.T) {
	t.Parallel()
	src := `import std.dyn

error BadKey

interface Source {
    Get(&self, k: int): BadKey!int
    Tag(&self): str
}

struct Pair {
    k: int
    v: int
}

impl Source for Pair {
    Get(&self, k: int): BadKey!int {
        if k != self.k {
            fail BadKey
        }
        return self.v
    }
    Tag(&self): str {
        return "pair"
    }
}

struct Empty {
}

impl Source for Empty {
    Get(&self, k: int): BadKey!int {
        return k + 100
    }
    Tag(&self): str {
        return "empty"
    }
}

gen dyn.OfShared(Source)

ReadAny[T: Source](s: &T, k: int): int {
    return s.Get(k) else { -1 }
}

SumTags(xs: []SourceDynShared): int {
    var total := 0
    for s in xs {
        total += s.Tag().Len()
    }
    return total
}

EvalCheck(): int {
    p := Pair(k: 3, v: 42)
    e := Empty()
    s1 := SourceDynShared.Of(&p)
    s2 := s1
    s3 := SourceDynShared.Of(&e)
    r := dyn.SharedRef.Of(&p)
    var ok := 0
    if r.Is[Pair]() && !r.Is[Empty]() {
        ok = r.Get[Pair]().v
    }
    arr := [s1, s2, s3]
    return ReadAny(&s2, 3) + ReadAny(&s2, 4) + ReadAny(&s3, 5) + SumTags(arr[..]) + ok
}

const EvalVal = EvalCheck()

export Main(sys: &System): WriteError!void {
    var out := sys.Stdout()
    p := Pair(k: 3, v: 42)
    e := Empty()
    s1 := SourceDynShared.Of(&p)
    s2 := s1
    s3 := SourceDynShared.Of(&e)
    r := dyn.SharedRef.Of(&p)
    nat := EvalCheck()
    ev := EvalVal
    is_p := s1.obj.Is[Pair]()
    is_e := r.Is[Empty]()
    side := p.v
    arr := [s1, s2, s3]
    tags := SumTags(arr[..])
    try Print(mut out, "{nat} {ev} {is_p} {is_e} {side} {tags}\n", (nat, ev, is_p, is_e, side, tags))
}
`
	for _, flags := range [][]string{nil, {"--release"}} {
		name := "dev"
		if flags != nil {
			name = "release"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// EvalCheck: 42 + (-1) + 105 + (4 + 4 + 5) + 42 = 201; tags = 13.
			dynRun(t, src, 0, "201 201 true false 42 13\n", "", flags...)
		})
	}
}

// TestSTDDYN_SharedForgedMixPanics: pairing an object's SharedRef with another
// type's table panics with code 8 in dev and release.
func TestSTDDYN_SharedForgedMixPanics(t *testing.T) {
	t.Parallel()
	src := `import std.dyn

interface Ping {
    Val(&self): int
}

struct A {
    x: int
}

impl Ping for A {
    Val(&self): int {
        return self.x
    }
}

struct B {
    x: int
}

impl Ping for B {
    Val(&self): int {
        return self.x + 1
    }
}

gen dyn.OfShared(Ping)

Forge(a: &A, b: &B): int {
    da := PingDynShared.Of(a)
    bad := PingDynShared(obj: dyn.SharedRef.Of(b), table: da.table)
    return bad.Val()
}

export Main(sys: &System): WriteError!void {
    var out := sys.Stdout()
    a := A(x: 1)
    b := B(x: 2)
    try out.Str("start\n")
    k := Forge(&a, &b)
    try Print(mut out, "unreachable {k}\n", (k: k))
}
`
	for _, flags := range [][]string{nil, {"--release"}} {
		name := "dev"
		if flags != nil {
			name = "release"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dynRun(t, src, 101, "start\n", "dyn: an erased object recovered as a type it was not made from", flags...)
		})
	}
}
