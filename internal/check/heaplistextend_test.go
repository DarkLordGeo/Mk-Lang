// Why: HeapList[T].Extend, HeapList[T].Resize, List[T].Extend and
// List[T].Resize copy elements, so T must be Plain.
// What: TestHeapListExtendPlain, TestListExtendPlain, TestListResizePlain,
// TestHeapListResizePlain.
// How: checks the body against the implicit `T: Plain` and calls with plain
// and non-plain elements.

package check

import "testing"

// TestHeapListExtendPlain: std.core's `HeapList[T].Extend`
// copies its slice's elements, so its body sees an implicit `T: Plain`
// (a copy that needs it, here `CopyFrom`, checks clean) and every call whose
// element is not plain is E0701 at the method name, by a value or in the
// namespace form.
func TestHeapListExtendPlain(t *testing.T) {
	t.Parallel()
	core := fakePrelude() + "export Slice[T].CopyFrom(mut self, src: []T) {\n}\n" +
		"export struct HeapList[T] {\n\tn: int\n}\n" +
		"export HeapList[T].Extend(mut self, xs: []T, d: mut []T) {\n\td.CopyFrom(xs)\n}\n" +
		"export HeapList[T].Other(mut self, xs: []T) {\n}\n"
	for _, tc := range []struct{ name, src, want string }{
		{"plain", "F(l: mut HeapList[int], xs: []int, d: mut []int) {\n\tl.Extend(xs, d)\n}\n", ""},
		{"plain struct", "struct P {\n\tn: int\n}\n\nF(l: mut HeapList[P], xs: []P, d: mut []P) {\n\tl.Extend(xs, d)\n}\n", ""},
		{"not plain", "F(l: mut HeapList[Box[int]], xs: []Box[int], d: mut []Box[int]) {\n\tl.Extend(xs, d)\n}\n", "E0701@2:4"},
		{"not plain, namespace form", "F(l: mut HeapList[Box[int]], xs: []Box[int], d: mut []Box[int]) {\n\tHeapList[Box[int]].Extend(l, xs, d)\n}\n", "E0701@2:21"},
		{"generic caller, unbounded", "F[T](l: mut HeapList[T], xs: []T, d: mut []T) {\n\tl.Extend(xs, d)\n}\n", "E0701@2:4"},
		{"generic caller, plain", "F[T: Plain](l: mut HeapList[T], xs: []T, d: mut []T) {\n\tl.Extend(xs, d)\n}\n", ""},
		{"another method has no bound", "F(l: mut HeapList[Box[int]], xs: []Box[int]) {\n\tl.Other(xs)\n}\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorldCore(t, true, core)
			core := w.mods["std.core"]
			if got := codes(w, core.bodyDiags(t)); got != "" {
				t.Fatalf("std.core bodies: %s", got)
			}
			checkBody(t, w, tc.want, tc.src)
		})
	}
}

// TestListResizePlain: std.core's `List[T].Resize` writes copies of x, so its
// body sees an implicit `T: Plain` (a call that needs it, here `Copy`, checks
// clean) and every call whose element is not plain is E0701 at the method
// name, by a value or in the namespace form.
func TestListResizePlain(t *testing.T) {
	t.Parallel()
	core := fakePrelude() + "export struct List[T] {\n\tn: int\n}\n" +
		"Copy[U: Plain](x: U) {\n}\n" +
		"export List[T].Resize(mut self, n: int, x: T) {\n\tCopy(x)\n}\n" +
		"export List[T].Other(mut self, x: T) {\n}\n"
	for _, tc := range []struct{ name, src, want string }{
		{"plain", "F(l: mut List[int]) {\n\tl.Resize(3, 7)\n}\n", ""},
		{"not plain", "F(l: mut List[Box[int]], x: Box[int]) {\n\tl.Resize(3, x)\n}\n", "E0701@2:4"},
		{"not plain, namespace form", "F(l: mut List[Box[int]], x: Box[int]) {\n\tList[Box[int]].Resize(l, 3, x)\n}\n", "E0701@2:17"},
		{"generic caller, unbounded", "F[T](l: mut List[T], x: T) {\n\tl.Resize(3, x)\n}\n", "E0701@2:4"},
		{"generic caller, plain", "F[T: Plain](l: mut List[T], x: T) {\n\tl.Resize(3, x)\n\tl.Resize(4, x)\n}\n", ""},
		{"another method has no bound", "F(l: mut List[Box[int]], x: Box[int]) {\n\tl.Other(x)\n}\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorldCore(t, true, core)
			core := w.mods["std.core"]
			if got := codes(w, core.bodyDiags(t)); got != "" {
				t.Fatalf("std.core bodies: %s", got)
			}
			checkBody(t, w, tc.want, tc.src)
		})
	}
}

