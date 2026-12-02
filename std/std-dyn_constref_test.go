// Why: a const may hold a dyn.SharedRef, whose p is declared &u8 but points
// at a whole T; its data must be all of T, read back whole at compile time
// and at run time, and judged as T by the read-only rule (E1002).
//
// What: TestSTDDYN_ConstSharedRefKeepsType (built and run in dev, release
// and on the native backend) and TestSTDDYN_ConstSharedRefJudgedAsType.
//
// How: consts erase a u64, a field inside arena memory, arena memory, a zero-size
// value, a SharedRef by value in a struct and a gen dyn.OfShared object, and
// the program prints what Get gives back; then consts that erase a value
// holding an atomic must each be E1002 at their name.

package std

import (
	"strconv"
	"strings"
	"testing"
)

// constRefMain erases values into consts and reads them back whole.
const constRefMain = `import std.dyn

interface Source {
    Get(&self): u64
}

struct Pair {
    a: u32
    b: u64
}

impl Source for Pair {
    Get(&self): u64 {
        return self.b + u64(self.a)
    }
}

gen dyn.OfShared(Source)

struct Unit {
}

plain view struct Holder {
    r: dyn.SharedRef
    n: int
}

MakePair(a: &Arena): &Pair from a {
    c := a.Put(P) else {
        return MakePair(a)
    }
    return &*c
}

MakeBig(a: &Arena): &u64 from a {
    c := a.Put(u64(0x1112131415161718)) else {
        return MakeBig(a)
    }
    return &*c
}

const Big: u64 = 0x0102030405060708
const P: Pair = Pair(a: 7, b: 0x2122232425262728)
const U: Unit = Unit()

const R: dyn.SharedRef = dyn.SharedRef.Of(&Big)
const Back: u64 = *R.Get[u64]()
const R2: dyn.SharedRef = R
const RB: dyn.SharedRef = dyn.SharedRef.Of(&MakePair(EvalArena()).b)
const RA: dyn.SharedRef = dyn.SharedRef.Of(MakeBig(EvalArena()))
const RU: dyn.SharedRef = dyn.SharedRef.Of(&U)
const H: Holder = Holder(r: dyn.SharedRef.Of(&Big), n: 1)
const ON: ?dyn.SharedRef = none
const S: SourceDynShared = SourceDynShared.Of(&P)

export Main(sys: &System): WriteError!void {
    r := R
    r2 := R2
    rb := RB
    ra := RA
    ru := RU
    h := H
    s := S
    x := *r.Get[u64]()
    x2 := *r2.Get[u64]()
    b := *rb.Get[u64]()
    a := *ra.Get[u64]()
    u := ru.Is[Unit]()
    hx := *h.r.Get[u64]()
    sg := s.Get()
    var ox: u64 = 0
    if o := ON {
        ox = *o.Get[u64]()
    }
    try sys.Print("{Back} {x} {x2} {b} {a} {u} {hx} {ox} {sg}\n", (Back, x, x2, b, a, u, hx, ox, sg))
}
`

// TestSTDDYN_ConstSharedRefKeepsType: every SharedRef a const holds gives
// back its whole value, at compile time (Back) and at run time, and a
// zero-size one is accepted, in dev, release and on the native backend.
func TestSTDDYN_ConstSharedRefKeepsType(t *testing.T) {
	t.Parallel()
	big := strconv.FormatUint(0x0102030405060708, 10)
	want := strings.Join([]string{big, big, big,
		strconv.FormatUint(0x2122232425262728, 10),
		strconv.FormatUint(0x1112131415161718, 10),
		"true", big, "0",
		strconv.FormatUint(0x2122232425262728+7, 10)}, " ") + "\n"
	for _, c := range []struct {
		name  string
		flags []string
	}{
		{"dev", nil},
		{"release", []string{"--release"}},
		{"native", []string{"--backend", "native"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dynRun(t, constRefMain, 0, want, "", c.flags...)
		})
	}
}

// constRefAtomic declares values holding atomics and helpers that make
// them in an arena; each case appends one const.
const constRefAtomic = `import std.dyn
import std.atomic

interface Reader {
    Read(&self): i64
}

gen dyn.OfShared(Reader)

struct Counter {
    n: atomic.AtomicInt
}

impl Reader for Counter {
    Read(&self): i64 {
        return self.n.Load()
    }
}

plain view struct Holder {
    r: dyn.SharedRef
    n: int
}

MakeInt(a: &Arena): &atomic.AtomicInt from a {
    c := a.Put(atomic.AtomicInt.New(1)) else {
        return MakeInt(a)
    }
    return &*c
}

MakeBool(a: &Arena): &atomic.AtomicBool from a {
    c := a.Put(atomic.AtomicBool.New(true)) else {
        return MakeBool(a)
    }
    return &*c
}

MakeCounter(a: &Arena): &Counter from a {
    c := a.Put(Counter(n: atomic.AtomicInt.New(1))) else {
        return MakeCounter(a)
    }
    return &*c
}

`

// TestSTDDYN_ConstSharedRefJudgedAsType: a const whose SharedRef erases a
// value holding an atomic is E1002 at its name, as a const holding that
// reference unerased is: the atomic's data would be emitted read-only.
func TestSTDDYN_ConstSharedRefJudgedAsType(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, decl string }{
		{"atomic-int", "const R: dyn.SharedRef = dyn.SharedRef.Of(MakeInt(EvalArena()))"},
		{"atomic-bool", "const R: dyn.SharedRef = dyn.SharedRef.Of(MakeBool(EvalArena()))"},
		{"in-struct", "const R: Holder = Holder(r: dyn.SharedRef.Of(MakeCounter(EvalArena())), n: 1)"},
		{"dyn-object", "const R: ReaderDynShared = ReaderDynShared.Of(MakeCounter(EvalArena()))"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			src := constRefAtomic + c.decl + "\n"
			line := strconv.Itoa(strings.Count(constRefAtomic, "\n") + 1)
			out, _ := dynCheck(t, src)
			if got := strings.Join(diagCodes(out), ","); got != line+" E1002" {
				t.Errorf("want one E1002 at line %s, got %q\n%s", line, got, out)
			}
		})
	}
}
