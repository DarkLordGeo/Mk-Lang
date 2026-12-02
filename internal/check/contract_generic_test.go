// Why: a generic callee's parameter types name its type parameters, so
// whether a call in a contract passes an Io is known only at the call's
// instance; and a method named by two bounds of a type parameter has no one
// meaning, whichever bound is listed first.
// What: TestContractIoGenericInstance, TestContractIoGenericCrossModule,
// TestContractIoGenericLoaded (E0101 through an instance's arguments),
// TestBoundMethodAmbiguous, TestBoundMethodAmbiguousFacts,
// TestBoundMethodAmbiguousCrossModule and TestBoundMethodLoaded (E0206
// ambiguous-member across bounds).
// How: small modules through runBodyCases, two-module worlds whose read
// sets are inspected, and callers checked against callees from source and
// loaded from their interfaces, whose diagnostics and bodies must agree.

package check

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"mk/internal/types"
)

func TestContractIoGenericInstance(t *testing.T) {
	t.Parallel()
	const ctx = "struct Ctx {\n\tio: Io\n}\n\n"
	const ready = " {\n\treturn true\n}\n\n"
	const ready2 = "Ready2[T](x: &T): bool" + ready
	const holder = "struct Holder[T] {\n\tv: T\n}\n\nHolder[T].Ready(&self): bool" + ready
	runBodyCases(t, []bodyCase{
		{"an inferred argument", ioPred(ready2, "io: &Io", "Ready2(io)"), "E0101@6:11"},
		{"an explicit argument", ioPred(ready2, "io: &Io", "Ready2[Io](io)"), "E0101@6:11"},
		{"an argument holding Io", ioPred(ctx+ready2, "c: &Ctx", "Ready2(c)"), "E0101@10:11"},
		{"an optional argument", ioPred("Ready1[T](x: T): bool"+ready, "o: ?Io", "Ready1(o)"), "E0101@6:11"},
		{"a generic struct's method", ioPred(holder, "h: &Holder[Io]", "h.Ready()"), "E0101@10:11"},
		{"a generic struct's method, namespace form", ioPred(holder, "h: &Holder[Io]", "Holder.Ready(h)"), "E0101@10:11"},
		{"a generic struct's method over a struct", ioPred(ctx+holder, "h: &Holder[Ctx]", "h.Ready()"), "E0101@14:11"},
		{"a generic type's argument, as for any callee", ioPred("struct Tag[T] {\n\tn: int\n}\n\nReady3[T](x: &Tag[T]): bool"+ready, "g: &Tag[Io]", "Ready3(g)"), "E0101@10:11"},
		{"a generic method's own argument", ioPred("struct P {\n\tn: int\n}\n\nP.Ready[T](&self, x: &T): bool"+ready, "p: &P, io: &Io", "p.Ready(io)"), "E0101@10:11"},
		{"an ensures", ready2 + "F(io: &Io, a: int): int\n\tensures Ready2(io)\n{\n\treturn a\n}\n", "E0101@6:10"},
		{"an invariant", "struct Ctx {\n\tio: Io\n\tinvariant Ready2(self)\n}\n\n" + ready2, "E0101@3:12"},
		// No parameter of the instance holds an Io: still allowed.
		{"a plain argument", ioPred(ready2, "n: &int", "Ready2(n)"), ""},
		{"a plain generic struct's method", ioPred(holder, "h: &Holder[int]", "h.Ready()"), ""},
		{"Io as an argument no parameter carries", ioPred("Size[T](): bool"+ready, "io: &Io", "Size[Io]()"), ""},
	})
}

// ioLib is a library with a private-Io struct, a generic function and a
// generic struct with a method.
const ioLib = "export struct Ctx {\n\tio: Io\n}\n\nexport struct Holder[T] {\n\tv: T\n}\n\n" +
	"export Holder[T].Ready(&self): bool {\n\treturn true\n}\n\nexport Ready2[T](x: &T): bool {\n\treturn true\n}\n"

