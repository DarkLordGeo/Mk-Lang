// Why: a guessed directory name must not select the wrong package.
// What: SelectWorkspaceMembers resolves build, check and test selections.
// How: find the workspace, match package names before aliases, and return
// the selected roots in manifest order.

package driver

import (
	"path/filepath"
	"strings"
)

// SelectWorkspaceMembers returns the roots named by selectors. A manifest
// name wins over a workspace entry that happens to spell the same name.
func SelectWorkspaceMembers(cfg Config, selectors []string) ([]string, error) {
	if len(selectors) == 0 {
		return nil, nil
	}
	discovery := Config{Root: cfg.Root, Target: cfg.Target}
	ws, err := selectionWorkspace(discovery)
	if err != nil && discovery.Target.Name != "" {
		// A member manifest can be valid on the host but fail for the
		// requested target. Let the member command report that failure.
		host := Config{Root: cfg.Root}
		if found, hostErr := selectionWorkspace(host); hostErr == nil {
			discovery, ws, err = host, found, nil
		}
	}
	if err != nil {
		return nil, err
	}
	if ws == nil {
		dir, name, err := MemberDir(discovery, selectors[0])
		if err != nil {
			return nil, err
		}
		for _, selector := range selectors[1:] {
			if selector != name {
				return nil, usagef("--member %s: the package here is %s and belongs to no workspace", selector, name)
			}
		}
		return []string{dir}, nil
	}
	names := make([]string, len(ws.mans))
	for i, m := range ws.mans {
		if m == nil {
			m = ws.man
		}
		names[i] = m.Name
	}
	selected := make([]bool, len(ws.members))
	for _, selector := range selectors {
		i := workspaceMemberIndex(names, ws.man.Members, selector)
		if i < 0 {
			return nil, usagef("--member %s: no such member; the workspace's members are %s", selector, strings.Join(names, ", "))
		}
		selected[i] = true
	}
	var roots []string
	for i, dir := range ws.members {
		if selected[i] {
			roots = append(roots, dir)
		}
	}
	return roots, nil
}

func selectionWorkspace(cfg Config) (*wsInfo, error) {
	s, err := NewSession(cfg)
	if err != nil {
		return nil, err
	}
	ws, ds := s.workspaceOnly()
	if len(ds) > 0 {
		return nil, &diagError{ds: ds}
	}
	return ws, nil
}

func workspaceMemberIndex(names, entries []string, selector string) int {
	for i, name := range names {
		if name == selector {
			return i
		}
	}
	clean := func(path string) string {
		return strings.Trim(filepath.ToSlash(filepath.Clean(path)), "/")
	}
	alias := clean(selector)
	for i, entry := range entries {
		if clean(entry) == alias {
			return i
		}
	}
	return -1
}
