// Why: in system-libc mode std.sys starts threads with pthread_create and
// reclaims what an ended thread held (its stack mapping and alternate
// signal stack) through pthread_tryjoin_np and the start's ready
// handshake, a path the static runtime never takes; a reap that never
// succeeds would leak a whole mapping per thread and pass every other
// test.
//
// What: TestFFI_ThreadExit, std.sys's four Linux "ThreadExit" blocks built
// in system-libc mode and run on x86_64-linux in dev and release.
//
// How: testLinks gives every build the libc.so.6 link, as TestFFI_Runtime
// does; each profile's links are checked to be libc-mode ones, and exactly
// four blocks must run and pass. It needs the Linux runner (MK_LINUX=1 on
// a Windows host).

package driver

import (
	"testing"

	"mk/internal/toolchain"
	"mk/internal/types"
)

func TestFFI_ThreadExit(t *testing.T) {
	prefix := runner(t, linuxT)
	testLinks = []Link{{Name: "libc.so.6", Kind: linkDynamic, Target: linuxT.Name, Field: "links (FFI-ThreadExit)"}}
	t.Cleanup(func() { testLinks = nil })
	for _, prof := range []types.Profile{types.Dev, types.Release} {
		links, libc := 0, 0
		hooks := TestHooks{OnLink: func(j toolchain.LinkJob) {
			links++
			if j.Interp != "" {
				libc++
			}
		}}
		t.Run(prof.String(), func(t *testing.T) {
			cfg := Config{StdTests: "std.sys", StdDir: ffiStd(), Target: linuxT, Profile: prof, CacheDir: t.TempDir(), TestHooks: hooks}
			rep := mkTest(t, cfg, TestOptions{Run: "ThreadExit"})
			if len(rep.Tests) != 4 {
				t.Errorf("-run ThreadExit selected %d blocks, want 4", len(rep.Tests))
			}
			for _, tc := range rep.Tests {
				judgeStdTest(t, tc, len(prefix) > 0)
			}
		})
		if links == 0 || libc != links {
			t.Errorf("%v: %d of %d links in system-libc mode", prof, libc, links)
		}
	}
}
