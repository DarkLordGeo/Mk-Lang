// Why: every MIR local lives in its frame slot, and a statement that reads a
// local the previous statement just stored, or a local it just loaded, would
// otherwise reload it from memory each time.
//
// What: regCache, the per-block set of locals whose current value a
// caller-saved register still holds, and the fnEmit methods that load, store
// and reuse them: cacheLocal, loadLocalGP, loadLocalXMM, storeLocalGP,
// storeLocalXMM, storeTempGP, storeTempXMM, storeResultGP, storeResultXMM,
// leaLocal and loadReturnScalar.
//
// How: the cache holds facts "register R holds local L" for projection-free
// scalar locals. A fact is true only at the code offset and label count at
// which it was recorded: any instruction emitted by code that does not update
// the cache (calls, intrinsics, stores through pointers, copies) moves the
// offset, and any bound label (a block start or an internal join) moves the
// count, so the next use finds the cache stale and empties it. Stores always
// write the slot (write-through), so memory stays the truth on every path. A
// reused register gives exactly the bits the replaced load would: a narrow
// value whose upper bits are not known to be zero is extended on reuse.

package native

import (
	"mk/internal/abi"
	"mk/internal/mir"
	"mk/internal/types"
)

// rcExt is what a GP register holds above a local's low bytes.
type rcExt uint8

const (
	rcDirty rcExt = iota // unknown upper bits
	rcZero               // zero-extended, as a zero-extending load leaves it
)

type rcFact struct {
	local mir.LocalID
	reg   uint8 // a Reg, or an XMM when xmm
	xmm   bool
	ext   rcExt // GP only; an 8-byte local is always complete
}

type regCache struct {
	at    int // code offset at which facts are true
	binds int // label count at which facts are true
	facts []rcFact
}

// rcBegin drops every fact when anything was emitted or bound since the
// cache last recorded one.
func (fe *fnEmit) rcBegin() {
	if fe.a.off() != fe.rc.at || fe.a.binds != fe.rc.binds {
		fe.rc.facts = fe.rc.facts[:0]
	}
}

// rcEnd records the current code offset and label count as the point at
// which the facts hold.
func (fe *fnEmit) rcEnd() {
	fe.rc.at = fe.a.off()
	fe.rc.binds = fe.a.binds
}

// rcDropReg forgets every fact about register r of the given class.
func (fe *fnEmit) rcDropReg(r uint8, xmm bool) {
	out := fe.rc.facts[:0]
	for _, f := range fe.rc.facts {
		if f.reg != r || f.xmm != xmm {
			out = append(out, f)
		}
	}
	fe.rc.facts = out
}

// rcDropLocal forgets every register holding local l.
func (fe *fnEmit) rcDropLocal(l mir.LocalID) {
	out := fe.rc.facts[:0]
	for _, f := range fe.rc.facts {
		if f.local != l {
			out = append(out, f)
		}
	}
	fe.rc.facts = out
}

func (fe *fnEmit) rcFind(l mir.LocalID, xmm bool) (rcFact, bool) {
	for _, f := range fe.rc.facts {
		if f.local == l && f.xmm == xmm {
			return f, true
		}
	}
	return rcFact{}, false
}

// cacheLocal reports whether p names a whole scalar local with a frame slot,
// the only places the cache tracks.
func (fe *fnEmit) cacheLocal(p mir.Place) (mir.LocalID, bool) {
	if p.Proj.Len != 0 {
		return 0, false
	}
	sl := fe.locals[p.Local]
	if sl.size == 0 || sl.off == 0 {
		return 0, false
	}
	if r := fe.pe.reprOf(sl.t); r.kind != rScalar {
		return 0, false
	}
	return p.Local, true
}

// loadLocalGP loads the low bytes of local l into dst, zero-extended or, when
// sext, sign-extended: the bits movLoad or movsxLoad of the slot would give.
func (fe *fnEmit) loadLocalGP(l mir.LocalID, dst Reg, bytes int, sext bool) {
	a := fe.a
	fe.rcBegin()
	if bytes != fe.rcBytes(l) {
		if sext {
			a.movsxLoad(bytes, dst, RBP, -fe.locals[l].off)
		} else {
			a.movLoad(bytes, dst, RBP, -fe.locals[l].off)
		}
		fe.rcDropReg(uint8(dst), false)
		fe.rcEnd()
		return
	}
	ext := rcZero
	if f, ok := fe.rcFind(l, false); ok {
		src := Reg(f.reg)
		switch {
		case bytes == 8:
			a.movRR(dst, src)
		case sext:
			a.extS(bytes*8, dst, src)
			ext = rcDirty
		case f.ext == rcZero:
			a.movRR(dst, src)
		default:
			a.extZ(bytes*8, dst, src)
		}
	} else if sext {
		a.movsxLoad(bytes, dst, RBP, -fe.locals[l].off)
		ext = rcDirty
	} else {
		a.movLoad(bytes, dst, RBP, -fe.locals[l].off)
	}
	fe.rcDropReg(uint8(dst), false)
	fe.rc.facts = append(fe.rc.facts, rcFact{local: l, reg: uint8(dst), ext: ext})
	fe.rcEnd()
}

