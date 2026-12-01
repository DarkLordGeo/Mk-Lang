// Why: private-to-private borrow verification needs a positional algebraic
// lifetime summary so callers can check loans, writes, and ended parameters
// without re-analyzing callee bodies or leaking private facts into public APIs.
//
// What: OriginBits, OriginPair, BoundaryOrigin, BoundaryPathOrigin, ReturnDest,
// WriteDest, BoundarySummary, and canonicalize/clone/equal/hash helpers.
//
// How: origins use a positional dictionary starting with LOCAL=0, STATIC_RO=1,
// GLOBAL_WRITABLE=2, then H(i) and B(i,*) per parameter i (1-based), then up
// to 64 canonical 2-step B(i,path) origins; destination rows hold growable
// []uint64 bitsets for shared and exclusive origins.

package types

import (
	"cmp"
	"math/bits"
	"slices"

	"mk/internal/source"
)

// Built-in origin dictionary indices and bounds for BoundarySummary.
const (
	OriginIDLocal          uint32 = 0
	OriginIDStaticRO       uint32 = 1
	OriginIDGlobalWritable uint32 = 2
	// NumFixedOrigins is the count of built-in non-parameter origins (0..2).
	NumFixedOrigins uint32 = 3

	// MaxBoundaryPathOrigins caps distinct 2-step B(i, path) origins per summary.
	MaxBoundaryPathOrigins = 64
	// MaxBoundaryPathSteps caps field steps in a tracked B(i, path) or Write(i, path).
	MaxBoundaryPathSteps = 2
)

// OriginKind classifies an entry in a BoundarySummary's origin dictionary.
type OriginKind uint8

const (
	// OriginLocal is a callee-local stack/frame origin (index 0).
	OriginLocal OriginKind = iota
	// OriginStaticRO is a read-only static origin (index 1).
	OriginStaticRO
	// OriginGlobalWritable is a writable global origin (index 2).
	OriginGlobalWritable
	// OriginHeld is H(Param): held directly from parameter Param (1-based).
	OriginHeld
	// OriginBehindAny is B(Param, *): behind parameter Param through any path.
	OriginBehindAny
	// OriginBehindPath is B(Param, Path): behind parameter Param along Path.
	OriginBehindPath
)

// BoundaryOrigin describes one entry of a BoundarySummary's origin dictionary.
type BoundaryOrigin struct {
	Kind  OriginKind
	Param ParamIndex
	Path  []uint32
}

// BoundaryPathOrigin is one tracked B(Param, Path) origin (up to 2 field steps).
type BoundaryPathOrigin struct {
	Param ParamIndex
	Path  []uint32
}

// OriginBits is a growable bitset over origin dictionary IDs. Trailing zero
// words are stripped in canonical form so an empty bitset is nil.
type OriginBits []uint64

// Set sets bit id in b, growing the word slice as needed.
func (b *OriginBits) Set(id uint32) {
	w := int(id / 64)
	if w >= len(*b) {
		grown := make([]uint64, w+1)
		copy(grown, *b)
		*b = grown
	}
	(*b)[w] |= uint64(1) << (id % 64)
}

// Has reports whether bit id is set in b.
func (b OriginBits) Has(id uint32) bool {
	w := int(id / 64)
	if w >= len(b) {
		return false
	}
	return b[w]&(uint64(1)<<(id%64)) != 0
}

// IsEmpty reports whether no bit is set in b.
func (b OriginBits) IsEmpty() bool {
	for _, w := range b {
		if w != 0 {
			return false
		}
	}
	return true
}

// Trim strips trailing zero words so canonical empty bitsets are nil.
func (b *OriginBits) Trim() {
	n := len(*b)
	for n > 0 && (*b)[n-1] == 0 {
		n--
	}
	if n == 0 {
		*b = nil
		return
	}
	*b = (*b)[:n]
}

