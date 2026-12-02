// Why: private algebraic boundary summaries and their module-local SCC cache
// metadata must persist deterministically across sessions and reject stale or
// corrupt versions as clean cache misses.
//
// What: versioned canonical binary encoding, validation, decoding, and SHA-256
// digesting for types.BoundarySummary (EncodeBoundary, DecodeBoundary,
// BoundaryDigest) and per-unit SCC flow cache sidecars (PrivateUnitRecord,
// EncodePrivateUnitRecord, DecodePrivateUnitRecord, PrivateUnitCacheKey).
//
// How: writes explicit format magic and version tags before canonical sorted
// boundary rows and validates every structural invariant (param indices, path
// step bounds, origin bounds, and trailing EOF) on decode.

package iface

import (
	"slices"

	"mk/internal/source"
	"mk/internal/types"
)

// BoundaryRecordVersion is the version of the standalone BoundarySummary
// binary record; bumping it causes stale entries to fail closed as misses.
const BoundaryRecordVersion uint64 = 1

// PrivateUnitRecordVersion is the version of PrivateUnitRecord; bumping it
// invalidates cached private flow SCC sidecars cleanly.
const PrivateUnitRecordVersion uint64 = 2

var (
	boundaryMagic    = [4]byte{'M', 'K', 'B', 1}
	privateUnitMagic = [4]byte{'M', 'K', 'P', 1}
)

// BoundaryDigest returns the canonical semantic SHA-256 digest of b without
// mutating b. A nil summary yields the canonical absent digest.
func BoundaryDigest(b *types.BoundarySummary) source.Hash {
	if b == nil {
		return (*types.BoundarySummary)(nil).Hash()
	}
	cp := b.Clone()
	cp.Canonicalize()
	return cp.Hash()
}

// EncodeBoundary encodes b in canonical versioned form. It does not mutate b.
func EncodeBoundary(b *types.BoundarySummary) []byte {
	var e Encoder
	e.raw(boundaryMagic[:])
	e.Uvarint(BoundaryRecordVersion)
	writeVersionedBoundary(&e, b)
	return e.Out()
}

// DecodeBoundary decodes and validates a canonical versioned BoundarySummary
// record. Version mismatches, corrupt bytes, or violated invariants return
// (nil, false). A valid absent summary returns (nil, true).
func DecodeBoundary(raw []byte) (*types.BoundarySummary, bool) {
	if len(raw) < len(boundaryMagic) || [4]byte(raw[:4]) != boundaryMagic {
		return nil, false
	}
	d := NewDecoder(raw[4:])
	if v := d.Uvarint(); d.Err != nil || v != BoundaryRecordVersion {
		return nil, false
	}
	b, ok := readVersionedBoundary(d)
	if !ok || d.Err != nil || d.off != len(d.buf) {
		return nil, false
	}
	return b, true
}

func writeVersionedBoundary(e *Encoder, b *types.BoundarySummary) {
	if b == nil {
		e.Bool(false)
		return
	}
	cp := b.Clone()
	cp.Canonicalize()
	e.Bool(true)
	e.Uvarint(uint64(cp.NumParams))
	e.Uvarint(uint64(len(cp.PathOrigins)))
	for _, po := range cp.PathOrigins {
		e.Uvarint(uint64(po.Param))
		e.Uvarint(uint64(len(po.Path)))
		for _, s := range po.Path {
			e.Uvarint(uint64(s))
		}
	}
	e.Uvarint(uint64(len(cp.Returns)))
	for _, r := range cp.Returns {
		e.Bool(r.Whole)
		e.Uvarint(uint64(r.Field))
		writeOriginPair(e, r.OriginPair)
	}
	e.Uvarint(uint64(len(cp.Writes)))
	for _, wd := range cp.Writes {
		e.Uvarint(uint64(wd.Param))
		e.Uvarint(uint64(len(wd.Path)))
		for _, s := range wd.Path {
			e.Uvarint(uint64(s))
		}
		writeOriginPair(e, wd.OriginPair)
	}
	writeOriginPair(e, cp.WriteGlobal)
	e.Uvarint(uint64(len(cp.MustEndOnSuccess)))
	for _, p := range cp.MustEndOnSuccess {
		e.Uvarint(uint64(p))
	}
}

