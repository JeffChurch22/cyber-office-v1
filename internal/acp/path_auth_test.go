package acp

import (
	"errors"
	"reflect"
	"testing"
)

func TestResolveSymlinkTarget_WindowsAndPOSIX(t *testing.T) {
	winCur := `C:\workspace\.worktrees\CO-008`

	winDenied := []struct {
		name   string
		target string
	}{
		{"empty", ""},
		{"nul_byte", "sub\x00file"},
		{"nt_native", `\??\C:\outside\secret.txt`},
		{"nt_native_slash", `/??/C:/outside/secret.txt`},
		{"win32_verbatim", `\\?\C:\outside\secret.txt`},
		{"win32_device", `\\.\PhysicalDrive0`},
		{"unc_backslash", `\\server\share\secret.txt`},
		{"unc_slash", `//server/share/secret.txt`},
		{"volume_rooted_backslash", `\Windows\System32\drivers\etc\hosts`},
		{"volume_rooted_slash", `/etc/passwd`},
		{"drive_relative_other", `D:secret.txt`},
		{"drive_relative_same", `C:secret.txt`},
		{"drive_relative_lower", `c:..\outside.txt`},
		{"drive_only", `C:`},
	}

	for _, tc := range winDenied {
		t.Run("windows_denied/"+tc.name, func(t *testing.T) {
			_, _, err := resolveSymlinkTarget(winCur, tc.target, true)
			if !errors.Is(err, ErrPathDenied) {
				t.Fatalf("resolveSymlinkTarget(%q, %q, true) err = %v, want ErrPathDenied", winCur, tc.target, err)
			}
		})
	}

	winAllowed := []struct {
		name      string
		target    string
		wantCur   string
		wantParts []string
	}{
		{
			name:      "drive_absolute_backslash",
			target:    `C:\outside\secret.txt`,
			wantCur:   `C:\`,
			wantParts: []string{"", "outside", "secret.txt"},
		},
		{
			name:      "drive_absolute_slash",
			target:    `D:/ws/file.go`,
			wantCur:   `D:\`,
			wantParts: []string{"", "ws", "file.go"},
		},
		{
			name:      "relative_backslash",
			target:    `..\other\file.go`,
			wantCur:   winCur,
			wantParts: []string{"..", "other", "file.go"},
		},
		{
			name:      "relative_slash",
			target:    `sub/file.go`,
			wantCur:   winCur,
			wantParts: []string{"sub", "file.go"},
		},
	}

	for _, tc := range winAllowed {
		t.Run("windows_allowed/"+tc.name, func(t *testing.T) {
			gotCur, gotParts, err := resolveSymlinkTarget(winCur, tc.target, true)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotCur != tc.wantCur || !reflect.DeepEqual(gotParts, tc.wantParts) {
				t.Fatalf("resolveSymlinkTarget(%q, %q, true) = (%q, %v), want (%q, %v)",
					winCur, tc.target, gotCur, gotParts, tc.wantCur, tc.wantParts)
			}
		})
	}

	posixCur := "/workspace/.worktrees/CO-008"
	for _, tc := range []struct {
		name   string
		target string
	}{
		{"empty", ""},
		{"nul_byte", "foo\x00bar"},
	} {
		t.Run("posix_denied/"+tc.name, func(t *testing.T) {
			_, _, err := resolveSymlinkTarget(posixCur, tc.target, false)
			if !errors.Is(err, ErrPathDenied) {
				t.Fatalf("resolveSymlinkTarget(%q, %q, false) err = %v, want ErrPathDenied", posixCur, tc.target, err)
			}
		})
	}

	for _, tc := range []struct {
		name      string
		target    string
		wantCur   string
		wantParts []string
	}{
		{
			name:      "absolute",
			target:    "/etc/passwd",
			wantCur:   "/",
			wantParts: []string{"", "etc", "passwd"},
		},
		{
			name:      "relative",
			target:    "../../outside/secret.txt",
			wantCur:   posixCur,
			wantParts: []string{"..", "..", "outside", "secret.txt"},
		},
	} {
		t.Run("posix_allowed/"+tc.name, func(t *testing.T) {
			gotCur, gotParts, err := resolveSymlinkTarget(posixCur, tc.target, false)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotCur != tc.wantCur || !reflect.DeepEqual(gotParts, tc.wantParts) {
				t.Fatalf("resolveSymlinkTarget(%q, %q, false) = (%q, %v), want (%q, %v)",
					posixCur, tc.target, gotCur, gotParts, tc.wantCur, tc.wantParts)
			}
		})
	}
}
