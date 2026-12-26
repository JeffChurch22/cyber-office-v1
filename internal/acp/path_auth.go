package acp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const maxSymlinkDepth = 40

// RootPathAuthorizer allows file access only inside one or more root folders.
// Every root and target path is resolved across symlinks before checking containment,
// blocking both `../` escapes and symlink escapes (including dangling symlinks).
type RootPathAuthorizer struct {
	roots []string
}

// NewRootPathAuthorizer creates a PathAuthorizer limited to the given absolute root directories.
func NewRootPathAuthorizer(roots ...string) (*RootPathAuthorizer, error) {
	if len(roots) == 0 {
		return nil, fmt.Errorf("%w: at least one allowed root is required", ErrPathDenied)
	}

	resolvedRoots := make([]string, 0, len(roots))
	for _, r := range roots {
		resolved, err := resolvePath(r)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid root %q: %v", ErrPathDenied, r, err)
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid root %q: %v", ErrPathDenied, r, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("%w: root %q is not a directory", ErrPathDenied, r)
		}
		resolvedRoots = append(resolvedRoots, resolved)
	}

	return &RootPathAuthorizer{roots: resolvedRoots}, nil
}

// AuthorizePath checks that path resolves inside at least one allowed root folder.
func (a *RootPathAuthorizer) AuthorizePath(ctx context.Context, _ FileOp, path string) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if a == nil || len(a.roots) == 0 {
		return fmt.Errorf("%w: no allowed roots configured", ErrPathDenied)
	}

	resolved, err := resolvePath(path)
	if err != nil {
		return err
	}

	for _, root := range a.roots {
		if isWithinRoot(root, resolved) {
			return nil
		}
	}

	return fmt.Errorf("%w: %q is outside allowed folders", ErrPathDenied, path)
}

// OpenRootFor opens the matching allowed root with os.OpenRoot and returns the
// root handle along with resolved's path relative to that root.
func (a *RootPathAuthorizer) OpenRootFor(resolved string) (*os.Root, string, error) {
	if a == nil || len(a.roots) == 0 {
		return nil, "", fmt.Errorf("%w: no allowed roots configured", ErrPathDenied)
	}
	for _, root := range a.roots {
		if !isWithinRoot(root, resolved) {
			continue
		}
		r, err := os.OpenRoot(root)
		if err != nil {
			return nil, "", fmt.Errorf("opening allowed root: %w", err)
		}
		rel, err := filepath.Rel(root, resolved)
		if err != nil {
			_ = r.Close()
			return nil, "", fmt.Errorf("%w: resolving relative path: %v", ErrPathDenied, err)
		}
		return r, rel, nil
	}
	return nil, "", fmt.Errorf("%w: %q is outside allowed folders", ErrPathDenied, resolved)
}

// resolvePath converts an absolute path into its cleaned, symlink-resolved path.
// It walks components left to right so symlink + `..` tricks and dangling symlinks
// resolve to their real destination before authorization checks run.
func resolvePath(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: empty path", ErrPathDenied)
	}
	if strings.ContainsRune(raw, '\x00') {
		return "", fmt.Errorf("%w: path contains NUL byte", ErrPathDenied)
	}
	if !filepath.IsAbs(raw) {
		return "", fmt.Errorf("%w: path %q must be absolute", ErrPathDenied, raw)
	}

	vol := filepath.VolumeName(raw)
	cur := vol + string(filepath.Separator)
	parts := splitPathSegments(raw[len(vol):])
	symlinkCount := 0

	for len(parts) > 0 {
		seg := parts[0]
		parts = parts[1:]

		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			cur = filepath.Dir(cur)
			continue
		}

		next := filepath.Join(cur, seg)
		info, err := os.Lstat(next)
		if err == nil && info.Mode()&os.ModeIrregular != 0 {
			return "", fmt.Errorf("%w: unsupported reparse point or irregular path component %q in %q", ErrPathDenied, next, raw)
		}
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			symlinkCount++
			if symlinkCount > maxSymlinkDepth {
				return "", fmt.Errorf("%w: too many symlink levels in %q", ErrPathDenied, raw)
			}
			target, readErr := os.Readlink(next)
			if readErr != nil {
				return "", fmt.Errorf("%w: reading symlink %q: %v", ErrPathDenied, next, readErr)
			}
			if filepath.IsAbs(target) {
				targetVol := filepath.VolumeName(target)
				cur = targetVol + string(filepath.Separator)
				targetParts := splitPathSegments(target[len(targetVol):])
				parts = append(targetParts, parts...)
			} else {
				targetParts := splitPathSegments(target)
				parts = append(targetParts, parts...)
			}
			continue
		}
		if err == nil || errors.Is(err, os.ErrNotExist) {
			cur = next
			continue
		}
		return "", fmt.Errorf("%w: inspecting %q: %v", ErrPathDenied, next, err)
	}

	return filepath.Clean(cur), nil
}

// splitPathSegments splits a path suffix on the OS separator (and '/' on Windows).
func splitPathSegments(p string) []string {
	if filepath.Separator != '/' {
		p = strings.ReplaceAll(p, "/", string(filepath.Separator))
	}
	return strings.Split(p, string(filepath.Separator))
}

// isWithinRoot reports whether target equals root or sits inside root.
func isWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}
