// Why: `become f(args)` lowers to TermTailCall, a call that replaces the
// frame; the validator must check it as strictly as TermCall and also
// check what the tail call adds, including target tail-ABI argument rules.
//
// What: callArgs, directCallee, genericCount, argTypes, reborrows (the
// checks a call and a tail call share, invariants M5 and M10), tailCall,
// TailParamKind, CheckTailABI, and ValidateTailABI.
//
// How: a tail call has no destination, target, error edge or spawn; with
// Env.Sig its callee's result and error set must equal the body's own, since
// the callee's return is the body's, CallValue checks argument types against
// the fn type, and CheckTailABI/ValidateTailABI enforce indirect-argument
// forwarding against a caller-supplied classifier (such as abi.LowerTail).

package mir

import (
	"fmt"

	"mk/internal/types"
)

// callArgs checks a call's argument range, operands and modes (M5, M10) and
// returns the arguments: a reborrow is a copy of a mut T or mut []T, and with
// Env.Facts a plain value is copied and any other moved.
func (v *validator) callArgs(t *Terminator) []Arg {
	b, tab := v.b, v.tab
	v.rng(t.Args, len(b.Args), "argument")
	args := b.Args[t.Args.Start:t.Args.End()]
	for _, a := range args {
		ty := v.argOperand(a.Operand)
		switch a.Mode {
		case ArgReborrow:
			k := tab.Kind(ty)
			if a.Operand.Kind != OpCopy || (k != types.KMut && k != types.KMutSlice) {
				v.fail("M10", "reborrow of %s", v.ts(ty))
			}
		case ArgCopy, ArgMove:
			if f := v.env.Facts; f != nil {
				if facts, ok := f(ty); ok && (facts.Kind == types.Plain) != (a.Mode == ArgCopy) {
					v.fail("M10", "%s passed by %v", v.ts(ty), a.Mode)
				}
			}
		default:
			v.fail("M2", "argument mode %d", a.Mode)
		}
	}
	return args
}

// directCallee checks what a direct call and a direct tail call share (M5):
// the callee names an item, its generic arguments are in range and well
// formed, and, with Env.Callee, there are at least as many arguments as
// parameters, and those past the parameters are environment arguments unless
// the callee is variadic (its extra arguments are its variadic ones). It
// returns the callee's signature, nil when Env cannot give one. what names
// the terminator in messages ("call", "tail call").
func (v *validator) directCallee(t *Terminator, args []Arg, what string) *types.Signature {
	if t.Callee.Fn.Item == types.NoItem {
		// A direct call names its function; a call through a value
		// is CallValue.
		v.fail("M5", "direct %s of no item", what)
	}
	v.rng(t.Callee.Fn.Args, len(v.b.GenericArgs), "generic argument")
	v.genericArgs(t.Callee.Fn.Args)
	if v.env.Callee == nil {
		return nil
	}
	sig := v.env.Callee(t.Callee.Fn.Item)
	if sig == nil {
		return nil
	}
	if len(args) < len(sig.Params) {
		v.fail("M5", "%d arguments, callee has %d parameters (variadic %v)", len(args), len(sig.Params), sig.Variadic)
	}
	if !sig.Variadic {
		v.envArgs(t, args[len(sig.Params):], len(sig.Params))
	}
	return sig
}

// genericCount checks that a direct call of a generic callee gives all its
// generic arguments (M5) and reports whether nothing about the callee is
// generic: no generic arguments and no generics, where the argument types
// can be compared with the parameters'.
func (v *validator) genericCount(t *Terminator, sig *types.Signature) bool {
	if len(sig.Generics) > 0 && int(t.Callee.Fn.Args.Len) != len(sig.Generics) {
		v.fail("M5", "%d generic arguments, callee has %d generics", t.Callee.Fn.Args.Len, len(sig.Generics))
	}
	return t.Callee.Fn.Args.Len == 0 && len(sig.Generics) == 0
}

// argTypes checks argument types for a callee that is not generic (M5):
// argument types equal the parameters' (a reborrow passes a mut T or mut []T
// of the parameter's own type); a fn argument may carry fewer flows than its
// parameter.
func (v *validator) argTypes(args []Arg, params []types.Param) {
	for i, a := range args {
		if at := v.argOperand(a.Operand); i < len(params) && !v.fits(at, params[i].Type) {
			v.fail("M5", "argument %d is %s, parameter is %s", i, v.ts(at), v.ts(params[i].Type))
		}
	}
}

// reborrows checks that a reborrow argument goes into a mut T or mut []T
// parameter (M10); param gives the type of parameter i < n.
func (v *validator) reborrows(args []Arg, n int, param func(i int) types.TypeID) {
	for i, a := range args {
		if i < n && a.Mode == ArgReborrow {
			if k := v.tab.Kind(param(i)); k != types.KMut && k != types.KMutSlice {
				v.fail("M10", "reborrow into a parameter of %s", v.ts(param(i)))
			}
		}
	}
}

