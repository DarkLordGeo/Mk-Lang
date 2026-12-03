// Why: mk query answers editors and readers; a wrong find, members, stack
// or lookup answer sends them to the wrong code.
// What: tests of `find` over a word that names a module and over `unwrap`,
// `members` of a prelude interface, `stack` through a
// Slice[T] namespace function as mono instantiates it, `members` of one
// module's type, and the editor's exact lookup.
// How: runs mk query over small packages and std and compares the items
// listed.

package driver

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"debug/pe"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"mk/internal/diag"
	"mk/internal/pgo"
	"mk/internal/types"
)

// TestFindNamesModuleItems: `mk query find csv` lists
// std.csv's top-level names, though none of them has csv in its name.
func TestFindNamesModuleItems(t *testing.T) {
	t.Parallel()
	dir := testPkg(t, map[string]string{"q.mk": querySource})
	a := queryOne(t, dir, "find", "csv")
	answerHas(t, a, "Records  ", "WriteRecord  ", "std.csv")
	if text := a.Text(); strings.Contains(text, "no name matches") {
		t.Errorf("find csv found nothing:\n%s", text)
	}
}

const sliceStackSource = `Copy(dst: mut []u8, src: []u8) {
    dst.CopyFrom(src)
}

CopyList(l: mut List[u8], src: []u8) {
    l.CopyFrom(src)
}

CopyGen[T: Plain](l: mut List[T], src: []T) {
    l.CopyFrom(src)
}

Items[S: Slice[u8]](s: mut S): int {
    return s.ItemsMut().Len()
}

export Main(sys: &System) {
    var a: [4]u8 = [1, 2, 3, 4]
    b: [4]u8 = [5, 6, 7, 8]
    Copy(mut a[..], b[..])
}
`

// TestStackThroughSliceFunction: `self.ItemsMut()` in Slice[T].CopyFrom
// is no call once mono makes self a slice, so a caller has a static bound;
// on a List the implementer's ItemsMut, which mono calls first, is in the
// chain; an interface call on a type parameter is still not followed.
func TestStackThroughSliceFunction(t *testing.T) {
	t.Parallel()
	dir := testPkg(t, map[string]string{"q.mk": sliceStackSource})
	answerHas(t, queryOne(t, dir, "stack", "Main"), "bounded: no recursion",
		"deepest direct chain: 4 frame(s): Main -> Copy -> Slice.CopyFrom -> Fail")
	answerHas(t, queryOne(t, dir, "stack", "CopyList"), "bounded: no recursion", "CopyList -> std.core#impl(std.core.Slice[$0] for std.core.List):ItemsMut")
	answerHas(t, queryOne(t, dir, "stack", "CopyGen"), "bounded: no recursion", "CopyGen -> std.core#impl(std.core.Slice[$0] for std.core.List):ItemsMut")
	answerHas(t, queryOne(t, dir, "stack", "Items"), "no static bound: 1 indirect call(s), first q.mk:14")
}

func TestImplCoherence_EquivalentArgumentSpellings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, decls, first, second string
	}{
		{"literal", "interface Visit[const N: int] {}\n", "16", "0x10"},
		{"type alias", "interface Visit[T] {}\n\nstruct A {}\n\ntype B = A\n", "A", "B"},
		{"import alias", "interface Visit[T] {}\n", "dep.A", "q.A"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"pkg.mk":   "const Package = pkg.Package(name: \"witness\")\n",
				"first.mk": tc.decls + "\nstruct X {}\n\nimpl Visit[" + tc.first + "] for X {}\n",
				"other.mk": "impl Visit[" + tc.second + "] for X {}\n",
			}
			if tc.name == "import alias" {
				files["dep/types.mk"] = "export struct A {}\n"
				files["first.mk"] = "import dep\n\n" + files["first.mk"]
				files["other.mk"] = "import q = dep\n\ntype Used = q.A\n\n" + files["other.mk"]
			}
			r := check(t, Config{Root: testPkg(t, files), StdDir: fakeStd(t)})
			if ds := r.Report.Diags; len(ds) != 1 || ds[0].Diag.Code != diag.E0704 ||
				!strings.Contains(ds[0].Diag.Message, "a second impl") {
				t.Fatalf("want one duplicate impl E0704, got:\n%s", r.Report.Text(r.Sources))
			}
		})
	}
}