// TestContractIoGenericCrossModule: an instance over another module's
// struct with a private Io field holds an Io, and the caller records that
// it read the struct's fields.
func TestContractIoGenericCrossModule(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, param, call, want string }{
		{"a function over a struct", "c: &iolib.Ctx", "iolib.Ready2(c)", "E0101@4:11"},
		{"a function over Io", "io: &Io", "iolib.Ready2(io)", "E0101@4:11"},
		{"a method over Io", "h: &iolib.Holder[Io]", "h.Ready()", "E0101@4:11"},
		{"a method over a struct", "h: &iolib.Holder[iolib.Ctx]", "h.Ready()", "E0101@4:11"},
		{"no Io", "n: &int", "iolib.Ready2(n)", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, true)
			w.add("iolib", opt{}, ioLib)
			b := checkBody(t, w, tc.want, "import iolib\n\n"+ioPred("", tc.param, tc.call))
			if !strings.Contains(tc.param, "Ctx") {
				return
			}
			found := false
			for _, id := range b.m.Units() {
				for _, r := range w.c.Check(b.m, id).Reads.Sorted() {
					if r.Kind == types.ReadFields && r.Key.String() == "iolib.Ctx" {
						found = true
					}
				}
			}
			if !found {
				t.Fatalf("the predicate does not record reading iolib.Ctx's fields")
			}
		})
	}
}

// TestContractIoGenericLoaded: a callee module loaded from its interface
// gives the caller the diagnostics and bodies (read sets included) a callee
// checked from source does, so warm and cold checks agree.
func TestContractIoGenericLoaded(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, param, call string }{
		{"a function over a struct", "c: &iolib.Ctx", "iolib.Ready2(c)"},
		{"a method over Io", "h: &iolib.Holder[Io]", "h.Ready()"},
		{"a method over a struct", "h: &iolib.Holder[iolib.Ctx]", "h.Ready()"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, _ := loadWorld(t)
			lib := w.add("iolib", opt{}, ioLib)
			app := w.add("app", opt{stopBefore: true}, "import iolib\n\n"+ioPred("", tc.param, tc.call))
			want := checkApp(t, w, w.c, app)
			if !bytes.Contains(want.json, []byte("E0101")) {
				t.Fatalf("from source, no E0101: %s", want.json)
			}
			c2, _ := loadedChecker(t, w, w.core, w.mods["lib"].id, lib.id)
			got := checkApp(t, w, c2, app)
			sameApp(t, w, got, want)
		})
	}
}

// sameApp fails t when two checks of one importer differ in diagnostics or
// bodies.
func sameApp(t *testing.T, w *world, got, want checkedApp) {
	t.Helper()
	if !bytes.Equal(got.json, want.json) {
		t.Errorf("diagnostics differ:\nSignatures: %s\nLoad:       %s", want.json, got.json)
	}
	if len(got.bodies) != len(want.bodies) {
		t.Fatalf("%d units, want %d", len(got.bodies), len(want.bodies))
	}
	for i := range want.bodies {
		if !reflect.DeepEqual(got.bodies[i], want.bodies[i]) {
			t.Errorf("unit %s differs after Load", w.items.Get(want.bodies[i].Item).Key)
		}
	}
}

// boundCall is decls, then the generic function F[T: bounds] whose body
// calls x.M(): the call's M is at line lines(decls)+2, column 11.
func boundCall(decls, bounds string) string {
	return decls + "F[T: " + bounds + "](x: &T): int {\n\treturn x.M()\n}\n"
}

func TestBoundMethodAmbiguous(t *testing.T) {
	t.Parallel()
	const a = "interface A {\n\tM(&self): int\n}\n\n"
	const b = "interface B {\n\tM(&self): int\n}\n\n"
	const n = "interface N {\n\tK(&self): int\n}\n\n"
	const conv = "interface Conv[U] {\n\tM(&self): U\n}\n\n"
	runBodyCases(t, []bodyCase{
		{"two bounds", boundCall(a+b, "A + B"), "E0206@10:11"},
		{"two bounds, the other order", boundCall(a+b, "B + A"), "E0206@10:11"},
		{"three bounds, two declare it", boundCall(a+n+b, "A + N + B"), "E0206@14:11"},
		{"one generic interface, two arguments", conv + "F[T: Conv[int] + Conv[str]](x: &T): int {\n\treturn x.M()\n}\n", "E0206@6:11"},
		{"a generic struct's method", a + b + "struct S[T: A + B] {\n\tv: T\n}\n\nS[T].G(&self): int {\n\treturn self.v.M()\n}\n", "E0206@14:16"},
		// One bound declares it: no ambiguity.
		{"one bound declares it", boundCall(a+n, "A + N"), ""},
		{"one bound", boundCall(a, "A"), ""},
		{"one interface listed twice", boundCall(a, "A + A"), ""},
		{"one generic interface listed twice", conv + "F[T: Conv[int] + Conv[int]](x: &T): int {\n\treturn x.M()\n}\n", ""},
		{"one generic interface, one argument", conv + "F[T: Conv[int]](x: &T): int {\n\treturn x.M()\n}\n", ""},
		{"no bound declares it", boundCall(n, "N"), "E0703@6:11"},
	})
}

