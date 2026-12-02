// Why: an Event's IME text points into a buffer the window frees on a later
// poll, so the checker must keep an Event from living across the next
// Poll or Next, while the usual event loops still compile.
// What: TestWindowEventLoan.
// How: mk check over a copy of std on one program whose every unsound use of
// an Event carries a `// <- Exxxx` marker, and on one program of the accepted
// loops for each hosted target.

package std

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var windowLoanMarker = regexp.MustCompile(`// <- (E\d{4})`)

// windowLoanReject holds the uses that must not compile: each keeps an Event,
// or the IME text inside one, alive across a call that may free its buffer,
// or ends the window while one lives.
const windowLoanReject = `import std.window

struct Keep {
    ev: ?window.Event
}

HoldAcrossPolls(w: mut window.Window): int {
    var held: ?window.Event = none
    for _ in 0..128 {
        ev := w.Poll() else { break } // <- E0501
        if held.IsNone() {
            held = some(ev)
        }
    }
    if h := held {
        match h.kind {
            .ImeCommit(text: t) { return t.Len() }
            _ {}
        }
    }
    return 0
}

HoldNextAcrossPolls(w: mut window.Window, io: Io): int {
    first := w.Next(io) else { return 0 }
    for _ in 0..128 {
        _ = w.Poll() // <- E0501
    }
    match first.kind {
        .ImePreedit(text: t, cursor_start: _, cursor_end: _) { return t.Len() }
        _ {}
    }
    return 0
}

HoldTextAcrossPolls(w: mut window.Window): int {
    var keep := ""
    for ev := w.Poll() { // <- E0501
        match ev.kind {
            .ImeCommit(text: t) { keep = t }
            _ {}
        }
    }
    return keep.Len()
}

HoldInStruct(w: mut window.Window): bool {
    var k := Keep(ev: none)
    k.ev = w.Poll()
    _ = w.Poll() // <- E0501
    return k.ev.IsSome()
}

Pump(w: mut window.Window): ?window.Event from w {
    return w.Poll()
}

HoldThroughHelper(w: mut window.Window): bool {
    a := Pump(w) else { return false }
    _ = Pump(w) // <- E0501
    match a.kind {
        .ImeCommit(text: t) { return t.Len() > 0 }
        _ { return true }
    }
}

SizeWhileHeld(w: mut window.Window): int {
    ev := w.Poll() else { return 0 }
    s := w.Size() // <- E0504
    match ev.kind {
        .ImeCommit(text: t) { return t.Len() + s.width }
        _ {}
    }
    return 0
}

CloseWhileHeld(w: window.Window): int {
    var v := w
    ev := v.Poll() else {
        v.Close()
        return 0
    }
    v.Close() // <- E0503
    match ev.kind {
        .ImeCommit(text: t) { return t.Len() }
        _ {}
    }
    return 0
}

Look(w: &window.Window) {
    _ = w.Size()
}

ShareAcrossTasks(io: Io, w: &window.Window) {
    scope s := io.Scope() {
        s.go Look(w) // <- E1002
    }
}

export Main(sys: &System) {
    _ = sys
}
`

// windowLoanAccept holds the loops std.window's documentation shows: an
// Event read and dropped before the next call, the window used once the
// Event is done with, and a window handed to helpers and tasks.
const windowLoanAccept = `import std.window

Feed(k: window.EventKind): int {
    match k {
        .ImeCommit(text: t) { return t.Len() }
        .ImePreedit(text: t, cursor_start: _, cursor_end: _) { return t.Len() }
        _ { return 0 }
    }
}

PollLoop(w: mut window.Window): int {
    var n := 0
    for ev := w.Poll() {
        match ev.kind {
            .Dropped(count: _) {
                held := w.Held()
                if held.IsDown(window.Key.KeyA) {
                    n += 1
                }
            }
            .Resized(width: _, height: _) {
                s := w.Size()
                n += s.width
            }
            .ImeCommit(text: t) {
                n += t.Len()
                w.SetImeRect(0, 0, 1, 1) else {}
            }
            _ {}
        }
    }
    return n
}

NextLoop(w: mut window.Window, io: Io): int {
    var n := 0
    for _ in 0..4 {
        ev := w.Next(io) else { break }
        n += Feed(ev.kind)
        w.SetTitle("seen") else {}
    }
    return n
}

Pump(w: mut window.Window): ?window.Event from w {
    return w.Poll()
}

PumpTwice(w: mut window.Window): int {
    var n := 0
    if a := Pump(w) {
        n += Feed(a.kind)
    }
    if b := Pump(w) {
        n += Feed(b.kind)
    }
    return n + PollLoop(w)
}

Run(w: window.Window) {
    var v := w
    _ = PollLoop(mut v)
    v.Close()
}

Spawn(io: Io, w: window.Window) {
    scope s := io.Scope() {
        s.go Run(w)
    }
}

export Main(sys: &System) {
    var w := window.Open(sys.io, window.DefaultWindowOptions) else { return }
    _ = PumpTwice(mut w)
    w.Close()
}
`

// TestWindowEventLoan checks that every marked line of windowLoanReject draws
// exactly its code, and that windowLoanAccept checks clean on every hosted
// target.
func TestWindowEventLoan(t *testing.T) {
	root := t.TempDir()
	stdDir := copyStd(t, root, nil)
	write := func(dir, src string) string {
		d := filepath.Join(root, dir)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "main.mk"), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		return d
	}
	t.Run("reject", func(t *testing.T) {
		d := write("reject", windowLoanReject)
		out, _ := mkCmd(t, d, stdDir, "check", "main.mk")
		var want []string
		for i, l := range strings.Split(windowLoanReject, "\n") {
			if m := windowLoanMarker.FindStringSubmatch(l); m != nil {
				want = append(want, strconv.Itoa(i+1)+" "+m[1])
			}
		}
		got := diagCodes(out)
		slices.Sort(want)
		slices.Sort(got)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("want %v, got %v\n%s", want, got, out)
		}
		if strings.Contains(out, "std/") || strings.Contains(out, "std\\") {
			t.Errorf("std drew a diagnostic:\n%s", out)
		}
	})
	d := write("accept", windowLoanAccept)
	for _, tgt := range []string{"x86_64-windows", "x86_64-linux", "aarch64-linux", "x86_64-macos", "aarch64-macos"} {
		t.Run("accept/"+tgt, func(t *testing.T) {
			out, status := mkCmd(t, d, stdDir, "check", "--target", tgt, "main.mk")
			if status != 0 {
				t.Fatalf("mk check --target %s: exit %d\n%s", tgt, status, out)
			}
		})
	}
}