func TestImplKey_Symbols(t *testing.T) {
	const src = `interface Visit[T] {
    Score(&self): int
}

struct Tag[T, const N: int] {}

struct Box[T] {
    value: T
}

impl[T] Visit[Tag[T, 0x10]] for Box[T] {
    Score(&self): int {
        return 42
    }
}

export Main(sys: &System): int {
    b := Box[int](value: 7)
    return b.Score() - 42
}
`
	const symbol = "mk.main#impl(main.Visit[main.Tag[$0, 0x10]] for main.Box):Score."
	root := testPkg(t, map[string]string{"main.mk": src})
	file := filepath.Join(root, "main.mk")
	for _, tc := range []struct {
		name    string
		target  types.Target
		profile types.Profile
		backend BackendMode
	}{
		{"windows/llvm-dev", types.X86_64Windows, types.Dev, BackendLLVM},
		{"windows/llvm-release", types.X86_64Windows, types.Release, BackendLLVM},
		{"windows/native-dev", types.X86_64Windows, types.Dev, BackendNative},
		{"linux/llvm-object", types.X86_64Linux, types.Dev, BackendLLVM},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.target.OS == types.OSWindows && runtime.GOOS != "windows" {
				t.Skip("Windows executable requires a Windows host")
			}
			cfg := Config{Root: file, Target: tc.target, Profile: tc.profile, Backend: tc.backend, Tools: needTools(t), NoCache: true}
			out := filepath.Join(t.TempDir(), "score"+exeSuffix(tc.target))
			_, _, objs := incBuild(t, cfg, out)
			if tc.profile == types.Dev {
				found := false
				for _, obj := range objs {
					if tc.target.OS == types.OSWindows {
						f, err := pe.NewFile(bytes.NewReader(obj))
						if err != nil {
							t.Fatal(err)
						}
						for _, s := range f.Symbols {
							found = found || s.SectionNumber > 0 && strings.HasPrefix(s.Name, symbol)
						}
						continue
					}
					f, err := elf.NewFile(bytes.NewReader(obj))
					if err != nil {
						t.Fatal(err)
					}
					syms, err := f.Symbols()
					if err != nil {
						t.Fatal(err)
					}
					for _, s := range syms {
						found = found || s.Section != elf.SHN_UNDEF && strings.HasPrefix(s.Name, symbol)
					}
				}
				if !found {
					t.Errorf("link objects do not define %s<instance hash>", symbol)
				}
			}
			if tc.target.OS == types.OSWindows {
				if stdout, stderr, code := runExe(t, tc.target, out, ""); code != 0 {
					t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
				}
			}
		})
	}
}

