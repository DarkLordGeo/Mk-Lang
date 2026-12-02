// Why: RDI and RSI are callee-saved on Win64 and the native backend uses both
// as scratch registers, so every function saves them, and a Win64 unwind
// (RtlVirtualUnwind: backtraces, the fault handler, SEH) restores a caller's
// registers only from the saves the function's UNWIND_INFO describes. One
// fixed prologue lets every function share one UNWIND_INFO record.
//
// What: win64SavedBytes, emitWin64Prologue (push rbp; push rdi; push rsi;
// lea rbp, [rsp+16]) and win64UnwindInfo, the UNWIND_INFO that describes it.
//
// How: the saves are pushes, which UWOP_PUSH_NONVOL records (UWOP_SAVE_NONVOL
// offsets are unsigned from the frame base and cannot reach below RBP). The
// lea sets RBP 16 bytes above the stack pointer, so [rbp] is the caller's
// RBP and [rbp+8] the return address as on every other target, with RDI at
// [rbp-8] and RSI at [rbp-16]. The record is built by assembling the same
// prologue and taking each code's offset from the end of its instruction.

package native

// win64SavedBytes is the size of the RDI and RSI saves below the saved RBP;
// the first local slot is below them.
const win64SavedBytes = 16

// Win64 UNWIND_CODE operations.
const (
	uwPushNonvol = 0
	uwSetFPReg   = 3
)

// emitWin64Prologue emits the fixed Win64 prologue. The caller reserves the
// rest of the frame (its frame size minus win64SavedBytes) after it.
func emitWin64Prologue(a *x64Asm) {
	a.push(RBP)
	a.push(RDI)
	a.push(RSI)
	a.lea(RBP, RSP, win64SavedBytes)
}

// win64UnwindInfo returns the UNWIND_INFO (version 1, no handler) of
// emitWin64Prologue: frame register RBP at offset win64SavedBytes from RSP,
// and its codes in reverse prologue order.
func win64UnwindInfo() []byte {
	a := newX64Asm()
	type code struct {
		off byte
		op  byte
	}
	var codes []code
	for _, r := range []Reg{RBP, RDI, RSI} {
		a.push(r)
		codes = append(codes, code{byte(a.off()), uwPushNonvol | byte(r)<<4})
	}
	a.lea(RBP, RSP, win64SavedBytes)
	codes = append(codes, code{byte(a.off()), uwSetFPReg})
	info := []byte{0x01, byte(a.off()), byte(len(codes)), byte(RBP) | (win64SavedBytes/16)<<4}
	for i := len(codes) - 1; i >= 0; i-- {
		info = append(info, codes[i].off, codes[i].op)
	}
	return info
}
