// Why: a package's shim, C sources and assembly sources are independent
// Clang runs, often many, and their flags may name files relative to the
// package as a C build run from its root would.
// What: cObjectsOf, which compiles one package's C objects (cObjects).
// How: three passes over the jobs in link order. The first, serial,
// builds each job's command line and key base and takes a cache hit; the
// second compiles the misses, each Clang run in the package root, so a
// relative -I, -include or -imacros names a path of the package. A miss
// whose flags are all plain or search-path flags (cobjSearchDirs) writes
// only its object and the side files named after it, so those run at once
// on the world's workers (world.parallel); any other flag may write in the
// working directory, so such a miss runs by itself, after them, in link
// order. Explicit -save-temps jobs stage their intermediate files privately
// so that even independent builds can compile in the same package root.
// The third pass, serial again and in link order, keys and stores each
// compiled object (the dependency hasher is one goroutine's) and reports
// the first failure. The objects, their order and their keys do not
// depend on the worker count. Under MK_CACHE_VERIFY a hit is compiled again
// and compared with the stored object (cobj_verify.go).

package driver

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"strconv"

	"mk/internal/cache"
	"mk/internal/cimport"
	"mk/internal/diag"
	"mk/internal/source"
	"mk/internal/toolchain"
)

// cobjJob is one object of a package's C: its source, the compile, and
// what the passes of cObjectsOf learn of it.
type cobjJob struct {
	in    string
	rel   string // the package-relative path, canonical; "" for the shim
	asm   bool
	shim  bool
	flags []string
	name  string

	saveTemps int  // index of the explicit option in cj.Flags, or -1
	saveCwd   bool // publish saved intermediates in the package root

	cj       toolchain.CJob
	src      []byte
	args     []string
	base     source.Hash
	dirs     []string // the header search path (cobjSearchDirs)
	plain    bool     // every flag is plain or a search path (cobjSearchDirs)
	modelled bool     // the key models every way the compile reads
	hit      bool
	found    cobjHit // under MK_CACHE_VERIFY, the stored object to compare
	key      source.Hash
	err      error // the compile's
}