func readVersionedBoundary(d *Decoder) (*types.BoundarySummary, bool) {
	if !d.Bool() {
		return nil, d.Err == nil
	}
	np := d.Uvarint()
	if d.Err != nil || np > 1<<20 {
		return nil, false
	}
	b := &types.BoundarySummary{NumParams: uint32(np)}
	npo := d.Uvarint()
	if d.Err != nil || npo > types.MaxBoundaryPathOrigins {
		return nil, false
	}
	if npo > 0 {
		b.PathOrigins = make([]types.BoundaryPathOrigin, npo)
	}
	for i := range b.PathOrigins {
		p := d.Uvarint()
		ns := d.Uvarint()
		if d.Err != nil || p == 0 || p > np || ns == 0 || ns > types.MaxBoundaryPathSteps {
			return nil, false
		}
		path := make([]uint32, ns)
		for j := range path {
			path[j] = uint32(d.Uvarint())
		}
		b.PathOrigins[i] = types.BoundaryPathOrigin{Param: types.ParamIndex(p), Path: path}
	}
	maxOrig := uint32(b.OriginCount())
	nr := d.Uvarint()
	if d.Err != nil || nr > 1<<20 {
		return nil, false
	}
	if nr > 0 {
		b.Returns = make([]types.ReturnDest, nr)
	}
	for i := range b.Returns {
		whole := d.Bool()
		fld := d.Uvarint()
		pair, ok := readOriginPairChecked(d, maxOrig)
		if !ok {
			return nil, false
		}
		b.Returns[i] = types.ReturnDest{Whole: whole, Field: uint32(fld), OriginPair: pair}
	}
	nw := d.Uvarint()
	if d.Err != nil || nw > 1<<20 {
		return nil, false
	}
	if nw > 0 {
		b.Writes = make([]types.WriteDest, nw)
	}
	for i := range b.Writes {
		p := d.Uvarint()
		ns := d.Uvarint()
		if d.Err != nil || p == 0 || p > np || ns > types.MaxBoundaryPathSteps {
			return nil, false
		}
		var path []uint32
		if ns > 0 {
			path = make([]uint32, ns)
			for j := range path {
				path[j] = uint32(d.Uvarint())
			}
		}
		pair, ok := readOriginPairChecked(d, maxOrig)
		if !ok {
			return nil, false
		}
		b.Writes[i] = types.WriteDest{Param: types.ParamIndex(p), Path: path, OriginPair: pair}
	}
	wg, ok := readOriginPairChecked(d, maxOrig)
	if !ok {
		return nil, false
	}
	b.WriteGlobal = wg
	nm := d.Uvarint()
	if d.Err != nil || nm > np {
		return nil, false
	}
	if nm > 0 {
		b.MustEndOnSuccess = make([]types.ParamIndex, nm)
	}
	for i := range b.MustEndOnSuccess {
		p := d.Uvarint()
		if d.Err != nil || p == 0 || p > np {
			return nil, false
		}
		b.MustEndOnSuccess[i] = types.ParamIndex(p)
	}
	if d.Err != nil {
		return nil, false
	}
	b.Canonicalize()
	return b, true
}

func writeOriginPair(e *Encoder, op types.OriginPair) {
	writeOriginBits(e, op.Shared)
	writeOriginBits(e, op.Exclusive)
}

func writeOriginBits(e *Encoder, ob types.OriginBits) {
	w := len(ob)
	for w > 0 && ob[w-1] == 0 {
		w--
	}
	e.Uvarint(uint64(w))
	for i := range w {
		e.Uvarint(ob[i])
	}
}

func readOriginPairChecked(d *Decoder, maxOrigins uint32) (types.OriginPair, bool) {
	sh, ok := readOriginBitsChecked(d, maxOrigins)
	if !ok {
		return types.OriginPair{}, false
	}
	ex, ok := readOriginBitsChecked(d, maxOrigins)
	if !ok {
		return types.OriginPair{}, false
	}
	return types.OriginPair{Shared: sh, Exclusive: ex}, true
}

