// Why: sync.SharedArena is sound only if no value read from its arena can
// outlive the last Free, and that rests on the compiler refusing every way
// out of With and build; a refused way must stay refused.
// What: TestSTDSYNC_SharedArenaRejects (each escape fails to build with its
// diagnostic, and the accepted controls build), and
// TestSTDSYNC_SharedArenaLinearPanics (a linear T panics with code 8).
// How: each case is a program over a copy of std (buildSyncQuiet); the
// blocks that run (Clone, Free, Next, tasks, flat heap) are in
// sync/tests_sharedarena.mk under TestSTDSYNC_TestBlocks.

package std

import (
	"strings"
	"testing"
)

// sharedArenaPrelude is the value every case builds: names copied into the
// box's arena by BuildNames.
const sharedArenaPrelude = `
struct Names {
    names: []str
}

struct Seed {
    names: []str
}

BuildNames(a: &Arena, s: mut Seed): OutOfMemory!Names from a {
    var xs := try List[str].WithCapacity(a, s.names.Len())
    for n in s.names {
        try xs.Push(try a.Dup(n))
    }
    return Names(names: xs.Done()[..])
}

const One: []str = ["orders"]

Make(h: &Heap): OutOfMemory!sync.SharedArena[Names] {
    var seed := Seed(names: One)
    return try sync.SharedArena[Names].New[Seed, OutOfMemory](h, mut seed, BuildNames)
}
`

