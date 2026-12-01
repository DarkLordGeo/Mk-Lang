// Why: multi-scrutinee matches, or-pattern bindings, match guards and
// recursive static-str error payloads cross syntax, check, lower, eval and
// borrow together, so end-to-end tests must exercise the full compiler pipeline.
//
// What: TestMatchPayload_CompileAndEval (compile-time evaluation via const),
// TestMatchPayload_GuardAndOrBorrow (linear & borrow enforcement on guards and
// or-pattern bindings), and TestMatchPayload_RecursiveErrorStrLoans (static
// loan and E0605 rules on ?str, [N]str and struct-holding-str payloads).
//
// How: each test compiles self-contained Mk programs with Session.Check and
// asserts exact pass/fail diagnostics alongside compile-time results.

package driver

import (
	"strings"
	"testing"

	"mk/internal/diag"
)

func TestMatchPayload_CompileAndEval(t *testing.T) {
	t.Parallel()
	r := checkText(t, `enum Cmd {
    Move(dx: int)
    Jump(dx: int)
    Wait
}

error Bad(msg: str)

Fallible(n: int): Bad!int {
    if n < 0 {
        fail Bad(msg: "neg")
    }
    return n * 2
}

RunMulti(a: Cmd, b: Cmd, k: int): int {
    match a, b, k {
        .Move(dx) | .Jump(dx), .Move(dx: dy) | .Jump(dx: dy), n if dx + dy > n {
            return dx + dy + 100
        }
        .Move(dx) | .Jump(dx), .Wait, _ if dx > 10 {
            return dx + 200
        }
        .Move(dx) | .Jump(dx), _, _ {
            return dx + 300
        }
        .Wait, .Move(dx: y) | .Jump(dx: y), _ {
            return y + 400
        }
        _, _, _ {
            return 999
        }
    }
}

RunUnions(x: int, y: int): int {
    match Fallible(x), Fallible(y) {
        ok(a), ok(b) if a > b {
            return a - b
        }
        ok(a), ok(b) {
            return a + b
        }
        ok(a), err(_) {
            return a + 1000
        }
        err(_), _ {
            return -1
        }
    }
}

RunAll(): int {
    s1 := RunMulti(Cmd.Move(dx: 7), Cmd.Jump(dx: 8), 10)
    s2 := RunMulti(Cmd.Move(dx: 2), Cmd.Jump(dx: 3), 10)
    s3 := RunMulti(Cmd.Jump(dx: 20), Cmd.Wait, 0)
    s4 := RunMulti(Cmd.Jump(dx: 5), Cmd.Wait, 0)
    s5 := RunMulti(Cmd.Wait, Cmd.Jump(dx: 9), 0)
    u1 := RunUnions(10, 3)
    u2 := RunUnions(3, 10)
    u3 := RunUnions(4, -1)
    u4 := RunUnions(-1, 5)
    return s1 + s2 + s3 + s4 + s5 + u1 + u2 + u3 + u4
}

const EvalCheck = RunAll()

F(): int {
    if EvalCheck != 1351 + 14 + 26 + 1008 - 1 {
        Panic("bad eval result")
    }
    return EvalCheck
}
`)
	if len(r.Report.Diags) != 0 {
		t.Fatalf("unexpected diagnostics:\n%s", diagLines(r))
	}
}

