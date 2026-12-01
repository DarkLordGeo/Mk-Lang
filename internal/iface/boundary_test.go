// Why: verifies that versioned boundary records and private SCC sidecar records
// round-trip canonically, stay insensitive to unsorted input, and reject stale
// versions or malformed bytes as cache misses.
//
// What: unit tests for EncodeBoundary, DecodeBoundary, BoundaryDigest,
// PrivateUnitRecord, and PrivateUnitCacheKey.
//
// How: constructs boundary summaries including >64 parameters, multi-step path
// origins, empty field overrides, and verifies bit-identical round-trips and
// fail-closed decoding on mutated headers/payloads.

package iface

import (
	"bytes"
	"testing"

	"mk/internal/source"
	"mk/internal/types"
)

func TestBoundaryRecordRoundTripAndCanonical(t *testing.T) {
	if got, ok := DecodeBoundary(EncodeBoundary(nil)); !ok || got != nil {
		t.Fatalf("nil round-trip = (%v, %v), want (nil, true)", got, ok)
	}
	if hNil, hEmpty := BoundaryDigest(nil), BoundaryDigest(&types.BoundarySummary{}); hNil == hEmpty {
		t.Fatal("nil and empty BoundarySummary should digest distinctly")
	}

	b1 := &types.BoundarySummary{NumParams: 70}
	p1, ok := b1.AddPathOrigin(2, []uint32{3, 1})
	if !ok {
		t.Fatal("AddPathOrigin(2, [3, 1]) failed")
	}
	p2, ok := b1.AddPathOrigin(1, []uint32{0})
	if !ok {
		t.Fatal("AddPathOrigin(1, [0]) failed")
	}
	retWhole := b1.EnsureReturn(true, 0)
	retWhole.Shared.Set(b1.HeldOrigin(1))
	retWhole.Exclusive.Set(p1)
	retWhole.Shared.Set(b1.HeldOrigin(70))
	retField0 := b1.EnsureReturn(false, 0)
	retField0.Shared.Set(p2)
	// Explicit empty field override must survive encoding when whole is non-empty.
	_ = b1.EnsureReturn(false, 1)

	w1 := b1.EnsureWrite(3, []uint32{2})
	w1.Shared.Set(types.OriginIDStaticRO)
	w1.Exclusive.Set(b1.BehindAnyOrigin(70))
	b1.WriteGlobal.Exclusive.Set(types.OriginIDGlobalWritable)
	b1.MustEndOnSuccess = []types.ParamIndex{5, 1}

	enc1 := EncodeBoundary(b1)
	dec1, ok := DecodeBoundary(enc1)
	if !ok || dec1 == nil {
		t.Fatalf("DecodeBoundary failed: %v", ok)
	}
	if !dec1.Equal(b1) {
		t.Fatalf("decoded summary differs:\n got %+v\nwant %+v", dec1, b1)
	}
	if BoundaryDigest(b1) != BoundaryDigest(dec1) {
		t.Fatal("BoundaryDigest changed across EncodeBoundary/DecodeBoundary")
	}

	// Build logically equivalent summary in reversed insertion order.
	b2 := &types.BoundarySummary{NumParams: 70}
	p2b, _ := b2.AddPathOrigin(1, []uint32{0})
	p1b, _ := b2.AddPathOrigin(2, []uint32{3, 1})
	_ = b2.EnsureReturn(false, 1)
	rf0 := b2.EnsureReturn(false, 0)
	rf0.Shared.Set(p2b)
	rw := b2.EnsureReturn(true, 0)
	rw.Shared.Set(b2.HeldOrigin(70))
	rw.Shared.Set(b2.HeldOrigin(1))
	rw.Exclusive.Set(p1b)
	w2 := b2.EnsureWrite(3, []uint32{2})
	w2.Exclusive.Set(b2.BehindAnyOrigin(70))
	w2.Shared.Set(types.OriginIDStaticRO)
	b2.WriteGlobal.Exclusive.Set(types.OriginIDGlobalWritable)
	b2.MustEndOnSuccess = []types.ParamIndex{1, 5, 1}

	enc2 := EncodeBoundary(b2)
	if !bytes.Equal(enc1, enc2) {
		t.Fatal("EncodeBoundary bytes depend on insertion order")
	}
	if BoundaryDigest(b1) != BoundaryDigest(b2) {
		t.Fatal("BoundaryDigest depends on insertion order")
	}
}

