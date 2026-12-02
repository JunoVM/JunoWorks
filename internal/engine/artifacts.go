// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package engine

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/JunoVM/junoworks/internal/model"
)

const (
	maxArtFiles = 500
	maxArtBytes = 256 << 20
)

// collect copies the files matching the step's globs from the workspace into
// the run's artifact directory and returns their relative paths.
func (c *runCtl) collect(st model.Step) ([]string, error) {
	if len(st.Artifacts) == 0 {
		return nil, nil
	}
	dst, err := c.e.st.ArtifactDir(c.run.ID, st.Name)
	if err != nil {
		return nil, err
	}
	return CopyArtifacts(c.proj.Workspace, dst, st.Artifacts)
}

// CopyArtifacts copies regular files that match globs (relative to ws) into
// dst. The workspace is written by an untrusted payload, so symlinks are
// never followed: a path whose resolved location leaves ws is skipped.
func CopyArtifacts(ws, dst string, globs []string) ([]string, error) {
	root, err := filepath.EvalSymlinks(ws)
	if err != nil {
		return nil, err
	}
	fsys := os.DirFS(root)
	seen := map[string]bool{}
	var total int64
	for _, g := range globs {
		ms, err := fs.Glob(fsys, g)
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			if !safeRel(root, m) {
				continue
			}
			fs.WalkDir(fsys, m, func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() || seen[p] {
					return nil
				}
				if !safeRel(root, p) || len(seen) >= maxArtFiles {
					return nil
				}
				n, cerr := copyOne(filepath.Join(root, p), filepath.Join(dst, p), maxArtBytes-total)
				if cerr == nil {
					total += n
					seen[p] = true
				}
				return nil
			})
		}
	}
	var out []string
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}

// safeRel is true when no component of rel below root is a symlink.
func safeRel(root, rel string) bool {
	cur := root
	for _, part := range strings.Split(rel, "/") {
		cur = filepath.Join(cur, part)
		st, err := os.Lstat(cur)
		if err != nil || st.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	return true
}

func copyOne(src, dst string, room int64) (int64, error) {
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > room {
		return 0, fmt.Errorf("skipped")
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return 0, err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(in, room))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return n, err
}
