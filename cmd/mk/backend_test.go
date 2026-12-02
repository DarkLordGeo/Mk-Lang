// Why: --backend (llvm or native) must be accepted across build, run, and
// test commands and reject unknown backend names with exit status 2.
//
// What: TestBackendFlags verifying flag parsing and validation for
// newNativeFlagSet ("build", "run") and newTestFlagSet ("test").
//
// How: parses argument slices into flag sets, validates backend selection
// into driver.Config.Backend, and checks invalid values fail.

package main

import (
	"io"
	"testing"

	"mk/internal/driver"
)

func TestBackendFlags(t *testing.T) {
	t.Parallel()
	for _, cmd := range []string{"build", "run"} {
		for _, tc := range []struct {
			args []string
			ok   bool
			want driver.BackendMode
		}{
			{nil, true, driver.BackendLLVM},
			{[]string{"--backend", "llvm"}, true, driver.BackendLLVM},
			{[]string{"--backend", "native"}, true, driver.BackendNative},
			{[]string{"--backend", "bogus"}, false, driver.BackendLLVM},
		} {
			var nf nativeFlags
			fs := newNativeFlagSet(cmd, io.Discard, &nf)
			if _, _, err := parseArgs(fs, tc.args, false); err != nil {
				t.Fatalf("%s %v: %v", cmd, tc.args, err)
			}
			cfg, ok := nf.config("", io.Discard)
			if ok != tc.ok {
				t.Fatalf("%s %v: ok=%v, want %v", cmd, tc.args, ok, tc.ok)
			}
			if ok && cfg.Backend != tc.want {
				t.Fatalf("%s %v: Backend=%v, want %v", cmd, tc.args, cfg.Backend, tc.want)
			}
		}
	}

	var good bool
	var cfg driver.Config
	for _, tc := range []struct {
		v    string
		ok   bool
		want driver.BackendMode
	}{
		{"", true, driver.BackendLLVM},
		{"llvm", true, driver.BackendLLVM},
		{"native", true, driver.BackendNative},
		{"invalid", false, driver.BackendLLVM},
	} {
		var tf testFlags
		fs := newTestFlagSet(io.Discard, &tf)
		if err := fs.Parse([]string{"--backend", tc.v}); err != nil {
			t.Fatalf("test --backend=%q parse: %v", tc.v, err)
		}
		cfg = driver.Config{}
		good = backendFlag(&cfg, tf.backend, io.Discard)
		if good != tc.ok || (good && cfg.Backend != tc.want) {
			t.Fatalf("test --backend=%q: ok=%v want=%v, backend=%v", tc.v, good, tc.ok, cfg.Backend)
		}
	}
}
