// Why: an unwinder that stops in a function's epilogue, after `leave` has
// popped the frame and before the ret or the tail jump leaves it (a
// profiler's sample, a debugger's step, a signal), must still find the
// caller. The Win64 unwinder knows it is in an epilogue only by the exit
// instruction it stops at; the System V unwinder reads the row .eh_frame
// gives for that address.
//
// What: Epilogue (where a function leaves its frame), fnEmit.epilogue (emits
// one and records it), finishEpilogues, and ehFrameFDE (a function's
// .eh_frame FDE).
//
// How: every exit is the Win64 RDI and RSI reloads, `leave`, then one exit
// instruction: ret, a jmp rel32 to a tail callee, or a REX.W jmp r/m64
// through a register (jmpReg), the forms RtlVirtualUnwind takes for an
// epilogue, so Win64 needs no data beyond the shared UNWIND_INFO. The FDE
// gives the prologue's rows (CFA rsp+16 and rbp saved at CFA-16 after push
// rbp, CFA rbp+16 after mov rbp, rsp) and at each exit instruction
// remembers the body's row, sets CFA rsp+8 and restores rbp, then brings
// the body's row back after it when more code follows.

package native

import "encoding/binary"

// Epilogue is one exit of a function: Exit is the offset of its exit
// instruction (just after `leave`) and End the offset just past it.
type Epilogue struct {
	Exit uint32
	End  uint32
}

// epilogue leaves the frame and ends the function with exit, which emits one
// ret or jump out of it, and records where that exit lies.
func (fe *fnEmit) epilogue(exit func()) {
	a := fe.a
	if fe.win {
		a.movLoad(8, RDI, RBP, -8)
		a.movLoad(8, RSI, RBP, -16)
	}
	a.leave()
	at := uint32(a.off())
	exit()
	fe.epis = append(fe.epis, Epilogue{Exit: at, End: uint32(a.off())})
}

// finishEpilogues is the function's exits once its prologue is prolog bytes
// long.
func (fe *fnEmit) finishEpilogues(prolog uint32) []Epilogue {
	if len(fe.epis) == 0 {
		return nil
	}
	out := make([]Epilogue, len(fe.epis))
	for i, e := range fe.epis {
		out[i] = Epilogue{Exit: e.Exit + prolog, End: e.End + prolog}
	}
	return out
}

// DWARF call frame instructions the FDEs use.
const (
	cfaNop           = 0x00
	cfaAdvanceLoc    = 0x40 // | delta < 64
	cfaAdvanceLoc1   = 0x02
	cfaAdvanceLoc2   = 0x03
	cfaAdvanceLoc4   = 0x04
	cfaOffset        = 0x80 // | reg, ULEB128 factored offset
	cfaRestore       = 0xC0 // | reg
	cfaDefCFA        = 0x0C
	cfaDefCFAReg     = 0x0D
	cfaDefCFAOffset  = 0x0E
	cfaRememberState = 0x0A
	cfaRestoreState  = 0x0B

	dwRegRBP = 6
	dwRegRSP = 7
)

// ehFrameFDE is fn's FDE at offset at of an .eh_frame whose CIE is at 0
// (code alignment 1, data alignment -8, pc-relative sdata4 addresses, CFA
// rsp+8 on entry). Its pc_begin, at offset 8, takes a PC32 relocation
// against fn's code; its length is a multiple of 8.
func ehFrameFDE(at int, fn *FuncSym) []byte {
	fde := make([]byte, 16, 32)
	binary.LittleEndian.PutUint32(fde[4:], uint32(at+4)) // back to the CIE
	binary.LittleEndian.PutUint32(fde[12:], uint32(len(fn.Code)))
	fde = append(fde, 0) // augmentation data length
	loc := uint32(0)
	advance := func(to uint32) {
		switch d := to - loc; {
		case d < 64:
			fde = append(fde, cfaAdvanceLoc|byte(d))
		case d <= 0xFF:
			fde = append(fde, cfaAdvanceLoc1, byte(d))
		case d <= 0xFFFF:
			fde = binary.LittleEndian.AppendUint16(append(fde, cfaAdvanceLoc2), uint16(d))
		default:
			fde = binary.LittleEndian.AppendUint32(append(fde, cfaAdvanceLoc4), d)
		}
		loc = to
	}
	advance(1) // push rbp
	fde = append(fde, cfaDefCFAOffset, 16, cfaOffset|dwRegRBP, 2)
	advance(4) // mov rbp, rsp
	fde = append(fde, cfaDefCFAReg, dwRegRBP)
	for _, e := range fn.Epilogues {
		advance(e.Exit)
		fde = append(fde, cfaRememberState, cfaDefCFA, dwRegRSP, 8, cfaRestore|dwRegRBP)
		if e.End < uint32(len(fn.Code)) {
			advance(e.End)
			fde = append(fde, cfaRestoreState)
		}
	}
	for len(fde)%8 != 0 {
		fde = append(fde, cfaNop)
	}
	binary.LittleEndian.PutUint32(fde[0:], uint32(len(fde)-4))
	return fde
}