// tailCall checks a TermTailCall (M5): no destination, target, error edge or
// spawn; a direct callee that names its function, or a call through a fn
// value; the arguments as a call's (callArgs, directCallee, genericCount,
// argTypes, reborrows). With Env.Sig, the callee's result and error set
// equal the body's own, since the callee's return is the body's: for a fn
// value always, its type being written in the body, and for a direct callee
// with Env.Callee only when nothing is generic, neither the callee, its
// reference nor the body. The generic case is check's E0312, which compares
// the declared signatures; an instance keeps generic callees'
// references (Fn.Args), so mono's validation does not compare them either.
func (v *validator) tailCall(t *Terminator) {
	b, tab := v.b, v.tab
	if t.HasErr || t.Spawn != NoLocal || t.Target != 0 || t.Dest != (Place{}) {
		v.fail("M5", "a tail call has no destination, target, error edge or spawn")
	}
	args := v.callArgs(t)
	own := v.env.Sig
	same := func(result types.TypeID, errs types.ErrorSetID, what string) {
		if own != nil && (result != own.Result || errs != own.Errors) {
			v.fail("M5", "tail call to %s returning %s, the body returns %s",
				what, v.ts(tab.ReturnType(result, errs)), v.ts(own.ReturnType(tab)))
		}
	}
	switch t.Callee.Kind {
	case CallDirect:
		sig := v.directCallee(t, args, "tail call")
		if sig == nil {
			return
		}
		if !v.genericCount(t, sig) {
			return
		}
		v.argTypes(args, sig.Params)
		v.reborrows(args, len(sig.Params), func(i int) types.TypeID { return sig.Params[i].Type })
		if b.GenericCount == 0 {
			same(sig.Result, sig.Errors, "a function")
		}
	case CallValue:
		ft := v.operand(t.Callee.Value)
		if tab.Kind(ft) != types.KFn {
			v.fail("M5", "tail call through %s", v.ts(ft))
		}
		fn := tab.Get(ft).Fn
		if len(args) < len(fn.Params) {
			v.fail("M5", "%d arguments, fn value has %d parameters", len(args), len(fn.Params))
		}
		v.envArgs(t, args[len(fn.Params):], len(fn.Params))
		v.reborrows(args, len(fn.Params), func(i int) types.TypeID { return fn.Params[i].Type })
		for i, p := range fn.Params {
			if at := v.argOperand(args[i].Operand); !v.fits(at, p.Type) {
				v.fail("M5", "argument %d is %s, fn value parameter is %s", i, v.ts(at), v.ts(p.Type))
			}
		}
		same(fn.Result, fn.Errors, "a fn value")
	default:
		v.fail("M5", "tail call of callee kind %d: only a direct call or a fn value", t.Callee.Kind)
	}
}

// TailParamKind describes how a tail-call parameter travels under a target's
// tail ABI (such as abi.LowerTail).
type TailParamKind uint8

const (
	// TailParamDirect passes in registers (including unpacked 9-16 byte
	// GP-only two-scalar aggregates on Win64 under abi.LowerTail), so any
	// well-typed argument expression is valid in a tail call.
	TailParamDirect TailParamKind = iota
	// TailParamIndirect passes a pointer to caller-owned memory; a tail call
	// must forward the caller's own unchanged, non-var parameter at the same
	// position so callee execution never reads expired stack frame memory.
	TailParamIndirect
	// TailParamByval passes by value as a stack copy (System V MEMORY class);
	// a fn-value tail call cannot preserve that memory across the call.
	TailParamByval
)

// TailParamClassifier classifies parameter i of concrete signature
// (params, result) under a target tail ABI.
type TailParamClassifier func(params []types.TypeID, result types.TypeID, i int) TailParamKind

// ValidateTailABI runs Body.Validate(env) and then checks every concrete
// TermTailCall against classify via CheckTailABI.
func (b *Body) ValidateTailABI(env *Env, classify TailParamClassifier) error {
	if err := b.Validate(env); err != nil {
		return err
	}
	return b.CheckTailABI(classify)
}

// CheckTailABI verifies that every TermTailCall in concrete body b satisfies
// the argument forwarding constraints of classify (typically backed by
// abi.LowerTail). Generic bodies (GenericCount != 0) or nil classify are
// skipped.
func (b *Body) CheckTailABI(classify TailParamClassifier) error {
	if classify == nil || b.GenericCount != 0 {
		return nil
	}
	n := int(b.ParamCount)
	if n+1 > len(b.Locals) {
		return fmt.Errorf("mir.Validate: M1: body has %d params but %d locals", n, len(b.Locals))
	}
	params := make([]types.TypeID, n)
	for i := range params {
		params[i] = b.Locals[i+1].Type
	}
	result := b.Locals[ReturnLocal].Type
	kinds := make([]TailParamKind, n)
	for i := range kinds {
		kinds[i] = classify(params, result, i)
	}
	for bi := range b.Blocks {
		t := &b.Blocks[bi].Term
		if t.Kind != TermTailCall {
			continue
		}
		if int(t.Args.Start) < 0 || int(t.Args.Start)+int(t.Args.Len) > len(b.Args) {
			return fmt.Errorf("mir.Validate: M5: bb%d: tail call argument range out of bounds", bi)
		}
		args := b.Args[t.Args.Start:t.Args.End()]
		for i := 0; i < n && i < len(args); i++ {
			switch kinds[i] {
			case TailParamDirect:
				continue
			case TailParamByval:
				if t.Callee.Kind == CallValue {
					return fmt.Errorf("mir.Validate: M5: bb%d: tail call through fn value passes parameter %d byval in memory", bi, i+1)
				}
				fallthrough
			case TailParamIndirect:
				o := args[i].Operand
				if (o.Kind != OpCopy && o.Kind != OpMove) || o.Place.Proj.Len != 0 || int(o.Place.Local) != i+1 || b.Locals[i+1].Var {
					return fmt.Errorf("mir.Validate: M5: bb%d: tail call argument %d travels in memory and is not unchanged parameter %d", bi, i+1, i+1)
				}
			}
		}
	}
	return nil
}
