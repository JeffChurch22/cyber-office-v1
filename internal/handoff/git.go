package handoff

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	defaultCleanupTimeout   = 10 * time.Second
	defaultCommandWaitDelay = time.Second
	repoMergeLockFileName   = "cyber-office-merge.lock"
	repoMergeLockPollDelay  = 10 * time.Millisecond
)

var repoMergeLocks sync.Map // map[string]chan struct{}

var blockedGitRepoEnvKeys = map[string]struct{}{
	"GIT_DIR":                          {},
	"GIT_WORK_TREE":                    {},
	"GIT_COMMON_DIR":                   {},
	"GIT_INDEX_FILE":                   {},
	"GIT_OBJECT_DIRECTORY":             {},
	"GIT_ALTERNATE_OBJECT_DIRECTORIES": {},
	"GIT_SUPER_PREFIX":                 {},
}

// commandEnv builds a child process environment from s.env (or os.Environ()
// when Config.Env is unset), strips Git repository-location overrides that
// would hijack cmd.Dir, and applies extraEnv on top.
func (s *Service) commandEnv(extraEnv []string) []string {
	base := s.env
	if len(base) == 0 {
		base = os.Environ()
	}

	overrideKeys := make(map[string]struct{}, len(extraEnv))
	for _, kv := range extraEnv {
		if k, _, ok := strings.Cut(kv, "="); ok {
			overrideKeys[strings.ToUpper(k)] = struct{}{}
		}
	}

	env := make([]string, 0, len(base)+len(extraEnv))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(k)
		if _, blocked := blockedGitRepoEnvKeys[upper]; blocked {
			continue
		}
		if _, overridden := overrideKeys[upper]; overridden {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, extraEnv...)
	return env
}

func cleanupContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		return context.WithTimeout(context.Background(), defaultCleanupTimeout)
	}
	return context.WithTimeout(context.WithoutCancel(parent), defaultCleanupTimeout)
}

func (s *Service) acquireRepoMergeLock(ctx context.Context) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	commonDir, err := s.gitCommonDir(ctx, s.repoRoot)
	if err != nil {
		return nil, err
	}
	lockPath := filepath.Join(commonDir, repoMergeLockFileName)
	key := canonicalComparePath(lockPath)

	chVal, _ := repoMergeLocks.LoadOrStore(key, make(chan struct{}, 1))
	ch := chVal.(chan struct{})
	select {
	case ch <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	releaseInProc := func() { <-ch }
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		releaseInProc()
		return nil, fmt.Errorf("handoff: open repo merge lock %q: %w", lockPath, err)
	}

	for {
		locked, lockErr := tryLockFileExclusive(f)
		if lockErr != nil {
			_ = f.Close()
			releaseInProc()
			return nil, fmt.Errorf("handoff: acquire repo merge lock %q: %w", lockPath, lockErr)
		}
		if locked {
			break
		}
		timer := time.NewTimer(repoMergeLockPollDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = f.Close()
			releaseInProc()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			_ = unlockFile(f)
			_ = f.Close()
			releaseInProc()
		})
	}, nil
}

