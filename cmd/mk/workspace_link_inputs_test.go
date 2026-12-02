// Why: a workspace build must not link against a superseded member artifact.
// What: TestWorkspace_LinkInputs checks a warm ELF archive and a Windows DLL.
// How: seed an old library in the build directory, replace it via an earlier
// member, and check the later member's executable after serial and parallel builds.

package main

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWorkspace_LinkInputs(t *testing.T) {
	for _, tc := range []struct {
		name, target, kind, lib, exe string
		oldSymbol                    string
		prefixBins                   int
	}{
		{"warm ELF archive", "x86_64-linux", "static", "libapi.a", "consumer", "Api", 16},
		{"Windows DLL", "x86_64-windows", "dynamic", "api.dll", "consumer.exe", "OldApi", 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.kind == "dynamic" && runtime.GOOS != "windows" {
				t.Skip("runs the Windows consumer")
			}
			var bins strings.Builder
			for i := range tc.prefixBins {
				fmt.Fprintf(&bins, "        pkg.Bin(name: \"pre%d\", root: \".\", kind: \"static\", runtime: \"none\"),\n", i)
			}
			producerManifest := fmt.Sprintf(`const Package = pkg.Package(
    name: "producer",
    bins: [
%s        pkg.Bin(name: "api", root: ".", kind: %q, runtime: "none"),
    ],
)
`, bins.String(), tc.kind)
			ws := writeFiles(t, map[string]string{
				"producer/pkg.mk": producerManifest,
				"consumer/pkg.mk": fmt.Sprintf(`const Package = pkg.Package(
    name: "consumer",
    bins: [pkg.Bin(name: "consumer", root: ".")],
    links: [pkg.Link(name: %q, kind: %q, path: %q, target: %q)],
    unsafe_modules: ["."],
)
`, tc.lib, tc.kind, tc.lib, tc.target),
				"consumer/main.mk": `extern Api(): i32

export Main(sys: &System): int {
    unsafe "Api takes no arguments and returns an integer" {
        return int(Api())
    }
}
`,
			})
			producer, consumer := filepath.Join(ws, "producer"), filepath.Join(ws, "consumer")
			t.Chdir(consumer)
			api := filepath.Join(producer, "api.mk")
			put := func(path string, data []byte) {
				t.Helper()
				if err := os.WriteFile(path, data, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			readLib := func(t *testing.T) []byte {
				t.Helper()
				b, err := os.ReadFile(tc.lib)
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			const apiSource = "export extern %s(): i32 {\n    return %d\n}\n"
			put(api, fmt.Appendf(nil, apiSource, tc.oldSymbol, 11))
			args := []string{"build", "--target", tc.target}
			if st, out, errOut := mk(append(args, "--bin", "api", producer)...); st != 0 {
				t.Fatalf("seed library: %d, stdout %q, stderr %q", st, out, errOut)
			}
			put(filepath.Join(ws, "pkg.mk"), []byte(`const Package = pkg.Package(
    name: "workspace",
    members: ["producer", "consumer"],
)
`))
			old := readLib(t)
			if tc.kind == "static" {
				if st, out, errOut := mk(append(args, consumer)...); st != 0 {
					t.Fatalf("seed consumer: %d, stdout %q, stderr %q", st, out, errOut)
				}
				workspaceELFReturn(t, tc.exe, 11)
			} else {
				args = append(args, "--no-cache")
			}
			put(api, fmt.Appendf(nil, apiSource, "Api", 22))
			for _, jobs := range []string{"1", "8"} {
				for i := range 5 {
					t.Run(fmt.Sprintf("j%s/run%d", jobs, i+1), func(t *testing.T) {
						put(tc.lib, old)
						if st, out, errOut := mk(append(args, "-j", jobs, ws+"/...")...); st != 0 {
							t.Fatalf("rebuild: %d, stdout %q, stderr %q", st, out, errOut)
						}
						if bytes.Equal(readLib(t), old) {
							t.Fatal("producer did not replace the library")
						}
						if tc.kind == "static" {
							workspaceELFReturn(t, tc.exe, 22)
							return
						}
						cmd := exec.Command(filepath.Join(consumer, tc.exe))
						out, err := cmd.CombinedOutput()
						if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 22 {
							t.Fatalf("consumer exit = %v, want 22: %v\n%s", cmd.ProcessState, err, out)
						}
					})
				}
			}
		})
	}
}

func workspaceELFReturn(t *testing.T, path string, want uint32) {
	t.Helper()
	f, err := elf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	syms, err := f.Symbols()
	if err != nil {
		t.Fatal(err)
	}
	for _, sym := range syms {
		if sym.Name != "Api" || elf.ST_TYPE(sym.Info) != elf.STT_FUNC || sym.Size == 0 {
			continue
		}
		section := f.Sections[sym.Section]
		code := make([]byte, sym.Size)
		if _, err := section.ReadAt(code, int64(sym.Value-section.Addr)); err != nil {
			t.Fatal(err)
		}
		// Api returns a constant. The dev object carries its little-endian
		// immediate in the function, not at a call site or elsewhere in .text.
		if !bytes.Contains(code, binary.LittleEndian.AppendUint32(nil, want)) {
			t.Fatalf("consumer's Api code % x does not return %d", code, want)
		}
		return
	}
	t.Fatal("consumer has no linked Api function")
}
