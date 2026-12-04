// Why: native entropy must fill the buffer or report refusal, without ever
// accepting bytes from a simulated or foreign Io.
// What: TestSTDCRYPTO_RandomNative.
// How: run against the real OS source and a test-only platform source that
// reports an error after a partial write.

package std

import (
	"runtime"
	"testing"
)

const entropyFixture = `import std.core
import std.raw
import std.rt

export EntropyCompileIo(): Io {
    return core.MakeIo(raw.Null[core.IoTable](), 0)
}

export EntropyUsesTasks(): bool {
    return rt.UsesTasks()
}

export EntropyForeign(table: &IoTable): Foreign {
    unsafe "the test's table outlives its Foreign" {
        return ForeignIo(raw.Null[u8](), table)
    }
}
`

func TestSTDCRYPTO_RandomNative(t *testing.T) {
	fixtures := map[string]string{"runtime/entropy_fixture.mk": entropyFixture}
	t.Run("system", func(t *testing.T) {
		const src = `import std.crypto
import std.runtime

export Main(sys: &System): crypto.EntropyUnavailable!void {
    Assert(!runtime.EntropyUsesTasks())
    var b: [640]u8 = [0; 640]
    zero: [640]u8 = [0; 640]
    try crypto.RandomNative(sys.io, mut b[..])
    Assert(!crypto.Equal(b[..64], zero[..64]))
    Assert(!crypto.Equal(b[512..], zero[512..]))
}
`
		for _, mode := range cryptoModes {
			exe := buildNative(t, fixtures, src, mode...)
			if r := runNative(t, exe, ""); r.code != 0 {
				t.Fatalf("exit %d: %s", r.code, r.stderr)
			}
		}
	})
	t.Run("capability", func(t *testing.T) {
		const src = `import std.crypto
import std.runtime
import std.sim

ExpectRefused(io: Io) {
    var b: [4]u8 = [42; 4]
    var refused := false
    crypto.RandomNative(io, mut b[..]) else e {
        match e {
            crypto.EntropyUnavailable { refused = true }
        }
    }
    Assert(refused && b[0] == 42 && b[3] == 42)
}

ForeignRandom(io: Io, buf: mut []u8): runtime.IoResult {
    _ = io
    for i in 0..buf.Len() {
        buf[i] = 7
    }
    return runtime.IoResult(value: 0, err: runtime.SysErr.None, os: 0)
}

Pinned(io: Io) {
    var b: [32]u8 = [0; 32]
    crypto.RandomNative(io, mut b[..]) else { Assert(false) }
}

Join(thread: runtime.Joined, io: Io) {
    thread.Join(io) else { Join(thread, io.NoCancel()) }
}

export Main(sys: &System): OutOfMemory|Canceled|crypto.EntropyUnavailable!void {
    var s := try sim.Sim.New(sys.arena, 42)
    defer s.Free()
    ExpectRefused(s.Io())
    ExpectRefused(s.Io().NoCancel())

    var table := runtime.InertTable
    table.random = ForeignRandom
    foreign := runtime.EntropyForeign(&table)
    defer foreign.Release()
    io := foreign.Io()
    var b: [4]u8 = [0; 4]
    try crypto.Random(io, mut b[..])
    Assert(b[0] == 7 && b[3] == 7)
    ExpectRefused(io)

    scope cut := sys.io.Scope() {
        cut.Cancel()
        try crypto.RandomNative(sys.io, mut b[..])
        try crypto.RandomNative(sys.io.NoCancel(), mut b[..])
    }
    Join(runtime.Thread(sys.io, Pinned), sys.io)
}
`
		exe := buildNative(t, fixtures, src)
		if r := runNative(t, exe, ""); r.code != 0 {
			t.Fatalf("exit %d: %s", r.code, r.stderr)
		}
	})
	t.Run("refused", func(t *testing.T) {
		const src = `import std.crypto

export Main(sys: &System): crypto.EntropyUnavailable!void {
    var b: [32]u8 = [0; 32]
    try crypto.RandomNative(sys.io, mut b[..0])
    crypto.RandomNative(sys.io, mut b[..]) else e {
        match e {
            crypto.EntropyUnavailable {
                Assert(b[0] == 42)
                return
            }
        }
    }
    Assert(false)
}
`
		const random = `export Random(buf: mut []u8): bool {
    buf[0] = 42
    return false
}
`
		sysDir := runtime.GOOS
		if sysDir == "darwin" {
			sysDir = "macos"
		}

		exe := buildNative(t, map[string]string{"sys/" + sysDir + "/random.mk": random}, src)
		if r := runNative(t, exe, ""); r.code != 0 {
			t.Fatalf("exit %d: %s", r.code, r.stderr)
		}
	})
}
