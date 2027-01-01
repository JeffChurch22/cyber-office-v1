package territory

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/jbrinkman/kairon/internal/acp"
	"github.com/jbrinkman/kairon/internal/store"
)

func setupOfficeFixture(t *testing.T) (ws string, outsideDir string) {
	t.Helper()
	base := t.TempDir()
	ws = filepath.Join(base, "workspace")
	outsideDir = filepath.Join(base, "outside")

	dirs := []string{
		filepath.Join(ws, ".office", "desks", "backend-lead"),
		filepath.Join(ws, ".office", "desks", "frontend-lead"),
		filepath.Join(ws, ".worktrees", "CO-008", "internal", "territory"),
		filepath.Join(ws, ".worktrees", "CO-008", "web"),
		filepath.Join(ws, ".worktrees", "CO-009", "internal"),
		filepath.Join(ws, ".worktrees", "contractor-CO-010", "assets"),
		filepath.Join(ws, ".office", "handoff", "CO-008"),
		filepath.Join(ws, "src"),
		outsideDir,
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	files := map[string]string{
		filepath.Join(ws, ".office", "desks", "backend-lead", "notes.md"):       "backend notes",
		filepath.Join(ws, ".office", "desks", "frontend-lead", "notes.md"):      "frontend notes",
		filepath.Join(ws, ".worktrees", "CO-008", "internal", "territory", "x"): "go code",
		filepath.Join(ws, ".worktrees", "CO-008", "web", "app.tsx"):             "ui code",
		filepath.Join(ws, ".worktrees", "CO-008", ".env.local"):                 "SECRET=1",
		filepath.Join(ws, ".worktrees", "CO-009", "internal", "y.go"):           "other ticket",
		filepath.Join(ws, ".worktrees", "contractor-CO-010", "assets", "a.png"): "asset",
		filepath.Join(ws, "src", "main.go"):                                     "prod source",
		filepath.Join(outsideDir, "secret.txt"):                                 "outside secret",
	}
	for p, body := range files {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	return ws, outsideDir
}

func mustAuth(t *testing.T, p Policy) *PathAuthorizer {
	t.Helper()
	a, err := NewPathAuthorizer(p)
	if err != nil {
		t.Fatalf("NewPathAuthorizer(%+v): %v", p, err)
	}
	return a
}

func assertDenied(t *testing.T, err error, wantLocked bool, label string) {
	t.Helper()
	if !errors.Is(err, ErrTerritoryDenied) {
		t.Fatalf("%s: err = %v, want ErrTerritoryDenied", label, err)
	}
	if !errors.Is(err, acp.ErrPathDenied) {
		t.Fatalf("%s: err = %v, want acp.ErrPathDenied", label, err)
	}
	if wantLocked && !errors.Is(err, ErrHandoffLocked) {
		t.Fatalf("%s: err = %v, want ErrHandoffLocked", label, err)
	}
}

func TestDeskOwnership_OwnerReadWrite_BossReadOnly_PeerDenied(t *testing.T) {
	ws, _ := setupOfficeFixture(t)
	ctx := context.Background()
	backendNote := filepath.Join(ws, ".office", "desks", "backend-lead", "notes.md")
	backendDesk := filepath.Join(ws, ".office", "desks", "backend-lead")
	desksRoot := filepath.Join(ws, ".office", "desks")

	owner := mustAuth(t, Policy{WorkspaceRoot: ws, SeatID: "backend-lead", Role: RoleLead})
	if err := owner.AuthorizePath(ctx, acp.FileOpRead, backendNote); err != nil {
		t.Fatalf("owner read own desk: %v", err)
	}
	if err := owner.AuthorizePath(ctx, acp.FileOpWrite, backendNote); err != nil {
		t.Fatalf("owner write own desk: %v", err)
	}
	// Bare desk directory or desks root cannot be written directly.
	assertDenied(t, owner.AuthorizePath(ctx, acp.FileOpWrite, backendDesk), false, "owner write bare desk dir")
	assertDenied(t, owner.AuthorizePath(ctx, acp.FileOpRead, desksRoot), false, "owner read bare desks root")

	for _, role := range []Role{RoleBoss, RoleCEO, RoleAuditor} {
		viewer := mustAuth(t, Policy{WorkspaceRoot: ws, SeatID: string(role) + "-seat", Role: role})
		if err := viewer.AuthorizePath(ctx, acp.FileOpRead, backendNote); err != nil {
			t.Fatalf("%s read backend desk: %v", role, err)
		}
		assertDenied(t, viewer.AuthorizePath(ctx, acp.FileOpWrite, backendNote), false, string(role)+" write backend desk")
	}

	peer := mustAuth(t, Policy{WorkspaceRoot: ws, SeatID: "frontend-lead", Role: RoleLead})
	assertDenied(t, peer.AuthorizePath(ctx, acp.FileOpRead, backendNote), false, "peer read backend desk")
	assertDenied(t, peer.AuthorizePath(ctx, acp.FileOpWrite, backendNote), false, "peer write backend desk")

	// Contractors do not own permanent desks, even if seat ID matches.
	contractor := mustAuth(t, Policy{WorkspaceRoot: ws, SeatID: "backend-lead", Role: RoleContractor})
	assertDenied(t, contractor.AuthorizePath(ctx, acp.FileOpRead, backendNote), false, "contractor read matching desk")
	assertDenied(t, contractor.AuthorizePath(ctx, acp.FileOpWrite, backendNote), false, "contractor write matching desk")
}

func TestSymlinkEscapesBlocked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink test runs on Linux/macOS")
	}
	ws, outsideDir := setupOfficeFixture(t)
	ctx := context.Background()
	wtDir := filepath.Join(ws, ".worktrees", "CO-008")
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	peerNote := filepath.Join(ws, ".office", "desks", "frontend-lead", "notes.md")

	links := map[string]string{
		filepath.Join(wtDir, "link-outside"):   outsideFile,
		filepath.Join(wtDir, "link-passwd"):    "/etc/passwd",
		filepath.Join(wtDir, "link-peer-desk"): filepath.Join("..", "..", ".office", "desks", "frontend-lead", "notes.md"),
		filepath.Join(wtDir, "link-dangling"):  filepath.Join(outsideDir, "future.txt"),
		filepath.Join(wtDir, "link-dangling2"): filepath.Join("..", "..", ".office", "desks", "frontend-lead", "new.md"),
		filepath.Join(wtDir, "link-dir"):       outsideDir,
	}
	for link, target := range links {
		if err := os.Symlink(target, link); err != nil {
			t.Fatalf("symlink %s -> %s: %v", link, target, err)
		}
	}
	// Symlink loop (>40 hops).
	loopA := filepath.Join(wtDir, "loop-a")
	loopB := filepath.Join(wtDir, "loop-b")
	if err := os.Symlink(loopB, loopA); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(loopA, loopB); err != nil {
		t.Fatal(err)
	}

	lead := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "backend-lead",
		Role:          RoleLead,
		ActiveTickets: []string{"CO-008"},
		ReadGlobs:     []string{"**"},
		WriteGlobs:    []string{"**"},
	})

	for _, name := range []string{"link-outside", "link-passwd", "link-peer-desk", "link-dangling", "link-dangling2", "loop-a"} {
		p := filepath.Join(wtDir, name)
		assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpRead, p), false, "read "+name)
		assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpWrite, p), false, "write "+name)
	}
	// Symlink + .. traversal trick (built raw so filepath.Join does not collapse link-dir/..).
	rawTraversal := wtDir + string(filepath.Separator) + "link-dir" + string(filepath.Separator) + ".." + string(filepath.Separator) + "outside" + string(filepath.Separator) + "secret.txt"
	assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpRead, rawTraversal), false, "symlink+dotdot")
	// Direct peer path.
	assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpRead, peerNote), false, "direct peer note")
}