func TestImplKey_LongArgumentsPGO(t *testing.T) {
	const src = `interface Visit[const N: int] {
    Score(&self): int
}

struct Box[T] {
    value: T
    ok: bool
}

impl[T] Visit[FIRST] for Box[T] {
    Score(&self): int {
        if self.ok {
            return 42
        }
        return 0
    }
}

export Main(sys: &System): int {
    b := Box[int](value: 7, ok: true)
    return b.Score() - 42
}
`
	const moreImpls = `struct OtherBox[T] {
    value: T
    ok: bool
}

impl[T] Visit[SECOND] for OtherBox[T] {
    Score(&self): int {
        if self.ok {
            return 17
        }
        return 0
    }
}

struct ShortBox {}

impl Visit[0xc] for ShortBox {
    Score(&self): int {
        return 3
    }
}

`
	const shortSymbol = "mk.main#impl(main.Visit[0xc] for main.ShortBox):Score"
	padding := "0x" + strings.Repeat("0", 65536)
	firstSum := sha256.Sum256([]byte("main#impl(main.Visit[" + padding + "a] for main.Box)"))
	secondSum := sha256.Sum256([]byte("main#impl(main.Visit[" + padding + "b] for main.OtherBox)"))
	firstDigest := hex.EncodeToString(firstSum[:])
	secondDigest := hex.EncodeToString(secondSum[:])
	first := strings.Replace(src, "FIRST", padding+"a", 1)
	both := strings.Replace(first, "export Main", strings.Replace(moreImpls, "SECOND", padding+"b", 1)+"export Main", 1)
	both = strings.Replace(both, "    return b.Score() - 42", `    c := OtherBox[int](value: 8, ok: true)
    return b.Score() + 2 * c.Score() + 4 * ShortBox().Score() - 88`, 1)
	for _, tc := range []struct {
		name, source string
		digests      []string
		short        bool
	}{
		{"long_literal", first, []string{firstDigest}, false},
		{"shared_prefix", both, []string{firstDigest, secondDigest}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := HostTarget()
			root := filepath.Join(writeTree(t, map[string]string{"main.mk": tc.source}), "main.mk")
			exe := filepath.Join(t.TempDir(), "gen"+exeSuffix(target))
			pgoBuildExe(t, target, root, PGOGen, "", exe, false)
			profDir := t.TempDir()
			runWithProfileDir(t, nil, exe, profDir)
			files, err := filepath.Glob(filepath.Join(profDir, "*.mkprof"))
			if err != nil || len(files) != 1 {
				t.Fatalf("want one generated profile, got %d (%v)", len(files), err)
			}
			merged := filepath.Join(t.TempDir(), "merged.mkprof")
			if _, err := MergeProfiles(merged, files); err != nil {
				t.Fatalf("profile merge: %v", err)
			}
			f, err := os.Open(merged)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			prof, err := pgo.Read(f)
			if err != nil {
				t.Fatal(err)
			}
			long := 0
			short := false
			var symbols []string
			for _, record := range prof.Records {
				key := record.Key
				if !strings.HasPrefix(key, "mk.main#impl(") {
					continue
				}
				if key == shortSymbol {
					short = true
				} else {
					long++
					if len(key) > 256 {
						t.Errorf("long impl symbol has %d bytes, want at most 256", len(key))
					}
				}
				if len(record.Counts) == 0 || record.Counts[0] != 1 {
					t.Errorf("impl symbol %q has counters %v, want one entry", key, record.Counts)
				}
				symbols = append(symbols, key)
			}
			if long != len(tc.digests) || short != tc.short {
				t.Fatalf("profile has %d long impl symbols and exact short symbol %t, want %d and %t", long, short, len(tc.digests), tc.short)
			}
			for _, digest := range tc.digests {
				found := false
				for _, symbol := range symbols {
					found = found || strings.Contains(symbol, digest)
				}
				if !found {
					t.Errorf("no impl symbol contains the full-key digest %s", digest)
				}
			}
			out := filepath.Join(t.TempDir(), "use"+exeSuffix(target))
			r, use := pgoBuildExe(t, target, root, PGOUse, merged, out, false)
			if len(r.PGOStale) != 0 {
				t.Errorf("fresh merged profile has %d stale records", len(r.PGOStale))
			}
			for _, symbol := range symbols {
				profiled := false
				for _, ll := range use {
					for line := range strings.SplitSeq(ll, "\n") {
						if strings.HasPrefix(line, "define ") && strings.Contains(line, `@"`+symbol+`"(`) && strings.Contains(line, "!prof") {
							profiled = true
						}
					}
				}
				if !profiled {
					t.Errorf("profile-use build did not attach counts to %q", symbol)
				}
			}
			runWithProfileDir(t, nil, out, t.TempDir())
		})
	}
}

const twoPoolsSource = `import std.mem

export struct Pool {
    export certs: []str
}

export Pool.New(certs: []str): Pool from certs {
    return Pool(certs: certs)
}

Hold(p: &mem.Pool[int]): int {
    return p.Len()
}
`