// Union adds all bits from o into b and keeps b trimmed.
func (b *OriginBits) Union(o OriginBits) {
	if len(o) == 0 {
		return
	}
	if len(o) > len(*b) {
		grown := make([]uint64, len(o))
		copy(grown, *b)
		*b = grown
	}
	for i, w := range o {
		(*b)[i] |= w
	}
	b.Trim()
}

// Intersects reports whether b and o share at least one set bit.
func (b OriginBits) Intersects(o OriginBits) bool {
	n := min(len(b), len(o))
	for i := 0; i < n; i++ {
		if b[i]&o[i] != 0 {
			return true
		}
	}
	return false
}

// Clone returns a canonical copy of b (nil when empty).
func (b OriginBits) Clone() OriginBits {
	out := slices.Clone(b)
	out.Trim()
	return out
}

// Equal reports whether b and o contain the exact same set bits.
func (b OriginBits) Equal(o OriginBits) bool {
	n := max(len(b), len(o))
	for i := 0; i < n; i++ {
		var aw, bw uint64
		if i < len(b) {
			aw = b[i]
		}
		if i < len(o) {
			bw = o[i]
		}
		if aw != bw {
			return false
		}
	}
	return true
}

// ForEach calls fn for every set bit in ascending order.
func (b OriginBits) ForEach(fn func(id uint32)) {
	for wi, w := range b {
		for w != 0 {
			bit := bits.TrailingZeros64(w)
			fn(uint32(wi*64 + bit))
			w &= w - 1
		}
	}
}

func (b OriginBits) remap(table []uint32) OriginBits {
	var out OriginBits
	b.ForEach(func(id uint32) {
		if int(id) < len(table) {
			out.Set(table[id])
		}
	})
	out.Trim()
	return out
}

// OriginPair holds the shared and exclusive origin bitsets for one destination.
type OriginPair struct {
	Shared    OriginBits
	Exclusive OriginBits
}

// IsEmpty reports whether both Shared and Exclusive are empty.
func (p OriginPair) IsEmpty() bool { return p.Shared.IsEmpty() && p.Exclusive.IsEmpty() }

// Clone returns a deep canonical copy of p.
func (p OriginPair) Clone() OriginPair {
	return OriginPair{Shared: p.Shared.Clone(), Exclusive: p.Exclusive.Clone()}
}

// Equal reports whether p and o hold identical shared and exclusive bits.
func (p OriginPair) Equal(o OriginPair) bool {
	return p.Shared.Equal(o.Shared) && p.Exclusive.Equal(o.Exclusive)
}

// Union merges o into p.
func (p *OriginPair) Union(o OriginPair) {
	p.Shared.Union(o.Shared)
	p.Exclusive.Union(o.Exclusive)
}

// Trim canonicalizes both bitsets.
func (p *OriginPair) Trim() {
	p.Shared.Trim()
	p.Exclusive.Trim()
}

func (p *OriginPair) remap(table []uint32) {
	p.Shared = p.Shared.remap(table)
	p.Exclusive = p.Exclusive.remap(table)
}

// ReturnDest records the shared and exclusive origins reaching either the
// whole return value (Whole == true, Field == 0) or result field Field.
type ReturnDest struct {
	Whole bool
	Field uint32
	OriginPair
}

// WriteDest records the shared and exclusive origins written into parameter
// Param along field path Path (empty for the parameter itself / wildcard).
type WriteDest struct {
	Param ParamIndex
	Path  []uint32
	OriginPair
}

// BoundarySummary is a private function's positional algebraic lifetime
// contract. It is never included in public API hashes (APIHash / mk.sig) or
// fn types.
type BoundarySummary struct {
	NumParams        uint32
	PathOrigins      []BoundaryPathOrigin
	Returns          []ReturnDest
	Writes           []WriteDest
	WriteGlobal      OriginPair
	MustEndOnSuccess []ParamIndex
}

// HeldOrigin returns the origin dictionary index of H(p).
func (s *BoundarySummary) HeldOrigin(p ParamIndex) uint32 {
	if p == NoParam || uint32(p) > s.NumParams {
		source.ICEf(source.Span{}, "BoundarySummary.HeldOrigin: param %d out of 1..%d", p, s.NumParams)
	}
	return NumFixedOrigins + 2*(uint32(p)-1)
}