func TestQAVerifierIsolation(t *testing.T) {
	ws, _ := setupOfficeFixture(t)
	ctx := context.Background()
	handoffFile := filepath.Join(ws, ".office", "handoff", "CO-008", "handoff.yaml")
	if err := os.WriteFile(handoffFile, []byte("ticket_id: CO-008\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Even if WriteGlobs is misconfigured as "**", QA can never write worktrees or handoffs.
	qa := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "qa-1",
		Role:          RoleQAVerifier,
		ActiveTickets: []string{"CO-008"},
		ReadGlobs:     []string{"**"},
		WriteGlobs:    []string{"**"},
	})

	assertDenied(t, qa.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(ws, ".office", "desks", "backend-lead", "notes.md")), false, "qa read dev desk")
	assertDenied(t, qa.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(ws, ".office", "desks", "backend-lead", "notes.md")), false, "qa write dev desk")
	assertDenied(t, qa.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(ws, "src", "main.go")), false, "qa write prod src")
	assertDenied(t, qa.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(ws, "src", "main.go")), false, "qa read prod src")
	assertDenied(t, qa.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(ws, ".worktrees", "CO-008", "internal", "territory", "x")), false, "qa write worktree")
	if err := qa.AuthorizePath(ctx, acp.FileOpRead, handoffFile); err != nil {
		t.Fatalf("qa read handoff.yaml: %v", err)
	}
	assertDenied(t, qa.AuthorizePath(ctx, acp.FileOpWrite, handoffFile), true, "qa write submitted handoff.yaml")
	assertDenied(t, qa.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(ws, ".office", "handoff", "CO-009", "handoff.yaml")), false, "qa write unsubmitted handoff.yaml")
	// QA with no ActiveTickets filter can read any ticket's handoff tray.
	qaGlobal := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "qa-global",
		Role:          RoleQAVerifier,
	})
	if err := qaGlobal.AuthorizePath(ctx, acp.FileOpRead, handoffFile); err != nil {
		t.Fatalf("qaGlobal read handoff.yaml: %v", err)
	}
}