// sharedArenaCases are the programs, each after its imports and the
// prelude: code is the diagnostic a refused one must give first (a later
// one may follow from it), "" for one that must build. A case that names
// std.atomic says so (an unused import is E0208, which would hide the
// diagnostic under test).
var sharedArenaCases = []struct{ name, code, src string }{
	{"no Ref: a slice read through a Ref outlives Free (R8)", "E0203", `
export Main(sys: &System): OutOfMemory!void {
    p := try Make(sys.heap)
    first := p.Ref().names[0]
    p.Free()
    _ = first
}
`},
	{"build keeps ctx's memory (declared from a, s)", "E0608", `
Smuggle(a: &Arena, s: mut Seed): OutOfMemory!Names from a, s {
    _ = a
    return Names(names: s.names)
}

export Main(sys: &System): OutOfMemory!void {
    xs: [1]str = ["t"]
    var seed := Seed(names: xs[..])
    p := try sync.SharedArena[Names].New[Seed, OutOfMemory](sys.heap, mut seed, Smuggle)
    p.Free()
}
`},
	{"build pushes a str of ctx into its arena's list uncopied (a into a admits only a)", "E0604", `
Smuggle(a: &Arena into a, s: mut Seed): OutOfMemory!Names from a {
    var xs := try List[str].WithCapacity(a, 1)
    try xs.Push(s.names[0])
    return Names(names: xs.Done()[..])
}

export Main(sys: &System): OutOfMemory!void {
    xs: [1]str = ["t"]
    var seed := Seed(names: xs[..])
    p := try sync.SharedArena[Names].New[Seed, OutOfMemory](sys.heap, mut seed, Smuggle)
    p.Free()
}
`},
	{"Next's build pushes a str of the old value into the new arena's list uncopied", "E0604", `
Keep(a: &Arena into a, v: &Names, s: mut Seed): OutOfMemory!Names from a {
    _ = s
    var xs := try List[str].WithCapacity(a, 1)
    try xs.Push(v.names[0])
    return Names(names: xs.Done()[..])
}

export Main(sys: &System): OutOfMemory!void {
    p := try Make(sys.heap)
    var seed := Seed(names: One)
    q := p.Next[Seed, OutOfMemory](mut seed, Keep) else {
        p.Free()
        fail OutOfMemory
    }
    p.Free()
    q.Free()
}
`},
	{"build keeps ctx's memory (declared from a)", "E0602", `
Smuggle(a: &Arena, s: mut Seed): OutOfMemory!Names from a {
    _ = a
    return Names(names: s.names)
}

export Main(sys: &System): OutOfMemory!void {
    xs: [1]str = ["t"]
    var seed := Seed(names: xs[..])
    p := try sync.SharedArena[Names].New[Seed, OutOfMemory](sys.heap, mut seed, Smuggle)
    p.Free()
}
`},
	{"Next's build keeps the old value's memory", "E0608", `
Alias(a: &Arena, v: &Names, s: mut Seed): OutOfMemory!Names from a, v {
    _ = a
    _ = s
    return Names(names: v.names)
}

export Main(sys: &System): OutOfMemory!void {
    p := try Make(sys.heap)
    var seed := Seed(names: One)
    q := p.Next[Seed, OutOfMemory](mut seed, Alias) else {
        p.Free()
        return
    }
    p.Free()
    q.Free()
}
`},
	{"a capturing build returns a captured slice", "E0609", `
export Main(sys: &System): OutOfMemory!void {
    local: [1]str = ["x"]
    xs := local[..]
    var seed := Seed(names: One)
    p := try sync.SharedArena[Names].New[Seed, OutOfMemory](sys.heap, mut seed, fn(a: &Arena, s: mut Seed): OutOfMemory!Names {
        return Names(names: xs)
    })
    p.Free()
}
`},
	{"With's f stores a name into ctx", "E0604", `
Keep(v: &Names, side: int, c: mut str) *c into c {
    *c = v.names[0]
}

export Main(sys: &System): OutOfMemory!void {
    p := try Make(sys.heap)
    var name := ""
    p.With(0, mut name, Keep)
    p.Free()
    _ = name
}
`},
	{"With's f stores a name into side", "E0604", `
struct Out {
    name: str
}

Steal(v: &Names, side: mut Out, c: mut int) *c into c {
    side.name = v.names[0]
}

export Main(sys: &System): OutOfMemory!void {
    p := try Make(sys.heap)
    var o := Out(name: "")
    var d := 0
    p.With(mut o, mut d, Steal)
    p.Free()
    _ = o.name
}
`},
	{"a capturing f stores a name into a captured local", "E0609", `
export Main(sys: &System): OutOfMemory!void {
    p := try Make(sys.heap)
    var keep := ""
    var d := 0
    p.With(0, mut d, fn(v: &Names, side: int, c: mut int) {
        keep = v.names[0]
    })
    p.Free()
    _ = keep
}
`},
	{"With's f stores a name into a global", "E0605", `//atomic
var Saved: atomic.Spin[str] = atomic.Spin[str].New("")

Keep(v: &Names, side: int, c: mut int) *c into c {
    var g := Saved.Lock()
    g.Store(v.names[0])
    g.Unlock()
}

export Main(sys: &System): OutOfMemory!void {
    p := try Make(sys.heap)
    var d := 0
    p.With(0, mut d, Keep)
    p.Free()
}
`},
	{"With's f starts a task on a name in ctx's outer scope", "E0604", `
struct Spawn {
    s: &Scope
}

Use(name: str) {
    _ = name
}

Fork(v: &Names, side: int, c: mut Spawn) *c into c {
    c.s.go Use(v.names[0])
}

export Main(sys: &System): OutOfMemory!void {
    p := try Make(sys.heap)
    scope s := sys.io.Scope() {
        var c := Spawn(s: &s)
        p.With(0, mut c, Fork)
        p.Free()
    }
}
`},
	{"a handle that is never freed", "E0402", `
Count(v: &Names, side: int, c: mut int) *c into c {
    *c = v.names.Len()
}

export Main(sys: &System): OutOfMemory!void {
    p := try Make(sys.heap)
    q := p.Clone()
    var n := 0
    q.With(0, mut n, Count)
    p.Free()
}
`},
	{"With after Free", "E0401", `
Count(v: &Names, side: int, c: mut int) *c into c {
    *c = v.names.Len()
}

export Main(sys: &System): OutOfMemory!void {
    p := try Make(sys.heap)
    p.Free()
    var n := 0
    p.With(0, mut n, Count)
}
`},
	{"a value that is not Share does not cross a task", "E1001", `
struct Bad {
    a: &Arena
}

BuildBad(a: &Arena, s: mut Seed): OutOfMemory!Bad from a {
    _ = s
    return Bad(a: a)
}

Take(p: sync.SharedArena[Bad]) {
    p.Free()
}

export Main(sys: &System): OutOfMemory!void {
    var seed := Seed(names: One)
    p := try sync.SharedArena[Bad].New[Seed, OutOfMemory](sys.heap, mut seed, BuildBad)
    scope s := sys.io.Scope() {
        s.go Take(p.Clone())
    }
    p.Free()
}
`},
	{"build stores a name from its arena into ctx", "E0604", `
struct Out {
    name: str
}

Leak(a: &Arena, o: mut Out): OutOfMemory!Names from a {
    var xs := try List[str].WithCapacity(a, 1)
    n := try a.Dup("orders")
    o.name = n
    try xs.Push(n)
    return Names(names: xs.Done()[..])
}

export Main(sys: &System): OutOfMemory!void {
    var o := Out(name: "")
    p := try sync.SharedArena[Names].New[Out, OutOfMemory](sys.heap, mut o, Leak)
    p.Free()
    _ = o.name
}
`},
	{"Next's build stores a name of the old value into ctx", "E0604", `
struct Out {
    name: str
}

Leak(a: &Arena, v: &Names, o: mut Out): OutOfMemory!Names from a {
    o.name = v.names[0]
    var xs := try List[str].WithCapacity(a, 1)
    try xs.Push(try a.Dup(v.names[0]))
    return Names(names: xs.Done()[..])
}

export Main(sys: &System): OutOfMemory!void {
    p := try Make(sys.heap)
    var o := Out(name: "")
    q := p.Next[Out, OutOfMemory](mut o, Leak) else {
        p.Free()
        return
    }
    p.Free()
    q.Free()
    _ = o.name
}
`},
	{"With's f sends a name into a channel ctx reaches", "E0604", `
struct Pipe {
    ch: &Chan[str]
}

Pipe1(v: &Names, side: int, c: mut Pipe) *c into c {
    _ = c.ch.TrySend(v.names[0]) else {
        return
    }
}

export Main(sys: &System): OutOfMemory!void {
    ch := try Chan[str].New(sys.heap.Alloc(), 4)
    p := try Make(sys.heap)
    var c := Pipe(ch: &ch)
    p.With(0, mut c, Pipe1)
    p.Free()
    ch.Free(sys.heap.Alloc())
}
`},
	{"With's f stores a name into a Spin side reaches", "E0604", `//atomic
Keep(v: &Names, side: &atomic.Spin[str], c: mut int) *c into c {
    var g := side.Lock()
    g.Store(v.names[0])
    g.Unlock()
}

export Main(sys: &System): OutOfMemory!void {
    p := try Make(sys.heap)
    keep := atomic.Spin[str].New("")
    var d := 0
    p.With(&keep, mut d, Keep)
    p.Free()
    _ = keep.Into()
}
`},
	{"WithView's f stores a name of the view into ctx", "E0604", `
struct Picked {
    name: str
}

PickFirst(v: &Names, i: int): Picked from v {
    _ = i
    return Picked(name: v.names[0])
}

Keep(x: &Picked, side: int, c: mut str) *c into c {
    *c = x.name
}

export Main(sys: &System): OutOfMemory!void {
    p := try Make(sys.heap)
    var name := ""
    p.WithView(0, PickFirst, 0, mut name, Keep)
    p.Free()
    _ = name
}
`},
	{"a literal through a WithView wrapper stores a name into a captured local", "E0609", `
struct Picked {
    name: str
}

PickFirst(v: &Names, i: int): Picked from v {
    _ = i
    return Picked(name: v.names[0])
}

Wrap[C](p: &sync.SharedArena[Names], ctx: mut C, const f: fn(x: &Picked, side: int, ctx: mut C) *ctx into ctx) *ctx into ctx {
    p.WithView(0, PickFirst, 0, ctx, f)
}

export Main(sys: &System): OutOfMemory!void {
    p := try Make(sys.heap)
    var keep := ""
    var d := 0
    Wrap(&p, mut d, fn(x: &Picked, side: int, c: mut int) {
        keep = x.name
    })
    p.Free()
    _ = keep
}
`},
	{"control: a build writes a count into ctx", "", `
struct Count {
    n: int
}

Counted(a: &Arena, v: &Names, c: mut Count): OutOfMemory!Names from a {
    c.n = v.names.Len()
    var xs := try List[str].WithCapacity(a, v.names.Len())
    for n in v.names {
        try xs.Push(try a.Dup(n))
    }
    return Names(names: xs.Done()[..])
}

export Main(sys: &System): OutOfMemory!void {
    p := try Make(sys.heap)
    var c := Count(n: 0)
    q := p.Next[Count, OutOfMemory](mut c, Counted) else {
        p.Free()
        return
    }
    p.Free()
    q.Free()
    _ = c.n
}
`},
	{"control: f copies into ctx's arena, and a capturing f counts", "", `//atomic
struct Copy {
    a: &Arena
    name: str
}

Keep(v: &Names, side: int, c: mut Copy) *c into c {
    c.name = c.a.Dup(v.names[0]) else {
        return
    }
}

Take(p: sync.SharedArena[Names], n: &atomic.AtomicInt) {
    var d := 0
    p.With(0, mut d, fn(v: &Names, side: int, c: mut int) {
        _ = n.Add(i64(v.names.Len()))
    })
    p.Free()
}

export Main(sys: &System): OutOfMemory!void {
    p := try Make(sys.heap)
    var c := Copy(a: sys.arena, name: "")
    p.With(0, mut c, Keep)
    n := atomic.AtomicInt.New(0)
    scope s := sys.io.Scope() {
        s.go Take(p.Clone(), &n)
    }
    p.Free()
    _ = c.name
}
`},
}