// cObjectsOf compiles one package's C objects into dir (cObjects).
func (w *world) cObjectsOf(ctx context.Context, ci *cImports, dir string, tools *toolchain.Tools, st *cache.Store, triple string, release bool, work string, cflags []string) ([]string, []source.Hash, []*diag.Diagnostic) {
	if ci == nil || ci.man == nil {
		return nil, nil, nil
	}
	if d := ci.missingShim(); d != nil {
		return nil, nil, []*diag.Diagnostic{d}
	}
	rd, err := tools.ResourceDir(ctx)
	if err != nil {
		return nil, nil, []*diag.Diagnostic{toolErr(err, "clang did not report its resource directory")}
	}
	opt := toolchain.O0
	if release {
		opt = toolchain.O3
	}
	var jobs []*cobjJob
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, []*diag.Diagnostic{diag.Toolchain("fs", "mkdir", err.Error(), "cannot make the C work directory")}
	}
	if ci.shim != "" {
		p := filepath.Join(dir, "mk_shim.c")
		if err := os.WriteFile(p, []byte(ci.shim), 0o644); err != nil {
			return nil, nil, []*diag.Diagnostic{diag.Toolchain("fs", "write", err.Error(), "cannot write the C shim")}
		}
		jobs = append(jobs, &cobjJob{in: p, shim: true, name: "mk_shim"})
	}
	for i, cs := range ci.man.CSources {
		jobs = append(jobs, &cobjJob{in: filepath.Join(ci.root, filepath.FromSlash(cs.Path)), rel: path.Clean(cs.Path), flags: cs.Flags, name: "c" + strconv.Itoa(i)})
	}
	for _, i := range asmSourcesFor(ci.man, w.cfg.Target.Name) {
		as := ci.man.AsmSources[i].Path
		jobs = append(jobs, &cobjJob{in: filepath.Join(ci.root, filepath.FromSlash(as)), rel: path.Clean(as), asm: true, name: "s" + strconv.Itoa(i)})
	}
	var sysroot string
	if len(ci.sysdir) > 0 {
		sysroot = ci.sysdir[0] // as the translation's --sysroot
	}
	// std.libc's generated headers, for the package's own C. They
	// come after the package root's -I and before a sysroot's -isystem:
	// the program links std.libc, not the sysroot's C library, so its
	// declarations are the ones a C source must see. The shim reads the
	// headers as the binding did and the assembly sources include
	// nothing of C, so neither gets them.
	var libcDir string
	if len(ci.man.CSources) > 0 {
		d, err := w.writeLibcHeaders(st, work)
		if err != nil {
			return nil, nil, []*diag.Diagnostic{diag.Toolchain("fs", "write", err.Error(), "cannot write std.libc's C headers")}
		}
		libcDir = d
	}
	include := cIncludeDirs(ci.man, ci.root)
	dh := cimport.NewDepHasher(st)
	defer dh.Save()
	// The misses: batch compiles on the workers, alone one at a time after
	// it, since its flags may write files in the package root that another
	// compile there would read or overwrite.
	var batch, alone []*cobjJob
	for _, j := range jobs {
		system := ci.sysdir
		if libcDir != "" && !j.shim && !j.asm {
			system = append([]string{libcDir}, ci.sysdir...)
		}
		j.cj = toolchain.CJob{Triple: triple, Input: j.in, Output: filepath.Join(dir, j.name+".o"), Dir: ci.root, Opt: opt, ResourceDir: rd,
			Include: include, System: system, Sysroot: sysroot, Flags: j.flags, Hosted: j.shim}
		if !j.asm {
			// The flags that keep the work directory out of the object's
			// debug information (cobjReproFlags), the bin's target flags
			// (cTargetFlags), then those the headers' triple fixes, come
			// before the manifest's own.
			j.cj.Flags = append(append(append(cobjReproFlags(j.rel), cflags...), ci.sysFlags...), j.flags...)
			// The object depends on every header the compile reads.
			j.cj.DepFile = filepath.Join(dir, j.name+".d")
			j.saveTemps, j.saveCwd = cobjSaveTemps(j.cj.Flags)
			if j.saveTemps >= 0 {
				// Each build owns its work tree and each job its slot in it.
				// Clang can use the final object path for side files without
				// sharing a directory of intermediates with another job.
				j.cj.Output = filepath.Join(dir, "unit-"+j.name, j.name+".o")
			}
		}
		if j.src, err = os.ReadFile(j.in); err != nil {
			return nil, nil, []*diag.Diagnostic{diag.Toolchain("fs", "read "+filepath.Base(j.in), pathErrText(err), "cannot read "+filepath.Base(j.in))}
		}
		switch {
		case cobjLookup(j, dh, st, tools, w.cfg.CacheVerify):
		case j.plain:
			batch = append(batch, j)
		default:
			alone = append(alone, j)
		}
	}
	compile := func(j *cobjJob) {
		if j.asm {
			j.err = tools.CompileAsm(ctx, j.cj)
		} else {
			j.err = compileCWithSavedTemps(ctx, tools, j.cj, j.saveTemps, j.saveCwd)
		}
	}
	faults := w.parallel(len(batch), func(k int) string { return "compile " + filepath.Base(batch[k].in) }, func(k int) { compile(batch[k]) })
	if len(faults) > 0 {
		return nil, nil, faults
	}
	for _, j := range alone {
		compile(j)
	}
	var objs []string
	var keys []source.Hash
	for _, j := range jobs {
		if !j.hit {
			if j.err == nil && j.found.path != "" {
				w.packs.verified(verifyFile(st, cache.KindCObj, j.found.key, j.found.path, j.cj.Output))
			}
			if d := cobjStore(j, dh, st, work); d != nil {
				return nil, nil, []*diag.Diagnostic{d}
			}
		}
		objs, keys = append(objs, j.cj.Output), append(keys, j.key)
	}
	return objs, keys, nil
}

