package handoff

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Manifest is the locked handoff.yaml written to .office/handoff/<ticket>/.
type Manifest struct {
	HandoffID           string    `yaml:"handoff_id,omitempty"`
	TicketID            string    `yaml:"ticket_id"`
	SeatID              string    `yaml:"seat_id,omitempty"`
	BaseGitSHA          string    `yaml:"base_git_sha"`
	HeadSHA             string    `yaml:"head_sha"`
	SpecVersion         string    `yaml:"spec_version"`
	QACheckCmd          string    `yaml:"qa_check_cmd"`
	StagedArtifactOrURL string    `yaml:"staged_artifact_or_url"`
	DiffStat            string    `yaml:"diff_stat"`
	PreReviewOK         bool      `yaml:"pre_review_ok,omitempty"`
	SubmittedAt         time.Time `yaml:"submitted_at,omitempty"`
}

// Validate checks that every required manifest field is present and safe.
func (m Manifest) Validate() error {
	if strings.TrimSpace(m.TicketID) == "" {
		return fmt.Errorf("%w: ticket_id", ErrMissingField)
	}
	if err := validateTicketID(m.TicketID); err != nil {
		return err
	}
	if strings.TrimSpace(m.BaseGitSHA) == "" {
		return fmt.Errorf("%w: base_git_sha", ErrMissingField)
	}
	if err := validateSHA("base_git_sha", m.BaseGitSHA); err != nil {
		return err
	}
	if strings.TrimSpace(m.HeadSHA) == "" {
		return fmt.Errorf("%w: head_sha", ErrMissingField)
	}
	if err := validateSHA("head_sha", m.HeadSHA); err != nil {
		return err
	}
	if strings.TrimSpace(m.SpecVersion) == "" {
		return fmt.Errorf("%w: spec_version", ErrMissingField)
	}
	if strings.TrimSpace(m.QACheckCmd) == "" {
		return fmt.Errorf("%w: qa_check_cmd", ErrMissingField)
	}
	if strings.TrimSpace(m.StagedArtifactOrURL) == "" {
		return fmt.Errorf("%w: staged_artifact_or_url", ErrMissingField)
	}
	if strings.TrimSpace(m.DiffStat) == "" {
		return fmt.Errorf("%w: diff_stat", ErrMissingField)
	}
	return nil
}

// MarshalYAML encodes the manifest after validating all required fields.
func (m Manifest) MarshalYAML() ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	raw, err := yaml.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("handoff: marshal manifest: %w", err)
	}
	return raw, nil
}

// ReadManifest loads and validates a regular, non-symlink handoff.yaml file from disk.
func ReadManifest(path string) (Manifest, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("handoff: stat manifest %q: %w", path, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return Manifest{}, fmt.Errorf("%w: manifest %q is a symlink", ErrInvalidInput, path)
	}
	if !fi.Mode().IsRegular() {
		return Manifest{}, fmt.Errorf("%w: manifest %q is not a regular file", ErrInvalidInput, path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("handoff: read manifest %q: %w", path, err)
	}
	var m Manifest
	if err := yaml.Unmarshal(raw, &m); err != nil {
		return Manifest{}, fmt.Errorf("handoff: parse manifest %q: %w", path, err)
	}
	if err := m.Validate(); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// parseManifestHandoffID extracts a safe handoff_id from raw manifest bytes
// when present, returning "" if absent, unparseable, or invalid as a filename segment.
func parseManifestHandoffID(raw []byte) string {
	var parsed struct {
		HandoffID string `yaml:"handoff_id"`
	}
	if err := yaml.Unmarshal(raw, &parsed); err != nil {
		return ""
	}
	id := strings.TrimSpace(parsed.HandoffID)
	if id == "" || validateSegment("handoff_id", id) != nil {
		return ""
	}
	return id
}

// verifyNoSymlinkFileChain verifies that targetFile sits strictly inside
// rootDir and that rootDir, every intermediate directory, and targetFile itself
// exist without symlinks.
func verifyNoSymlinkFileChain(rootDir, targetFile string) error {
	cleanRoot := filepath.Clean(rootDir)
	cleanTarget := filepath.Clean(targetFile)

	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil || rel == "." || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("%w: manifest path %q escapes handoff root %q", ErrInvalidInput, targetFile, rootDir)
	}

	rootInfo, err := os.Lstat(cleanRoot)
	if err != nil {
		return fmt.Errorf("handoff: stat handoff root %q: %w", cleanRoot, err)
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return fmt.Errorf("%w: handoff root %q is not a real directory", ErrInvalidInput, cleanRoot)
	}

	parts := strings.Split(rel, string(filepath.Separator))
	cur := cleanRoot
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			return fmt.Errorf("handoff: stat manifest path %q: %w", cur, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink not allowed in manifest path %q", ErrInvalidInput, cur)
		}
		if i < len(parts)-1 {
			if !fi.IsDir() {
				return fmt.Errorf("%w: %q is not a real directory", ErrInvalidInput, cur)
			}
		} else if !fi.Mode().IsRegular() {
			return fmt.Errorf("%w: manifest %q is not a regular file", ErrInvalidInput, cur)
		}
	}
	return nil
}

// verifyNoSymlinkPathAllowMissing verifies that targetPath sits strictly inside
// rootDir and that rootDir plus every existing segment down to targetPath has
// no symlinks and matches the expected directory/file kind. Missing trailing
// segments are allowed (for pre-write inspection).
func verifyNoSymlinkPathAllowMissing(rootDir, targetPath string, leafMustBeFile bool) error {
	cleanRoot := filepath.Clean(rootDir)
	cleanTarget := filepath.Clean(targetPath)

	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("%w: manifest path %q escapes root %q", ErrInvalidInput, targetPath, rootDir)
	}

	rootInfo, err := os.Lstat(cleanRoot)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("handoff: stat manifest root %q: %w", cleanRoot, err)
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return fmt.Errorf("%w: manifest root %q is not a real directory", ErrInvalidInput, cleanRoot)
	}
	if rel == "." {
		return nil
	}

	parts := strings.Split(rel, string(filepath.Separator))
	cur := cleanRoot
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("handoff: inspect manifest path %q: %w", cur, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink not allowed in manifest path %q", ErrInvalidInput, cur)
		}
		isLeaf := i == len(parts)-1
		if !isLeaf || !leafMustBeFile {
			if !fi.IsDir() {
				return fmt.Errorf("%w: %q is not a real directory", ErrInvalidInput, cur)
			}
		} else if !fi.Mode().IsRegular() {
			return fmt.Errorf("%w: manifest %q is not a regular file", ErrInvalidInput, cur)
		}
	}
	return nil
}

// writeManifestAtomic writes raw YAML bytes to dest via a temp file in the same
// directory so readers never observe a partially written handoff.yaml.
func writeManifestAtomic(dest string, data []byte) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("handoff: create tray dir %q: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".handoff-*.yaml.tmp")
	if err != nil {
		return fmt.Errorf("handoff: create temp manifest: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func(writeErr error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return writeErr
	}
	if err := tmp.Chmod(0o644); err != nil {
		return cleanup(fmt.Errorf("handoff: chmod temp manifest: %w", err))
	}
	if _, err := tmp.Write(data); err != nil {
		return cleanup(fmt.Errorf("handoff: write temp manifest: %w", err))
	}
	if err := tmp.Sync(); err != nil {
		return cleanup(fmt.Errorf("handoff: sync temp manifest: %w", err))
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("handoff: close temp manifest: %w", err)
	}
	if err := os.Rename(tmpName, dest); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("handoff: rename manifest into place: %w", err)
	}
	return nil
}