// TestMembersOfOneModule: `members Pool` lists the package's
// Pool and its one method, not std.mem's Pool[T] methods, and `members
// mem.Pool` lists std.mem's alone: a method belongs to the type that owns
// it, not to every type of the same name.
func TestMembersOfOneModule(t *testing.T) {
	t.Parallel()
	dir := testPkg(t, map[string]string{"q.mk": twoPoolsSource})
	own := queryOne(t, dir, "members", "Pool")
	answerHas(t, own, "export certs: []str", "New(certs: []str): Pool from certs")
	for _, l := range own.Answer {
		for _, m := range []string{"Add(", "GetPair(", "Sweep(", "Len("} {
			if strings.Contains(l, m) {
				t.Errorf("members Pool lists std.mem's %s: %s", m, l)
			}
		}
	}
	mem := queryOne(t, dir, "members", "mem.Pool")
	answerHas(t, mem, "Add(", "Len(&self): int", "Sweep(")
	for _, l := range mem.Answer {
		if strings.Contains(l, "certs") {
			t.Errorf("members mem.Pool lists the package's Pool: %s", l)
		}
	}
}

// TestQueryFindUnwrap: `find unwrap` lands on the compiler's `Must` of
// `?T` and `E!T`, which no source declares, and not on std.simd's `Or`.
func TestQueryFindUnwrap(t *testing.T) {
	t.Parallel()
	dir := testPkg(t, map[string]string{"q.mk": querySource})
	a := queryOne(t, dir, "find", "unwrap")
	answerHas(t, a, "?T.Must  builtin", "E!T.Must  builtin")
	if !a.Found || strings.Contains(a.Text(), ".Or  ") {
		t.Errorf("find unwrap:\n%s", a.Text())
	}
}

// TestQueryMembersPreludeInterface: `members Eq` answers the prelude
// interface's methods, then names std.derive's generator Eq, a function of
// the same name.
func TestQueryMembersPreludeInterface(t *testing.T) {
	t.Parallel()
	dir := testPkg(t, map[string]string{"q.mk": querySource})
	for _, c := range [][2]string{{"Eq", "Eq(&self"}, {"Hash", "Hash(&self"}, {"Format", "Format(&self"}} {
		a := queryOne(t, dir, "members", c[0])
		answerHas(t, a, c[1], "also derive."+c[0]+", a function: ")
		if strings.Contains(a.Text(), "is a function, not a type") {
			t.Errorf("members %s:\n%s", c[0], a.Text())
		}
	}
}

const outLenSource = `struct Out {
    at: int
}

Out.Len(&self): int {
    return self.at
}

Count(buf: mut []u8): int {
    var out := buf
    return out.Len()
}

export Main(sys: &System) {
    var b: [4]u8 = [1, 2, 3, 4]
    Assert(Count(mut b[..]) == Out(at: 4).Len())
}
`

// TestLookupExactNeverFolds: the editor's lookup takes the text at the
// cursor as written, so `out.Len` (a slice local's method) is not the
// package's `Out.Len`, which mk query's case-folded pass would find (as
// std.tls's Out.Len was found for `out.Len()` in std.compress).
func TestLookupExactNeverFolds(t *testing.T) {
	t.Parallel()
	s, _, _ := lspSession(t, writeTree(t, map[string]string{"q.mk": outLenSource}), t.TempDir(), false)
	if it, ok := s.Lookup("out.Len"); !ok || it.Owner != "Out" {
		t.Errorf("Lookup(out.Len), case-folded = %+v, %v; want Out.Len", it, ok)
	}
	if it, ok := s.LookupExact("out.Len"); ok {
		t.Errorf("LookupExact(out.Len) = %+v, want no item", it)
	}
	if it, ok := s.LookupExact("Out.Len"); !ok || it.Owner != "Out" || it.Name != "Len" {
		t.Errorf("LookupExact(Out.Len) = %+v, %v", it, ok)
	}
}

