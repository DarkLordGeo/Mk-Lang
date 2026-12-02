// Why: when polymorphization's body hash cannot find a callee's instance by
// its key, it must hash what tells callees apart: the callee's exact generic
// arguments (never the &T placeholder of the caller's refMap) and the
// features it inherits. Otherwise two callers of different callees hash
// alike and may share one body.
//
// What: TestPolyMissHashesExact (a bodiless callee and a callee with a body,
// each at &i32 and at &i64; a callee from a baseline and from an avx2
// caller) and its control TestPolyHitHashesClass.
//
// How: collects each world, removes the callee's keys from the table's
// index, and calls structBodyHash on the two callers' bodies with their own
// refMaps, as polymorphize's refinement step does.

package mono

import (
	"strings"
	"testing"

	"mk/internal/source"
	"mk/internal/types"
)

// polyMissSrc declares a bodiless callee Probe, a callee with a body Leaf,
// and their callers, reached at i32 and i64 and from an avx2 function.
const polyMissSrc = `Probe[U: Plain](x: U): int

Outer[T](x: &T): int {
    return Probe(x)
}

Leaf[U: Plain](x: U): int {
    return 7
}

CallLeaf[T](x: &T): int {
    return Leaf(x)
}

Root(): int {
    a := i32(1)
    b := i64(2)
    return Outer(&a) + Outer(&b) + CallLeaf(&a) + CallLeaf(&b)
}

Fast(): int cpu "avx2" {
    a := i32(1)
    return Outer(&a)
}
`

// polyMissWorld collects polyMissSrc and returns the table with a collector
// over the same Env.
func polyMissWorld(t *testing.T) (*collector, *Instances) {
	t.Helper()
	sw := newSrcWorldAt(t, "std.p", true, polyMissSrc)
	opt := Options{Target: types.X86_64Windows}
	in, ds := sw.collect(t, opt, sw.limitRoots()...)
	if len(ds) != 0 {
		t.Fatalf("diagnostics: %v %s", ds[0].Code, ds[0].Message)
	}
	c := &collector{env: sw.world, opt: opt.withDefaults(), index: map[string]int{}, plainIndex: map[types.ItemID]int{}, lits: newLiterals(sw.world)}
	return c, in
}

// polyInst is the List index of the instance named name.
func polyInst(t *testing.T, in *Instances, name string) int {
	t.Helper()
	var names []string
	for i := range in.List {
		if in.List[i].Name == name {
			return i
		}
		names = append(names, in.List[i].Name)
	}
	t.Fatalf("no instance %s among %s", name, strings.Join(names, ", "))
	return -1
}

// dropKeys removes from in's index every key of an instance whose name
// starts with prefix, and fails unless one was removed.
func dropKeys(t *testing.T, in *Instances, prefix string) {
	t.Helper()
	n := 0
	for k, i := range in.index {
		if strings.HasPrefix(in.List[i].Name, prefix) {
			delete(in.index, k)
			n++
		}
	}
	if n == 0 {
		t.Fatalf("no indexed instance named %s...", prefix)
	}
}

// refinedHash is structBodyHash of instance i, as polymorphize's refinement
// step computes it with classOf.
func refinedHash(t *testing.T, c *collector, in *Instances, i int, classOf []int) source.Hash {
	t.Helper()
	inst := &in.List[i]
	p := c.buildPolyPlan(inst.Item)
	if p == nil || !p.eligible || inst.Body == nil {
		t.Fatalf("%s is not eligible for sharing", inst.Name)
	}
	_, rmap, ok := c.polyInstanceKey(inst, p)
	if !ok {
		t.Fatalf("%s has no poly key", inst.Name)
	}
	return c.structBodyHash(inst.Body, inst.CPU, rmap, in, classOf)
}

func identityClasses(n int) []int {
	cls := make([]int, n)
	for i := range cls {
		cls[i] = i
	}
	return cls
}

// TestPolyMissHashesExact: with the callee's keys gone from the index, two
// callers whose bodies differ only in the callee they call hash apart.
func TestPolyMissHashesExact(t *testing.T) {
	for _, tc := range []struct {
		name   string
		a, b   string
		callee string
	}{
		// Probe[&i32] and Probe[&i64]: refMap gives &i32 and &i64 one tag.
		{"pointer argument", "std.p.Outer[i32]", "std.p.Outer[i64]", "std.p.Probe["},
		// Probe[&i32] and Probe[&i32] inheriting avx2: only the features differ.
		{"inherited features", "std.p.Outer[i32]", "std.p.Outer[i32] @cpu(avx,avx2)", "std.p.Probe["},
		// Leaf[&i32] and Leaf[&i64], a callee with a body.
		{"callee with a body", "std.p.CallLeaf[i32]", "std.p.CallLeaf[i64]", "std.p.Leaf["},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, in := polyMissWorld(t)
			a, b := polyInst(t, in, tc.a), polyInst(t, in, tc.b)
			dropKeys(t, in, tc.callee)
			cls := identityClasses(len(in.List))
			ha, hb := refinedHash(t, c, in, a, cls), refinedHash(t, c, in, b, cls)
			if ha == hb {
				t.Errorf("%s and %s hash alike with %s... unindexed", tc.a, tc.b, tc.callee)
			}
			// The same body hashes alike: the hash is a function of the body.
			if refinedHash(t, c, in, a, cls) != ha {
				t.Errorf("%s hashes differently twice", tc.a)
			}
		})
	}
}

// TestPolyHitHashesClass: with the callees indexed and both in one class,
// the two callers hash alike, so the body hashes TestPolyMissHashesExact
// compares differ by the callee alone.
func TestPolyHitHashesClass(t *testing.T) {
	for _, tc := range []struct {
		name             string
		a, b             string
		calleeA, calleeB string
	}{
		{"pointer argument", "std.p.Outer[i32]", "std.p.Outer[i64]", "std.p.Probe[&i32]", "std.p.Probe[&i64]"},
		{"inherited features", "std.p.Outer[i32]", "std.p.Outer[i32] @cpu(avx,avx2)", "std.p.Probe[&i32]", "std.p.Probe[&i32] @cpu(avx,avx2)"},
		{"callee with a body", "std.p.CallLeaf[i32]", "std.p.CallLeaf[i64]", "std.p.Leaf[&i32]", "std.p.Leaf[&i64]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, in := polyMissWorld(t)
			a, b := polyInst(t, in, tc.a), polyInst(t, in, tc.b)
			ca, cb := polyInst(t, in, tc.calleeA), polyInst(t, in, tc.calleeB)
			cls := identityClasses(len(in.List))
			if refinedHash(t, c, in, a, cls) == refinedHash(t, c, in, b, cls) {
				t.Errorf("%s and %s hash alike with %s and %s in different classes", tc.a, tc.b, tc.calleeA, tc.calleeB)
			}
			cls[cb] = cls[ca]
			if refinedHash(t, c, in, a, cls) != refinedHash(t, c, in, b, cls) {
				t.Errorf("%s and %s hash apart with %s and %s in one class", tc.a, tc.b, tc.calleeA, tc.calleeB)
			}
		})
	}
}