// BehindAnyOrigin returns the origin dictionary index of B(p, *).
func (s *BoundarySummary) BehindAnyOrigin(p ParamIndex) uint32 {
	if p == NoParam || uint32(p) > s.NumParams {
		source.ICEf(source.Span{}, "BoundarySummary.BehindAnyOrigin: param %d out of 1..%d", p, s.NumParams)
	}
	return NumFixedOrigins + 2*(uint32(p)-1) + 1
}

// OriginCount returns the total number of origins in s's dictionary.
func (s *BoundarySummary) OriginCount() int {
	if s == nil {
		return int(NumFixedOrigins)
	}
	return int(NumFixedOrigins) + 2*int(s.NumParams) + len(s.PathOrigins)
}

// Origin returns the BoundaryOrigin descriptor for dictionary ID id.
func (s *BoundarySummary) Origin(id uint32) BoundaryOrigin {
	switch id {
	case OriginIDLocal:
		return BoundaryOrigin{Kind: OriginLocal}
	case OriginIDStaticRO:
		return BoundaryOrigin{Kind: OriginStaticRO}
	case OriginIDGlobalWritable:
		return BoundaryOrigin{Kind: OriginGlobalWritable}
	}
	paramSpan := uint32(0)
	if s != nil {
		paramSpan = 2 * s.NumParams
	}
	if id < NumFixedOrigins+paramSpan {
		rel := id - NumFixedOrigins
		p := ParamIndex(rel/2 + 1)
		if rel%2 == 0 {
			return BoundaryOrigin{Kind: OriginHeld, Param: p}
		}
		return BoundaryOrigin{Kind: OriginBehindAny, Param: p}
	}
	idx := int(id - (NumFixedOrigins + paramSpan))
	if s == nil || idx >= len(s.PathOrigins) {
		source.ICEf(source.Span{}, "BoundarySummary.Origin: id %d out of range", id)
	}
	po := s.PathOrigins[idx]
	return BoundaryOrigin{Kind: OriginBehindPath, Param: po.Param, Path: po.Path}
}

// FindPathOrigin looks up B(p, path) in s's PathOrigins without mutating s.
func (s *BoundarySummary) FindPathOrigin(p ParamIndex, path []uint32) (uint32, bool) {
	if s == nil {
		return 0, false
	}
	base := NumFixedOrigins + 2*s.NumParams
	for i, po := range s.PathOrigins {
		if po.Param == p && slices.Equal(po.Path, path) {
			return base + uint32(i), true
		}
	}
	return 0, false
}

// AddPathOrigin returns the dictionary ID of B(p, path), adding it if
// PathOrigins has fewer than MaxBoundaryPathOrigins entries and path has at
// most MaxBoundaryPathSteps steps. When the path cap or step cap is exceeded,
// it falls back to B(p, *) and returns ok=false.
func (s *BoundarySummary) AddPathOrigin(p ParamIndex, path []uint32) (uint32, bool) {
	if p == NoParam || uint32(p) > s.NumParams {
		source.ICEf(source.Span{}, "BoundarySummary.AddPathOrigin: param %d out of 1..%d", p, s.NumParams)
	}
	if len(path) == 0 || len(path) > MaxBoundaryPathSteps {
		return s.BehindAnyOrigin(p), false
	}
	if id, ok := s.FindPathOrigin(p, path); ok {
		return id, true
	}
	if len(s.PathOrigins) >= MaxBoundaryPathOrigins {
		return s.BehindAnyOrigin(p), false
	}
	s.PathOrigins = append(s.PathOrigins, BoundaryPathOrigin{Param: p, Path: slices.Clone(path)})
	return NumFixedOrigins + 2*s.NumParams + uint32(len(s.PathOrigins)-1), true
}

