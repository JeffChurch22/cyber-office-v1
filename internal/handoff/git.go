package handoff

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

func (s *Service) runGit(ctx context.Context, dir string, extraEnv []string, args ...string) (string, string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	if len(s.env) > 0 || len(extraEnv) > 0 {
		env := make([]string, 0, len(s.env)+len(extraEnv))
		env = append(env, s.env...)
		env = append(env, extraEnv...)
		cmd.Env = env
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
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
	if len(s.env) > 0 || len(extraEnv) > 0 {
		env := make([]string, 0, len(s.env)+len(extraEnv))
		env = append(env, s.env...)
		env = append(env, extraEnv...)
		cmd.Env = env
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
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
	if strings.HasPrefix(branch, "-") || strings.ContainsAny(branch, " \t\r\n~^:?*[\\\x00") ||
		strings.Contains(branch, "..") || strings.Contains(branch, "@{") ||
		strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") ||
		strings.HasSuffix(branch, ".") || strings.HasSuffix(branch, ".lock") {
		return fmt.Errorf("%w: invalid base_branch %q", ErrInvalidInput, branch)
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