// TestListExtendPlain: std.core's `List[T].Extend` copies its slice's
// elements as HeapList's does, so its body sees an implicit `T: Plain` (its
// `CopyFrom` checks clean) and every call whose element is not plain is
// E0701 at the method name, and so is a HeapList Resize of a non-plain
// element.
func TestListExtendPlain(t *testing.T) {
	t.Parallel()
	core := fakePrelude() + "export Slice[T].CopyFrom(mut self, src: []T) {\n}\n" +
		"export struct List[T] {\n\tn: int\n}\n" +
		"export List[T].Extend(mut self, xs: []T, d: mut []T) {\n\td.CopyFrom(xs)\n}\n" +
		"export struct HeapList[T] {\n\tn: int\n}\n" +
		"export HeapList[T].Resize(mut self, x: T) {\n}\n"
	for _, tc := range []struct{ name, src, want string }{
		{"plain", "F(l: mut List[u8], xs: []u8, d: mut []u8) {\n\tl.Extend(xs, d)\n}\n", ""},
		{"not plain", "F(l: mut List[Box[int]], xs: []Box[int], d: mut []Box[int]) {\n\tl.Extend(xs, d)\n}\n", "E0701@2:4"},
		{"not plain, namespace form", "F(l: mut List[Box[int]], xs: []Box[int], d: mut []Box[int]) {\n\tList[Box[int]].Extend(l, xs, d)\n}\n", "E0701@2:17"},
		{"generic caller, unbounded", "F[T](l: mut List[T], xs: []T, d: mut []T) {\n\tl.Extend(xs, d)\n}\n", "E0701@2:4"},
		{"generic caller, plain", "F[T: Plain](l: mut List[T], xs: []T, d: mut []T) {\n\tl.Extend(xs, d)\n}\n", ""},
		{"HeapList.Resize is bounded too", "F(l: mut HeapList[Box[int]], x: Box[int]) {\n\tl.Resize(x)\n}\n", "E0701@2:4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorldCore(t, true, core)
			core := w.mods["std.core"]
			if got := codes(w, core.bodyDiags(t)); got != "" {
				t.Fatalf("std.core bodies: %s", got)
			}
			checkBody(t, w, tc.want, tc.src)
		})
	}
}