func (s *Service) runGit(ctx context.Context, dir string, extraEnv []string, args ...string) (string, string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = s.commandEnv(extraEnv)
	cmd.WaitDelay = defaultCommandWaitDelay
	setCommandProcessGroup(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	_ = cleanupCommandGroupAfterRun(cmd, err)
	if ctx != nil && ctx.Err() != nil && err != nil && !errors.Is(err, ctx.Err()) {
		err = errors.Join(ctx.Err(), err)
	}
	return stdout.String(), stderr.String(), err
}

func (s *Service) runScript(ctx context.Context, scriptName string, extraEnv []string, args ...string) (string, string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
	}
	scriptPath := filepath.Join(s.scriptsDir, scriptName)
	cmdArgs := append([]string{scriptPath}, args...)
	cmd := exec.CommandContext(ctx, "bash", cmdArgs...)
	cmd.Dir = s.repoRoot
	cmd.Env = s.commandEnv(extraEnv)
	cmd.WaitDelay = defaultCommandWaitDelay
	setCommandProcessGroup(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	_ = cleanupCommandGroupAfterRun(cmd, err)
	if ctx != nil && ctx.Err() != nil && err != nil && !errors.Is(err, ctx.Err()) {
		err = errors.Join(ctx.Err(), err)
	}
	return stdout.String(), stderr.String(), err
}

func (s *Service) repoGitPath(ctx context.Context, rel string) (string, error) {
	stdout, stderr, err := s.runGit(ctx, s.repoRoot, nil, "rev-parse", "--git-path", rel)
	if err != nil {
		return "", fmt.Errorf("handoff: resolve git path %q: %w (%s)", rel, err, strings.TrimSpace(stderr))
	}
	p := filepath.FromSlash(strings.TrimSpace(stdout))
	if p == "" {
		return "", fmt.Errorf("handoff: resolve git path %q: empty result", rel)
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(s.repoRoot, p)
	}
	return filepath.Clean(p), nil
}

func (s *Service) abortInProgressMerge(parentCtx context.Context, preMergeHead string, allowNoMergeHeadReset bool) error {
	cleanCtx, cancel := cleanupContext(parentCtx)
	defer cancel()

	mergeHeadPath, err := s.repoGitPath(cleanCtx, "MERGE_HEAD")
	if err != nil {
		return err
	}
	_, mergeHeadStatErr := os.Lstat(mergeHeadPath)
	if mergeHeadStatErr == nil {
		if _, stderr, abortErr := s.runGit(cleanCtx, s.repoRoot, nil, "merge", "--abort"); abortErr != nil {
			return fmt.Errorf("handoff: abort in-progress merge: %w (%s)", abortErr, strings.TrimSpace(stderr))
		}
		if _, afterErr := os.Lstat(mergeHeadPath); afterErr == nil {
			return fmt.Errorf("handoff: abort in-progress merge left MERGE_HEAD %q behind", mergeHeadPath)
		} else if !errors.Is(afterErr, os.ErrNotExist) {
			return fmt.Errorf("handoff: inspect MERGE_HEAD %q after abort: %w", mergeHeadPath, afterErr)
		}
		return nil
	}
	if !errors.Is(mergeHeadStatErr, os.ErrNotExist) {
		return fmt.Errorf("handoff: inspect MERGE_HEAD %q: %w", mergeHeadPath, mergeHeadStatErr)
	}

	// MERGE_HEAD is absent. Check whether tracked/staged changes exist.
	statusOut, statusErr, err := s.runGit(cleanCtx, s.repoRoot, nil, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return fmt.Errorf("handoff: check repo status during merge cleanup: %w (%s)", err, strings.TrimSpace(statusErr))
	}
	if strings.TrimSpace(statusOut) == "" {
		return nil
	}

	// Without MERGE_HEAD we cannot prove the merge created these dirty/staged
	// files (e.g., another actor may have staged edits after checkRepoRootClean
	// and before git merge started). Never reset unless a caller explicitly
	// opts in via allowNoMergeHeadReset.
	if !allowNoMergeHeadReset || preMergeHead == "" {
		return fmt.Errorf("handoff: merge cleanup skipped: tracked/staged changes exist without MERGE_HEAD; preserving edits for manual recovery")
	}

	headOut, headErr, err := s.runGit(cleanCtx, s.repoRoot, nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return fmt.Errorf("handoff: resolve HEAD during merge cleanup: %w (%s)", err, strings.TrimSpace(headErr))
	}
	if currentHead := strings.TrimSpace(headOut); currentHead != preMergeHead {
		return fmt.Errorf("handoff: merge cleanup refused: HEAD moved from %s to %s without MERGE_HEAD", preMergeHead, currentHead)
	}

	indexLockPath, err := s.repoGitPath(cleanCtx, "index.lock")
	if err != nil {
		return err
	}
	_, lockStatErr := os.Lstat(indexLockPath)
	if lockStatErr == nil {
		return fmt.Errorf("handoff: merge cleanup refused: index lock %q exists", indexLockPath)
	}
	if !errors.Is(lockStatErr, os.ErrNotExist) {
		return fmt.Errorf("handoff: inspect index lock %q: %w", indexLockPath, lockStatErr)
	}

	if _, stderr, resetErr := s.runGit(cleanCtx, s.repoRoot, nil, "reset", "--merge"); resetErr != nil {
		return fmt.Errorf("handoff: reset interrupted merge state: %w (%s)", resetErr, strings.TrimSpace(stderr))
	}
	return nil
}

func (s *Service) resolveCommitSHA(ctx context.Context, dir, sha string) (string, error) {
	if err := validateSHA("sha", sha); err != nil {
		return "", err
	}
	stdout, stderr, err := s.runGit(ctx, dir, nil, "rev-parse", "--verify", "--quiet", sha+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("%w: commit %q not found: %s", ErrInvalidInput, sha, strings.TrimSpace(stderr))
	}
	return strings.TrimSpace(stdout), nil
}

func (s *Service) gitCommonDir(ctx context.Context, dir string) (string, error) {
	stdout, stderr, err := s.runGit(ctx, dir, nil, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("%w: resolve git common dir in %q: %v (%s)", ErrInvalidInput, dir, err, strings.TrimSpace(stderr))
	}
	return canonicalGitPath(dir, strings.TrimSpace(stdout))
}

func (s *Service) gitDir(ctx context.Context, dir string) (string, error) {
	stdout, stderr, err := s.runGit(ctx, dir, nil, "rev-parse", "--git-dir")
	if err != nil {
		return "", fmt.Errorf("resolve git dir in %q: %w (%s)", dir, err, strings.TrimSpace(stderr))
	}
	return canonicalGitPath(dir, strings.TrimSpace(stdout))
}

func canonicalGitPath(baseDir, rawPath string) (string, error) {
	if rawPath == "" {
		return "", fmt.Errorf("%w: empty git directory path", ErrInvalidInput)
	}
	p := filepath.FromSlash(rawPath)
	if !filepath.IsAbs(p) {
		p = filepath.Join(baseDir, p)
	}
	absPath, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("resolve absolute git path %q: %w", rawPath, err)
	}
	if realPath, err := filepath.EvalSymlinks(absPath); err == nil {
		return filepath.Clean(realPath), nil
	}
	return filepath.Clean(absPath), nil
}