func TestImplKey_NativeCodeView(t *testing.T) {
	const impl = `interface Visit[const N: int] {
    Score(&self): int
}

struct X {
    n: int
}

impl Visit[ARG] for X {
    Score(&self): int {
        return self.n
    }
}

export Main(sys: &System): int {
    x := X(n: 42)
    return x.Score() - 42
}
`
	const generic = `Score[const N: int](n: int): int {
    return n + N
}

export Main(sys: &System): int {
    return Score[ARG](32) - 42
}
`
	const implKey = "main#impl(main.Visit[ARG] for main.X):Score"
	// The aligned procedure record occupies at most 65536 bytes,
	// including a 4-byte header, 35 fixed bytes and the name terminator.
	const maxName = 65536 - 4 - 35 - 1
	const atLimit = maxName - (len(implKey) - len("ARG")) - len("0xa")
	tools := needTools(t)
	readobj := filepath.Join(filepath.Dir(tools.Clang), "llvm-readobj"+filepath.Ext(tools.Clang))
	if _, err := os.Stat(readobj); err != nil {
		notRun(t, "llvm-readobj unavailable: %v", err)
	}
	for _, tc := range []struct {
		name, src, symPrefix string
		zeros                int
		exact                bool
	}{
		{"short", impl, "mk.main#impl(", 0, true},
		{"fits", impl, "mk.main#impl(", atLimit, true},
		{"first_overflow", impl, "mk.main#impl(", atLimit + 1, false},
		{"long_literal", impl, "mk.main#impl(", 65536, false},
		{"plain_generic", generic, "mk.main.Score.", 65536, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			arg := "0x" + strings.Repeat("0", tc.zeros) + "a"
			src := strings.Replace(tc.src, "ARG", arg, 1)
			dir := t.TempDir()
			file := filepath.Join(dir, "main.mk")
			if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			cfg := Config{Root: file, Target: types.X86_64Windows, Profile: types.Dev, Backend: BackendNative, Tools: tools, NoCache: true, Jobs: 2}
			_, _, objs := incBuild(t, cfg, filepath.Join(dir, "score.exe"))
			for _, obj := range objs {
				f, err := pe.NewFile(bytes.NewReader(obj))
				if err != nil {
					t.Fatal(err)
				}
				for _, sym := range f.Symbols {
					if sym.SectionNumber <= 0 || !strings.HasPrefix(sym.Name, tc.symPrefix) {
						continue
					}
					path := filepath.Join(dir, "score.obj")
					if err := os.WriteFile(path, obj, 0o644); err != nil {
						t.Fatal(err)
					}
					out, err := exec.Command(readobj, "--codeview", path).CombinedOutput()
					if err != nil {
						t.Fatalf("llvm-readobj --codeview: %v\n%s", err, out[max(0, len(out)-512):])
					}
					report := string(out)
					// This compilation record identifies the direct emitter,
					// so LLVM fallback cannot make the regression pass.
					if !strings.Contains(report, "VersionName: mk\n") {
						t.Fatal("Score was not emitted by the native backend")
					}
					var found bool
					for _, entry := range strings.Split(report, "GlobalProcSym {")[1:] {
						record, _, _ := strings.Cut(entry, "}\n")
						if !strings.Contains(record, "LinkageName: "+sym.Name+"\n") {
							continue
						}
						_, display, ok := strings.Cut(record, "DisplayName: ")
						display, _, _ = strings.Cut(display, "\n")
						if !ok || display == "" || len(display) > maxName {
							t.Fatalf("Score has no bounded CodeView display name, got %d bytes", len(display))
						}
						if tc.exact {
							want := strings.Replace(implKey, "ARG", arg, 1)
							if display != want {
								t.Fatalf("CodeView changed Score's exact %d-byte name", len(want))
							}
						}
						found = true
						break
					}
					if !found {
						t.Fatal("CodeView is missing Score's procedure record")
					}
					return
				}
			}
			t.Fatal("no object defines Score")
		})
	}
}