func TestBoundaryRecordRejectsStaleOrCorrupt(t *testing.T) {
	bs := &types.BoundarySummary{NumParams: 2}
	bs.EnsureReturn(true, 0).Shared.Set(bs.HeldOrigin(1))
	enc := EncodeBoundary(bs)

	// Stale magic / stale version.
	badMagic := bytes.Clone(enc)
	badMagic[0] = 'X'
	if _, ok := DecodeBoundary(badMagic); ok {
		t.Fatal("DecodeBoundary accepted bad magic")
	}
	badVer := bytes.Clone(enc)
	badVer[4] = 99
	if _, ok := DecodeBoundary(badVer); ok {
		t.Fatal("DecodeBoundary accepted stale version")
	}
	// Truncated or trailing garbage.
	if _, ok := DecodeBoundary(enc[:len(enc)-1]); ok {
		t.Fatal("DecodeBoundary accepted truncated payload")
	}
	if _, ok := DecodeBoundary(append(bytes.Clone(enc), 0)); ok {
		t.Fatal("DecodeBoundary accepted trailing bytes")
	}
	// Out-of-range origin bit encoded directly in wire bytes.
	var e Encoder
	e.raw(boundaryMagic[:])
	e.Uvarint(BoundaryRecordVersion)
	e.Bool(true)      // present
	e.Uvarint(1)      // NumParams = 1 (maxOrigins = 5)
	e.Uvarint(0)      // PathOrigins
	e.Uvarint(0)      // Returns
	e.Uvarint(0)      // Writes
	e.Uvarint(1)      // WriteGlobal.Shared words = 1
	e.Uvarint(1 << 6) // bit 6 >= maxOrigins (5)
	e.Uvarint(0)      // WriteGlobal.Exclusive words = 0
	e.Uvarint(0)      // MustEndOnSuccess
	if _, ok := DecodeBoundary(e.Out()); ok {
		t.Fatal("DecodeBoundary accepted out-of-range origin bit")
	}
}

func TestPrivateUnitRecordRoundTripAndValidation(t *testing.T) {
	bs := &types.BoundarySummary{NumParams: 1}
	bs.EnsureReturn(true, 0).Shared.Set(bs.HeldOrigin(1))
	rec := &PrivateUnitRecord{
		Boundary:  bs,
		LocalDeps: []types.Key{types.ItemKey("a", "Z"), types.ItemKey("a", "A"), types.ItemKey("a", "A")},
		SCCSize:   2,
		SelfLoop:  true,
		SCCDigest: source.HashString("test", "scc"),
	}
	enc := EncodePrivateUnitRecord(rec)
	dec, ok := DecodePrivateUnitRecord(enc)
	if !ok || dec == nil {
		t.Fatalf("DecodePrivateUnitRecord failed")
	}
	if dec.SCCSize != 2 || !dec.SelfLoop || dec.SCCDigest != rec.SCCDigest {
		t.Fatalf("decoded metadata mismatch: %+v", dec)
	}
	if len(dec.LocalDeps) != 2 || dec.LocalDeps[0].String() != "a.A" || dec.LocalDeps[1].String() != "a.Z" {
		t.Fatalf("LocalDeps not sorted/deduped: %+v", dec.LocalDeps)
	}
	if !dec.Boundary.Equal(bs) {
		t.Fatalf("decoded Boundary mismatch: %+v", dec.Boundary)
	}
	badVer := bytes.Clone(enc)
	badVer[4] = 42
	if _, ok := DecodePrivateUnitRecord(badVer); ok {
		t.Fatal("DecodePrivateUnitRecord accepted stale version")
	}
	k1 := PrivateUnitCacheKey(source.HashString("fn", "1"))
	k2 := PrivateUnitCacheKey(source.HashString("fn", "2"))
	if k1 == k2 {
		t.Fatal("PrivateUnitCacheKey collided")
	}
}