func (s *Service) isAncestor(ctx context.Context, dir, ancestorSHA, descendantSHA string) (bool, error) {
	_, stderr, err := s.runGit(ctx, dir, nil, "merge-base", "--is-ancestor", ancestorSHA, descendantSHA)
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, fmt.Errorf("check ancestry %s..%s: %v (%s)", ancestorSHA, descendantSHA, err, strings.TrimSpace(stderr))
}

func (s *Service) worktreesDirForScript() string {
	rel, err := filepath.Rel(s.repoRoot, s.worktreesDir)
	if err == nil && rel != "" && rel != "." && rel != ".." &&
		!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(s.worktreesDir)
}

func validateTicketID(ticketID string) error {
	if err := validateSegment("ticket_id", ticketID); err != nil {
		return err
	}
	if strings.HasPrefix(ticketID, "-") || strings.HasPrefix(ticketID, ".") ||
		strings.HasSuffix(ticketID, ".") || strings.HasSuffix(ticketID, ".lock") ||
		strings.Contains(ticketID, "..") || strings.Contains(ticketID, "@{") ||
		strings.ContainsAny(ticketID, " \t\r\n~^:?*[") {
		return fmt.Errorf("%w: ticket_id %q is not a safe git ref/path segment", ErrInvalidInput, ticketID)
	}
	return nil
}

func validateSegment(field, value string) error {
	if value == "" || strings.TrimSpace(value) != value {
		return fmt.Errorf("%w: %s %q cannot be empty or have surrounding whitespace", ErrInvalidInput, field, value)
	}
	if value == "." || value == ".." || strings.ContainsAny(value, "/\\\x00") {
		return fmt.Errorf("%w: %s %q must be a single path segment", ErrInvalidInput, field, value)
	}
	return nil
}

func validateSHA(field, sha string) error {
	trimmed := strings.TrimSpace(sha)
	if trimmed == "" || trimmed != sha {
		return fmt.Errorf("%w: %s must be a non-empty hex SHA", ErrInvalidInput, field)
	}
	if len(trimmed) < 4 || len(trimmed) > 64 {
		return fmt.Errorf("%w: %s %q has invalid length", ErrInvalidInput, field, sha)
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return fmt.Errorf("%w: %s %q must contain only hexadecimal characters", ErrInvalidInput, field, sha)
		}
	}
	return nil
}

func validateBranchName(branch string) error {
	if branch == "" || strings.TrimSpace(branch) != branch {
		return fmt.Errorf("%w: base_branch cannot be empty or have surrounding whitespace", ErrInvalidInput)
	}
	if strings.EqualFold(branch, "HEAD") || branch == "@" ||
		strings.HasPrefix(branch, "refs/") ||
		strings.HasPrefix(branch, "origin/") ||
		strings.HasPrefix(branch, "remotes/") {
		return fmt.Errorf("%w: base_branch %q must be a local branch name, not a ref or remote-tracking branch", ErrInvalidInput, branch)
	}
	if strings.HasPrefix(branch, "-") || strings.ContainsAny(branch, " 	\r\n~^:?*[\\\x00") ||
		strings.Contains(branch, "..") || strings.Contains(branch, "@{") || strings.Contains(branch, "//") ||
		strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") ||
		strings.HasSuffix(branch, ".") || strings.HasSuffix(branch, ".lock") {
		return fmt.Errorf("%w: invalid base_branch %q", ErrInvalidInput, branch)
	}
	for _, seg := range strings.Split(branch, "/") {
		if seg == "" || seg == "." || seg == ".." ||
			strings.HasPrefix(seg, ".") || strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, ".lock") {
			return fmt.Errorf("%w: invalid base_branch %q", ErrInvalidInput, branch)
		}
	}
	return nil
}

func defaultIDGenerator(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("handoff: crypto/rand failed: %v", err))
	}
	return prefix + "-" + hex.EncodeToString(b[:])
}

func ticketBranchName(ticketID string) string {
	return "spec/" + ticketID
}