// EnsureReturn returns a pointer to the ReturnDest OriginPair for (whole, field),
// appending a new entry if one does not yet exist.
func (s *BoundarySummary) EnsureReturn(whole bool, field uint32) *OriginPair {
	if whole {
		field = 0
	}
	for i := range s.Returns {
		if s.Returns[i].Whole == whole && s.Returns[i].Field == field {
			return &s.Returns[i].OriginPair
		}
	}
	s.Returns = append(s.Returns, ReturnDest{Whole: whole, Field: field})
	return &s.Returns[len(s.Returns)-1].OriginPair
}

// EnsureWrite returns a pointer to the WriteDest OriginPair for (p, path),
// appending a new entry if one does not yet exist.
func (s *BoundarySummary) EnsureWrite(p ParamIndex, path []uint32) *OriginPair {
	if p == NoParam || uint32(p) > s.NumParams {
		source.ICEf(source.Span{}, "BoundarySummary.EnsureWrite: param %d out of 1..%d", p, s.NumParams)
	}
	for i := range s.Writes {
		if s.Writes[i].Param == p && slices.Equal(s.Writes[i].Path, path) {
			return &s.Writes[i].OriginPair
		}
	}
	s.Writes = append(s.Writes, WriteDest{Param: p, Path: slices.Clone(path)})
	return &s.Writes[len(s.Writes)-1].OriginPair
}

func cmpPathOrigin(a, b BoundaryPathOrigin) int {
	return cmp.Or(cmp.Compare(a.Param, b.Param), slices.Compare(a.Path, b.Path))
}

func cmpReturnDest(a, b ReturnDest) int {
	if a.Whole != b.Whole {
		if a.Whole {
			return -1
		}
		return 1
	}
	return cmp.Compare(a.Field, b.Field)
}

func cmpWriteDest(a, b WriteDest) int {
	return cmp.Or(cmp.Compare(a.Param, b.Param), slices.Compare(a.Path, b.Path))
}

// Canonicalize sorts and deduplicates PathOrigins, remaps destination bitsets
// to canonical origin order, merges and drops empty destination rows, and
// sorts/deduplicates MustEndOnSuccess.
func (s *BoundarySummary) Canonicalize() {
	if s == nil {
		return
	}
	base := NumFixedOrigins + 2*s.NumParams
	total := int(base) + len(s.PathOrigins)
	remap := make([]uint32, total)
	for i := 0; i < int(base); i++ {
		remap[i] = uint32(i)
	}
	if len(s.PathOrigins) > 0 {
		type indexed struct {
			po  BoundaryPathOrigin
			old int
		}
		items := make([]indexed, len(s.PathOrigins))
		for i, po := range s.PathOrigins {
			items[i] = indexed{po: BoundaryPathOrigin{Param: po.Param, Path: slices.Clone(po.Path)}, old: i}
		}
		slices.SortFunc(items, func(a, b indexed) int { return cmpPathOrigin(a.po, b.po) })
		dedup := make([]BoundaryPathOrigin, 0, len(items))
		for _, it := range items {
			if len(dedup) == 0 || cmpPathOrigin(dedup[len(dedup)-1], it.po) != 0 {
				dedup = append(dedup, it.po)
			}
			remap[int(base)+it.old] = base + uint32(len(dedup)-1)
		}
		s.PathOrigins = dedup
	} else {
		s.PathOrigins = nil
	}

	if len(s.Returns) > 0 {
		for i := range s.Returns {
			if s.Returns[i].Whole {
				s.Returns[i].Field = 0
			}
			s.Returns[i].OriginPair.remap(remap)
		}
		slices.SortFunc(s.Returns, cmpReturnDest)
		out := make([]ReturnDest, 0, len(s.Returns))
		for _, r := range s.Returns {
			if r.IsEmpty() {
				continue
			}
			if n := len(out); n > 0 && out[n-1].Whole == r.Whole && out[n-1].Field == r.Field {
				out[n-1].Union(r.OriginPair)
				continue
			}
			out = append(out, r)
		}
		if len(out) == 0 {
			s.Returns = nil
		} else {
			s.Returns = out
		}
	} else {
		s.Returns = nil
	}

	if len(s.Writes) > 0 {
		for i := range s.Writes {
			s.Writes[i].OriginPair.remap(remap)
		}
		slices.SortFunc(s.Writes, cmpWriteDest)
		out := make([]WriteDest, 0, len(s.Writes))
		for _, w := range s.Writes {
			if w.IsEmpty() {
				continue
			}
			if n := len(out); n > 0 && out[n-1].Param == w.Param && slices.Equal(out[n-1].Path, w.Path) {
				out[n-1].Union(w.OriginPair)
				continue
			}
			w.Path = slices.Clone(w.Path)
			out = append(out, w)
		}
		if len(out) == 0 {
			s.Writes = nil
		} else {
			s.Writes = out
		}
	} else {
		s.Writes = nil
	}

	s.WriteGlobal.remap(remap)

	if len(s.MustEndOnSuccess) > 0 {
		filtered := make([]ParamIndex, 0, len(s.MustEndOnSuccess))
		for _, p := range s.MustEndOnSuccess {
			if p != NoParam {
				filtered = append(filtered, p)
			}
		}
		slices.Sort(filtered)
		filtered = slices.Compact(filtered)
		if len(filtered) == 0 {
			s.MustEndOnSuccess = nil
		} else {
			s.MustEndOnSuccess = filtered
		}
	} else {
		s.MustEndOnSuccess = nil
	}
}

