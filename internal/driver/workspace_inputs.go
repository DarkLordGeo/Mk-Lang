// Why: a member must see the same inputs it would read in a serial build.
// What: workspaceBuildOrder finds input dependencies between member builds.
// How: decode the manifests without building, compare their possible writes
// with later reads, and order anything whose paths cannot be bounded.

package driver

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"mk/internal/ast"
	"mk/internal/source"
	"mk/internal/syntax"
	"mk/internal/toolchain"
	"mk/internal/types"
)

type workspacePaths struct {
	files, dirs []string
	unknown     bool
}

type workspaceMemberIO struct {
	reads, writes, early workspacePaths
	affectsShared        bool
}

type workspaceInputPlan struct {
	after     [][]int
	manifests []*Manifest
}

func workspaceBuildOrder(cfg Config, roots []string) [][]int {
	return workspaceInputs(cfg, roots).after
}

func workspaceInputs(cfg Config, roots []string) workspaceInputPlan {
	// A failed preflight is not a command diagnostic. Run the real sessions in
	// order so the same errors, notes and status are reported as with -j 1.
	var plan workspaceInputPlan
	if ie := source.Guard("workspace build inputs", source.Span{}, func() {
		plan = planWorkspaceBuilds(cfg, roots)
	}); ie != nil || plan.after == nil {
		plan = workspaceInputPlan{after: make([][]int, len(roots))}
		for i := 1; i < len(roots); i++ {
			plan.after[i] = []int{i - 1}
		}
	}
	return plan
}

func planWorkspaceBuilds(cfg Config, roots []string) workspaceInputPlan {
	if cfg.ReadFile != nil || len(cfg.Overlay) != 0 || cfg.TestHooks.WrapFS != nil {
		return workspaceInputPlan{}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return workspaceInputPlan{}
	}
	s, err := NewSession(Config{Root: roots[0], Target: cfg.Target, StdDir: cfg.StdDir, Jobs: cfg.Jobs, Profile: cfg.Profile})
	if err != nil {
		return workspaceInputPlan{}
	}
	cfg.Target = s.cfg.Target
	w := newWorld(s.cfg)
	s.w = w
	ms := w.newManifestStep(w.stdTree())
	ms.loose = true // link files, include paths and bin roots are build inputs
	man, ds := ms.load(w.diskTree(s.root.dir, s.root.prefix), "pkg.mk", "main")
	if len(ds) != 0 || man == nil {
		return workspaceInputPlan{}
	}
	dw := &depWalk{s: s, ms: ms, rootDir: s.root.dir, wsRoot: s.root.dir, loaded: map[string]*Manifest{}}
	ws := dw.findWorkspace(man)
	if len(dw.diags) != 0 || ws == nil || len(ms.mw.data.m) != 0 {
		return workspaceInputPlan{}
	}

	// Resolving any member validates workspace manifests, even those of
	// unselected members. Their file reads are also inputs to each build.
	var manifests, shared, search workspacePaths
	byRoot := make(map[string]*Manifest, len(ws.members))
	manifests.file(filepath.Join(ws.dir, "pkg.mk"))
	workspaceManifestReads(&shared, ws.dir, ws.man)
	for i, dir := range ws.members {
		byRoot[pathKey(dir)] = ws.mans[i]
		manifests.file(filepath.Join(dir, "pkg.mk"))
		workspaceManifestReads(&shared, dir, ws.mans[i])
	}
	if s.cfg.StdDir != "" {
		shared.dir(s.cfg.StdDir)
		manifests.file(filepath.Join(s.cfg.StdDir, filepath.FromSlash(stdLayout.Manifest)))
	}
	for _, path := range cfg.ExtraObjects {
		shared.input(path)
	}
	if cfg.Profile == types.Release && cfg.PGO == PGOUse {
		shared.input(cfg.PGOFile)
	}
	workspaceToolReads(&search, cfg)
	if cfg.Target.OS == types.OSWindows {
		for _, dir := range filepath.SplitList(os.Getenv("LIB")) {
			search.searchDir(dir)
		}
		if runtime.GOOS == "windows" {
			root := os.Getenv("SystemRoot")
			if root == "" {
				root = `C:\Windows`
			}
			search.searchDir(filepath.Join(root, "System32"))
		}
	}
	// An unknown tool or library search directory may contain a tool or
	// an artifact. It is not an arbitrary reader of generated views.
	// Only known search directories can conflict with compile-time writes.
	knownSearch := workspacePaths{dirs: search.dirs}

	access := make([]workspaceMemberIO, len(roots))
	plan := workspaceInputPlan{after: make([][]int, len(roots)), manifests: make([]*Manifest, len(roots))}
	for i, root := range roots {
		m := byRoot[pathKey(root)]
		if m == nil {
			return workspaceInputPlan{}
		}
		a, ok := workspaceBuildIO(cfg, cwd, root, m)
		if len(m.Deps)+len(m.TestDeps) > 0 {
			sum := filepath.Join(ws.dir, "pkg.sum")
			a.reads.file(sum)
			if !cfg.Locked {
				a.early.file(sum)
			}
		}
		// An artifact that can replace a manifest would invalidate this plan.
		if !ok || manifests.conflicts(workspacePaths{files: a.writes.files}) || manifests.conflicts(a.early) {
			return workspaceInputPlan{}
		}
		sharedEarly := shared.conflicts(a.early) || knownSearch.conflicts(a.early)
		a.affectsShared = sharedEarly || shared.conflicts(a.writes) || search.conflicts(a.writes)
		for j := range i {
			prev := access[j]
			// Generated views and pkg.sum are written before the artifact
			// turn, so keep these later writers behind earlier readers too.
			if prev.affectsShared || sharedEarly || a.reads.conflicts(prev.writes) ||
				a.reads.conflicts(prev.early) || prev.reads.conflicts(a.early) ||
				a.early.conflicts(prev.early) || a.early.conflicts(prev.writes) {
				plan.after[i] = append(plan.after[i], j)
			}
		}
		access[i] = a
		plan.manifests[i] = m
	}
	return plan
}