// loadLocalXMM loads float local l into dst. A register that already holds
// it is reused only when it is dst: the scalar operations read only the low
// lane, which equals the slot.
func (fe *fnEmit) loadLocalXMM(l mir.LocalID, dst XMM, f64 bool) {
	fe.rcBegin()
	exact := f64 == (fe.rcBytes(l) == 8)
	if f, ok := fe.rcFind(l, true); ok && exact && XMM(f.reg) == dst {
		fe.rcEnd()
		return
	}
	fe.a.movXMMLoad(f64, dst, RBP, -fe.locals[l].off)
	fe.rcDropReg(uint8(dst), true)
	if exact {
		fe.rc.facts = append(fe.rc.facts, rcFact{local: l, reg: uint8(dst), xmm: true})
	}
	fe.rcEnd()
}

// storeLocalGP stores the low bytes of src into local l. zext says src is
// known to be zero-extended from those bytes.
func (fe *fnEmit) storeLocalGP(l mir.LocalID, bytes int, src Reg, zext bool) {
	fe.rcBegin()
	ext := rcDirty
	if zext || bytes == 8 {
		ext = rcZero
	} else {
		for _, f := range fe.rc.facts {
			if !f.xmm && Reg(f.reg) == src && f.ext == rcZero && fe.rcBytes(f.local) <= bytes {
				ext = rcZero
				break
			}
		}
	}
	fe.a.movStore(bytes, RBP, -fe.locals[l].off, src)
	fe.rcDropLocal(l)
	if bytes == fe.rcBytes(l) {
		fe.rc.facts = append(fe.rc.facts, rcFact{local: l, reg: uint8(src), ext: ext})
	}
	fe.rcEnd()
}

// storeLocalXMM stores float src into local l.
func (fe *fnEmit) storeLocalXMM(l mir.LocalID, f64 bool, src XMM) {
	fe.rcBegin()
	fe.a.movXMMStore(f64, RBP, -fe.locals[l].off, src)
	fe.rcDropLocal(l)
	if f64 == (fe.rcBytes(l) == 8) {
		fe.rc.facts = append(fe.rc.facts, rcFact{local: l, reg: uint8(src), xmm: true})
	}
	fe.rcEnd()
}

// tempDisp reports whether [rbp + disp, rbp + disp + bytes) lies in the
// scratch area below every local slot, which no local's fact describes.
func (fe *fnEmit) tempDisp(disp int32, bytes int) bool {
	return disp+int32(bytes) <= -fe.localsEnd
}

// storeTempGP stores the low bytes of src into a scratch slot; the facts
// stay true because no local lives there.
func (fe *fnEmit) storeTempGP(bytes int, disp int32, src Reg) {
	fe.rcBegin()
	fe.a.movStore(bytes, RBP, disp, src)
	fe.rcEnd()
}

// storeTempXMM stores float src into a scratch slot.
func (fe *fnEmit) storeTempXMM(f64 bool, disp int32, src XMM) {
	fe.rcBegin()
	fe.a.movXMMStore(f64, RBP, disp, src)
	fe.rcEnd()
}

// storeResultGP stores the low bytes of RAX into dst: straight into the slot
// of a tracked local, else through placeAddrReg. zext says RAX is known to be
// zero-extended from those bytes.
func (fe *fnEmit) storeResultGP(dst mir.Place, bytes int, zext bool) {
	if l, ok := fe.cacheLocal(dst); ok {
		fe.storeLocalGP(l, bytes, RAX, zext)
		return
	}
	fe.placeAddrReg(dst, RDI)
	fe.a.movStore(bytes, RDI, 0, RAX)
}

// storeResultXMM stores the float in XMM0 into dst.
func (fe *fnEmit) storeResultXMM(dst mir.Place, f64 bool) {
	if l, ok := fe.cacheLocal(dst); ok {
		fe.storeLocalXMM(l, f64, XMM0)
		return
	}
	fe.placeAddrReg(dst, RDI)
	fe.a.movXMMStore(f64, RDI, 0, XMM0)
}

// leaLocal sets dst to the address of local l's slot.
func (fe *fnEmit) leaLocal(dst Reg, l mir.LocalID) {
	fe.rcBegin()
	fe.a.lea(dst, RBP, -fe.locals[l].off)
	fe.rcDropReg(uint8(dst), false)
	fe.rcEnd()
}

// rcBytes is the width a fact about local l describes: its scalar size.
func (fe *fnEmit) rcBytes(l mir.LocalID) int {
	return fe.pe.reprOf(fe.locals[l].t).bytes
}

// loadReturnScalar loads the one-part scalar return value into RAX (extended
// as s.Ext asks) or XMM0.
func (fe *fnEmit) loadReturnScalar(r *repr, s abi.Slot) {
	l := mir.ReturnLocal
	if _, ok := fe.cacheLocal(mir.LocalPlace(l)); !ok {
		off := fe.locals[l].off
		switch {
		case s.Parts[0].Class == types.RegFloat:
			fe.a.movXMMLoad(r.bytes == 8, XMM0, RBP, -off)
		case s.Ext == abi.SignExt:
			fe.a.movsxLoad(r.bytes, RAX, RBP, -off)
		default:
			fe.a.movLoad(r.bytes, RAX, RBP, -off)
		}
		return
	}
	if s.Parts[0].Class == types.RegFloat {
		fe.loadLocalXMM(l, XMM0, r.bytes == 8)
		return
	}
	fe.loadLocalGP(l, RAX, r.bytes, s.Ext == abi.SignExt)
}