// IsEmpty reports whether s is nil or records no returns, writes, global writes,
// or must-end parameters.
func (s *BoundarySummary) IsEmpty() bool {
	if s == nil {
		return true
	}
	for _, r := range s.Returns {
		if !r.IsEmpty() {
			return false
		}
	}
	for _, w := range s.Writes {
		if !w.IsEmpty() {
			return false
		}
	}
	return s.WriteGlobal.IsEmpty() && len(s.MustEndOnSuccess) == 0
}

// Clone returns a deep copy of s, or nil when s is nil.
func (s *BoundarySummary) Clone() *BoundarySummary {
	if s == nil {
		return nil
	}
	out := &BoundarySummary{
		NumParams:        s.NumParams,
		WriteGlobal:      s.WriteGlobal.Clone(),
		MustEndOnSuccess: slices.Clone(s.MustEndOnSuccess),
	}
	if len(s.PathOrigins) > 0 {
		out.PathOrigins = make([]BoundaryPathOrigin, len(s.PathOrigins))
		for i, po := range s.PathOrigins {
			out.PathOrigins[i] = BoundaryPathOrigin{Param: po.Param, Path: slices.Clone(po.Path)}
		}
	}
	if len(s.Returns) > 0 {
		out.Returns = make([]ReturnDest, len(s.Returns))
		for i, r := range s.Returns {
			out.Returns[i] = ReturnDest{Whole: r.Whole, Field: r.Field, OriginPair: r.OriginPair.Clone()}
		}
	}
	if len(s.Writes) > 0 {
		out.Writes = make([]WriteDest, len(s.Writes))
		for i, w := range s.Writes {
			out.Writes[i] = WriteDest{Param: w.Param, Path: slices.Clone(w.Path), OriginPair: w.OriginPair.Clone()}
		}
	}
	return out
}

func (s *BoundarySummary) isCanonical() bool {
	if s == nil {
		return true
	}
	for i, po := range s.PathOrigins {
		if i > 0 && cmpPathOrigin(s.PathOrigins[i-1], po) >= 0 {
			return false
		}
	}
	for i, r := range s.Returns {
		if r.IsEmpty() || (r.Whole && r.Field != 0) || !isTrimmedPair(r.OriginPair) {
			return false
		}
		if i > 0 && cmpReturnDest(s.Returns[i-1], r) >= 0 {
			return false
		}
	}
	for i, w := range s.Writes {
		if w.IsEmpty() || !isTrimmedPair(w.OriginPair) {
			return false
		}
		if i > 0 && cmpWriteDest(s.Writes[i-1], w) >= 0 {
			return false
		}
	}
	if !isTrimmedPair(s.WriteGlobal) {
		return false
	}
	for i, p := range s.MustEndOnSuccess {
		if p == NoParam || (i > 0 && s.MustEndOnSuccess[i-1] >= p) {
			return false
		}
	}
	return true
}

