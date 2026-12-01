// Why: BoundarySummary, multi-target into, ReadPrivateFlow, and BoundFreeze are
// shared semantic contracts; canonicalization, hashing, and equality must be
// deterministic and independent of insertion order.
//
// What: tests for BoundarySummary (origins, 64-path cap, canonicalize, clone,
// equal, hash), Param/FnParam multi-target into, Store.Equal, ReadPrivateFlow,
// and BoundFreeze / MeetsFreeze.
//
// How: builds summaries in contrasting orders, exercises bitset growth beyond
// 64 bits and the 64-entry B(i,path) cap, and checks equality and hashes.

package types

import (
	"slices"
	"testing"

	"mk/internal/source"
)

func TestBoundarySummaryCanonicalAndHash(t *testing.T) {
	t.Parallel()
	if (*BoundarySummary)(nil).IsEmpty() != true {
		t.Fatal("nil BoundarySummary must be empty")
	}
	if !(*BoundarySummary)(nil).Equal(nil) {
		t.Fatal("nil == nil failed")
	}
	if (*BoundarySummary)(nil).Equal(&BoundarySummary{}) {
		t.Fatal("nil must not equal non-nil")
	}

	s1 := &BoundarySummary{NumParams: 2}
	p1A, ok1 := s1.AddPathOrigin(2, []uint32{1, 0})
	p1B, ok2 := s1.AddPathOrigin(1, []uint32{0})
	if !ok1 || !ok2 {
		t.Fatal("AddPathOrigin failed within cap")
	}

	rField := s1.EnsureReturn(false, 2)
	rField.Shared.Set(OriginIDLocal)
	rField.Shared.Set(p1A)
	rWhole := s1.EnsureReturn(true, 0)
	rWhole.Exclusive.Set(s1.HeldOrigin(1))
	// Empty return row should be dropped by Canonicalize.
	_ = s1.EnsureReturn(false, 9)

	w2 := s1.EnsureWrite(2, []uint32{1})
	w2.Exclusive.Set(p1B)
	w1 := s1.EnsureWrite(1, nil)
	w1.Shared.Set(OriginIDStaticRO)
	s1.WriteGlobal.Shared.Set(OriginIDGlobalWritable)
	s1.MustEndOnSuccess = []ParamIndex{2, 1, 2, NoParam}

	// Build s2 with reversed insertion order and duplicate rows.
	s2 := &BoundarySummary{NumParams: 2}
	p2B, _ := s2.AddPathOrigin(1, []uint32{0})
	p2A, _ := s2.AddPathOrigin(2, []uint32{1, 0})
	s2.EnsureReturn(true, 0).Exclusive.Set(s2.HeldOrigin(1))
	s2.EnsureReturn(false, 2).Shared.Set(p2A)
	s2.Returns = append(s2.Returns, ReturnDest{Whole: false, Field: 2, OriginPair: OriginPair{Shared: func() OriginBits {
		var b OriginBits
		b.Set(OriginIDLocal)
		return b
	}()}})
	s2.EnsureWrite(1, nil).Shared.Set(OriginIDStaticRO)
	s2.EnsureWrite(2, []uint32{1}).Exclusive.Set(p2B)
	s2.WriteGlobal.Shared.Set(OriginIDGlobalWritable)
	s2.MustEndOnSuccess = []ParamIndex{1, 2}

	if !s1.Equal(s2) {
		t.Fatal("summaries built in different orders must be equal")
	}
	if s1.Hash() != s2.Hash() {
		t.Fatal("equal summaries produced different hashes")
	}

	c := s1.Clone()
	c.Canonicalize()
	if !c.Equal(s1) || len(c.Returns) != 2 || !c.Returns[0].Whole || c.Returns[1].Field != 2 {
		t.Fatalf("unexpected canonical returns: %+v", c.Returns)
	}
	if !slices.Equal(c.MustEndOnSuccess, []ParamIndex{1, 2}) {
		t.Fatalf("MustEndOnSuccess = %v, want [1 2]", c.MustEndOnSuccess)
	}
	if got := c.Origin(c.HeldOrigin(1)); got.Kind != OriginHeld || got.Param != 1 {
		t.Fatalf("Origin(H(1)) = %+v", got)
	}
	if got := c.Origin(c.BehindAnyOrigin(2)); got.Kind != OriginBehindAny || got.Param != 2 {
		t.Fatalf("Origin(B(2,*)) = %+v", got)
	}
	// Mutating clone must not affect s1.
	c.WriteGlobal.Exclusive.Set(OriginIDLocal)
	if s1.Equal(c) || s1.Hash() == c.Hash() {
		t.Fatal("mutating clone changed original or failed to change hash")
	}
}

