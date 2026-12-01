// Why: Brotli decoding handles complex RFC 7932 Huffman, window, and static
// dictionary streams where malformed or truncated bytes must never panic or hang.
//
// What: FuzzBrotliDecode.
//
// How: seeds with RFC 7932 static dictionary vectors, uncompressed/RLE/node
// vectors, and truncated prefixes, fuzzing compress.Brotli, BrotliDecoder, and
// BrotliContent under strict output limits.

package std

import (
	"bufio"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func copyStdDirTB(tb testing.TB, srcRoot, dstRoot string) {
	tb.Helper()
	err := filepath.WalkDir(srcRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil {
			return err
		}
		dst := filepath.Join(dstRoot, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o644)
	})
	if err != nil {
		tb.Fatal(err)
	}
}

func buildBrAuditExe(tb testing.TB) string {
	tb.Helper()
	if existing := os.Getenv("MK_AUDIT_BR_EXE"); existing != "" {
		if _, err := os.Stat(existing); err == nil {
			return existing
		}
	}
	dir, err := os.MkdirTemp("", "brfuzz-bin-*")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		brAuditWorker.mu.Lock()
		if brAuditWorker.client != nil {
			brAuditWorker.client.close()
			brAuditWorker.client = nil
		}
		brAuditWorker.mu.Unlock()
		_ = os.RemoveAll(dir)
	})
	root := imgKitRoot(tb)
	stdDir := filepath.Join(dir, "std")
	copyStdDirTB(tb, filepath.Join(root, "std"), stdDir)
	shimPath := filepath.Join(stdDir, "compress", "zz_br_piece_shim.mk")
	if err := os.WriteFile(shimPath, []byte(brPieceShim), 0o644); err != nil {
		tb.Fatal(err)
	}
	mainPath := filepath.Join(dir, "main.mk")
	if err := os.WriteFile(mainPath, []byte(brOracleProg), 0o644); err != nil {
		tb.Fatal(err)
	}
	mkBin := filepath.Join(root, "mk")
	exe := filepath.Join(dir, "broracle")
	if runtime.GOOS == "windows" {
		mkBin += ".exe"
		exe += ".exe"
	}
	cmd := exec.Command(mkBin, "build", "--release", "-o", exe, mainPath)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "MK_STD="+stdDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		tb.Fatalf("mk build br oracle: %v\n%s", err, out)
	}
	_ = os.Setenv("MK_AUDIT_BR_EXE", exe)
	return exe
}

var brAuditWorker struct {
	mu     sync.Mutex
	exe    string
	client *brOracleClient
}

func startBrAuditClient(t testing.TB, exe string) *brOracleClient {
	t.Helper()
	brAuditWorker.mu.Lock()
	defer brAuditWorker.mu.Unlock()
	if brAuditWorker.client == nil || brAuditWorker.exe != exe {
		cmd := exec.Command(exe)
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		brAuditWorker.exe = exe
		brAuditWorker.client = &brOracleClient{cmd: cmd, in: in, out: bufio.NewReader(out)}
	}
	return brAuditWorker.client
}

func FuzzBrotliDecode(f *testing.F) {
	// Pre-build the oracle executable once before spawning fuzz workers so every
	// worker immediately runs fuzz iterations at native pipe speed.
	exe := buildBrAuditExe(f)

	// Seed valid RFC 7932 & static-dictionary vectors + truncated prefixes.
	fox := []byte("\x0b\x15\x80The quick brown fox jumps over the lazy dog\x03")
	dictSample := []byte{
		0x1b, 0x4f, 0x0a, 0x10, 0x9c, 0x09, 0x36, 0x4e, 0xa8, 0x77, 0x37, 0xbc, 0x26, 0x33, 0x63, 0xa3,
		0xd3, 0x20, 0x67, 0x78, 0x7a, 0xf2, 0x0d, 0x2d, 0xac, 0x41, 0xca, 0xe6, 0xf2, 0x32, 0x18, 0x1c,
		0xb0, 0xf7, 0xe0, 0xfb, 0x8b, 0x4d, 0x8b, 0xdb, 0xa0, 0xba, 0x39, 0xb3, 0xe7, 0x45, 0x61, 0xec,
		0x8a, 0x51, 0xcc, 0xc7, 0x3e, 0x1e, 0x52, 0x2b, 0x97, 0x6a, 0x86, 0xab, 0x3e, 0xd8, 0x90, 0xc4,
		0x4f, 0x8b, 0xf2, 0x5c, 0x34, 0x44, 0xc0, 0x0c, 0x19, 0x39, 0xc4, 0xfc, 0x40, 0x50, 0x04, 0xc4,
		0x12, 0x1c, 0x51, 0xa0, 0x5c, 0x41, 0xd3, 0xc5, 0x87, 0xf1, 0x97, 0x05, 0x00, 0xd0,
	}
	for _, s := range [][]byte{{}, {0x06}, {0xff, 0xff}, fox, fox[:len(fox)/2], dictSample, dictSample[:17]} {
		f.Add(s)
	}
	for _, v := range brEdgeVectors() {
		f.Add(v.comp)
		if len(v.comp) > 1 {
			f.Add(v.comp[:len(v.comp)-1])
		}
	}
	for _, v := range brGoogleVectors {
		if len(v.comp) <= 2048 {
			f.Add(v.comp)
		}
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 65536 {
			return
		}
		c := startBrAuditClient(t, exe)
		const outLim = 8192
		rOne := c.call(t, 1, outLim, 0, 0, data)
		rStream := c.call(t, 2, outLim, 0, int32(1|(1<<16)), data)
		if rOne.verdict != rStream.verdict {
			t.Fatalf("Brotli one-shot verdict %c != stream %c", rOne.verdict, rStream.verdict)
		}
		if rOne.verdict == 'O' && (rOne.n != rStream.n || rOne.crc != rStream.crc) {
			t.Fatalf("Brotli output mismatch: one-shot=(%d,%#x) stream=(%d,%#x)", rOne.n, rOne.crc, rStream.n, rStream.crc)
		}
		// Exercise BrotliContent wrapper (mode 2) with generous 64 KiB scratch arena.
		rContent := c.call(t, 4, 65536, outLim, 2, data)
		if rOne.verdict == 'O' && (rContent.verdict != 'O' || rContent.n != rOne.n || rContent.crc != rOne.crc) {
			t.Fatalf("BrotliContent mismatch on valid stream: (%c,%d,%#x) vs (%d,%#x)", rContent.verdict, rContent.n, rContent.crc, rOne.n, rOne.crc)
		}
	})
}