func isTrimmedPair(p OriginPair) bool {
	return (len(p.Shared) == 0 || p.Shared[len(p.Shared)-1] != 0) &&
		(len(p.Exclusive) == 0 || p.Exclusive[len(p.Exclusive)-1] != 0)
}

func (s *BoundarySummary) canonicalView() *BoundarySummary {
	if s == nil || s.isCanonical() {
		return s
	}
	c := s.Clone()
	c.Canonicalize()
	return c
}

// Equal reports whether s and o represent the same canonical summary.
func (s *BoundarySummary) Equal(o *BoundarySummary) bool {
	if s == o {
		return true
	}
	if s == nil || o == nil {
		return false
	}
	a, b := s.canonicalView(), o.canonicalView()
	if a.NumParams != b.NumParams || !a.WriteGlobal.Equal(b.WriteGlobal) ||
		!slices.Equal(a.MustEndOnSuccess, b.MustEndOnSuccess) ||
		len(a.PathOrigins) != len(b.PathOrigins) ||
		len(a.Returns) != len(b.Returns) ||
		len(a.Writes) != len(b.Writes) {
		return false
	}
	for i := range a.PathOrigins {
		if a.PathOrigins[i].Param != b.PathOrigins[i].Param || !slices.Equal(a.PathOrigins[i].Path, b.PathOrigins[i].Path) {
			return false
		}
	}
	for i := range a.Returns {
		if a.Returns[i].Whole != b.Returns[i].Whole || a.Returns[i].Field != b.Returns[i].Field ||
			!a.Returns[i].OriginPair.Equal(b.Returns[i].OriginPair) {
			return false
		}
	}
	for i := range a.Writes {
		if a.Writes[i].Param != b.Writes[i].Param || !slices.Equal(a.Writes[i].Path, b.Writes[i].Path) ||
			!a.Writes[i].OriginPair.Equal(b.Writes[i].OriginPair) {
			return false
		}
	}
	return true
}

// Hash returns the canonical SHA-256 digest of s in the domain "mk.boundary.v1".
func (s *BoundarySummary) Hash() source.Hash {
	h := source.NewHasher("mk.boundary.v1")
	if s == nil {
		h.Bool(false)
		return h.Sum()
	}
	c := s.canonicalView()
	h.Bool(true)
	h.Uvarint(uint64(c.NumParams))
	h.Uvarint(uint64(len(c.PathOrigins)))
	for _, po := range c.PathOrigins {
		h.Uvarint(uint64(po.Param))
		h.Uvarint(uint64(len(po.Path)))
		for _, step := range po.Path {
			h.Uvarint(uint64(step))
		}
	}
	hashBits := func(b OriginBits) {
		h.Uvarint(uint64(len(b)))
		for _, w := range b {
			h.Uvarint(w)
		}
	}
	hashPair := func(p OriginPair) {
		hashBits(p.Shared)
		hashBits(p.Exclusive)
	}
	h.Uvarint(uint64(len(c.Returns)))
	for _, r := range c.Returns {
		h.Bool(r.Whole)
		h.Uvarint(uint64(r.Field))
		hashPair(r.OriginPair)
	}
	h.Uvarint(uint64(len(c.Writes)))
	for _, w := range c.Writes {
		h.Uvarint(uint64(w.Param))
		h.Uvarint(uint64(len(w.Path)))
		for _, step := range w.Path {
			h.Uvarint(uint64(step))
		}
		hashPair(w.OriginPair)
	}
	hashPair(c.WriteGlobal)
	h.Uvarint(uint64(len(c.MustEndOnSuccess)))
	for _, p := range c.MustEndOnSuccess {
		h.Uvarint(uint64(p))
	}
	return h.Sum()
}