func TestBoundarySummaryPathCapAndBitsetGrowth(t *testing.T) {
	t.Parallel()
	s := &BoundarySummary{NumParams: 4}
	for i := uint32(0); i < MaxBoundaryPathOrigins; i++ {
		id, ok := s.AddPathOrigin(1, []uint32{i / 8, i % 8})
		if !ok {
			t.Fatalf("path %d rejected before cap", i)
		}
		if id < NumFixedOrigins+2*s.NumParams {
			t.Fatalf("unexpected id %d", id)
		}
		s.WriteGlobal.Shared.Set(id)
	}
	// Adding one more past 64 must fall back to B(2, *) with ok=false.
	fb, ok := s.AddPathOrigin(2, []uint32{9, 9})
	if ok || fb != s.BehindAnyOrigin(2) {
		t.Fatalf("past-cap AddPathOrigin = (%d, %v), want (%d, false)", fb, ok, s.BehindAnyOrigin(2))
	}
	// Exceeding 2 path steps also falls back to B(2, *).
	fb2, ok2 := s.AddPathOrigin(2, []uint32{1, 2, 3})
	if ok2 || fb2 != s.BehindAnyOrigin(2) {
		t.Fatalf("3-step AddPathOrigin = (%d, %v), want (%d, false)", fb2, ok2, s.BehindAnyOrigin(2))
	}
	if len(s.WriteGlobal.Shared) < 2 {
		t.Fatalf("expected multi-word bitset for >64 origins, got %d words", len(s.WriteGlobal.Shared))
	}
	var count int
	s.WriteGlobal.Shared.ForEach(func(uint32) { count++ })
	if count != MaxBoundaryPathOrigins {
		t.Fatalf("ForEach visited %d bits, want %d", count, MaxBoundaryPathOrigins)
	}
}

func TestReadPrivateFlowAndBoundFreeze(t *testing.T) {
	t.Parallel()
	if ReadPrivateFlow == 0 || ReadPrivateFlow >= numReadKinds || ReadPrivateFlow.String() != "private-flow" {
		t.Fatalf("ReadPrivateFlow = %d (%q)", ReadPrivateFlow, ReadPrivateFlow.String())
	}
	if ReadPrivateFlow.IsNegative() {
		t.Fatal("ReadPrivateFlow must not be negative")
	}
	var rs ReadSet
	rs.Add(Read{Kind: ReadPrivateFlow, Key: ItemKey("m", "Helper"), Hash: source.HashString("t", "b")})
	if rs.Len() != 1 || rs.Sorted()[0].Kind != ReadPrivateFlow {
		t.Fatalf("ReadSet failed to record ReadPrivateFlow: %+v", rs.Sorted())
	}

	if BoundFreeze.String() != "Freeze" {
		t.Fatalf("BoundFreeze.String() = %q", BoundFreeze.String())
	}
	if !(Shape{Freeze: true, LoanInterior: false}).MeetsFreeze() {
		t.Fatal("Shape{Freeze: true} must satisfy Freeze")
	}
	if (Shape{Freeze: true, LoanInterior: true}).MeetsFreeze() {
		t.Fatal("Shape with LoanInterior must not satisfy Freeze")
	}
	if !(Facts{Freeze: true, LoanInterior: false}).MeetsFreeze() {
		t.Fatal("Facts{Freeze: true} must satisfy Freeze")
	}
	if (Facts{Freeze: true, LoanInterior: true}).MeetsFreeze() {
		t.Fatal("Facts with LoanInterior must not satisfy Freeze")
	}
}

func TestMultiTargetIntoAndStorePath(t *testing.T) {
	t.Parallel()
	w := newWorld()
	ri := w.tab.Ref(I32)
	s := Signature{
		Params: []Param{
			{Name: w.in.Intern("a"), Type: ri},
			{Name: w.in.Intern("b"), Type: ri},
			{Name: w.in.Intern("x"), Type: ri, Into: 1, IntoTargets: []IntoTarget{{Param: 1, Path: []FieldStep{{Field: 0, Type: ri}}}, {Param: 2}}},
		},
		Result: Void,
		Flows: Flows{
			Stores: []Store{{From: 3, Into: 1, IntoPath: []FieldStep{{Field: 1, Type: ri}}}},
		},
	}
	if !s.Param(3).HasInto() || len(s.Param(3).AllIntoTargets()) != 2 {
		t.Fatalf("unexpected Param.AllIntoTargets: %+v", s.Param(3).AllIntoTargets())
	}
	ft := s.FnType(w.tab)
	got := w.tab.TypeString(ft, nil)
	if got != "fn(&i32, &i32, &i32 into $1.0, $2)" {
		t.Fatalf("TypeString = %q", got)
	}
	stA := Store{From: 1, Into: 2, IntoPath: []FieldStep{{Field: 0, Type: I32}}}
	stB := Store{From: 1, Into: 2, IntoPath: []FieldStep{{Field: 0, Type: I32}}}
	stC := Store{From: 1, Into: 2}
	if !stA.Equal(stB) || stA.Equal(stC) {
		t.Fatal("Store.Equal failed")
	}
}