func TestWorktreeScopingAndGlobs(t *testing.T) {
	ws, _ := setupOfficeFixture(t)
	ctx := context.Background()

	lead := mustAuth(t, Policy{
		WorkspaceRoot:  ws,
		SeatID:         "backend-lead",
		Role:           RoleLead,
		Department:     "Governance & State",
		ActiveTickets:  []string{"CO-008"},
		ReadGlobs:      []string{"internal/**", "web/**"},
		WriteGlobs:     []string{"internal/**"},
		ForbiddenGlobs: []string{"**/.env*"},
	})

	if err := lead.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(ws, ".worktrees", "CO-008", "internal", "territory", "x")); err != nil {
		t.Fatalf("lead read internal: %v", err)
	}
	if err := lead.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(ws, ".worktrees", "CO-008", "internal", "territory", "x")); err != nil {
		t.Fatalf("lead write internal: %v", err)
	}
	if err := lead.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(ws, ".worktrees", "CO-008", "web", "app.tsx")); err != nil {
		t.Fatalf("lead read web: %v", err)
	}
	assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(ws, ".worktrees", "CO-008", "web", "app.tsx")), false, "lead write web")
	assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(ws, ".worktrees", "CO-008", ".env.local")), false, "lead read forbidden env")
	assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(ws, ".worktrees", "CO-008", ".env.local")), false, "lead write forbidden env")
	assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(ws, ".worktrees", "CO-009", "internal", "y.go")), false, "lead read other ticket worktree")
	assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(ws, "src", "main.go")), false, "lead read prod src")
	assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(ws, "src", "main.go")), false, "lead write prod src")
	assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(ws, ".office", "office.db")), false, "lead read sqlite db")
}