func readOriginBitsChecked(d *Decoder, maxOrigins uint32) (types.OriginBits, bool) {
	nw := d.Uvarint()
	if d.Err != nil || nw > 1<<16 {
		return nil, false
	}
	maxWords := (uint64(maxOrigins) + 63) / 64
	if nw > maxWords {
		return nil, false
	}
	if nw == 0 {
		return nil, true
	}
	ob := make(types.OriginBits, nw)
	for i := range ob {
		ob[i] = d.Uvarint()
	}
	if d.Err != nil {
		return nil, false
	}
	badBit := false
	ob.ForEach(func(bit uint32) {
		if bit >= maxOrigins {
			badBit = true
		}
	})
	if badBit {
		return nil, false
	}
	return ob, true
}

// PrivateUnitRecord stores the versioned boundary summary and module-local SCC
// metadata of a reusable unit alongside its cached FuncResult, and the
// unit's Signature.SharedBeforeFail, which stage 7 computed and a reuse of
// the unit restores.
type PrivateUnitRecord struct {
	Boundary         *types.BoundarySummary
	LocalDeps        []types.Key
	SCCSize          uint32
	SelfLoop         bool
	SCCDigest        source.Hash
	SharedBeforeFail []uint32
}

// PrivateUnitCacheKey derives the store key for r paired with funcKey.
func PrivateUnitCacheKey(funcKey source.Hash) source.Hash {
	var e Encoder
	e.String("privflow")
	e.Uvarint(PrivateUnitRecordVersion)
	e.Hash(funcKey)
	return e.sum(DomKey)
}

// EncodePrivateUnitRecord encodes r in canonical versioned binary form.
func EncodePrivateUnitRecord(r *PrivateUnitRecord) []byte {
	var e Encoder
	e.raw(privateUnitMagic[:])
	e.Uvarint(PrivateUnitRecordVersion)
	if r == nil {
		e.Bool(false)
		return e.Out()
	}
	e.Bool(true)
	writeVersionedBoundary(&e, r.Boundary)
	deps := slices.Clone(r.LocalDeps)
	slices.SortFunc(deps, func(a, b types.Key) int { return a.Compare(b) })
	deps = compactSortedKeys(deps)
	e.Uvarint(uint64(len(deps)))
	for _, k := range deps {
		writeKey(&e, k)
	}
	e.Uvarint(uint64(r.SCCSize))
	e.Bool(r.SelfLoop)
	e.Hash(r.SCCDigest)
	e.Uvarint(uint64(len(r.SharedBeforeFail)))
	for _, k := range r.SharedBeforeFail {
		e.Uvarint(uint64(k))
	}
	return e.Out()
}

// DecodePrivateUnitRecord decodes and validates a PrivateUnitRecord bytes slice.
func DecodePrivateUnitRecord(raw []byte) (*PrivateUnitRecord, bool) {
	if len(raw) < len(privateUnitMagic) || [4]byte(raw[:4]) != privateUnitMagic {
		return nil, false
	}
	d := NewDecoder(raw[4:])
	if v := d.Uvarint(); d.Err != nil || v != PrivateUnitRecordVersion {
		return nil, false
	}
	if !d.Bool() {
		return nil, d.Err == nil && d.off == len(d.buf)
	}
	bs, ok := readVersionedBoundary(d)
	if !ok {
		return nil, false
	}
	nd := d.Uvarint()
	if d.Err != nil || nd > 1<<20 {
		return nil, false
	}
	var deps []types.Key
	if nd > 0 {
		deps = make([]types.Key, nd)
		for i := range deps {
			deps[i] = readKey(d)
		}
	}
	sccSize := d.Uvarint()
	selfLoop := d.Bool()
	sccDigest := d.Hash()
	shared := readSharedBeforeFail(d, 1<<16)
	if d.Err != nil || d.off != len(d.buf) || sccSize > 1<<20 {
		return nil, false
	}
	return &PrivateUnitRecord{
		Boundary:         bs,
		LocalDeps:        deps,
		SCCSize:          uint32(sccSize),
		SelfLoop:         selfLoop,
		SCCDigest:        sccDigest,
		SharedBeforeFail: shared,
	}, true
}

func compactSortedKeys(in []types.Key) []types.Key {
	if len(in) <= 1 {
		return in
	}
	out := in[:1]
	for _, k := range in[1:] {
		if k.Compare(out[len(out)-1]) != 0 {
			out = append(out, k)
		}
	}
	return out
}

func writeKey(e *Encoder, k types.Key) {
	e.String(k.String())
}

func readKey(d *Decoder) types.Key {
	return types.KeyFromString(d.String())
}