func workspaceManifestReads(reads *workspacePaths, root string, m *Manifest) {
	for _, l := range m.Links {
		if l.Path != "" {
			reads.input(filepath.Join(root, filepath.FromSlash(l.Path)))
		}
	}
	for _, b := range m.Bins {
		if b.LinkScript != "" {
			reads.input(filepath.Join(root, filepath.FromSlash(b.LinkScript)))
		}
	}
	for _, c := range m.CSources {
		reads.input(filepath.Join(root, filepath.FromSlash(c.Path)))
	}
	for _, asm := range m.AsmSources {
		reads.input(filepath.Join(root, filepath.FromSlash(asm.Path)))
	}
}

func workspaceToolReads(reads *workspacePaths, cfg Config) {
	switch {
	case cfg.Tools != nil:
		if cfg.Tools.Dir != "" {
			reads.searchDir(cfg.Tools.Dir)
		}
	case cfg.LLVMDir != "":
		reads.searchDir(cfg.LLVMDir)
	default:
		if dir := os.Getenv("MK_LLVM"); dir != "" {
			reads.searchDir(dir)
		}
		if exe, err := os.Executable(); err == nil {
			reads.searchDir(filepath.Join(filepath.Dir(canonDir(exe)), "..", "llvm", "bin"))
		}
		for _, dir := range append(toolchain.DefaultDirs(runtime.GOOS), filepath.SplitList(os.Getenv("PATH"))...) {
			if dir != "" {
				reads.searchDir(dir)
			}
		}
	}
}