// TestSmallListExtendPlain: std.coll's `SmallList[T, N].Extend` and
// `HeapSmallList[T, N].Extend` copy slice elements, so their bodies see
// implicit `T: Plain` and non-plain or unbounded generic calls reject with E0701.
func TestSmallListExtendPlain(t *testing.T) {
	t.Parallel()
	core := fakePrelude() + "export Slice[T].CopyFrom(mut self, src: []T) {\n}\n"
	coll := "import std.core\n" +
		"export struct SmallList[T, const N: int] {\n\tn: int\n}\n" +
		"export SmallList[T, N].Extend(mut self, xs: []T, d: mut []T) {\n\td.CopyFrom(xs)\n}\n" +
		"export SmallList[T, N].Other(mut self, xs: []T) {\n}\n" +
		"export struct HeapSmallList[T, const N: int] {\n\tn: int\n}\n" +
		"export HeapSmallList[T, N].Extend(mut self, xs: []T, d: mut []T) {\n\td.CopyFrom(xs)\n}\n" +
		"export HeapSmallList[T, N].Other(mut self, xs: []T) {\n}\n"
	for _, tc := range []struct{ name, src, want string }{
		{"plain SmallList", "import std.coll\nF(l: mut coll.SmallList[int, 4], xs: []int, d: mut []int) {\n\tl.Extend(xs, d)\n}\n", ""},
		{"plain HeapSmallList", "import std.coll\nF(l: mut coll.HeapSmallList[int, 4], xs: []int, d: mut []int) {\n\tl.Extend(xs, d)\n}\n", ""},
		{"not plain SmallList", "import std.coll\nF(l: mut coll.SmallList[Box[int], 4], xs: []Box[int], d: mut []Box[int]) {\n\tl.Extend(xs, d)\n}\n", "E0701@3:4"},
		{"not plain HeapSmallList", "import std.coll\nF(l: mut coll.HeapSmallList[Box[int], 4], xs: []Box[int], d: mut []Box[int]) {\n\tl.Extend(xs, d)\n}\n", "E0701@3:4"},
		{"not plain namespace", "import std.coll\nF(l: mut coll.SmallList[Box[int], 4], xs: []Box[int], d: mut []Box[int]) {\n\tcoll.SmallList[Box[int], 4].Extend(l, xs, d)\n}\n", "E0701@3:30"},
		{"generic caller unbounded", "import std.coll\nF[T](l: mut coll.HeapSmallList[T, 4], xs: []T, d: mut []T) {\n\tl.Extend(xs, d)\n}\n", "E0701@3:4"},
		{"generic caller plain", "import std.coll\nF[T: Plain](l: mut coll.HeapSmallList[T, 4], xs: []T, d: mut []T) {\n\tl.Extend(xs, d)\n}\n", ""},
		{"other method has no bound", "import std.coll\nF(l: mut coll.SmallList[Box[int], 4], xs: []Box[int]) {\n\tl.Other(xs)\n}\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorldCore(t, true, core)
			w.add("std.coll", opt{std: true}, coll)
			for _, p := range []string{"std.core", "std.coll"} {
				if got := codes(w, w.mods[p].bodyDiags(t)); got != "" {
					t.Fatalf("%s bodies: %s", p, got)
				}
			}
			checkBody(t, w, tc.want, tc.src)
		})
	}
}

// TestHeapListResizePlain: std.core's `HeapList[T].Resize` writes copies of
// x as List's does, so its body sees an implicit `T: Plain` (a call that
// needs it, here `Copy`, checks clean) and every call whose element is not
// plain is E0701 at the method name, by a value or in the namespace form.
func TestHeapListResizePlain(t *testing.T) {
	t.Parallel()
	core := fakePrelude() + "export struct HeapList[T] {\n\tn: int\n}\n" +
		"Copy[U: Plain](x: U) {\n}\n" +
		"export HeapList[T].Resize(mut self, a: &Alloc, n: int, x: T) {\n\tCopy(x)\n}\n" +
		"export HeapList[T].Other(mut self, x: T) {\n}\n"
	for _, tc := range []struct{ name, src, want string }{
		{"plain", "F(l: mut HeapList[int], a: &Alloc) {\n\tl.Resize(a, 3, 7)\n}\n", ""},
		{"not plain", "F(l: mut HeapList[Box[int]], a: &Alloc, x: Box[int]) {\n\tl.Resize(a, 3, x)\n}\n", "E0701@2:4"},
		{"not plain, namespace form", "F(l: mut HeapList[Box[int]], a: &Alloc, x: Box[int]) {\n\tHeapList[Box[int]].Resize(l, a, 3, x)\n}\n", "E0701@2:21"},
		{"generic caller, unbounded", "F[T](l: mut HeapList[T], a: &Alloc, x: T) {\n\tl.Resize(a, 3, x)\n}\n", "E0701@2:4"},
		{"generic caller, plain", "F[T: Plain](l: mut HeapList[T], a: &Alloc, x: T) {\n\tl.Resize(a, 3, x)\n\tl.Resize(a, 4, x)\n}\n", ""},
		{"another method has no bound", "F(l: mut HeapList[Box[int]], x: Box[int]) {\n\tl.Other(x)\n}\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorldCore(t, true, core)
			core := w.mods["std.core"]
			if got := codes(w, core.bodyDiags(t)); got != "" {
				t.Fatalf("std.core bodies: %s", got)
			}
			checkBody(t, w, tc.want, tc.src)
		})
	}
}
