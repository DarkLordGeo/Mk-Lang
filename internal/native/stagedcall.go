// Why: an ordinary call, a runtime call the backend makes on its own (a
// spawn, a join, a scope's entry) and a spawn thunk's call all pass
// arguments the same way once each argument's value is in a frame temporary.
//
// What: passStaged (stack, byval and register arguments of a call from
// staged temporaries), stageImm, stageAddr, callStaged (a call of a unit
// function with staged arguments), runtimeFunc (a std entry the backend
// calls by key) and site (the current position's site row).
//
// How: stack and byval arguments are stored first, register arguments are
// loaded last, so no copy can clobber an argument register; a scalar staged
// into an 8-byte temporary is loaded at its part's width with the slot's
// extension, as invokeCall always did.

package native

import (
	"strconv"

	"mk/internal/abi"
	"mk/internal/types"
)

// passStaged stores the arguments of a call of ns, each staged in the frame
// temporary [rbp - argTmp[i]], at their stack slots and loads them into their
// registers; the sret pointer, when ns has one, is rbp - sretTargetOff.
func (fe *fnEmit) passStaged(ns *nativeSig, argTmp []int32, sretTargetOff int32) {
	a := fe.a
	// Copy stack/byval arguments into [rsp + stkOff] first.
	for i, loc := range ns.pLocs {
		switch loc.slot.Kind {
		case abi.Ignore:
		case abi.Indirect:
			if loc.byval {
				a.lea(RDI, RSP, loc.bvOff)
				a.lea(RSI, RBP, -argTmp[i])
				fe.copyBytes(RDI, 0, RSI, 0, loc.slot.Size)
			} else if !loc.partInReg[0] {
				a.lea(RAX, RBP, -argTmp[i])
				a.movStore(8, RSP, loc.stkOff[0], RAX)
			}
		case abi.Direct:
			for pi := range loc.slot.Parts {
				if !loc.partInReg[pi] {
					a.movLoad(8, RAX, RBP, -argTmp[i]+int32(pi*8))
					a.movStore(8, RSP, loc.stkOff[pi], RAX)
				}
			}
		}
	}

	// Load register arguments last before the call.
	var sseUsed uint64
	if ns.sret {
		a.lea(ns.sretReg, RBP, -sretTargetOff)
	}
	for i, loc := range ns.pLocs {
		if loc.slot.Kind == abi.Ignore {
			continue
		}
		if loc.slot.Kind == abi.Indirect {
			if loc.partInReg[0] {
				a.lea(loc.gpRegs[0], RBP, -argTmp[i])
			}
			continue
		}
		sseUsed += fe.loadRegParts(loc, ns.s.Variadic, RBP, -argTmp[i])
	}
	if !fe.win && ns.s.Variadic {
		a.movImm64(RAX, min(sseUsed, 8))
	}
}

// loadRegParts loads the register parts of Direct argument loc from
// [base + disp] and returns how many went to XMM registers.
func (fe *fnEmit) loadRegParts(loc paramLoc, variadic bool, base Reg, disp int32) uint64 {
	a := fe.a
	var sse uint64
	for pi, part := range loc.slot.Parts {
		if !loc.partInReg[pi] {
			continue
		}
		pOff := int32(pi * 8)
		if loc.isXMM[pi] {
			sse++
			a.movXMMLoad(part.Bytes == 8, loc.xmmReg[pi], base, disp+pOff)
			if fe.win && variadic {
				// Win64 variadic floats travel in both XMM and GP shadow reg.
				a.movLoad(8, winGPRegs[int(loc.xmmReg[pi])], base, disp+pOff)
			}
			continue
		}
		w := int(part.Bytes)
		if w != 1 && w != 2 && w != 4 {
			w = 8
		}
		if loc.slot.Ext == abi.SignExt {
			a.movsxLoad(w, loc.gpRegs[pi], base, disp+pOff)
		} else {
			a.movLoad(w, loc.gpRegs[pi], base, disp+pOff)
		}
	}
	return sse
}

// stageImm stores v into a new 8-byte frame temporary and returns it.
func (fe *fnEmit) stageImm(v uint64) int32 {
	off := fe.allocTemp(8, 8)
	fe.a.movImm64(RAX, v)
	fe.a.movStore(8, RBP, -off, RAX)
	return off
}

// stageAddr stores the address of symbol sym into a new 8-byte frame
// temporary and returns it.
func (fe *fnEmit) stageAddr(sym string) int32 {
	off := fe.allocTemp(8, 8)
	fe.a.leaSym(RAX, sym, fe.pe.symRelocKind(sym), 0)
	fe.a.movStore(8, RBP, -off, RAX)
	return off
}

// callStaged calls Funcs[fi] with its arguments staged in argTmp; a Direct
// scalar result is left in RAX (or XMM0), and a result returned through
// memory is written to rbp - resOff.
func (fe *fnEmit) callStaged(fi int, argTmp []int32, resOff int32) {
	g := fe.pe
	ns := g.funcSigOf(fi)
	sym := g.unit.Funcs[fi].Symbol
	g.markExtern(sym)
	fe.needOut(ns.outSize)
	fe.passStaged(ns, argTmp, resOff)
	fe.a.callSym(sym)
}

// runtimeFunc is the Funcs index of the non-generic std entry k, if the
// unit has an instance of it.
func (pe *packEmit) runtimeFunc(k types.Key) (int, bool) {
	id, ok := pe.items.ByKey(k)
	if !ok {
		return 0, false
	}
	return pe.findFunc(id, nil)
}

// site is the pack's site row of the current span, named after the
// function and a counter when it is new.
func (fe *fnEmit) site() string {
	cand := "mk.pos." + fe.f.Symbol + "." + strconv.Itoa(fe.nsite)
	sym := fe.pe.siteRowSym(fe.spanOf(fe.span), cand)
	if sym == cand {
		fe.nsite++
	}
	return sym
}