func workspaceBuildIO(cfg Config, cwd, root string, m *Manifest) (workspaceMemberIO, bool) {
	var a workspaceMemberIO
	// build.File and Gen.Input can name any file under the package root.
	a.reads.dir(root)
	if cfg.GenView {
		dirs, _, err := packageDirs(diskTree(root, "", os.ReadFile), m)
		if err != nil {
			return a, false
		}
		for _, dir := range append(dirs, manifestSelectedDirs(m)...) {
			a.early.file(filepath.Join(root, filepath.FromSlash(dir), "gen", cfg.Target.Name, "gen.mk"))
		}
	}
	// C translation can write views even when ordinary gen views are off.
	for _, im := range m.CImports {
		a.early.file(filepath.Join(root, "gen", cfg.Target.Name, "c", im.Name+".mk"))
		if cfg.AllTargets {
			for _, t := range cTargets {
				if t.Name != cfg.Target.Name {
					a.early.file(filepath.Join(root, "gen", t.Name, "c", im.Name+".mk"))
				}
			}
		}
	}
	if cfg.Profile == types.Release && cfg.PGO == PGODefault {
		a.reads.file(filepath.Join(root, DefaultProfile))
	}
	// C and assembly may include arbitrary paths. Dependency resolution
	// can introduce new source trees, link inputs and copied libraries.
	deps := len(m.Deps)+len(m.TestDeps) > 0
	a.reads.unknown = a.reads.unknown || hasC(m) || deps
	t := cfg.Target
	format := toolchain.FormatOf(t.LLVMTriple)
	// Extra linker inputs can direct the linker to open unlisted files
	// (such as ELF .deplibs, Mach-O re-exports, or COFF default libraries).
	a.reads.unknown = a.reads.unknown || len(cfg.ExtraObjects) != 0
	win := format == toolchain.COFF
	macho := format == toolchain.MachO
	exe := false
	for _, b := range m.Bins {
		if cfg.Bin != "" && b.Name != cfg.Bin {
			continue
		}
		// Scripts can name both new inputs and search directories.
		a.reads.unknown = a.reads.unknown || b.LinkScript != ""
		if !workspaceOutputName(b.Name) {
			return a, false // an unusual output path could change a later manifest
		}
		if k, ok := libKind(b.Kind); ok {
			if !libTarget(t) {
				continue
			}
			a.writes.file(filepath.Join(cwd, libFileName(b.Name, b.ABI, k, t)))
			a.writes.file(filepath.Join(cwd, b.Name+".h"))
			if win && k == toolchain.Dynamic {
				a.writes.file(filepath.Join(cwd, b.Name+".lib"))
				if cfg.Debug || cfg.Symbols {
					a.writes.file(filepath.Join(cwd, b.Name+".pdb"))
				}
			}
		} else {
			exe = true
			name := b.Name + exeSuffix(t)
			if strings.HasSuffix(foldPath(name), ".mk") {
				return a, false // an earlier build could change the module listing
			}
			a.writes.file(filepath.Join(cwd, name))
			if win && (cfg.Debug || cfg.Symbols) {
				a.writes.file(filepath.Join(cwd, b.Name+".pdb"))
			}
		}
	}
	for _, l := range m.Links {
		if l.Target != t.Name {
			continue
		}
		ext := strings.ToLower(filepath.Ext(l.Path))
		if l.Kind == linkStatic || l.Kind == linkStaticCRT {
			// A regular ELF archive member can name other files through
			// .deplibs. Thin archives and linker scripts can also name
			// inputs not listed in pkg.mk.
			a.reads.unknown = a.reads.unknown || format == toolchain.ELF ||
				!workspaceRegularArchive(filepath.Join(root, filepath.FromSlash(l.Path)))
		}
		if exe && ((win && (l.Kind == linkDynamic || l.Kind == linkLazy) && ext == ".dll") ||
			(macho && l.Kind == linkDynamic && ext == ".dylib")) {
			// Mach-O validates the declared name against the install name.
			if !workspaceOutputName(l.Name) || strings.HasSuffix(foldPath(l.Name), ".mk") {
				return a, false
			}
			a.writes.file(filepath.Join(cwd, l.Name))
		}
	}
	a.writes.unknown = a.writes.unknown || exe && deps && (win || macho)
	return a, true
}

// workspaceMayWriteTestViews only allows overlap when the member cannot
// change a generated view. C translation can write even with GenView off.
func workspaceMayWriteTestViews(s *Session, m *Manifest) bool {
	if m == nil || len(m.CImports)+len(m.Deps)+len(m.TestDeps) != 0 ||
		s.customReadFile || len(s.cfg.Overlay) != 0 || s.cfg.TestHooks.WrapFS != nil {
		return true
	}
	if !s.cfg.GenView {
		return false
	}
	// Use the compiler's own source listing, including target-selected modules.
	tree := diskTree(s.root.dir, "", os.ReadFile)
	b := newBuild(&world{cfg: s.cfg}, nil)
	if err := b.listTree(tree, m, "main"); err != nil {
		return true
	}
	for _, mod := range b.mods {
		// An old view can be removed even in a module with no gen lines.
		view := filepath.Join(s.root.dir, filepath.FromSlash(mod.dir), "gen", s.cfg.Target.Name, "gen.mk")
		if _, err := os.Lstat(view); !os.IsNotExist(err) {
			return true
		}
		for _, file := range mod.files {
			data, err := tree.readFile(file.rel)
			if err != nil {
				return true
			}
			if bytes.Contains(data, []byte("gen")) {
				tokens, _ := syntax.Lex(source.NoFile, source.Normalize(data))
				if slices.ContainsFunc(tokens, func(tok ast.Token) bool { return tok.Kind == ast.TokGen }) {
					return true
				}
			}
		}
	}
	return false
}

