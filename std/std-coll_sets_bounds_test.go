// Why: a set call that would drop or lose a linear member must be refused
// when the program is checked, as the maps' calls are, not when it runs.
// What: TestSTDCOLL_SetsReleaseBounds, the E0701 of BTreeSet.Add,
// BTreeSet.Remove, HeapSet.Add, HeapSet.Remove and HeapSet.Free, a HeapSet
// nested in a heap container, and a HeapSet passed for a Free bound; and
// the calls on the same member types that must check clean.
// How: each case is one function body over two member types, SbLin (linear
// and Free) and SbBare (linear, not Free), checked with mk check over a
// copy of std; a refused case must report E0701 with its message, a clean
// one must exit 0.

package std

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// setsBoundsProgram holds the member types and FreeIt (a Free bound); %s
// is the function under check.
const setsBoundsProgram = `import std.coll

// SbLin is linear and Free.
linear struct SbLin {
    n: int
}

impl Free for SbLin {
    Free(self, a: &Alloc) {
        SbLin(n: _) := self
    }
}

impl Hash for SbLin {
    Hash(&self, h: mut Hasher) {
        h.U64(Trunc[u64](self.n))
    }
}

impl Eq for SbLin {
    Eq(&self, other: &SbLin): bool {
        return self.n == other.n
    }
}

impl Ord for SbLin {
    Less(&self, other: &SbLin): bool {
        return self.n < other.n
    }
}

// SbBare is linear and not Free.
linear struct SbBare {
    n: int
}

impl Hash for SbBare {
    Hash(&self, h: mut Hasher) {
        h.U64(Trunc[u64](self.n))
    }
}

impl Eq for SbBare {
    Eq(&self, other: &SbBare): bool {
        return self.n == other.n
    }
}

impl Ord for SbBare {
    Less(&self, other: &SbBare): bool {
        return self.n < other.n
    }
}

FreeIt[X: Free](x: X, a: &Alloc) {
    x.Free(a)
}

%s
`

// setsBoundsCode is the code of one diagnostic line of mk check.
var setsBoundsCode = regexp.MustCompile(`\.mk:\d+:\d+: (E\d{4}) `)

