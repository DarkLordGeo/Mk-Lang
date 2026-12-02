// Why: --backend=native accelerates -O0 dev builds by emitting x86-64 COFF/ELF
// object files directly in Go while preserving identical link keys, cache keys,
// and automatic per-pack fallback to LLVM/clang.
//
// What: toNativeUnit, toNativeConfig, nativeObjKey, and world.tryNativePack.
//
// How: adapts codegen.Unit and codegen.Config into native.Unit and
// native.Config once per unit, calls native.EmitPack for each eligible pack,
// writes the resulting .o bytes into work on success, or returns
// FallbackReason so emitPacks seamlessly runs LLVM codegen and clang.

package driver

import (
	"errors"
	"os"
	"path/filepath"

	"mk/internal/codegen"
	"mk/internal/diag"
	"mk/internal/native"
	"mk/internal/source"
)

func toNativeUnit(u *codegen.Unit) *native.Unit {
	funcs := make([]native.Func, len(u.Funcs))
	for i := range u.Funcs {
		f := &u.Funcs[i]
		funcs[i] = native.Func{
			Symbol:    f.Symbol,
			Key:       f.Key,
			Item:      f.Item,
			Args:      f.Args,
			Body:      f.Body,
			Spawned:   f.Spawned,
			AddrTaken: f.AddrTaken,
			Local:     f.Local,
			Pack:      f.Pack,
			Alias:     f.Alias,
		}
	}
	globals := make([]native.Global, len(u.Globals))
	for i, gl := range u.Globals {
		globals[i] = native.Global{
			Item:   gl.Item,
			Pack:   gl.Pack,
			Local:  gl.Local,
			Define: gl.Define,
		}
	}
	return &native.Unit{
		Funcs:   funcs,
		Packs:   u.Packs,
		Lookup:  u.Lookup,
		Globals: globals,
	}
}

func toNativeConfig(cfg codegen.Config) native.Config {
	return native.Config{
		Target:           cfg.Target,
		Profile:          cfg.Profile,
		CPU:              cfg.CPU,
		RootModule:       cfg.RootModule,
		Main:             cfg.Main,
		Debug:            cfg.Debug,
		Size:             cfg.Size,
		Cover:            cfg.Cover,
		PGOGen:           cfg.PGOGen,
		HasPGO:           cfg.PGO != nil,
		FramePointers:    cfg.FramePointers,
		GeneralRegsOnly:  cfg.GeneralRegsOnly,
		TrapForm:         cfg.TrapForm,
		NoBoundsChecks:   cfg.TestNoBoundsChecks,
		NoOverflowChecks: cfg.TestNoOverflowChecks,
		Library:          cfg.Library,
		Frames:           cfg.Frames,
		Lazy:             cfg.Lazy,
	}
}

func nativeObjKey(build source.Hash, triple, cpu string, obj []byte) source.Hash {
	h := source.NewHasher("mk.driver.nativeobj.v1")
	h.Hash(build)
	h.String(triple)
	h.String(cpu)
	h.Bytes(obj)
	return h.Sum()
}

func (w *world) tryNativePack(nu *native.Unit, i int, cfg codegen.Config, ncfg native.Config, env cgEnv, work, name string) (objPath string, key source.Hash, size int, fallback string, d *diag.Diagnostic) {
	res, err := native.EmitPack(nu, i, env, ncfg)
	if err != nil {
		var nie *native.InternalError
		if errors.As(err, &nie) {
			return "", source.Hash{}, 0, "", diag.FromInternal(nie.IE)
		}
		return "", source.Hash{}, 0, "", diag.FromInternal(&source.InternalError{Where: "native " + name, What: err.Error()})
	}
	if res.FallbackReason != "" {
		return "", source.Hash{}, 0, res.FallbackReason, nil
	}
	objPath = filepath.Join(work, name+".o")
	if err := os.WriteFile(objPath, res.Object, 0o644); err != nil {
		return "", source.Hash{}, 0, "", diag.Toolchain("fs", "write "+name+".o", pathErrText(err), "cannot write "+name+".o")
	}
	triple := cfg.Triple
	if triple == "" {
		triple = cfg.Target.LLVMTriple
	}
	return objPath, nativeObjKey(w.buildID(), triple, cfg.CPU, res.Object), len(res.Object), "", nil
}