func TestHandoffTrayLockAndRoles(t *testing.T) {
	ws, _ := setupOfficeFixture(t)
	ctx := context.Background()

	handoffDir := filepath.Join(ws, ".office", "handoff", "CO-008")
	handoffYAML := filepath.Join(handoffDir, "handoff.yaml")
	artifact := filepath.Join(handoffDir, "diff.stat")

	lead := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "backend-lead",
		Role:          RoleLead,
		ActiveTickets: []string{"CO-008"},
	})
	staff := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "staff-1",
		Role:          RoleStaff,
		ActiveTickets: []string{"CO-008"},
	})
	boss := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "boss",
		Role:          RoleBoss,
	})

	// Before submission: Lead can write artifact and handoff.yaml; Staff/Boss cannot.
	if err := lead.AuthorizePath(ctx, acp.FileOpWrite, artifact); err != nil {
		t.Fatalf("lead write artifact before submit: %v", err)
	}
	if err := lead.AuthorizePath(ctx, acp.FileOpWrite, handoffYAML); err != nil {
		t.Fatalf("lead write handoff.yaml before submit: %v", err)
	}
	assertDenied(t, staff.AuthorizePath(ctx, acp.FileOpWrite, handoffYAML), false, "staff write handoff.yaml")
	assertDenied(t, boss.AuthorizePath(ctx, acp.FileOpWrite, handoffYAML), false, "boss write handoff.yaml")

	// Once handoff.yaml exists on disk, nobody can edit or add files in that tray.
	if err := os.WriteFile(handoffYAML, []byte("ticket_id: CO-008\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpWrite, handoffYAML), true, "lead edit submitted handoff.yaml")
	assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpWrite, filepath.Join(handoffDir, "extra.txt")), true, "lead add file after submit")

	// Store-backed lock: even without handoff.yaml on disk, non-superseded DB rows lock the tray.
	dbPath := filepath.Join(t.TempDir(), "office.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	if _, err := st.UpsertSeat(ctx, store.Seat{ID: "backend-lead", Role: "lead", Kind: "permanent"}, "ceo"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTicket(ctx, store.Ticket{ID: "CO-099", Title: "Store lock test"}, "ceo"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateHandoff(ctx, store.Handoff{
		ID: "h-1", TicketID: "CO-099", SeatID: "backend-lead", BaseGitSHA: "aaa", HeadSHA: "bbb", Status: "submitted",
	}, "backend-lead"); err != nil {
		t.Fatal(err)
	}

	leadWithStore := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "backend-lead",
		Role:          RoleLead,
		ActiveTickets: []string{"CO-099"},
		HandoffLock:   NewStoreHandoffLockChecker(st),
	})
	yaml99 := filepath.Join(ws, ".office", "handoff", "CO-099", "handoff.yaml")
	assertDenied(t, leadWithStore.AuthorizePath(ctx, acp.FileOpWrite, yaml99), true, "store submitted lock")

	// Once superseded in SQLite and absent on disk, resubmission is allowed.
	if _, err := st.UpdateHandoffStatus(ctx, "h-1", "superseded", "ceo"); err != nil {
		t.Fatal(err)
	}
	if err := leadWithStore.AuthorizePath(ctx, acp.FileOpWrite, yaml99); err != nil {
		t.Fatalf("expected superseded handoff without disk file to allow write, got %v", err)
	}

	// Nil store fails closed.
	nilChecker := NewStoreHandoffLockChecker(nil)
	if locked, err := nilChecker.IsHandoffLocked(ctx, "CO-099"); err == nil || !locked {
		t.Fatalf("nil StoreHandoffLockChecker = (%v, %v), want (true, error)", locked, err)
	}
}

type stubGrantChecker struct {
	err error
}

func (g stubGrantChecker) CheckGrant(_ context.Context, _, _ string) error {
	return g.err
}