// TestSTDCOLL_SetsReleaseBounds: every set call that would drop a linear
// member, store one in arena memory, or free a member that is not Free is
// E0701 at the call, naming the call; the generic forms say the member may
// be linear. Take, FreeEach and FreeEmpty, a Free member, and a Free bound
// on T check clean.
func TestSTDCOLL_SetsReleaseBounds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		body string
		want []string // nil: a clean check
	}{
		{"BTreeSet.Add of a linear Free member", `F(ar: &Arena) {
    var s := coll.BTreeSet[SbLin].New(ar)
    x := SbLin(n: 1)
    _ = s.Add(x) else {
        SbLin(n: _) := x
        return
    }
}`, []string{"`SbLin` is linear", "`BTreeSet.Add` would store it in arena memory"}},
		{"BTreeSet.Add of a linear member that is not Free", `F(ar: &Arena) {
    var s := coll.BTreeSet[SbBare].New(ar)
    x := SbBare(n: 1)
    _ = s.Add(x) else {
        SbBare(n: _) := x
        return
    }
}`, []string{"`SbBare` is linear", "`BTreeSet.Add` would store it in arena memory"}},
		{"BTreeSet.Remove of a linear member", `F(ar: &Arena) {
    var s := coll.BTreeSet[SbLin].New(ar)
    p := SbLin(n: 1)
    _ = s.Remove(&p)
    SbLin(n: _) := p
}`, []string{"`SbLin` is linear", "`BTreeSet.Remove` would drop it"}},
		{"BTreeSet.Add of a generic member", `G[T: Ord](ar: &Arena, x: T) {
    var s := coll.BTreeSet[T].New(ar)
    _ = s.Add(x) else {
        Panic("out of memory")
    }
}`, []string{"`T` may be linear", "`BTreeSet.Add`"}},
		{"HeapSet.Remove of a linear Free member", `F(h: &Alloc) {
    var s := coll.HeapSet[SbLin].New(h)
    p := SbLin(n: 1)
    _ = s.Remove(&p)
    SbLin(n: _) := p
    s.Free(h)
}`, []string{"`SbLin` is linear", "`HeapSet.Remove` would drop it"}},
		{"HeapSet.Add of a member that is not Free", `F(h: &Alloc) {
    var s := coll.HeapSet[SbBare].New(h)
    _ = s.Add(h, SbBare(n: 1)) else {
        Panic("out of memory")
    }
    s.FreeEach(h, fn(x: SbBare) {
        SbBare(n: _) := x
    })
}`, []string{"`SbBare` is linear and not `Free`", "`HeapSet.Add` would drop it"}},
		{"HeapSet.Free of members that are not Free", `F(h: &Alloc) {
    s := coll.HeapSet[SbBare].New(h)
    s.Free(h)
}`, []string{"`SbBare` is linear and not `Free`", "`HeapSet.Free` would drop it"}},
		{"HeapList.Free of a HeapSet of members that are not Free", `F(h: &Alloc) {
    l := HeapList[coll.HeapSet[SbBare]].New(h)
    l.Free(h)
}`, []string{"its element `SbBare` is linear and not `Free`", "`HeapList.Free` would drop it"}},
		{"a HeapSet of members that are not Free for a Free bound", `F(h: &Alloc) {
    s := coll.HeapSet[SbBare].New(h)
    FreeIt(s, h)
}`, []string{"its element `SbBare` is linear and not `Free`"}},
		{"HeapSet.Add of a generic member", `G[T: Hash + Eq](h: &Alloc, x: T) {
    var s := coll.HeapSet[T].New(h)
    _ = s.Add(h, x) else {
        Panic("out of memory")
    }
    s.FreeEmpty(h)
}`, []string{"`T` may be linear and not `Free`", "`HeapSet.Add`"}},
		{"HeapSet.Remove of a generic member", `G[T: Hash + Eq + Free](h: &Alloc, p: &T) {
    var s := coll.HeapSet[T].New(h)
    _ = s.Remove(p)
    s.Free(h)
}`, []string{"`T` may be linear", "`HeapSet.Remove` would drop it"}},
		{"HeapSet.Free of a generic member", `G[T: Hash + Eq](h: &Alloc) {
    s := coll.HeapSet[T].New(h)
    s.Free(h)
}`, []string{"`T` may be linear and not `Free`", "`HeapSet.Free`"}},

		{"HeapSet of a linear Free member: Add, Take, Free", `F(h: &Alloc) {
    var s := coll.HeapSet[SbLin].New(h)
    _ = s.Add(h, SbLin(n: 1)) else {
        Panic("out of memory")
    }
    _ = s.Add(h, SbLin(n: 1)) else {
        Panic("out of memory")
    }
    p := SbLin(n: 1)
    if got := s.Take(&p) {
        got.Free(h)
    }
    SbLin(n: _) := p
    s.Free(h)
}`, nil},
		{"HeapSet of members that are not Free: Take, FreeEach, FreeEmpty", `F(h: &Alloc) {
    var s := coll.HeapSet[SbBare].New(h)
    p := SbBare(n: 1)
    if got := s.Take(&p) {
        SbBare(n: _) := got
    }
    SbBare(n: _) := p
    s.FreeEach(h, fn(x: SbBare) {
        SbBare(n: _) := x
    })
    e := coll.HeapSet[SbBare].New(h)
    e.FreeEmpty(h)
}`, nil},
		{"BTreeSet of a linear member: Has, Take", `F(ar: &Arena) {
    var s := coll.BTreeSet[SbLin].New(ar)
    p := SbLin(n: 1)
    _ = s.Has(&p)
    if got := s.Take(&p) {
        SbLin(n: _) := got
    }
    SbLin(n: _) := p
}`, nil},
		{"sets of int", `F(ar: &Arena, h: &Alloc): OutOfMemory!void {
    var b := coll.BTreeSet[int].New(ar)
    _ = try b.Add(1)
    _ = b.Remove(&1)
    var s := coll.HeapSet[int].New(h)
    onerr s.Free(h)
    _ = try s.Add(h, 1)
    _ = s.Remove(&1)
    s.Free(h)
}`, nil},
		{"HeapList.Free of a HeapSet of Free members", `F(h: &Alloc) {
    l := HeapList[coll.HeapSet[SbLin]].New(h)
    l.Free(h)
    s := coll.HeapSet[SbLin].New(h)
    FreeIt(s, h)
}`, nil},
		{"HeapSet of a generic Free member: Add, Free", `G[T: Hash + Eq + Free](h: &Alloc, x: T) {
    var s := coll.HeapSet[T].New(h)
    _ = s.Add(h, x) else {
        Panic("out of memory")
    }
    s.Free(h)
}`, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			out, status := checkTree(t, nil, fmt.Sprintf(setsBoundsProgram, c.body))
			if c.want == nil {
				if status != 0 {
					t.Fatalf("exit %d, want a clean check\n%s", status, out)
				}
				return
			}
			if status == 0 || !strings.Contains(out, "E0701") {
				t.Fatalf("exit %d, want E0701\n%s", status, out)
			}
			for _, w := range c.want {
				if !strings.Contains(out, w) {
					t.Errorf("the output lacks %q\n%s", w, out)
				}
			}
			for _, m := range setsBoundsCode.FindAllStringSubmatch(out, -1) {
				if m[1] != "E0701" {
					t.Errorf("an error other than E0701: %s\n%s", m[1], out)
				}
			}
		})
	}
}
