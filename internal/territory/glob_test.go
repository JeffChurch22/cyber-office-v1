package territory

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateGlob(t *testing.T) {
	valid := []string{
		"*",
		"**",
		"*.go",
		"**/*.go",
		"internal/**",
		"internal/**/guard_test.go",
		"web/src/[a-z]*.ts",
		"file?.txt",
		"a/b/c.md",
	}
	for _, pat := range valid {
		if err := ValidateGlob(pat); err != nil {
			t.Errorf("ValidateGlob(%q) unexpected error: %v", pat, err)
		}
	}

	invalid := []string{
		"",
		"   ",
		"/etc/passwd",
		"C:/Windows/System32/*",
		"internal\\**",
		"../secret",
		"internal/../secret",
		"internal/\x00foo",
		"bad[pattern",
	}
	for _, pat := range invalid {
		err := ValidateGlob(pat)
		if !errors.Is(err, ErrInvalidPolicy) {
			t.Errorf("ValidateGlob(%q) err = %v, want ErrInvalidPolicy", pat, err)
		}
	}
}

func TestMatchGlob(t *testing.T) {
	cases := []struct {
		pattern string
		target  string
		want    bool
	}{
		{"internal/**", "internal/foo.go", true},
		{"internal/**", "internal/a/b/c.go", true},
		{"internal/**", "internal", false},
		{"internal/**", "web/app.tsx", false},
		{"**/*.go", "main.go", true},
		{"**/*.go", "a/b/c.go", true},
		{"**/*.go", "a/b/c.txt", false},
		{"**", "anything/at/all.txt", true},
		{"**", "single", true},
		{"*.go", "main.go", true},
		{"*.go", "internal/main.go", false},
		{"file?.txt", "file1.txt", true},
		{"file?.txt", "file12.txt", false},
		{"src/[ab]*.ts", "src/app.ts", true},
		{"src/[ab]*.ts", "src/cap.ts", false},
		{"**/.env*", ".env", true},
		{"**/.env*", "app/.env.local", true},
		{"**/.env*", "app/env.local", false},
		{"a/**/b/**/c", "a/b/c", true},
		{"a/**/b/**/c", "a/x/y/b/z/c", true},
		{"a/**/b/**/c", "a/x/y/b/z/d", false},
		{"internal/**", "", false},
	}

	for _, tc := range cases {
		if got := MatchGlob(tc.pattern, tc.target); got != tc.want {
			t.Errorf("MatchGlob(%q, %q) = %v, want %v", tc.pattern, tc.target, got, tc.want)
		}
	}

	// Adversarial repeated ** pattern must finish quickly without backtracking explosion.
	advPat := strings.Repeat("a/**/", 25) + "end"
	advTarget := strings.Repeat("a/", 50) + "nope"
	if MatchGlob(advPat, advTarget) {
		t.Fatalf("expected adversarial non-matching glob to return false")
	}
}

func TestMatchGlobCaseSensitivity(t *testing.T) {
	if matchGlobCase("**/.env*", "app/.ENV.LOCAL", false) {
		t.Fatalf("expected case-sensitive match to return false")
	}
	if !matchGlobCase("**/.env*", "app/.ENV.LOCAL", true) {
		t.Fatalf("expected case-insensitive match to return true")
	}
	if !matchGlobCase("INTERNAL/**", "internal/guard.go", true) {
		t.Fatalf("expected case-insensitive prefix match to return true")
	}
	if matchGlobCase("INTERNAL/**", "internal/guard.go", false) {
		t.Fatalf("expected case-sensitive prefix match to return false")
	}
	if !matchAnyGlobForOS([]string{"**/.env*"}, "app/.ENV.LOCAL", true) {
		t.Fatalf("expected case-insensitive forbidden glob helper to match on Windows/macOS")
	}
}
