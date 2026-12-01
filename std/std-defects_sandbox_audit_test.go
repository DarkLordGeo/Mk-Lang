// Why: kits/sandbox must confine a real OS child process and enforce Job
// spawn blocking, Windows Process Mitigation Win32k blocking, and Restricted
// Token + Low integrity filesystem denial.
//
// What: TestSandboxAudit_RealConfinedChild.
//
// How: builds a release Mk helper child importing `sandbox`, launches real
// confined child processes on Windows, and verifies blocked spawn/Win32k/FS fail.

package std

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func sandboxRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "std", "embed.go")); err == nil {
			return dir
		}
		p := filepath.Dir(dir)
		if p == dir {
			t.Fatalf("repo root not found from %s", dir)
		}
		dir = p
	}
}

func TestSandboxAudit_RealConfinedChild(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-specific Job/Token/Win32k confinement check; Linux uses Landlock/seccomp unit tests")
	}
	root := sandboxRepoRoot(t)
	mkBin := filepath.Join(root, "mk.exe")
	tmp := t.TempDir()
	pkgDir := filepath.Join(tmp, "pkg")
	if err := os.MkdirAll(filepath.Join(pkgDir, "src", "main"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(pkgDir, "src", "probe"), 0o755); err != nil {
		t.Fatal(err)
	}

	pkgMk := `const Package = pkg.Package(
    name: "sbaudit",
    bins: [pkg.Bin(name: "sbaudit", root: "src/main", link_script: "", cpu: "", subsystem: "console")],
    deps: [pkg.Dep(name: "sandbox", kit: "sandbox")],
    c_sources: [],
    c_imports: [],
    asm_sources: [],
    targets: [],
    unsafe_modules: ["src/probe"],
    links: [],
)
`
	probeMk := `import std.dl
import std.raw

// ProbeCreatePopupMenu invokes user32!CreatePopupMenu (backed by win32k!NtUserCreateMenu)
// and cleans up the menu if created, returning true iff Win32k allowed menu creation.
export ProbeCreatePopupMenu(io: Io): bool {
    user32_lib := dl.Open(io, "user32.dll", dl.Search.System) else { return false }
    p_create := user32_lib.Symbol("CreatePopupMenu") else {
        user32_lib.Close(io)
        return false
    }
    p_destroy := user32_lib.Symbol("DestroyMenu") else {
        user32_lib.Close(io)
        return false
    }
    var allowed := false
    unsafe "FFI call to Win32 user32 menu API for confinement verification" {
        fn_create := raw.FnFromAddr[fn(): uint](raw.Addr(p_create))
        fn_destroy := raw.FnFromAddr[fn(uint): i32](raw.Addr(p_destroy))
        h := fn_create()
        if h != 0 {
            _ = fn_destroy(h)
            allowed = true
        }
    }
    user32_lib.Close(io)
    return allowed
}

// ProbeSpawnRestricted launches cmdline using CreateProcessAsUserW with token h_tok
// and waits for exit, returning (spawned_ok, child_exit_code).
export ProbeSpawnRestricted(a: &Arena, io: Io, h_tok: uint, cmdline: str): (ok: bool, code: u32) {
    adv := dl.Open(io, "advapi32.dll", dl.Search.System) else { return (ok: false, code: 99) }
    k32 := dl.Open(io, "kernel32.dll", dl.Search.System) else {
        adv.Close(io)
        return (ok: false, code: 98)
    }
    p_cp := adv.Symbol("CreateProcessAsUserW") else {
        adv.Close(io)
        k32.Close(io)
        return (ok: false, code: 97)
    }
    p_wait := k32.Symbol("WaitForSingleObject") else {
        adv.Close(io)
        k32.Close(io)
        return (ok: false, code: 96)
    }
    p_exit := k32.Symbol("GetExitCodeProcess") else {
        adv.Close(io)
        k32.Close(io)
        return (ok: false, code: 95)
    }
    p_close := k32.Symbol("CloseHandle") else {
        adv.Close(io)
        k32.Close(io)
        return (ok: false, code: 94)
    }

    // UTF-16 nul-terminated command line
    cb := cmdline.AsBytes()
    var wcmd := a.Slice[u16](cb.Len() + 1) else {
        adv.Close(io)
        k32.Close(io)
        return (ok: false, code: 93)
    }
    for i in 0..cb.Len() { wcmd[i] = u16(cb[i]) }
    wcmd[cb.Len()] = 0

    var si: [104]u8 = [0; 104]
    si[0] = 104 // STARTUPINFOW.cb = 104
    var pi: [24]u8 = [0; 24]
    var res_ok := false
    var res_code: u32 = 92
    unsafe "FFI call to Win32 CreateProcessAsUserW to launch confined child" {
        fn_cp := raw.FnFromAddr[fn(uint, *u8, *u16, *u8, *u8, i32, u32, *u8, *u8, *u8, *u8): i32](raw.Addr(p_cp))
        fn_wait := raw.FnFromAddr[fn(uint, u32): u32](raw.Addr(p_wait))
        fn_exit := raw.FnFromAddr[fn(uint, *u32): i32](raw.Addr(p_exit))
        fn_close := raw.FnFromAddr[fn(uint): i32](raw.Addr(p_close))

        ok_sp := fn_cp(h_tok, raw.Null[u8](), raw.DataMut(mut wcmd[..]), raw.Null[u8](), raw.Null[u8](), 0, 0x00000008, raw.Null[u8](), raw.Null[u8](), raw.DataMut(mut si[..]), raw.DataMut(mut pi[..]))
        if ok_sp != 0 {
            h_proc := *raw.PtrCast[u8, uint](raw.Data(pi[0..8]))
            h_thr := *raw.PtrCast[u8, uint](raw.Data(pi[8..16]))
            _ = fn_wait(h_proc, 10000)
            var exit_code: u32 = 127
            _ = fn_exit(h_proc, raw.OfMut(mut exit_code))
            _ = fn_close(h_thr)
            _ = fn_close(h_proc)
            res_ok = true
            res_code = exit_code
        }
    }
    adv.Close(io)
    k32.Close(io)
    return (ok: res_ok, code: res_code)
}
`
	mainMk := `import sandbox
import src.probe
import std.fs
import std.proc

CloseJob(j: &sandbox.WinJob, io: Io) {
    _ = j.Close(io)
}

CloseTok(t: &sandbox.WinRestrictedToken, io: Io) {
    _ = t.Close(io)
}

TrySpawnNoop(a: &Arena, io: Io, self_exe: str): bool {
    args: [2]str = [self_exe, "noop"]
    _ = proc.Run(a, io, args[..], "".AsBytes(), 4096) else { return false }
    return true
}

TryWriteFile(io: Io, path: str, data: []u8): bool {
    fs.WriteAll(io, path, data) else { return false }
    return true
}

export Main(sys: &System): WriteError|OutOfMemory!int {
    a := sys.arena
    io := sys.io
    var out := sys.Stdout()
    mode := sys.args[1]

    if mode == "noop" {
        return 0
    }
    if mode == "job-spawn" {
        var lim := sandbox.DefaultWorkerJobLimits()
        lim.active_process_limit = 1
        lim.ui_restrict_flags = sandbox.JobUiLimitAll
        job := sandbox.CreateJob(a, io, "", lim) else {
            try Print(mut out, "create-job-err\n")
            return 1
        }
        defer CloseJob(&job, io)
        job.AssignCurrentProcess(io) else {
            try Print(mut out, "assign-err\n")
            return 2
        }
        q := job.QueryLimits(a, io) else {
            try Print(mut out, "query-err\n")
            return 3
        }
        Assert(q.active_process_limit == 1 && q.kill_on_job_close)

        // Attempting to spawn a child inside active_process_limit=1 job MUST fail.
        if TrySpawnNoop(a, io, sys.args[0]) {
            try Print(mut out, "unexpected-spawn-succeeded\n")
            try out.Flush()
            return 4
        }
        try Print(mut out, "job-spawn-blocked ok\n")
        try out.Flush()
        return 0
    }
    if mode == "win32k-baseline" {
        if !probe.ProbeCreatePopupMenu(io) {
            return 12
        }
        try Print(mut out, "win32k-baseline ok\n")
        try out.Flush()
        return 0
    }
    if mode == "win32k" {
        // Apply SyscallDisallowWin32k BEFORE touching user32.dll so Win32k initialization is blocked.
        sandbox.ApplyMitigationPolicy(io, sandbox.PolicySystemCallDisable, sandbox.SyscallDisallowWin32k) else e {
            try Print(mut out, "mitigation-apply-err {e}\n", (e))
            try out.Flush()
            return 5
        }
        flags := sandbox.QueryMitigationPolicy(io, sandbox.PolicySystemCallDisable) else e {
            try Print(mut out, "mitigation-query-err {e}\n", (e))
            try out.Flush()
            return 6
        }
        Assert((flags & sandbox.SyscallDisallowWin32k) != 0)
        after := probe.ProbeCreatePopupMenu(io)
        if after {
            try Print(mut out, "win32k-unexpectedly-allowed\n")
            try out.Flush()
            return 7
        }
        try Print(mut out, "win32k-blocked ok\n")
        try out.Flush()
        return 0
    }
    if mode == "spawn-restricted" {
        tok := sandbox.CreateRestrictedToken(io, sandbox.TokenDisableMaxPrivilege | sandbox.TokenLua, sandbox.IntegrityLow, true) else {
            try Print(mut out, "tok-err\n")
            try out.Flush()
            return 8
        }
        defer CloseTok(&tok, io)
        Assert(tok.is_restricted && tok.integrity_rid == sandbox.IntegrityLow)
        blocked_file := sys.args[2]
        allowed_file := sys.args[3]
        exe := sys.args[0]
        cmdline := try a.Fmt("\"{e}\" child-fs \"{b}\" \"{al}\"", (e: exe, b: blocked_file, al: allowed_file))
        r := probe.ProbeSpawnRestricted(a, io, tok.handle, cmdline)
        if !r.ok || r.code != 0 {
            try Print(mut out, "restricted-spawn-failed ok={o} code={c}\n", (o: r.ok, c: r.code))
            try out.Flush()
            return 9
        }
        try Print(mut out, "restricted-child-fs-enforced ok\n")
        try out.Flush()
        return 0
    }
    if mode == "child-fs" {
        blocked_file := sys.args[2]
        allowed_file := sys.args[3]
        // Medium-integrity parent directory MUST deny write from Low/Restricted child.
        if TryWriteFile(io, blocked_file, "denied".AsBytes()) {
            return 10
        }
        // Low-integrity explicit directory MUST allow write.
        if !TryWriteFile(io, allowed_file, "allowed".AsBytes()) {
            return 11
        }
        return 0
    }
    return 99
}
`
	if err := os.WriteFile(filepath.Join(pkgDir, "pkg.mk"), []byte(pkgMk), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "src", "probe", "probe.mk"), []byte(probeMk), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "src", "main", "main.mk"), []byte(mainMk), 0o644); err != nil {
		t.Fatal(err)
	}

	exeDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(exeDir, "sbaudit.exe")
	build := exec.Command(mkBin, "build", "--release", "-o", exe, ".")
	build.Dir = pkgDir
	build.Env = append(os.Environ(),
		"MK_STD="+filepath.Join(root, "std"),
		"MK_KITS="+filepath.Join(root, "kits"),
		"MK_CACHE="+filepath.Join(tmp, "cache"),
		"MK_WORK="+filepath.Join(tmp, "work"),
	)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("mk build failed: %v\n%s", err, out)
	}

	// Sub-case 1: Real child process confined by WinJob active_process_limit=1 cannot spawn.
	out, err := exec.Command(exe, "job-spawn").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "job-spawn-blocked ok") {
		t.Fatalf("job-spawn failed: %v\n%s", err, out)
	}

	// Sub-case 2: Baseline process can invoke Win32k API; confined child under SyscallDisallowWin32k fails.
	out, err = exec.Command(exe, "win32k-baseline").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "win32k-baseline ok") {
		t.Fatalf("win32k-baseline failed: %v\n%s", err, out)
	}
	out, err = exec.Command(exe, "win32k").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "win32k-blocked ok") {
		t.Fatalf("win32k failed: %v\n%s", err, out)
	}

	// Sub-case 3: Real child process launched with CreateRestrictedToken (Restricted SID + Low integrity).
	blockedDir := filepath.Join(tmp, "blocked")
	allowedDir := filepath.Join(tmp, "allowed")
	if err := os.MkdirAll(blockedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(allowedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Grant Restricted SID (S-1-5-12) read+exec to exeDir and rw to allowedDir + Low integrity on allowedDir.
	for _, args := range [][]string{
		{exeDir, "/grant", "*S-1-5-12:(OI)(CI)(RX)"},
		{exe, "/setintegritylevel", "L"},
		{allowedDir, "/grant", "*S-1-5-12:(OI)(CI)(M)"},
		{allowedDir, "/setintegritylevel", "(OI)(CI)L"},
	} {
		if icOut, icErr := exec.Command("icacls", args...).CombinedOutput(); icErr != nil {
			t.Skipf("icacls %v unavailable/denied: %v\n%s", args, icErr, icOut)
		}
	}
	blockedFile := filepath.Join(blockedDir, "secret.txt")
	allowedFile := filepath.Join(allowedDir, "ok.txt")
	out, err = exec.Command(exe, "spawn-restricted", blockedFile, allowedFile).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "restricted-child-fs-enforced ok") {
		t.Fatalf("spawn-restricted failed: %v\n%s", err, out)
	}
	if _, statErr := os.Stat(blockedFile); !os.IsNotExist(statErr) {
		t.Fatalf("confined child managed to create blockedFile %s", blockedFile)
	}
	gotAllowed, readErr := os.ReadFile(allowedFile)
	if readErr != nil || string(gotAllowed) != "allowed" {
		t.Fatalf("allowedFile missing or wrong content: err=%v content=%q", readErr, gotAllowed)
	}
}
