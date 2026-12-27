package territory

import (
	"fmt"
	"path"
	"runtime"
	"strings"
)

// ValidateGlob checks that pattern is a safe, slash-separated relative glob
// supporting *, ?, [...], and ** segments.
func ValidateGlob(pattern string) error {
	if strings.TrimSpace(pattern) == "" {
		return fmt.Errorf("%w: empty glob pattern", ErrInvalidPolicy)
	}
	if strings.ContainsRune(pattern, '\x00') {
		return fmt.Errorf("%w: glob %q contains NUL byte", ErrInvalidPolicy, pattern)
	}
	if strings.ContainsRune(pattern, '\\') {
		return fmt.Errorf("%w: glob %q must use '/' separators", ErrInvalidPolicy, pattern)
	}
	if strings.HasPrefix(pattern, "/") || hasWindowsDrivePrefix(pattern) {
		return fmt.Errorf("%w: glob %q must be relative", ErrInvalidPolicy, pattern)
	}

	segs := strings.Split(pattern, "/")
	for _, seg := range segs {
		if seg == "" {
			return fmt.Errorf("%w: glob %q contains empty segment", ErrInvalidPolicy, pattern)
		}
		if seg == "." || seg == ".." {
			return fmt.Errorf("%w: glob %q contains disallowed segment %q", ErrInvalidPolicy, pattern, seg)
		}
		if seg == "**" {
			continue
		}
		if _, err := path.Match(seg, ""); err != nil {
			return fmt.Errorf("%w: invalid glob %q: %v", ErrInvalidPolicy, pattern, err)
		}
	}
	return nil
}

// MatchGlob reports whether a slash-separated relative target matches pattern.
// It uses iterative dynamic programming so repeated ** segments never cause
// exponential backtracking.
//
// A leading or middle ** matches zero or more segments. A trailing ** requires
// at least one segment (so "internal/**" matches "internal/a.go" but not bare
// "internal", while "**" alone matches any non-empty relative path).
func MatchGlob(pattern, target string) bool {
	return matchGlobCase(pattern, target, runtime.GOOS == "windows")
}

func matchGlobCase(pattern, target string, caseInsensitive bool) bool {
	if pattern == "" || target == "" {
		return false
	}
	if caseInsensitive {
		pattern = strings.ToLower(pattern)
		target = strings.ToLower(target)
	}

	rawPat := strings.Split(pattern, "/")
	pat := make([]string, 0, len(rawPat))
	for _, seg := range rawPat {
		if seg == "**" && len(pat) > 0 && pat[len(pat)-1] == "**" {
			continue
		}
		pat = append(pat, seg)
	}
	tgt := strings.Split(target, "/")

	m := len(pat)
	n := len(tgt)
	prev := make([]bool, n+1)
	curr := make([]bool, n+1)
	prev[0] = true

	for i := 1; i <= m; i++ {
		pSeg := pat[i-1]
		isTrailingDoubleStar := pSeg == "**" && i == m

		curr[0] = false
		if pSeg == "**" && !isTrailingDoubleStar {
			curr[0] = prev[0]
		}

		for j := 1; j <= n; j++ {
			if pSeg == "**" {
				if isTrailingDoubleStar {
					// Match 1+ segments: previous pattern ended at j-1, or already matched >=1 segment ending at j-1.
					curr[j] = prev[j-1] || curr[j-1]
				} else {
					// Match 0+ segments.
					curr[j] = prev[j] || curr[j-1]
				}
				continue
			}
			matched, err := path.Match(pSeg, tgt[j-1])
			curr[j] = err == nil && matched && prev[j-1]
		}

		prev, curr = curr, prev
		for j := range curr {
			curr[j] = false
		}
	}

	return prev[n]
}

func hasWindowsDrivePrefix(p string) bool {
	if len(p) < 2 {
		return false
	}
	ch := p[0]
	isLetter := (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z')
	return isLetter && p[1] == ':'
}