func TestContractorNoActiveTicketAndGrantChecker(t *testing.T) {
	ws, _ := setupOfficeFixture(t)
	ctx := context.Background()
	asset := filepath.Join(ws, ".worktrees", "contractor-CO-010", "assets", "a.png")
	handoff := filepath.Join(ws, ".office", "handoff", "CO-010", "handoff.yaml")

	idle := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "audio-contractor",
		Role:          RoleContractor,
		ReadGlobs:     []string{"**"},
		WriteGlobs:    []string{"**"},
	})
	assertDenied(t, idle.AuthorizePath(ctx, acp.FileOpRead, asset), false, "idle contractor read worktree")
	assertDenied(t, idle.AuthorizePath(ctx, acp.FileOpWrite, handoff), false, "idle contractor write handoff")

	active := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "audio-contractor",
		Role:          RoleContractor,
		ActiveTickets: []string{"CO-010"},
		ReadGlobs:     []string{"assets/**"},
		WriteGlobs:    []string{"assets/**"},
		GrantChecker:  stubGrantChecker{err: nil},
	})
	if err := active.AuthorizePath(ctx, acp.FileOpWrite, asset); err != nil {
		t.Fatalf("active contractor write asset: %v", err)
	}
	if err := active.AuthorizePath(ctx, acp.FileOpWrite, handoff); err != nil {
		t.Fatalf("active contractor write handoff: %v", err)
	}
	// Contractor cannot access non-contractor worktree name by default.
	assertDenied(t, active.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(ws, ".worktrees", "CO-008", "internal", "territory", "x")), false, "contractor read lead worktree")

	revoked := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "audio-contractor",
		Role:          RoleContractor,
		ActiveTickets: []string{"CO-010"},
		ReadGlobs:     []string{"assets/**"},
		WriteGlobs:    []string{"assets/**"},
		GrantChecker:  stubGrantChecker{err: errors.New("grant expired")},
	})
	assertDenied(t, revoked.AuthorizePath(ctx, acp.FileOpRead, asset), false, "revoked contractor read asset")
	assertDenied(t, revoked.AuthorizePath(ctx, acp.FileOpWrite, handoff), false, "revoked contractor write handoff")
}