func manifestSelectedDirs(m *Manifest) []string {
	if m == nil {
		return nil
	}
	var out []string
	for _, sel := range m.Targets {
		for _, ms := range sel.Modules {
			out = append(out, ms.Dir)
		}
	}
	return out
}

func workspaceOutputName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\:`)
}

func workspaceRegularArchive(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var prefix [8]byte
	_, err = io.ReadFull(f, prefix[:])
	return err == nil && string(prefix[:]) == "!<arch>\n"
}

func (p *workspacePaths) file(path string) { p.add(&p.files, path) }
func (p *workspacePaths) dir(path string)  { p.add(&p.dirs, path) }

func (p *workspacePaths) input(path string) {
	p.file(path)
	if _, err := os.Stat(path); err != nil {
		p.unknown = true // a missing input could be a dangling alias of an output
	}
}

func (p *workspacePaths) add(paths *[]string, path string) {
	abs, err := filepath.Abs(path)
	if err != nil {
		p.unknown = true
		return
	}
	// Keep the spelling as well as the resolved path: renaming an output
	// over a symlink changes what a subsequent read via that name sees.
	spelling, real := foldPath(abs), canonDir(abs)
	*paths = append(*paths, spelling)
	if resolved := foldPath(real); resolved != spelling {
		*paths = append(*paths, resolved)
	}
	if runtime.GOOS == "windows" && workspaceReparsePoint(real) != "" {
		p.unknown = true
	}
}

func (p *workspacePaths) searchDir(path string) {
	abs, err := filepath.Abs(path)
	if err != nil {
		p.unknown = true
		return
	}
	spelling := foldPath(abs)
	p.dirs = append(p.dirs, spelling)
	real, ok := workspaceResolveSearchDir(abs)
	if !ok {
		p.unknown = true
		return
	}
	if resolved := foldPath(real); resolved != spelling {
		p.dirs = append(p.dirs, resolved)
	}
}

// Resolve directory junctions past EvalSymlinks so search directories only
// conflict with writes that can land inside them. Limit link hops for cycles.
func workspaceResolveSearchDir(path string) (string, bool) {
	path = canonDir(path)
	if runtime.GOOS != "windows" {
		return path, true
	}
	for range 64 {
		link := workspaceReparsePoint(path)
		if link == "" {
			return path, true
		}
		rel, err := filepath.Rel(link, path)
		if err != nil {
			break
		}
		dest, err := os.Readlink(link)
		if err != nil {
			break
		}
		if !filepath.IsAbs(dest) {
			dest = filepath.Join(filepath.Dir(link), dest)
		}
		path = canonDir(filepath.Join(dest, rel))
	}
	return "", false
}

// EvalSymlinks can leave Windows junctions in a path, including in a
// parent of a missing file. Return the closest unresolved link, if any.
func workspaceReparsePoint(path string) string {
	for {
		if fi, err := os.Lstat(path); err == nil {
			mode := fi.Mode()
			if mode&os.ModeSymlink != 0 || mode&os.ModeIrregular != 0 && isReparse(path) {
				return path
			}
		}
		parent := filepath.Dir(path)
		if parent == path {
			return ""
		}
		path = parent
	}
}

func workspaceContains(dir, path string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}

func (p workspacePaths) conflicts(writes workspacePaths) bool {
	if writes.unknown || p.unknown && len(writes.files) != 0 {
		return true
	}
	for _, out := range writes.files {
		if slices.Contains(p.files, out) {
			return true
		}
		for _, dir := range p.dirs {
			if workspaceContains(dir, out) {
				return true
			}
		}
	}
	return false
}