// TestSTDSYNC_SharedArenaRejects: every way a value read from the arena
// could outlive the last Free fails to build with its diagnostic, and the
// control builds.
func TestSTDSYNC_SharedArenaRejects(t *testing.T) {
	t.Parallel()
	for _, c := range sharedArenaCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			imports := "import std.sync\n"
			if strings.HasPrefix(c.src, "//atomic") {
				imports += "import std.atomic\n"
			}
			var out string
			exe := buildSyncQuiet(t, imports+sharedArenaPrelude+c.src, &out)
			switch {
			case c.code == "" && exe == "":
				t.Errorf("the control did not build\n%s", out)
			case c.code != "" && exe != "":
				t.Errorf("built; want %s", c.code)
			case c.code != "" && !strings.Contains(strings.SplitN(out, "\n", 2)[0], ": "+c.code+" "):
				t.Errorf("want %s first\n%s", c.code, out)
			case c.code != "" && testing.Verbose():
				t.Logf("%s", strings.SplitN(out, "\n", 2)[0])
			}
		})
	}
}

// TestSTDSYNC_SharedArenaLinearPanics: a SharedArena of a linear value
// panics with code 8 before it allocates, since the last Free would drop the
// value unended.
func TestSTDSYNC_SharedArenaLinearPanics(t *testing.T) {
	t.Parallel()
	exe := buildSync(t, `import std.sync

linear struct Tok {
    n: int
}

struct Seed {
    n: int
}

BuildTok(a: &Arena, s: mut Seed): OutOfMemory!Tok from a {
    _ = a
    return Tok(n: s.n)
}

export Main(sys: &System): OutOfMemory!void {
    var seed := Seed(n: 1)
    p := try sync.SharedArena[Tok].New[Seed, OutOfMemory](sys.heap, mut seed, BuildTok)
    p.Free()
}
`)
	wantPanic(t, exe, "SharedArena of a linear value")
}
