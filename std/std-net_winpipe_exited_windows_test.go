// Why: WinPipeListener.Accept holds the client's process open, checked to
// be the process that holds the client's PID; a client that connected and
// then exited, its pipe end kept alive by another process, must be refused
// rather than resolved to whatever process holds that PID next.
//
// What: TestWinPipeAcceptRefusesExitedClient and its child-process helper
// TestWinPipeExitedClientHelper.
//
// How: the "serve-late" mode of the program winPipeForgedBuild makes
// listens and accepts only once its standard input closes; the helper, a
// second run of this test binary, connects to the pipe, duplicates its pipe
// end into this test process and exits; then the server accepts and must
// answer Reset.

package std

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestWinPipeExitedClientHelper is not a test: run with
// MK_WINPIPE_HELPER_PIPE and MK_WINPIPE_HELPER_PARENT set, it connects to
// that pipe, duplicates its pipe end into the parent process, prints
// "HANDED <number>" and exits.
func TestWinPipeExitedClientHelper(t *testing.T) {
	pipe := os.Getenv("MK_WINPIPE_HELPER_PIPE")
	parent := os.Getenv("MK_WINPIPE_HELPER_PARENT")
	if pipe == "" || parent == "" {
		t.Skip("helper process only")
	}
	ppid, err := strconv.ParseUint(parent, 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	name, err := syscall.UTF16PtrFromString(pipe)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatalf("CreateFile: %v", err)
	}
	// PROCESS_DUP_HANDLE.
	pp, err := syscall.OpenProcess(0x0040, false, uint32(ppid))
	if err != nil {
		t.Fatalf("OpenProcess: %v", err)
	}
	self, _ := syscall.GetCurrentProcess()
	var dup syscall.Handle
	if err := syscall.DuplicateHandle(self, h, pp, &dup, 0, false, syscall.DUPLICATE_SAME_ACCESS); err != nil {
		t.Fatalf("DuplicateHandle: %v", err)
	}
	fmt.Printf("HANDED %d\n", uintptr(dup))
}

func TestWinPipeAcceptRefusesExitedClient(t *testing.T) {
	exe := winPipeForgedBuild(t)
	pipe := fmt.Sprintf(`\\.\pipe\mk-pipeexited-%d-%d`, os.Getpid(), time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	srv := exec.CommandContext(ctx, exe, "serve-late", pipe)
	stdin, err := srv.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := srv.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	srv.Stderr = os.Stderr
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(stdout)
	first, err := r.ReadString('\n')
	if err != nil || !strings.HasPrefix(first, "READY ") {
		_ = srv.Process.Kill()
		_ = srv.Wait()
		t.Fatalf("server did not start: %q %v", first, err)
	}

	helper := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWinPipeExitedClientHelper$", "-test.count=1", "-test.v")
	helper.Env = append(os.Environ(),
		"MK_WINPIPE_HELPER_PIPE="+pipe,
		"MK_WINPIPE_HELPER_PARENT="+strconv.Itoa(os.Getpid()),
	)
	hout, herr := helper.CombinedOutput()
	var handed syscall.Handle
	for _, line := range strings.Split(string(hout), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "HANDED "); ok {
			n, perr := strconv.ParseUint(v, 10, 64)
			if perr == nil {
				handed = syscall.Handle(n)
			}
		}
	}
	if herr != nil || handed == 0 {
		_ = srv.Process.Kill()
		_ = srv.Wait()
		t.Fatalf("helper failed: %v\n%s", herr, hout)
	}
	// The connecting process has exited; this process keeps its pipe end.
	defer syscall.CloseHandle(handed)

	_ = stdin.Close()
	var rest strings.Builder
	for {
		line, rerr := r.ReadString('\n')
		rest.WriteString(line)
		if rerr != nil {
			break
		}
	}
	if err := srv.Wait(); err != nil {
		t.Fatalf("server failed: %v\n%s", err, rest.String())
	}
	out := rest.String()
	t.Logf("server: %s", strings.TrimSpace(out))
	if !strings.Contains(out, "ACCEPT-ERR") || !strings.Contains(out, "Reset") {
		t.Errorf("Accept held a client whose process had exited; want ACCEPT-ERR Reset:\n%s", out)
	}
}
