// Why: go test -fuzz spawns GOMAXPROCS worker subprocesses and runs many seeds;
// rebuilding a release driver per worker or spawning a new process per input
// destroys fuzz throughput.
// What: fuzzCachedExe (cross-worker executable sharing via env), fuzzPipe
// (persistent line-oriented child process pool), and fuzzPipesStopAll.
// How: the first build stores its path in an environment variable inherited by
// fuzz workers and keeps the executable under packageTempDir until TestMain;
// fuzzPipe reuses one long-running child process per driver, restarting on crash.

package std

import (
	"bufio"
	"bytes"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
)

var fuzzExeCache struct {
	mu   sync.Mutex
	exe  map[string]string
	skip map[string]string
	fail map[string]string
}

// fuzzCachedExe returns an executable built once per key and shared with fuzz
// worker subprocesses through MK_FUZZ_EXE_<envKey>. buildFn runs at most once
// per key per process (and zero times in workers that inherit the env var).
func fuzzCachedExe(t testing.TB, envKey string, buildFn func(t testing.TB) (exe, skip, fail string)) string {
	t.Helper()
	envName := "MK_FUZZ_EXE_" + envKey
	if exe := os.Getenv(envName); exe != "" {
		if _, err := os.Stat(exe); err == nil {
			return exe
		}
	}
	fuzzExeCache.mu.Lock()
	defer fuzzExeCache.mu.Unlock()
	if fuzzExeCache.exe == nil {
		fuzzExeCache.exe = map[string]string{}
		fuzzExeCache.skip = map[string]string{}
		fuzzExeCache.fail = map[string]string{}
	}
	if exe, ok := fuzzExeCache.exe[envKey]; ok {
		return exe
	}
	if msg, ok := fuzzExeCache.skip[envKey]; ok {
		t.Skip(msg)
	}
	if msg, ok := fuzzExeCache.fail[envKey]; ok {
		t.Fatal(msg)
	}
	exe, skip, fail := buildFn(t)
	if skip != "" {
		fuzzExeCache.skip[envKey] = skip
		t.Skip(skip)
	}
	if fail != "" {
		fuzzExeCache.fail[envKey] = fail
		t.Fatal(fail)
	}
	fuzzExeCache.exe[envKey] = exe
	_ = os.Setenv(envName, exe)
	return exe
}

// fuzzPipe keeps one line-oriented driver process alive across fuzz inputs
// instead of spawning a new OS process per input.
type fuzzPipe struct {
	mu   sync.Mutex
	exe  string
	args []string
	cmd  *exec.Cmd
	in   *bufio.Writer
	inC  interface{ Close() error }
	out  *bufio.Reader
	errb *bytes.Buffer
	reg  bool
}

var fuzzPipeReg struct {
	mu    sync.Mutex
	pipes []*fuzzPipe
}

func (p *fuzzPipe) registerLocked() {
	if p.reg {
		return
	}
	p.reg = true
	fuzzPipeReg.mu.Lock()
	fuzzPipeReg.pipes = append(fuzzPipeReg.pipes, p)
	fuzzPipeReg.mu.Unlock()
}

func (p *fuzzPipe) stopLocked() {
	if p.cmd == nil {
		return
	}
	_ = p.inC.Close()
	_ = p.cmd.Wait()
	p.cmd = nil
	p.in = nil
	p.inC = nil
	p.out = nil
	p.errb = nil
}

// Stop ends the child process so its executable can be removed.
func (p *fuzzPipe) Stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopLocked()
}

// fuzzPipesStopAll ends every registered fuzzPipe before packageTempDir cleanup.
func fuzzPipesStopAll() {
	fuzzPipeReg.mu.Lock()
	ps := append([]*fuzzPipe(nil), fuzzPipeReg.pipes...)
	fuzzPipeReg.mu.Unlock()
	for _, p := range ps {
		p.Stop()
	}
}

// AskLines writes each record followed by '\n' to the persistent child process
// and reads the matching number of answer lines.
func (p *fuzzPipe) AskLines(t *testing.T, exe string, args []string, records ...string) []string {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd != nil && p.exe != exe {
		p.stopLocked()
	}
	if p.cmd == nil {
		p.registerLocked()
		cmd := exec.Command(exe, args...)
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			_ = stdin.Close()
			t.Fatal(err)
		}
		var eb bytes.Buffer
		cmd.Stderr = &eb
		if err := cmd.Start(); err != nil {
			_ = stdin.Close()
			t.Fatal(err)
		}
		p.exe = exe
		p.args = args
		p.cmd = cmd
		p.inC = stdin
		p.in = bufio.NewWriterSize(stdin, 64*1024)
		p.out = bufio.NewReaderSize(stdout, 64*1024)
		p.errb = &eb
	}
	for _, rec := range records {
		if _, err := p.in.WriteString(rec); err != nil {
			p.diedLocked(t, records, err)
		}
		if err := p.in.WriteByte('\n'); err != nil {
			p.diedLocked(t, records, err)
		}
	}
	if err := p.in.Flush(); err != nil {
		p.diedLocked(t, records, err)
	}
	out := make([]string, len(records))
	for i := range records {
		line, err := p.out.ReadString('\n')
		if err != nil {
			p.diedLocked(t, records, err)
		}
		out[i] = strings.TrimRight(line, "\r\n")
	}
	return out
}

func (p *fuzzPipe) diedLocked(t *testing.T, records []string, err error) {
	t.Helper()
	_ = p.inC.Close()
	waitErr := p.cmd.Wait()
	stderr := ""
	if p.errb != nil {
		stderr = p.errb.String()
	}
	p.cmd = nil
	p.in = nil
	p.inC = nil
	p.out = nil
	p.errb = nil
	sample := strings.Join(records, " | ")
	if len(sample) > 120 {
		sample = sample[:120] + "..."
	}
	t.Fatalf("fuzz driver died on %q: %v (wait: %v)\nstderr: %s", sample, err, waitErr, stderr)
}