// TestBoundMethodAmbiguousFacts: the E0206 names each interface as a
// candidate, in (module path, item key) order whatever the bound order.
func TestBoundMethodAmbiguousFacts(t *testing.T) {
	t.Parallel()
	const decls = "interface A {\n\tM(&self): int\n}\n\ninterface B {\n\tM(&self): int\n}\n\n"
	var first string
	for _, bounds := range []string{"A + B", "B + A"} {
		w := newWorld(t, true)
		b := checkBody(t, w, "E0206@10:11", boundCall(decls, bounds))
		d := b.bodyDiags(t)[0]
		if got := fact(d, "reason"); got != "ambiguous-member" {
			t.Fatalf("%s: reason %q, want ambiguous-member", bounds, got)
		}
		if !strings.Contains(d.Message, "more than one bound of `T`") {
			t.Fatalf("%s: message %q", bounds, d.Message)
		}
		got := fact(d, "candidates")
		if strings.Count(got, "@") != 2 {
			t.Fatalf("%s: candidates %s, want the two interfaces", bounds, got)
		}
		if first == "" {
			first = got
		} else if got != first {
			t.Fatalf("candidates %s with %s, %s with A + B", got, bounds, first)
		}
	}
}

const ifaceA = "export interface A {\n\tM(&self): int\n}\n\nimpl A for int {\n\tM(&self): int {\n\t\treturn 1\n\t}\n}\n"
const ifaceB = "export interface B {\n\tM(&self): int\n}\n\nimpl B for int {\n\tM(&self): int {\n\t\treturn 2\n\t}\n}\n"
const ifaceBOther = "export interface B {\n\tK(&self): int\n}\n\nimpl B for int {\n\tK(&self): int {\n\t\treturn 2\n\t}\n}\n"

// TestBoundMethodAmbiguousCrossModule: bounds from two modules that both
// declare the method are E0206 in either order; when only one declares
// it, the caller still records reading the other bound's signature, so
// it is checked again when that interface gains the method.
func TestBoundMethodAmbiguousCrossModule(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, b, bounds, want string }{
		{"both declare it", ifaceB, "ifa.A + ifb.B", "E0206@5:11"},
		{"both declare it, the other order", ifaceB, "ifb.B + ifa.A", "E0206@5:11"},
		{"one declares it", ifaceBOther, "ifa.A + ifb.B", ""},
		{"one declares it, the other order", ifaceBOther, "ifb.B + ifa.A", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, true)
			w.add("ifa", opt{}, ifaceA)
			w.add("ifb", opt{}, tc.b)
			b := checkBody(t, w, tc.want, "import ifa\nimport ifb\n\n"+boundCall("", tc.bounds))
			seen := map[string]bool{}
			for _, id := range b.m.Units() {
				for _, r := range w.c.Check(b.m, id).Reads.Sorted() {
					if r.Kind == types.ReadSignature {
						seen[r.Key.String()] = true
					}
				}
			}
			if !seen["ifa.A"] || !seen["ifb.B"] {
				t.Fatalf("signature reads %v, want ifa.A and ifb.B", seen)
			}
		})
	}
}

// TestBoundMethodLoaded: interfaces loaded from their modules' interfaces
// give the caller the diagnostics and bodies they give from source.
func TestBoundMethodLoaded(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, b, bounds, want string }{
		{"ambiguous", ifaceB, "ifa.A + ifb.B", "E0206"},
		{"ambiguous, the other order", ifaceB, "ifb.B + ifa.A", "E0206"},
		{"one declares it", ifaceBOther, "ifb.B + ifa.A", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, _ := loadWorld(t)
			ia := w.add("ifa", opt{}, ifaceA)
			ib := w.add("ifb", opt{}, tc.b)
			app := w.add("app", opt{stopBefore: true}, "import ifa\nimport ifb\n\n"+boundCall("", tc.bounds))
			want := checkApp(t, w, w.c, app)
			if (tc.want != "") != bytes.Contains(want.json, []byte("E0206")) {
				t.Fatalf("from source, want %q: %s", tc.want, want.json)
			}
			c2, _ := loadedChecker(t, w, w.core, w.mods["lib"].id, ia.id, ib.id)
			sameApp(t, w, checkApp(t, w, c2, app), want)
		})
	}
}