// cobjLookup forms j's command line and key base, and reports whether the
// store holds its object, which it then copies to the job's output. Under
// verify (MK_CACHE_VERIFY) a stored object is recorded in j.found and the
// job is compiled anyway, to be compared with it (verifyFile).
func cobjLookup(j *cobjJob, dh *cimport.DepHasher, st *cache.Store, tools *toolchain.Tools, verify bool) bool {
	j.args, _ = toolchain.CArgs(j.cj, j.asm)
	h := source.NewHasher("mk.driver.cobj.v4")
	h.Hash(tools.Identity())
	// The source's path, which the command line's -I names the root of:
	// the same bytes elsewhere search other headers beside them and
	// expand __FILE__ to another path.
	h.String(j.rel)
	// The working directory, where a flag's relative path resolves.
	h.String(j.cj.WorkDir())
	for _, a := range j.args {
		if a == j.in || a == j.cj.Output || a == j.cj.DepFile {
			continue
		}
		h.String(a)
	}
	h.Bytes(j.src)
	j.base = h.Sum()
	// A flag cobjSearchDirs does not model leaves the object uncached: a
	// miss, never a stale hit. So does an assembly source, or a unit whose
	// text spells an assembler file directive: the files .include and
	// .incbin read are in no dependency file. So does a debug flag whose
	// object names a path of the build's work directory (cobjDebugFlags):
	// a fresh compile in another build would differ from it.
	j.dirs, j.plain = cobjSearchDirs(j.cj)
	j.modelled = j.plain && !j.asm && cobjAsmFree(j.src, j.args) && cobjDebugPathFree(j.args)
	if st == nil || !j.modelled {
		return false
	}
	key, ok := cobjCandidate(dh, cimport.Cands(st, cobjListKey(j.base)), j.base)
	if !ok {
		return false
	}
	p, ok, _ := st.FilePath(cache.KindCObj, key)
	if !ok {
		return false
	}
	if verify {
		j.found = cobjHit{key: key, path: p}
		return false
	}
	data, err := os.ReadFile(p)
	if err != nil || os.WriteFile(j.cj.Output, data, 0o644) != nil {
		return false
	}
	j.hit, j.key = true, key
	return true
}

// cobjStore keys the compiled object of j, stores it when its key models
// what the compile read, and returns the compile's failure as a
// diagnostic.
func cobjStore(j *cobjJob, dh *cimport.DepHasher, st *cache.Store, work string) *diag.Diagnostic {
	if j.err != nil {
		what := "the C source " + filepath.Base(j.in)
		if j.asm {
			what = "the assembly source " + filepath.Base(j.in)
		} else if j.shim {
			what = "the C import shim"
		}
		return toolErrIn(j.err, "clang", what+" did not compile", work)
	}
	// A quoted include may search beside the source, but the shim is in
	// this build's own work directory, where no header can appear.
	var roots []string
	if !j.shim {
		roots = []string{j.in}
	}
	// The lookups of text no dependency holds: the command line's
	// macros, and the shim, which is no root.
	texts := defineLines(j.args)
	if j.shim {
		texts = append(texts, string(j.src))
	}
	key, cand, ok := cobjKeyIn(dh, j.base, j.cj.DepFile, j.cj.WorkDir(), j.in, j.dirs, roots, texts...)
	if !ok || !j.modelled || !cobjDepsAsmFree(cand.Deps) {
		// An object not cached may have read what its key does not name
		// (a file a flag names, a header the -MD list leaves out or names
		// by a path this cannot read, a file its assembly reads), so the
		// link's key takes its bytes.
		data, err := os.ReadFile(j.cj.Output)
		if err != nil {
			return diag.Toolchain("fs", "read "+filepath.Base(j.cj.Output), pathErrText(err), "cannot read the object of "+filepath.Base(j.in))
		}
		key = source.HashBytes("mk.driver.cobj.bytes.v1", data)
	} else if st != nil {
		cimport.PutCand(st, cobjListKey(j.base), cand)
		storeFile(st, cache.KindCObj, key, j.cj.Output)
	}
	j.key = key
	return nil
}
