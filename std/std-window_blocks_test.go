// Why: std.window's portable test blocks must pass at dev and release and under
// both carrier counts, and its API must type-check on every target.
// What: TestWindow_Blocks and TestWindow_CheckTargets.
// How: runs `mk test --std=std.window` over a copy of std in each mode, and
// runs `mk check --target=<t>` on a minimal caller importing std.window.

package std

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var windowSummary = regexp.MustCompile(`(?m)^(\d+) passed, (\d+) failed`)

func windowBlocks(t *testing.T, carriers string, flags ...string) {
	t.Helper()
	root := t.TempDir()
	stdDir := copyStd(t, root, nil)
	t.Setenv("MK_CARRIERS", carriers)
	t.Setenv("MK_CACHE", filepath.Join(root, "cache"))
	args := append([]string{"test", "--std=std.window"}, flags...)
	out, status := mkCmd(t, root, stdDir, args...)
	if strings.Contains(out, "no usable LLVM") {
		t.Skipf("needs the LLVM toolchain: %s", out)
	}
	m := windowSummary.FindStringSubmatch(out)
	if status != 0 || m == nil || m[2] != "0" {
		t.Fatalf("mk %s (MK_CARRIERS=%s): exit %d\n%s", strings.Join(args, " "), carriers, status, out)
	}
	if m[1] == "0" {
		t.Fatalf("mk %s: no block ran\n%s", strings.Join(args, " "), out)
	}
}

// TestWindow_Blocks runs every std.window block on this host.
func TestWindow_Blocks(t *testing.T) {
	for _, prof := range []string{"dev", "release"} {
		for _, carriers := range []string{"1", "16"} {
			t.Run(prof+"/"+carriers, func(t *testing.T) {
				var flags []string
				if prof == "release" {
					flags = append(flags, "--release")
				}
				windowBlocks(t, carriers, flags...)
			})
		}
	}
}

// TestWindow_CheckTargets verifies std.window compiles on all 5 hosted targets
// and that simulated Io handles fail cleanly with Unsupported.
func TestWindow_CheckTargets(t *testing.T) {
	root := t.TempDir()
	stdDir := copyStd(t, root, nil)
	pkg := "const Package = pkg.Package(name: \"winchk\", mk: \"0.6\", bins: [pkg.Bin(name: \"app\", root: \"src\", subsystem: \"console\")])\n"
	main := `import std.sim
import std.window

FailIfNotUnsupported(e: window.Error, what: str) {
    match e {
        window.Unsupported { return }
        _ { Panic(what) }
    }
}

CheckSimGet(w: &window.Window, a: &Alloc, sio: Io) {
    _ = w.GetClipboard(a, sio) else e {
        FailIfNotUnsupported(e, "GetClipboard must return Unsupported under Sim")
        return
    }
    Panic("GetClipboard succeeded under Sim")
}

CheckSimSet(w: &window.Window, sio: Io) {
    w.SetClipboard(sio, "sim") else e {
        FailIfNotUnsupported(e, "SetClipboard must return Unsupported under Sim")
        return
    }
    Panic("SetClipboard succeeded under Sim")
}

CheckSimMon(w: &window.Window, sio: Io) {
    _ = w.MonitorInfo(sio) else e {
        FailIfNotUnsupported(e, "MonitorInfo must return Unsupported under Sim")
        return
    }
    Panic("MonitorInfo succeeded under Sim")
}

export Main(sys: &System) {
    var simw := sim.Sim.New(sys.arena, 1) else { return }
    defer simw.Free()
    sio := simw.Io()
    match window.Open(sys.heap, sio, window.DefaultWindowOptions) {
        ok(sw) {
            sw.Close()
            Panic("window.Open succeeded under Sim")
        }
        err(e) {
            FailIfNotUnsupported(e, "window.Open must return Unsupported under Sim")
        }
    }

    var opts := window.DefaultWindowOptions
    opts.title = "winchk"
    opts.width = 120
    opts.height = 90
    opts.resizable = false
    opts.fullscreen = window.Fullscreen.Windowed
    opts.visible = false
    opts.events = 64
    w := window.Open(sys.heap, sys.io, opts) else { return }
    defer w.Close()

    _ = w.SetImeRect(10, 20, 4, 16) else {}
    CheckSimGet(&w, sys.arena.Alloc(), sio)
    CheckSimSet(&w, sio)
    CheckSimMon(&w, sio)
    for ev := w.Poll() {
        match ev.kind {
            .Pointer(x: _, y: _, id: _) {}
            .Button(button: _, down: _, x: _, y: _, mods: _, id: _) {}
            .Touch(phase: _, x: _, y: _, id: _) {}
            .ImePreedit(text: _, cursor_start: _, cursor_end: _) {}
            .ImeCommit(text: _) {}
            _ {}
        }
    }
}
`
	if err := os.WriteFile(filepath.Join(root, "pkg.mk"), []byte(pkg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "main.mk"), []byte(main), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MK_CACHE", filepath.Join(root, "cache"))
	for _, tgt := range []string{"x86_64-windows", "x86_64-linux", "aarch64-linux", "x86_64-macos", "aarch64-macos"} {
		t.Run(tgt, func(t *testing.T) {
			out, status := mkCmd(t, root, stdDir, "check", "--target", tgt)
			if status != 0 {
				t.Fatalf("mk check --target %s failed (exit %d):\n%s", tgt, status, out)
			}
		})
	}
	out, status := mkCmd(t, root, stdDir, "run")
	if status != 0 {
		t.Fatalf("mk run failed (exit %d):\n%s", status, out)
	}
}