func TestMatchPayload_GuardAndOrBorrow(t *testing.T) {
	t.Parallel()
	const prelude = `linear struct Tok {
    v: int
}

Tok.Val(&self): int {
    return self.v
}

Tok.Close(self): int {
    Tok(v) := self
    return v
}

enum Holder {
    OwnA(t: Tok)
    OwnB(t: Tok)
    Empty
}

DropTok(t: Tok): bool {
    _ = t.Close()
    return true
}
`
	// Guard immutably borrows non-plain linear binding; on false falls through to next arm which consumes it; on true arm consumes it; or-pattern shares t cleanly.
	rOk := checkText(t, prelude+`Consume(h: Holder): int {
    match h {
        .OwnA(t) | .OwnB(t) if t.Val() > 10 {
            return t.Close() + 100
        }
        .OwnA(t) | .OwnB(t) {
            return t.Close()
        }
        .Empty {
            return 0
        }
    }
}
`)
	if len(rOk.Report.Diags) != 0 {
		t.Fatalf("valid guard & linear or-pattern failed:\n%s", diagLines(rOk))
	}

	// Moving linear binding inside a guard must be rejected by borrow checker (E0409).
	rMoveInGuard := checkText(t, prelude+`BadGuardMove(h: Holder): int {
    match h {
        .OwnA(t) | .OwnB(t) if DropTok(t) {
            return t.Close()
        }
        .OwnA(t) | .OwnB(t) {
            return t.Close()
        }
        .Empty {
            return 0
        }
    }
}
`)
	if len(rMoveInGuard.Report.Diags) == 0 || rMoveInGuard.Report.Diags[0].Diag.Code != diag.E0409 {
		t.Fatalf("expected E0409 moving out of guard borrow, got:\n%s", diagLines(rMoveInGuard))
	}

	// Mutating through match mut guard must be rejected.
	rMutInGuard := checkText(t, `enum Box {
    Num(v: int)
    Zero
}

Bump(p: mut int): bool {
    *p += 1
    return true
}

BadMutGuard(var b: Box): int {
    match mut b {
        .Num(v: x) if Bump(x) {
            return *x
        }
        _ {
            return 0
        }
    }
}
`)
	if len(rMutInGuard.Report.Diags) == 0 || rMutInGuard.Report.Diags[0].Diag.Code != diag.E0301 {
		t.Fatalf("expected E0301 for mut in guard, got:\n%s", diagLines(rMutInGuard))
	}

	// Unconsumed linear binding in or-pattern must still report E0402.
	rLeak := checkText(t, prelude+`Leak(h: Holder): int {
    match h {
        .OwnA(t) | .OwnB(t) {
            return t.Val()
        }
        .Empty {
            return 0
        }
    }
}
`)
	foundE0402 := false
	for _, e := range rLeak.Report.Diags {
		if e.Diag.Code == diag.E0402 {
			foundE0402 = true
		}
	}
	if !foundE0402 {
		t.Fatalf("expected E0402 for unconsumed linear or-pattern binding, got:\n%s", diagLines(rLeak))
	}
}

func TestMatchPayload_RecursiveErrorStrLoans(t *testing.T) {
	t.Parallel()
	const types = `struct Pos {
    name: str
    line: int
}

error Rich(opt: ?str, arr: [2]str, pos: Pos)
`
	// Valid static construction, none, and reading recursive str fields outliving &Rich.
	rOk := checkText(t, types+`MakeStatic(): Rich {
    var e := Rich(opt: some("static"), arr: ["a", "b"], pos: Pos(name: "file.mk", line: 1))
    e.opt = none
    e.arr[0] = "c"
    e.pos.name = "other.mk"
    e.pos.line = 2
    return e
}

Outlives(): str {
    e := MakeStatic()
    r := &e
    if false {
        _ = r.opt
    }
    return r.pos.name
}
`)
	if len(rOk.Report.Diags) != 0 {
		t.Fatalf("valid static recursive str error payload failed:\n%s", diagLines(rOk))
	}

	// Every non-static construction, mutation, or mut borrow through recursive str fields must report E0605.
	badCases := []struct {
		name string
		src  string
	}{
		{"construct opt str", types + `Bad(s: str): Rich { return Rich(opt: some(s), arr: ["a", "b"], pos: Pos(name: "x", line: 1)) }`},
		{"construct array str", types + `Bad(s: str): Rich { return Rich(opt: none, arr: ["a", s], pos: Pos(name: "x", line: 1)) }`},
		{"construct struct str", types + `Bad(s: str): Rich { return Rich(opt: none, arr: ["a", "b"], pos: Pos(name: s, line: 1)) }`},
		{"assign struct field str", types + `Bad(var e: Rich, s: str) { e.pos.name = s }`},
		{"assign struct holding str", types + `Bad(var e: Rich, s: str) { e.pos = Pos(name: s, line: 1) }`},
		{"assign array elem str", types + `Bad(var e: Rich, s: str) { e.arr[1] = s }`},
		{"assign opt str", types + `Bad(var e: Rich, s: str) { e.opt = some(s) }`},
		{"mut borrow struct field", types + "Bad(var e: Rich) {\n    p := mut e.pos\n    _ = p\n}"},
		{"mut borrow nested str", types + "Bad(var e: Rich) {\n    p := mut e.pos.name\n    _ = p\n}"},
		{"mut borrow array elem", types + "Bad(var e: Rich) {\n    p := mut e.arr[0]\n    _ = p\n}"},
		{"mut borrow opt str", types + "Bad(var e: Rich) {\n    p := mut e.opt\n    _ = p\n}"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := checkText(t, tc.src+"\n")
			hasE0605 := false
			for _, e := range r.Report.Diags {
				if e.Diag.Code == diag.E0605 {
					hasE0605 = true
				}
			}
			if !hasE0605 {
				t.Fatalf("%s: expected E0605, got:\n%s", tc.name, diagLines(r))
			}
			if strings.Contains(diagLines(r), "E0000") {
				t.Fatalf("%s: ICE:\n%s", tc.name, diagLines(r))
			}
		})
	}
}