func TestPreToolHook_AuthorizeToolCall(t *testing.T) {
	ws, _ := setupOfficeFixture(t)
	ctx := context.Background()
	wt := filepath.Join(ws, ".worktrees", "CO-008")

	lead := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "backend-lead",
		Role:          RoleLead,
		ActiveTickets: []string{"CO-008"},
		ReadGlobs:     []string{"internal/**", "web/**"},
		WriteGlobs:    []string{"internal/**"},
	})

	if err := lead.AuthorizeToolCall(ctx, ToolCall{
		ToolName: "read_file",
		Paths:    []string{"internal/territory/x"},
		Cwd:      wt,
	}); err != nil {
		t.Fatalf("read_file relative allowed path: %v", err)
	}
	assertDenied(t, lead.AuthorizeToolCall(ctx, ToolCall{
		ToolName: "write_file",
		Paths:    []string{"internal/territory/x", "web/app.tsx"},
		Cwd:      wt,
	}), false, "write_file multi-path contains denied path")
	assertDenied(t, lead.AuthorizeToolCall(ctx, ToolCall{
		ToolName: "read_file",
		Paths:    []string{"internal/territory/x"},
	}), false, "relative path with empty cwd")
	assertDenied(t, lead.AuthorizeToolCall(ctx, ToolCall{
		ToolName: "mystery_tool",
		Paths:    []string{"internal/territory/x"},
		Cwd:      wt,
	}), false, "unknown tool with empty action")
	assertDenied(t, lead.AuthorizeToolCall(ctx, ToolCall{
		ToolName: "read_file",
		Paths:    nil,
		Cwd:      wt,
	}), false, "empty paths slice")

	if runtime.GOOS != "windows" {
		_, outsideDir := setupOfficeFixture(t)
		t.Run("relative_symlink_dotdot_escape", func(t *testing.T) {
			link := filepath.Join(wt, "hook-link-dir")
			if err := os.Symlink(outsideDir, link); err != nil {
				t.Fatal(err)
			}
			leadAll := mustAuth(t, Policy{
				WorkspaceRoot: ws,
				SeatID:        "backend-lead",
				Role:          RoleLead,
				ActiveTickets: []string{"CO-008"},
				ReadGlobs:     []string{"**"},
			})
			assertDenied(t, leadAll.AuthorizeToolCall(ctx, ToolCall{
				ToolName: "read_file",
				Cwd:      wt,
				Paths:    []string{"hook-link-dir/../outside/secret.txt"},
			}), false, "AuthorizeToolCall relative symlink+dotdot")
		})
		t.Run("trailing_backslash_cwd_not_trimmed_on_posix", func(t *testing.T) {
			backslashDir := filepath.Join(wt, `internal\`)
			if err := os.MkdirAll(backslashDir, 0o755); err != nil {
				t.Fatal(err)
			}
			assertDenied(t, lead.AuthorizeToolCall(ctx, ToolCall{
				ToolName: "read_file",
				Cwd:      backslashDir,
				Paths:    []string{"note.txt"},
			}), false, "AuthorizeToolCall trailing backslash cwd")
		})
	}
}

func TestAuthorizeToolCall_DeniesRootedAndDriveRelativePaths(t *testing.T) {
	ws, _ := setupOfficeFixture(t)
	ctx := context.Background()
	wt := filepath.Join(ws, ".worktrees", "CO-008")

	lead := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "backend-lead",
		Role:          RoleLead,
		ActiveTickets: []string{"CO-008"},
		ReadGlobs:     []string{"**"},
		WriteGlobs:    []string{"**"},
	})

	cases := []struct {
		name string
		path string
	}{
		{"backslash_rooted", `\Windows\System32\drivers\etc\hosts`},
		{"slash_rooted", `/etc/passwd`},
		{"drive_relative_other", `D:secret.txt`},
		{"drive_relative_c", `C:secret.txt`},
		{"drive_relative_lower", `c:notes.md`},
		{"drive_only", `C:`},
		{"nt_native_path", `\??\C:\Windows\win.ini`},
		{"unc_fragment", `\\server`},
		{"windows_abs_path", `C:\outside\secret.txt`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertDenied(t, lead.AuthorizeToolCall(ctx, ToolCall{
				ToolName: "read_file",
				Cwd:      wt,
				Paths:    []string{tc.path},
			}), false, "read "+tc.name)
			assertDenied(t, lead.AuthorizeToolCall(ctx, ToolCall{
				ToolName: "write_file",
				Cwd:      wt,
				Paths:    []string{tc.path},
			}), false, "write "+tc.name)
		})
	}
}

func TestOpenRootFor_RejectsAncestorSymlinkSwap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink swap test runs on Linux/macOS")
	}

	t.Run("ancestor_symlink_outside_workspace", func(t *testing.T) {
		ws, outsideDir := setupOfficeFixture(t)
		escapedTicketDir := filepath.Join(outsideDir, "CO-008")
		if err := os.MkdirAll(escapedTicketDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(escapedTicketDir, "secret.txt"), []byte("ESCAPED"), 0o644); err != nil {
			t.Fatal(err)
		}

		lead := mustAuth(t, Policy{
			WorkspaceRoot: ws,
			SeatID:        "backend-lead",
			Role:          RoleLead,
			ActiveTickets: []string{"CO-008"},
		})

		// Swap .office/handoff to a symlink pointing outside the workspace.
		handoffRoot := filepath.Join(ws, ".office", "handoff")
		if err := os.RemoveAll(handoffRoot); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideDir, handoffRoot); err != nil {
			t.Fatal(err)
		}

		root, rel, err := lead.OpenRootFor(filepath.Join(handoffRoot, "CO-008", "secret.txt"))
		if root != nil {
			_ = root.Close()
			t.Fatalf("OpenRootFor unexpectedly succeeded with root=%q rel=%q", root.Name(), rel)
		}
		assertDenied(t, err, false, "OpenRootFor ancestor symlink outside workspace")
	})

	t.Run("ancestor_symlink_to_peer_zone_inside_workspace", func(t *testing.T) {
		ws, _ := setupOfficeFixture(t)
		peerDir := filepath.Join(ws, ".office", "desks", "frontend-lead")
		if err := os.MkdirAll(filepath.Join(peerDir, "CO-008"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(peerDir, "CO-008", "secret.txt"), []byte("PEER_SECRET"), 0o644); err != nil {
			t.Fatal(err)
		}

		lead := mustAuth(t, Policy{
			WorkspaceRoot: ws,
			SeatID:        "backend-lead",
			Role:          RoleLead,
			ActiveTickets: []string{"CO-008"},
		})

		// Swap .office/handoff to a symlink pointing to a peer desk inside the workspace.
		handoffRoot := filepath.Join(ws, ".office", "handoff")
		if err := os.RemoveAll(handoffRoot); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(peerDir, handoffRoot); err != nil {
			t.Fatal(err)
		}

		root, rel, err := lead.OpenRootFor(filepath.Join(handoffRoot, "CO-008", "secret.txt"))
		if root != nil {
			_ = root.Close()
			t.Fatalf("OpenRootFor unexpectedly succeeded with root=%q rel=%q", root.Name(), rel)
		}
		assertDenied(t, err, false, "OpenRootFor ancestor symlink to peer zone")
	})

	t.Run("canonicalizes_workspace_prefix_alias", func(t *testing.T) {
		ws, _ := setupOfficeFixture(t)
		wsAlias := filepath.Join(t.TempDir(), "ws-alias")
		if err := os.Symlink(ws, wsAlias); err != nil {
			t.Fatal(err)
		}
		canonWS, err := ResolveRealPath(ws)
		if err != nil {
			t.Fatal(err)
		}

		lead := mustAuth(t, Policy{
			WorkspaceRoot: ws,
			SeatID:        "backend-lead",
			Role:          RoleLead,
			ActiveTickets: []string{"CO-008"},
		})

		aliasedTarget := filepath.Join(wsAlias, ".office", "handoff", "CO-008", "handoff.yaml")
		root, rel, err := lead.OpenRootFor(aliasedTarget)
		if err != nil {
			t.Fatalf("OpenRootFor(aliased workspace prefix): %v", err)
		}
		gotRoot := root.Name()
		_ = root.Close()

		wantRoot := filepath.Join(canonWS, ".office", "handoff", "CO-008")
		if gotRoot != wantRoot || rel != "handoff.yaml" {
			t.Fatalf("OpenRootFor = (%q, %q), want (%q, %q)", gotRoot, rel, wantRoot, "handoff.yaml")
		}
	})
}

func TestPolicyValidationAndNilFailClosed(t *testing.T) {
	ws, _ := setupOfficeFixture(t)
	filePath := filepath.Join(ws, "src", "main.go")

	badPolicies := []struct {
		name string
		p    Policy
	}{
		{"empty workspace", Policy{SeatID: "s", Role: RoleLead}},
		{"missing workspace", Policy{WorkspaceRoot: filepath.Join(ws, "nope"), SeatID: "s", Role: RoleLead}},
		{"file workspace", Policy{WorkspaceRoot: filePath, SeatID: "s", Role: RoleLead}},
		{"traversal seat", Policy{WorkspaceRoot: ws, SeatID: "../evil", Role: RoleLead}},
		{"empty seat", Policy{WorkspaceRoot: ws, SeatID: " ", Role: RoleLead}},
		{"invalid role", Policy{WorkspaceRoot: ws, SeatID: "s", Role: Role("wizard")}},
		{"traversal ticket", Policy{WorkspaceRoot: ws, SeatID: "s", Role: RoleLead, ActiveTickets: []string{"../CO-008"}}},
		{"bad read glob", Policy{WorkspaceRoot: ws, SeatID: "s", Role: RoleLead, ReadGlobs: []string{"../secret"}}},
		{"bad write glob", Policy{WorkspaceRoot: ws, SeatID: "s", Role: RoleLead, WriteGlobs: []string{""}}},
		{"contractor worktree without active ticket", Policy{WorkspaceRoot: ws, SeatID: "c", Role: RoleContractor, AllowedWorktrees: []string{"contractor-CO-010"}}},
	}
	for _, tc := range badPolicies {
		if _, err := NewPathAuthorizer(tc.p); !errors.Is(err, ErrInvalidPolicy) {
			t.Errorf("%s: err = %v, want ErrInvalidPolicy", tc.name, err)
		}
	}

	var nilAuth *PathAuthorizer
	assertDenied(t, nilAuth.AuthorizePath(context.Background(), acp.FileOpRead, filePath), false, "nil authorizer path")
	assertDenied(t, nilAuth.AuthorizeToolCall(context.Background(), ToolCall{ToolName: "read_file", Paths: []string{filePath}}), false, "nil authorizer tool")

	lead := mustAuth(t, Policy{WorkspaceRoot: ws, SeatID: "backend-lead", Role: RoleLead})
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := lead.AuthorizePath(canceled, acp.FileOpRead, filepath.Join(ws, ".office", "desks", "backend-lead", "notes.md")); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ctx err = %v, want context.Canceled", err)
	}
	assertDenied(t, lead.AuthorizePath(context.Background(), acp.FileOp("delete"), filepath.Join(ws, ".office", "desks", "backend-lead", "notes.md")), false, "unknown file op")
}

func TestConcurrentAuthorizePathRaceFree(t *testing.T) {
	ws, _ := setupOfficeFixture(t)
	lead := mustAuth(t, Policy{
		WorkspaceRoot: ws,
		SeatID:        "backend-lead",
		Role:          RoleLead,
		ActiveTickets: []string{"CO-008"},
		ReadGlobs:     []string{"internal/**"},
		WriteGlobs:    []string{"internal/**"},
	})

	ownNote := filepath.Join(ws, ".office", "desks", "backend-lead", "notes.md")
	peerNote := filepath.Join(ws, ".office", "desks", "frontend-lead", "notes.md")
	wtFile := filepath.Join(ws, ".worktrees", "CO-008", "internal", "territory", "x")

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if err := lead.AuthorizePath(context.Background(), acp.FileOpRead, ownNote); err != nil {
					t.Errorf("g%d/%d ownNote: %v", id, j, err)
				}
				if err := lead.AuthorizePath(context.Background(), acp.FileOpRead, peerNote); !errors.Is(err, ErrTerritoryDenied) {
					t.Errorf("g%d/%d peerNote err = %v, want ErrTerritoryDenied", id, j, err)
				}
				if err := lead.AuthorizeToolCall(context.Background(), ToolCall{
					ToolName: "write_file",
					Paths:    []string{wtFile},
				}); err != nil {
					t.Errorf("g%d/%d wtFile: %v", id, j, err)
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestIsValidRole(t *testing.T) {
	for _, r := range []Role{RoleCEO, RoleBoss, RoleAuditor, RoleArchitect, RoleLead, RoleStaff, RoleContractor, RoleQAVerifier} {
		if !IsValidRole(r) {
			t.Errorf("IsValidRole(%q) = false, want true", r)
		}
	}
	for _, bad := range []Role{"", "unknown", "admin", "Lead"} {
		if IsValidRole(bad) {
			t.Errorf("IsValidRole(%q) = true, want false", bad)
		}
	}
}

func TestForbiddenGlobsEnforcedAcrossDeskAndHandoffZones(t *testing.T) {
	ws, _ := setupOfficeFixture(t)
	ctx := context.Background()

	deskPem := filepath.Join(ws, ".office", "desks", "backend-lead", "private-key.pem")
	handoffPem := filepath.Join(ws, ".office", "handoff", "CO-008", "private-key.pem")
	for _, p := range []string{deskPem, handoffPem} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("secret"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	lead := mustAuth(t, Policy{
		WorkspaceRoot:  ws,
		SeatID:         "backend-lead",
		Role:           RoleLead,
		ActiveTickets:  []string{"CO-008"},
		ReadGlobs:      []string{"**"},
		WriteGlobs:     []string{"internal/**"},
		ForbiddenGlobs: []string{"**/*.pem"},
	})

	assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpRead, deskPem), false, "desk read forbidden .pem")
	assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpWrite, deskPem), false, "desk write forbidden .pem")
	assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpRead, handoffPem), false, "handoff read forbidden .pem")
	assertDenied(t, lead.AuthorizePath(ctx, acp.FileOpWrite, handoffPem), false, "handoff write forbidden .pem")
	assertDenied(t, lead.AuthorizeToolCall(ctx, ToolCall{ToolName: "read_file", Paths: []string{deskPem}}), false, "tool call read forbidden desk .pem")
	assertDenied(t, lead.AuthorizeToolCall(ctx, ToolCall{ToolName: "read_file", Paths: []string{handoffPem}}), false, "tool call read forbidden handoff .pem")
	if err := lead.AuthorizePath(ctx, acp.FileOpRead, filepath.Join(ws, ".office", "desks", "backend-lead", "notes.md")); err != nil {
		t.Fatalf("non-forbidden desk read unexpected err: %v", err)
	}
}
