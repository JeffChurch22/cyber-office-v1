package territory

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const maxSymlinkDepth = 40

// ResolveRealPath converts an absolute path into its canonical, symlink-resolved
// path. It walks left-to-right so symlink + ".." tricks and dangling symlinks
// resolve to their real targets, rejects irregular path components (such as
// Windows directory junctions), and resolves OS-level aliases on the deepest
// existing prefix via filepath.EvalSymlinks.
func ResolveRealPath(raw string) (string, error) {
	return resolveRealPath(raw, "")
}

// resolveRealPath implements ResolveRealPath and, when denySymlinkUnder is
// non-empty, fails closed if any symlink is encountered inside denySymlinkUnder.
func resolveRealPath(raw, denySymlinkUnder string) (string, error) {
	if raw == "" {
		return "", deny("empty path")
	}
	if strings.ContainsRune(raw, '\x00') {
		return "", deny("path contains NUL byte")
	}
	if !filepath.IsAbs(raw) {
		return "", deny("path %q must be absolute", raw)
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
			return "", deny("unsupported reparse point or irregular path component %q in %q", next, raw)
		}
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			if denySymlinkUnder != "" {
				curCanon, canonErr := evalExistingPrefix(filepath.Clean(cur))
				if canonErr != nil {
					return "", canonErr
				}
				if _, within := isWithinRoot(denySymlinkUnder, curCanon); within {
					return "", deny("refusing symlink %q inside workspace root", next)
				}
			}
			symlinkCount++
			if symlinkCount > maxSymlinkDepth {
				return "", deny("too many symlink levels in %q", raw)
			}
			target, readErr := os.Readlink(next)
			if readErr != nil {
				return "", deny("reading symlink %q: %v", next, readErr)
			}
			nextCur, targetParts, targetErr := resolveSymlinkTarget(cur, target, runtime.GOOS == "windows")
			if targetErr != nil {
				return "", targetErr
			}
			cur = nextCur
			parts = append(targetParts, parts...)
			continue
		}
		if err == nil || errors.Is(err, os.ErrNotExist) {
			cur = next
			continue
		}
		return "", deny("inspecting %q: %v", next, err)
	}

	cleaned := filepath.Clean(cur)
	return evalExistingPrefix(cleaned)
}

// evalExistingPrefix calls filepath.EvalSymlinks on the deepest existing
// prefix of p and re-attaches any missing suffix segments.
func evalExistingPrefix(p string) (string, error) {
	var suffix []string
	cur := p
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return filepath.Clean(resolved), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", deny("resolving %q: %v", p, err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", deny("no existing parent for %q", p)
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
	}
}

// resolveSymlinkTarget interprets a symlink target relative to cur.
// On Windows it fails closed on NT/device/verbatim prefixes (\??\, \\?\, \\.\),
// UNC targets (\\server\share), drive-less volume-rooted targets (\foo, /foo),
// and drive-relative targets (D:foo).
func resolveSymlinkTarget(cur, target string, isWindows bool) (string, []string, error) {
	if target == "" {
		return "", nil, deny("empty symlink target")
	}
	if strings.ContainsRune(target, '\x00') {
		return "", nil, deny("symlink target contains NUL byte")
	}

	if isWindows {
		norm := strings.ReplaceAll(target, "/", `\`)
		if strings.HasPrefix(norm, `\??\`) || norm == `\??` ||
			strings.HasPrefix(norm, `\\?\`) || norm == `\\?` ||
			strings.HasPrefix(norm, `\\.\`) || norm == `\\.` {
			return "", nil, deny("unsupported NT or device symlink target %q", target)
		}
		if strings.HasPrefix(norm, `\\`) {
			return "", nil, deny("unsupported UNC symlink target %q", target)
		}
		if strings.HasPrefix(norm, `\`) {
			return "", nil, deny("unsupported volume-rooted symlink target %q", target)
		}
		if hasWindowsDrivePrefix(norm) {
			if len(norm) < 3 || norm[2] != '\\' {
				return "", nil, deny("unsupported drive-relative symlink target %q", target)
			}
			return norm[:2] + `\`, strings.Split(norm[2:], `\`), nil
		}
		return cur, strings.Split(norm, `\`), nil
	}

	if strings.HasPrefix(target, "/") {
		return "/", strings.Split(target, "/"), nil
	}
	return cur, strings.Split(target, "/"), nil
}

// splitPathSegments splits a path suffix on the OS separator (and '/' on Windows).
func splitPathSegments(p string) []string {
	if filepath.Separator != '/' {
		p = strings.ReplaceAll(p, "/", string(filepath.Separator))
	}
	return strings.Split(p, string(filepath.Separator))
}

// isWithinRoot reports whether target equals root or sits inside root, and
// returns target's slash-separated path relative to root ("" when equal).
// On Windows, comparisons are case-insensitive.
func isWithinRoot(root, target string) (string, bool) {
	cleanRoot := filepath.Clean(root)
	cleanTarget := filepath.Clean(target)

	if runtime.GOOS == "windows" {
		rootSlash := filepath.ToSlash(cleanRoot)
		targetSlash := filepath.ToSlash(cleanTarget)
		if strings.EqualFold(rootSlash, targetSlash) {
			return "", true
		}
		prefix := strings.TrimRight(rootSlash, "/") + "/"
		if len(targetSlash) <= len(prefix) || !strings.EqualFold(targetSlash[:len(prefix)], prefix) {
			return "", false
		}
		return targetSlash[len(prefix):], true
	}

	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil {
		return "", false
	}
	if rel == "." {
		return "", true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}
