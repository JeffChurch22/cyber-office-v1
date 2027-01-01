package office

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jbrinkman/kairon/internal/store"
)

func setupSuccessionEnv(t *testing.T) (string, *store.Store, *SuccessionService) {
	t.Helper()
	ctx := context.Background()
	ws := t.TempDir()

	st, err := store.Open(ctx, filepath.Join(ws, ".office", "office.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	_, err = st.UpsertSeat(ctx, store.Seat{
		ID:             "backend-lead",
		Role:           "backend-lead",
		Department:     "backend",
		Kind:           "permanent",
		Model:          "gemini-4-neon-medium",
		Status:         "idle",
		DeskPath:       ".office/desks/backend-lead",
		ConversationID: "conv-orig-1",
	}, "ceo")
	if err != nil {
		t.Fatalf("UpsertSeat(backend-lead): %v", err)
	}

	_, err = st.UpsertSeat(ctx, store.Seat{
		ID:             "contractor-audio",
		Role:           "contractor",
		Department:     "media",
		Kind:           "contractor",
		Model:          "gemini-4-hydrogen-medium",
		Status:         "idle",
		ConversationID: "conv-contractor-1",
	}, "boss")
	if err != nil {
		t.Fatalf("UpsertSeat(contractor): %v", err)
	}

	fixedTime := time.Date(2026, 12, 27, 6, 15, 0, 0, time.UTC)
	svc, err := NewSuccessionService(ws, st, WithClock(func() time.Time { return fixedTime }))
	if err != nil {
		t.Fatalf("NewSuccessionService: %v", err)
	}
	return ws, st, svc
}

func seedDeskFile(t *testing.T, ws, seatID, relPath, content string) {
	t.Helper()
	full := filepath.Join(ws, ".office", "desks", seatID, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(%s): %v", full, err)
	}
}

func TestSuccession_RejectsNonCEOActors(t *testing.T) {
	ctx := context.Background()
	ws, st, svc := setupSuccessionEnv(t)
	seedDeskFile(t, ws, "backend-lead", "notes/todo.md", "keep me safe")

	seqBefore, err := st.LatestEventSeq(ctx)
	if err != nil {
		t.Fatalf("LatestEventSeq: %v", err)
	}

	nonCEOs := []string{"", "boss", "auditor", "fresh-eyes-auditor", "returning-auditor", "backend-lead", "CEO", " ceo "}
	for _, actor := range nonCEOs {
		_, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
			SeatID:     "backend-lead",
			Mode:       SuccessionArchive,
			DecisionBy: actor,
		})
		if !errors.Is(err, ErrCEOApprovalRequired) {
			t.Fatalf("DecisionBy=%q err = %v, want ErrCEOApprovalRequired", actor, err)
		}
	}

	// Verify desk and SQLite state are untouched.
	gotBytes, err := os.ReadFile(filepath.Join(ws, ".office", "desks", "backend-lead", "notes", "todo.md"))
	if err != nil || string(gotBytes) != "keep me safe" {
		t.Fatalf("desk file mutated after rejected calls: (%q, %v)", string(gotBytes), err)
	}
	seat, err := st.GetSeat(ctx, "backend-lead")
	if err != nil || seat.ConversationID != "conv-orig-1" {
		t.Fatalf("seat changed after rejected calls: (%+v, %v)", seat, err)
	}
	seqAfter, err := st.LatestEventSeq(ctx)
	if err != nil || seqAfter != seqBefore {
		t.Fatalf("event seq changed from %d to %d on rejected calls", seqBefore, seqAfter)
	}
}

func TestSuccession_RejectsContractorAndInvalidInputs(t *testing.T) {
	ctx := context.Background()
	_, _, svc := setupSuccessionEnv(t)

	if _, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:     "contractor-audio",
		Mode:       SuccessionArchive,
		DecisionBy: "ceo",
	}); !errors.Is(err, ErrInvalidSuccession) {
		t.Fatalf("contractor succession err = %v, want ErrInvalidSuccession", err)
	}

	if _, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:     "backend-lead",
		Mode:       SuccessionMode("wipe"),
		DecisionBy: "ceo",
	}); !errors.Is(err, ErrInvalidSuccession) {
		t.Fatalf("unknown mode err = %v, want ErrInvalidSuccession", err)
	}
}

func TestSuccession_InheritModeKeepsDeskAndConversationWithOptionalHandover(t *testing.T) {
	ctx := context.Background()
	ws, st, svc := setupSuccessionEnv(t)
	seedDeskFile(t, ws, "backend-lead", "notes/plan.md", "existing notes")
	seedDeskFile(t, ws, "backend-lead", "references/api.md", "api contract")

	// First inherit without handover note: does not create HANDOVER.md.
	res1, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:     "backend-lead",
		Mode:       SuccessionInherit,
		DecisionBy: "ceo",
	})
	if err != nil {
		t.Fatalf("ExecuteSuccession(inherit, no note): %v", err)
	}
	if res1.OldConversationID != "conv-orig-1" || res1.NewConversationID != "conv-orig-1" {
		t.Fatalf("inherit changed conversation_id: old=%q new=%q", res1.OldConversationID, res1.NewConversationID)
	}
	if res1.ArchiveID != "" || res1.ArchivePath != "" {
		t.Fatalf("inherit should not create archive: id=%q path=%q", res1.ArchiveID, res1.ArchivePath)
	}
	if _, err := os.Stat(filepath.Join(ws, ".office", "desks", "backend-lead", "HANDOVER.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("HANDOVER.md should not exist when HandoverNote is empty, stat err=%v", err)
	}

	// Second inherit WITH handover note: keeps files and writes HANDOVER.md.
	res2, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:       "backend-lead",
		Mode:         SuccessionInherit,
		DecisionBy:   "ceo",
		HandoverNote: "Continue CO-011 rollout cleanly.",
		NewModel:     "gemini-4-carbon-medium",
	})
	if err != nil {
		t.Fatalf("ExecuteSuccession(inherit, with note): %v", err)
	}
	if res2.NewConversationID != "conv-orig-1" {
		t.Fatalf("inherit 2 conversation_id = %q, want conv-orig-1", res2.NewConversationID)
	}

	// Original files remain untouched.
	planBytes, err := os.ReadFile(filepath.Join(ws, ".office", "desks", "backend-lead", "notes", "plan.md"))
	if err != nil || string(planBytes) != "existing notes" {
		t.Fatalf("notes/plan.md = (%q, %v), want existing notes", string(planBytes), err)
	}
	handoverBytes, err := os.ReadFile(filepath.Join(ws, ".office", "desks", "backend-lead", "HANDOVER.md"))
	if err != nil || !strings.Contains(string(handoverBytes), "Continue CO-011 rollout cleanly.") {
		t.Fatalf("HANDOVER.md = (%q, %v), want handover note", string(handoverBytes), err)
	}

	// Third inherit WITH second handover note appends instead of clobbering.
	if _, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:       "backend-lead",
		Mode:         SuccessionInherit,
		DecisionBy:   "ceo",
		HandoverNote: "Second handover update.",
	}); err != nil {
		t.Fatalf("ExecuteSuccession(inherit, append note): %v", err)
	}
	handoverBytes2, err := os.ReadFile(filepath.Join(ws, ".office", "desks", "backend-lead", "HANDOVER.md"))
	if err != nil {
		t.Fatalf("ReadFile HANDOVER.md: %v", err)
	}
	if !strings.Contains(string(handoverBytes2), "Continue CO-011 rollout cleanly.") ||
		!strings.Contains(string(handoverBytes2), "Second handover update.") {
		t.Fatalf("HANDOVER.md lost previous note: %s", string(handoverBytes2))
	}

	// Verify SQLite seat and successions records.
	seat, err := st.GetSeat(ctx, "backend-lead")
	if err != nil {
		t.Fatalf("GetSeat: %v", err)
	}
	if seat.ConversationID != "conv-orig-1" || seat.Model != "gemini-4-carbon-medium" {
		t.Fatalf("seat = %+v, want conv-orig-1 and gemini-4-carbon-medium", seat)
	}
	records, err := st.ListSuccessionsBySeat(ctx, "backend-lead")
	if err != nil || len(records) != 3 {
		t.Fatalf("ListSuccessionsBySeat = (%d, %v), want 3", len(records), err)
	}
}

func TestSuccession_ArchiveModeMovesFilesWritesMetadataAndRotatesConversation(t *testing.T) {
	ctx := context.Background()
	ws, st, svc := setupSuccessionEnv(t)

	seedDeskFile(t, ws, "backend-lead", "notes/todo.md", "old todo")
	seedDeskFile(t, ws, "backend-lead", "references/schema.sql", "CREATE TABLE x;")
	seedDeskFile(t, ws, "backend-lead", "scratch/debug.log", "line 1\nline 2")
	seedDeskFile(t, ws, "backend-lead", "chat_metadata.json", `{"custom":"predecessor"}`)

	res, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:       "backend-lead",
		Mode:         SuccessionArchive,
		DecisionBy:   "ceo",
		HandoverNote: "Fresh start after audit.",
	})
	if err != nil {
		t.Fatalf("ExecuteSuccession(archive): %v", err)
	}

	if res.OldConversationID != "conv-orig-1" {
		t.Fatalf("OldConversationID = %q, want conv-orig-1", res.OldConversationID)
	}
	if res.NewConversationID == "" || res.NewConversationID == res.OldConversationID {
		t.Fatalf("NewConversationID = %q, want rotated value distinct from %q", res.NewConversationID, res.OldConversationID)
	}
	if !strings.HasPrefix(res.ArchiveID, "backend-lead-20261227T061500Z") {
		t.Fatalf("ArchiveID = %q, want prefix backend-lead-20261227T061500Z", res.ArchiveID)
	}
	wantArchiveRel := ".office/archives/desks/" + res.ArchiveID
	if res.ArchivePath != wantArchiveRel {
		t.Fatalf("ArchivePath = %q, want %q", res.ArchivePath, wantArchiveRel)
	}

	// Clean desk contains ONLY HANDOVER.md.
	deskDir := filepath.Join(ws, ".office", "desks", "backend-lead")
	deskEntries, err := os.ReadDir(deskDir)
	if err != nil {
		t.Fatalf("ReadDir(desk): %v", err)
	}
	if len(deskEntries) != 1 || deskEntries[0].Name() != "HANDOVER.md" {
		t.Fatalf("clean desk entries = %v, want only HANDOVER.md", entryNames(deskEntries))
	}
	handover, err := os.ReadFile(filepath.Join(deskDir, "HANDOVER.md"))
	if err != nil {
		t.Fatalf("ReadFile(HANDOVER.md): %v", err)
	}
	for _, want := range []string{"Fresh start after audit.", res.ArchiveID, res.OldConversationID, res.NewConversationID} {
		if !strings.Contains(string(handover), want) {
			t.Fatalf("HANDOVER.md missing %q:\n%s", want, string(handover))
		}
	}

	// Archive contains all old files safely + chat_metadata.json + preserved predecessor chat_metadata.
	archiveDir := filepath.Join(ws, filepath.FromSlash(res.ArchivePath))
	for rel, wantContent := range map[string]string{
		"notes/todo.md":                  "old todo",
		"references/schema.sql":          "CREATE TABLE x;",
		"scratch/debug.log":              "line 1\nline 2",
		"chat_metadata.predecessor.json": `{"custom":"predecessor"}`,
	} {
		got, err := os.ReadFile(filepath.Join(archiveDir, filepath.FromSlash(rel)))
		if err != nil || string(got) != wantContent {
			t.Fatalf("archived %q = (%q, %v), want %q", rel, string(got), err, wantContent)
		}
	}

	metaBytes, err := os.ReadFile(filepath.Join(archiveDir, "chat_metadata.json"))
	if err != nil {
		t.Fatalf("ReadFile(chat_metadata.json): %v", err)
	}
	for _, want := range []string{res.SuccessionID, res.OldConversationID, res.NewConversationID, `"mode": "archive"`} {
		if !strings.Contains(string(metaBytes), want) {
			t.Fatalf("chat_metadata.json missing %q:\n%s", want, string(metaBytes))
		}
	}

	// Seat in SQLite has rotated conversation_id and recorded succession.
	seat, err := st.GetSeat(ctx, "backend-lead")
	if err != nil || seat.ConversationID != res.NewConversationID {
		t.Fatalf("seat = (%+v, %v), want ConversationID=%q", seat, err, res.NewConversationID)
	}
	records, err := st.ListSuccessionsBySeat(ctx, "backend-lead")
	if err != nil || len(records) != 1 || records[0].ArchivePath != wantArchiveRel || records[0].NewConversationID != res.NewConversationID {
		t.Fatalf("ListSuccessionsBySeat = (%+v, %v)", records, err)
	}

	// Second archive at the exact same clock timestamp gets a distinct archive ID.
	res2, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:     "backend-lead",
		Mode:       SuccessionArchive,
		DecisionBy: "ceo",
	})
	if err != nil {
		t.Fatalf("second ExecuteSuccession(archive): %v", err)
	}
	if res2.ArchiveID == res.ArchiveID {
		t.Fatalf("second archive collided with first ArchiveID %q", res.ArchiveID)
	}
	if res2.NewConversationID == res.NewConversationID {
		t.Fatalf("second archive did not rotate conversation_id: %q", res2.NewConversationID)
	}

	// Explicit reuse of current conversation_id is rejected.
	if _, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:            "backend-lead",
		Mode:              SuccessionArchive,
		DecisionBy:        "ceo",
		NewConversationID: res2.NewConversationID,
	}); !errors.Is(err, ErrInvalidSuccession) {
		t.Fatalf("reusing conversation_id err = %v, want ErrInvalidSuccession", err)
	}
}

func entryNames(entries []os.DirEntry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name()
	}
	return out
}

func TestSuccession_SelectiveModeCopiesChosenDrawersAndArchivesRest(t *testing.T) {
	ctx := context.Background()
	ws, st, svc := setupSuccessionEnv(t)

	seedDeskFile(t, ws, "backend-lead", "references/api.md", "v1 contract")
	seedDeskFile(t, ws, "backend-lead", "references/sub/schema.sql", "CREATE TABLE t;")
	seedDeskFile(t, ws, "backend-lead", "scratch/tmp.log", "noisy scratch")
	seedDeskFile(t, ws, "backend-lead", "notes/personal.md", "private notes")
	seedDeskFile(t, ws, "backend-lead", "stray.txt", "root stray")
	// Also seed an empty directory inside references to verify directory preservation.
	emptySub := filepath.Join(ws, ".office", "desks", "backend-lead", "references", "empty-sub")
	if err := os.MkdirAll(emptySub, 0o755); err != nil {
		t.Fatalf("MkdirAll empty-sub: %v", err)
	}

	res, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:          "backend-lead",
		Mode:            SuccessionSelective,
		DecisionBy:      "ceo",
		SelectedFolders: []string{"references/"},
		HandoverNote:    "Keep API references only.",
	})
	if err != nil {
		t.Fatalf("ExecuteSuccession(selective): %v", err)
	}

	if res.OldConversationID != "conv-orig-1" || res.NewConversationID == "" || res.NewConversationID == res.OldConversationID {
		t.Fatalf("selective did not rotate conversation_id: old=%q new=%q", res.OldConversationID, res.NewConversationID)
	}
	if len(res.SelectedFolders) != 1 || res.SelectedFolders[0] != "references" {
		t.Fatalf("SelectedFolders = %v, want [references]", res.SelectedFolders)
	}

	deskDir := filepath.Join(ws, ".office", "desks", "backend-lead")
	archiveDir := filepath.Join(ws, filepath.FromSlash(res.ArchivePath))

	// New desk MUST have chosen references/ + HANDOVER.md.
	for rel, want := range map[string]string{
		"references/api.md":         "v1 contract",
		"references/sub/schema.sql": "CREATE TABLE t;",
	} {
		got, err := os.ReadFile(filepath.Join(deskDir, filepath.FromSlash(rel)))
		if err != nil || string(got) != want {
			t.Fatalf("new desk %q = (%q, %v), want %q", rel, string(got), err, want)
		}
	}
	if info, err := os.Stat(filepath.Join(deskDir, "references", "empty-sub")); err != nil || !info.IsDir() {
		t.Fatalf("expected empty-sub dir preserved in new desk: (%v, %v)", info, err)
	}
	handover, err := os.ReadFile(filepath.Join(deskDir, "HANDOVER.md"))
	if err != nil || !strings.Contains(string(handover), "Keep API references only.") || !strings.Contains(string(handover), "references") {
		t.Fatalf("HANDOVER.md = (%q, %v)", string(handover), err)
	}

	// New desk MUST NOT have unchosen drawers.
	for _, excluded := range []string{"scratch", "notes", "stray.txt"} {
		if _, err := os.Stat(filepath.Join(deskDir, excluded)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("new desk should not contain %q, stat err=%v", excluded, err)
		}
	}

	// Archive MUST have everything else + chat_metadata.json.
	for rel, want := range map[string]string{
		"scratch/tmp.log":   "noisy scratch",
		"notes/personal.md": "private notes",
		"stray.txt":         "root stray",
	} {
		got, err := os.ReadFile(filepath.Join(archiveDir, filepath.FromSlash(rel)))
		if err != nil || string(got) != want {
			t.Fatalf("archive %q = (%q, %v), want %q", rel, string(got), err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(archiveDir, "chat_metadata.json")); err != nil {
		t.Fatalf("expected chat_metadata.json in archive: %v", err)
	}
	// Archive MUST NOT contain chosen drawer.
	if _, err := os.Stat(filepath.Join(archiveDir, "references")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archive should not contain chosen drawer references, stat err=%v", err)
	}

	// SQLite succession record captures normalized SelectedFoldersJSON.
	records, err := st.ListSuccessionsBySeat(ctx, "backend-lead")
	if err != nil || len(records) != 1 || string(records[0].SelectedFoldersJSON) != `["references"]` {
		t.Fatalf("ListSuccessionsBySeat = (%+v, %v)", records, err)
	}
}

func TestSuccession_SelectiveNestedFolderAndValidation(t *testing.T) {
	ctx := context.Background()
	ws, _, svc := setupSuccessionEnv(t)

	seedDeskFile(t, ws, "backend-lead", "references/go/style.md", "go style")
	seedDeskFile(t, ws, "backend-lead", "references/legacy/old.md", "legacy doc")
	seedDeskFile(t, ws, "backend-lead", "scratch/a.txt", "scratch")

	// Reject empty, unsafe, duplicate, and missing selections before touching desk.
	badSelections := [][]string{
		nil,
		{},
		{"../outside"},
		{"/etc/passwd"},
		{"C:secret"},
		{"references", "references/"},
		{"does-not-exist"},
	}
	for _, bad := range badSelections {
		_, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
			SeatID:          "backend-lead",
			Mode:            SuccessionSelective,
			DecisionBy:      "ceo",
			SelectedFolders: bad,
		})
		if err == nil || (!errors.Is(err, ErrInvalidSuccession) && !errors.Is(err, ErrUnsafePath)) {
			t.Fatalf("SelectedFolders=%v err = %v, want ErrInvalidSuccession or ErrUnsafePath", bad, err)
		}
	}

	// Nested folder selection keeps references/go and archives references/legacy + scratch.
	res, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:          "backend-lead",
		Mode:            SuccessionSelective,
		DecisionBy:      "ceo",
		SelectedFolders: []string{"references/go"},
	})
	if err != nil {
		t.Fatalf("ExecuteSuccession(selective nested): %v", err)
	}

	deskDir := filepath.Join(ws, ".office", "desks", "backend-lead")
	archiveDir := filepath.Join(ws, filepath.FromSlash(res.ArchivePath))

	if b, err := os.ReadFile(filepath.Join(deskDir, "references", "go", "style.md")); err != nil || string(b) != "go style" {
		t.Fatalf("desk references/go/style.md = (%q, %v)", string(b), err)
	}
	if _, err := os.Stat(filepath.Join(deskDir, "references", "legacy")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("desk should not have references/legacy, stat err=%v", err)
	}
	if b, err := os.ReadFile(filepath.Join(archiveDir, "references", "legacy", "old.md")); err != nil || string(b) != "legacy doc" {
		t.Fatalf("archive references/legacy/old.md = (%q, %v)", string(b), err)
	}
	if _, err := os.Stat(filepath.Join(archiveDir, "references", "go")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archive should not have references/go, stat err=%v", err)
	}
}

func TestSuccession_ArchiveReadRequiresLoggedGrantAndLogsEveryRead(t *testing.T) {
	ctx := context.Background()
	ws, st, svc := setupSuccessionEnv(t)

	// Add a peer permanent seat to verify cross-seat isolation.
	if _, err := st.UpsertSeat(ctx, store.Seat{
		ID:             "frontend-lead",
		Role:           "frontend-lead",
		Department:     "frontend",
		Kind:           "permanent",
		DeskPath:       ".office/desks/frontend-lead",
		ConversationID: "conv-fe-1",
	}, "ceo"); err != nil {
		t.Fatalf("UpsertSeat(frontend-lead): %v", err)
	}

	seedDeskFile(t, ws, "backend-lead", "notes/postmortem.md", "root cause analysis")
	seedDeskFile(t, ws, "backend-lead", "scratch/bench.txt", "1200 ops/sec")

	res, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:     "backend-lead",
		Mode:       SuccessionArchive,
		DecisionBy: "ceo",
	})
	if err != nil {
		t.Fatalf("ExecuteSuccession(archive): %v", err)
	}
	archiveID := res.ArchiveID

	// 1. Replacement agent is denied BEFORE GrantArchiveRead.
	has, err := svc.HasArchiveReadGrant(ctx, "backend-lead", archiveID)
	if err != nil || has {
		t.Fatalf("HasArchiveReadGrant before grant = (%v, %v), want (false, nil)", has, err)
	}
	if _, err := svc.ReadArchivedFile(ctx, "backend-lead", archiveID, "notes/postmortem.md"); !errors.Is(err, ErrArchiveReadDenied) {
		t.Fatalf("ReadArchivedFile before grant err = %v, want ErrArchiveReadDenied", err)
	}
	if _, err := svc.ListArchivedFiles(ctx, "backend-lead", archiveID); !errors.Is(err, ErrArchiveReadDenied) {
		t.Fatalf("ListArchivedFiles before grant err = %v, want ErrArchiveReadDenied", err)
	}

	// 2. GrantArchiveRead rejects missing reason or nonexistent archive.
	if _, err := svc.GrantArchiveRead(ctx, "backend-lead", archiveID, "   "); !errors.Is(err, ErrInvalidSuccession) {
		t.Fatalf("GrantArchiveRead blank reason err = %v, want ErrInvalidSuccession", err)
	}
	if _, err := svc.GrantArchiveRead(ctx, "backend-lead", "backend-lead-99999999T000000Z", "check"); !errors.Is(err, ErrArchiveNotFound) {
		t.Fatalf("GrantArchiveRead missing archive err = %v, want ErrArchiveNotFound", err)
	}

	// 3. CEO grants read access to replacement backend-lead.
	grant, err := svc.GrantArchiveRead(ctx, "backend-lead", archiveID, "Investigate prior SQLite migration notes")
	if err != nil {
		t.Fatalf("GrantArchiveRead: %v", err)
	}
	if grant.SeatID != "backend-lead" || grant.ArchiveID != archiveID || grant.EventSeq <= 0 {
		t.Fatalf("unexpected grant: %+v", grant)
	}

	// 4. Replacement agent can list and read archived files, and every read is logged to events.
	files, err := svc.ListArchivedFiles(ctx, "backend-lead", archiveID)
	if err != nil {
		t.Fatalf("ListArchivedFiles after grant: %v", err)
	}
	if len(files) != 3 {
		t.Fatalf("ListArchivedFiles = %v, want 3 files (chat_metadata.json, notes/postmortem.md, scratch/bench.txt)", files)
	}

	got1, err := svc.ReadArchivedFile(ctx, "backend-lead", archiveID, "notes/postmortem.md")
	if err != nil || string(got1) != "root cause analysis" {
		t.Fatalf("ReadArchivedFile(postmortem) = (%q, %v)", string(got1), err)
	}
	got2, err := svc.ReadArchivedFile(ctx, "backend-lead", archiveID, "scratch/bench.txt")
	if err != nil || string(got2) != "1200 ops/sec" {
		t.Fatalf("ReadArchivedFile(bench) = (%q, %v)", string(got2), err)
	}

	// 5. Peer seat still cannot read the archive without its own grant.
	if _, err := svc.ReadArchivedFile(ctx, "frontend-lead", archiveID, "notes/postmortem.md"); !errors.Is(err, ErrArchiveReadDenied) {
		t.Fatalf("peer ReadArchivedFile err = %v, want ErrArchiveReadDenied", err)
	}

	// 6. A fresh SuccessionService instance on the same store honors persisted grants.
	svcReloaded, err := NewSuccessionService(ws, st)
	if err != nil {
		t.Fatalf("NewSuccessionService reload: %v", err)
	}
	got3, err := svcReloaded.ReadArchivedFile(ctx, "backend-lead", archiveID, "notes/postmortem.md")
	if err != nil || string(got3) != "root cause analysis" {
		t.Fatalf("reloaded ReadArchivedFile = (%q, %v)", string(got3), err)
	}

	// 7. Inherit succession keeps conversation_id, so existing grant stays valid.
	if _, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:     "backend-lead",
		Mode:       SuccessionInherit,
		DecisionBy: "ceo",
	}); err != nil {
		t.Fatalf("ExecuteSuccession(inherit): %v", err)
	}
	if _, err := svc.ReadArchivedFile(ctx, "backend-lead", archiveID, "notes/postmortem.md"); err != nil {
		t.Fatalf("ReadArchivedFile after inherit should remain valid: %v", err)
	}

	// 8. A new archive succession rotates conversation_id and invalidates the prior incarnation's grant.
	if _, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:     "backend-lead",
		Mode:       SuccessionArchive,
		DecisionBy: "ceo",
	}); err != nil {
		t.Fatalf("second ExecuteSuccession(archive): %v", err)
	}
	if _, err := svc.ReadArchivedFile(ctx, "backend-lead", archiveID, "notes/postmortem.md"); !errors.Is(err, ErrArchiveReadDenied) {
		t.Fatalf("ReadArchivedFile after next conversation rotation err = %v, want ErrArchiveReadDenied", err)
	}

	// 9. Verify SQLite events table recorded grant, allowed reads, and denied reads.
	events, err := st.EventsSinceSeq(ctx, 0)
	if err != nil {
		t.Fatalf("EventsSinceSeq: %v", err)
	}
	var grantedCount, readCount, deniedCount int
	for _, ev := range events {
		switch ev.EventType {
		case "archive.read_granted":
			grantedCount++
		case "archive.read":
			readCount++
		case "archive.read_denied":
			deniedCount++
		}
	}
	if grantedCount != 1 {
		t.Fatalf("archive.read_granted count = %d, want 1", grantedCount)
	}
	// 1 list + 4 file reads = 5 archive.read events.
	if readCount != 5 {
		t.Fatalf("archive.read count = %d, want 5", readCount)
	}
	// 2 before grant + 1 peer + 1 after rotation = 4 archive.read_denied events.
	if deniedCount != 4 {
		t.Fatalf("archive.read_denied count = %d, want 4", deniedCount)
	}
}

func TestSuccession_BlocksPathTraversalAndDirectoryRead(t *testing.T) {
	ctx := context.Background()
	ws, _, svc := setupSuccessionEnv(t)

	seedDeskFile(t, ws, "backend-lead", "references/ok.md", "ok")
	res, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:     "backend-lead",
		Mode:       SuccessionArchive,
		DecisionBy: "ceo",
	})
	if err != nil {
		t.Fatalf("ExecuteSuccession(archive): %v", err)
	}
	if _, err := svc.GrantArchiveRead(ctx, "backend-lead", res.ArchiveID, "audit check"); err != nil {
		t.Fatalf("GrantArchiveRead: %v", err)
	}

	// Reject traversal, rooted, drive-relative, ADS, and NUL paths on ReadArchivedFile.
	for _, badRel := range []string{
		"",
		"../secret.txt",
		"references/../../secret.txt",
		"/etc/passwd",
		`\Windows\win.ini`,
		"C:secret.txt",
		"references/ok.md:ads",
		"references/ok\x00.md",
		"references/",
	} {
		if _, err := svc.ReadArchivedFile(ctx, "backend-lead", res.ArchiveID, badRel); err == nil {
			t.Fatalf("ReadArchivedFile(%q) unexpectedly succeeded", badRel)
		}
	}

	// Reject unsafe seatID / archiveID segments.
	for _, badSeg := range []string{"../other", "a/b", `a\b`, "C:seat", "seat\x00x"} {
		if _, err := svc.ReadArchivedFile(ctx, "backend-lead", badSeg, "references/ok.md"); !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("ReadArchivedFile archiveID=%q err = %v, want ErrUnsafePath", badSeg, err)
		}
		if _, err := svc.GrantArchiveRead(ctx, badSeg, res.ArchiveID, "reason"); !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("GrantArchiveRead seatID=%q err = %v, want ErrUnsafePath", badSeg, err)
		}
	}

	// Reading a directory as a file must fail with ErrUnsafePath.
	if _, err := svc.ReadArchivedFile(ctx, "backend-lead", res.ArchiveID, "references"); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("ReadArchivedFile(directory) err = %v, want ErrUnsafePath", err)
	}
}

func TestSuccession_BlocksSymlinksInDeskAndArchive(t *testing.T) {
	ctx := context.Background()
	ws, _, svc := setupSuccessionEnv(t)

	// Create an outside secret file that symlinks attempt to reach.
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("top secret"), 0o600); err != nil {
		t.Fatalf("WriteFile outside: %v", err)
	}

	seedDeskFile(t, ws, "backend-lead", "references/ok.md", "ok")
	linkPath := filepath.Join(ws, ".office", "desks", "backend-lead", "references", "escape.txt")
	if err := os.Symlink(outside, linkPath); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink creation unavailable on Windows without privileges: %v", err)
		}
		t.Fatalf("os.Symlink: %v", err)
	}

	// All 3 modes must refuse a desk containing a symlink.
	for _, req := range []SuccessionRequest{
		{SeatID: "backend-lead", Mode: SuccessionInherit, DecisionBy: "ceo"},
		{SeatID: "backend-lead", Mode: SuccessionArchive, DecisionBy: "ceo"},
		{SeatID: "backend-lead", Mode: SuccessionSelective, DecisionBy: "ceo", SelectedFolders: []string{"references"}},
	} {
		if _, err := svc.ExecuteSuccession(ctx, req); !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("mode %s with symlink err = %v, want ErrUnsafePath", req.Mode, err)
		}
	}

	// Remove symlink, archive cleanly, then plant a symlink inside the archive and verify Read/List refuse it.
	if err := os.Remove(linkPath); err != nil {
		t.Fatalf("Remove symlink: %v", err)
	}
	res, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:     "backend-lead",
		Mode:       SuccessionArchive,
		DecisionBy: "ceo",
	})
	if err != nil {
		t.Fatalf("ExecuteSuccession(archive): %v", err)
	}
	if _, err := svc.GrantArchiveRead(ctx, "backend-lead", res.ArchiveID, "audit check"); err != nil {
		t.Fatalf("GrantArchiveRead: %v", err)
	}

	// Plant a symlink inside archive and confirm both ReadArchivedFile and ListArchivedFiles reject it.
	archiveLink := filepath.Join(ws, filepath.FromSlash(res.ArchivePath), "leak.txt")
	if err := os.Symlink(outside, archiveLink); err != nil {
		t.Fatalf("os.Symlink in archive: %v", err)
	}
	if _, err := svc.ReadArchivedFile(ctx, "backend-lead", res.ArchiveID, "leak.txt"); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("ReadArchivedFile(symlink) err = %v, want ErrUnsafePath", err)
	}
	if _, err := svc.ListArchivedFiles(ctx, "backend-lead", res.ArchiveID); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("ListArchivedFiles(symlink) err = %v, want ErrUnsafePath", err)
	}
}

func TestSuccession_RollsBackDeskIfStoreRecordFails(t *testing.T) {
	ctx := context.Background()
	ws := t.TempDir()

	st, err := store.Open(ctx, filepath.Join(ws, ".office", "office.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	if _, err := st.UpsertSeat(ctx, store.Seat{
		ID:             "backend-lead",
		Role:           "backend-lead",
		Department:     "backend",
		Kind:           "permanent",
		DeskPath:       ".office/desks/backend-lead",
		ConversationID: "conv-orig-1",
	}, "ceo"); err != nil {
		t.Fatalf("UpsertSeat: %v", err)
	}

	// Pre-occupy succession ID "succ-fixed" so RecordSuccession fails with UNIQUE constraint.
	if _, err := st.RecordSuccession(ctx, store.Succession{
		ID:         "succ-fixed",
		SeatID:     "backend-lead",
		Mode:       "inherit",
		DecisionBy: "ceo",
	}, "ceo"); err != nil {
		t.Fatalf("seed RecordSuccession: %v", err)
	}

	// Always return "fixed" for succession ID (first call) and unique suffixes after.
	idCalls := 0
	svc, err := NewSuccessionService(ws, st,
		WithClock(func() time.Time { return time.Date(2026, 12, 27, 7, 0, 0, 0, time.UTC) }),
		WithIDGenerator(func() string {
			idCalls++
			if idCalls == 1 || idCalls == 4 {
				return "fixed"
			}
			return "tmp" + string(rune('a'+idCalls))
		}),
	)
	if err != nil {
		t.Fatalf("NewSuccessionService: %v", err)
	}

	seedDeskFile(t, ws, "backend-lead", "notes/important.md", "do not lose")
	seedDeskFile(t, ws, "backend-lead", "references/keep.md", "keep me")

	// Archive mode fails on duplicate succession ID and rolls back both desk and seat.
	if _, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:     "backend-lead",
		Mode:       SuccessionArchive,
		DecisionBy: "ceo",
	}); err == nil {
		t.Fatal("expected archive succession to fail on duplicate succession ID")
	}

	gotNotes, err := os.ReadFile(filepath.Join(ws, ".office", "desks", "backend-lead", "notes", "important.md"))
	if err != nil || string(gotNotes) != "do not lose" {
		t.Fatalf("desk not restored after archive rollback: (%q, %v)", string(gotNotes), err)
	}
	seat, err := st.GetSeat(ctx, "backend-lead")
	if err != nil || seat.ConversationID != "conv-orig-1" {
		t.Fatalf("seat not rolled back after archive failure: (%+v, %v)", seat, err)
	}
	archives, err := os.ReadDir(filepath.Join(ws, ".office", "archives", "desks"))
	if err != nil || len(archives) != 0 {
		t.Fatalf("expected zero leftover archives after archive rollback, got %d (%v)", len(archives), err)
	}

	// Selective mode also fails on duplicate succession ID and rolls back cleanly.
	idCalls = 3 // next call (4) returns "fixed" for successionID
	if _, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:          "backend-lead",
		Mode:            SuccessionSelective,
		DecisionBy:      "ceo",
		SelectedFolders: []string{"references"},
	}); err == nil {
		t.Fatal("expected selective succession to fail on duplicate succession ID")
	}

	gotNotes, err = os.ReadFile(filepath.Join(ws, ".office", "desks", "backend-lead", "notes", "important.md"))
	if err != nil || string(gotNotes) != "do not lose" {
		t.Fatalf("desk not restored after selective rollback: (%q, %v)", string(gotNotes), err)
	}
	seat, err = st.GetSeat(ctx, "backend-lead")
	if err != nil || seat.ConversationID != "conv-orig-1" {
		t.Fatalf("seat not rolled back after selective failure: (%+v, %v)", seat, err)
	}
	archives, err = os.ReadDir(filepath.Join(ws, ".office", "archives", "desks"))
	if err != nil || len(archives) != 0 {
		t.Fatalf("expected zero leftover archives after selective rollback, got %d (%v)", len(archives), err)
	}
}

func TestSuccession_RejectsFIFOInArchiveWithoutBlocking(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX FIFO test only runs on Unix")
	}
	ctx := context.Background()
	ws, _, svc := setupSuccessionEnv(t)

	seedDeskFile(t, ws, "backend-lead", "notes/a.md", "hello")
	res, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:     "backend-lead",
		Mode:       SuccessionArchive,
		DecisionBy: "ceo",
	})
	if err != nil {
		t.Fatalf("ExecuteSuccession(archive): %v", err)
	}
	if _, err := svc.GrantArchiveRead(ctx, "backend-lead", res.ArchiveID, "inspect"); err != nil {
		t.Fatalf("GrantArchiveRead: %v", err)
	}

	fifoPath := filepath.Join(ws, filepath.FromSlash(res.ArchivePath), "pipe.fifo")
	if err := mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		_, readErr := svc.ReadArchivedFile(ctx, "backend-lead", res.ArchiveID, "pipe.fifo")
		done <- readErr
	}()

	select {
	case err := <-done:
		if !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("ReadArchivedFile(FIFO) err = %v, want ErrUnsafePath", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ReadArchivedFile blocked on FIFO instead of failing closed before open")
	}
}

func TestSuccession_ConcurrentOperationsRaceFree(t *testing.T) {
	ctx := context.Background()
	ws, st, svc := setupSuccessionEnv(t)

	if _, err := st.UpsertSeat(ctx, store.Seat{
		ID:             "frontend-lead",
		Role:           "frontend-lead",
		Department:     "frontend",
		Kind:           "permanent",
		DeskPath:       ".office/desks/frontend-lead",
		ConversationID: "conv-fe-1",
	}, "ceo"); err != nil {
		t.Fatalf("UpsertSeat(frontend-lead): %v", err)
	}

	seedDeskFile(t, ws, "backend-lead", "notes/spec.md", "backend spec")
	seedDeskFile(t, ws, "frontend-lead", "references/ui.md", "ui spec")
	seedDeskFile(t, ws, "frontend-lead", "scratch/tmp.txt", "temp")

	res, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:     "backend-lead",
		Mode:       SuccessionArchive,
		DecisionBy: "ceo",
	})
	if err != nil {
		t.Fatalf("ExecuteSuccession(archive): %v", err)
	}
	if _, err := svc.GrantArchiveRead(ctx, "backend-lead", res.ArchiveID, "concurrent check"); err != nil {
		t.Fatalf("GrantArchiveRead: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 24)

	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := svc.ReadArchivedFile(ctx, "backend-lead", res.ArchiveID, "notes/spec.md")
			if err != nil {
				errs <- err
				return
			}
			if string(b) != "backend spec" {
				errs <- errors.New("unexpected content")
			}
		}()
	}
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := svc.ListArchivedFiles(ctx, "backend-lead", res.ArchiveID); err != nil {
				errs <- err
			}
		}()
	}
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
				SeatID:          "frontend-lead",
				Mode:            SuccessionSelective,
				DecisionBy:      "ceo",
				SelectedFolders: []string{"references"},
			}); err != nil {
				errs <- err
			}
		}()
	}

	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent operation failed: %v", err)
	}
}

func TestSuccession_RejectsConversationIDReusePreventingGrantRevival(t *testing.T) {
	ctx := context.Background()
	ws, st, svc := setupSuccessionEnv(t)

	seedDeskFile(t, ws, "backend-lead", "notes/secret.md", "confidential")
	seedDeskFile(t, ws, "backend-lead", "references/doc.md", "ref doc")

	// 1. Rotate conv-orig-1 -> conv-A (creates archive1).
	resA, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:            "backend-lead",
		Mode:              SuccessionArchive,
		DecisionBy:        "ceo",
		NewConversationID: "conv-A",
	})
	if err != nil {
		t.Fatalf("ExecuteSuccession(-> conv-A): %v", err)
	}

	// 2. Grant archive read on archive1 under conv-A and verify read succeeds.
	if _, err := svc.GrantArchiveRead(ctx, "backend-lead", resA.ArchiveID, "audit under conv-A"); err != nil {
		t.Fatalf("GrantArchiveRead(conv-A): %v", err)
	}
	got, err := svc.ReadArchivedFile(ctx, "backend-lead", resA.ArchiveID, "notes/secret.md")
	if err != nil || string(got) != "confidential" {
		t.Fatalf("ReadArchivedFile under conv-A = (%q, %v), want confidential", string(got), err)
	}

	// 3. Rotate conv-A -> conv-B; old grant must no longer work.
	seedDeskFile(t, ws, "backend-lead", "references/doc.md", "ref doc b")
	if _, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:            "backend-lead",
		Mode:              SuccessionArchive,
		DecisionBy:        "ceo",
		NewConversationID: "conv-B",
	}); err != nil {
		t.Fatalf("ExecuteSuccession(-> conv-B): %v", err)
	}
	if _, err := svc.ReadArchivedFile(ctx, "backend-lead", resA.ArchiveID, "notes/secret.md"); !errors.Is(err, ErrArchiveReadDenied) {
		t.Fatalf("ReadArchivedFile under conv-B err = %v, want ErrArchiveReadDenied", err)
	}

	// 4. Attempting to rotate back to conv-A (A -> B -> A) in archive mode MUST fail.
	if _, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:            "backend-lead",
		Mode:              SuccessionArchive,
		DecisionBy:        "ceo",
		NewConversationID: "conv-A",
	}); !errors.Is(err, ErrInvalidSuccession) {
		t.Fatalf("ExecuteSuccession(archive back to conv-A) err = %v, want ErrInvalidSuccession", err)
	}

	// 5. Attempting to rotate back to conv-A in selective mode MUST also fail.
	seedDeskFile(t, ws, "backend-lead", "references/doc.md", "ref doc c")
	if _, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:            "backend-lead",
		Mode:              SuccessionSelective,
		DecisionBy:        "ceo",
		SelectedFolders:   []string{"references"},
		NewConversationID: "conv-A",
	}); !errors.Is(err, ErrInvalidSuccession) {
		t.Fatalf("ExecuteSuccession(selective back to conv-A) err = %v, want ErrInvalidSuccession", err)
	}

	// 6. Attempting to reuse the original pre-succession conversation_id MUST also fail.
	if _, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:            "backend-lead",
		Mode:              SuccessionArchive,
		DecisionBy:        "ceo",
		NewConversationID: "conv-orig-1",
	}); !errors.Is(err, ErrInvalidSuccession) {
		t.Fatalf("ExecuteSuccession(reuse conv-orig-1) err = %v, want ErrInvalidSuccession", err)
	}

	// 7. Seat remains on conv-B and old archive1 grant is still denied.
	seat, err := st.GetSeat(ctx, "backend-lead")
	if err != nil || seat.ConversationID != "conv-B" {
		t.Fatalf("seat = (%+v, %v), want ConversationID=conv-B", seat, err)
	}
	if _, err := svc.ReadArchivedFile(ctx, "backend-lead", resA.ArchiveID, "notes/secret.md"); !errors.Is(err, ErrArchiveReadDenied) {
		t.Fatalf("ReadArchivedFile after rejected reuse err = %v, want ErrArchiveReadDenied", err)
	}
}

func TestSuccession_RejectsWindowsAliasesReservedNamesAndInvalidChars(t *testing.T) {
	ctx := context.Background()
	ws, _, svc := setupSuccessionEnv(t)

	seedDeskFile(t, ws, "backend-lead", "references/console.md", "ok console")
	seedDeskFile(t, ws, "backend-lead", "references/my notes.md", "ok space")
	seedDeskFile(t, ws, "backend-lead", "references/.hidden", "ok dotfile")
	seedDeskFile(t, ws, "backend-lead", "references/go/style.md", "go style")
	seedDeskFile(t, ws, "backend-lead", "scratch/tmp.txt", "scratch")

	// 1. Unsafe seat_id / archive_id segments must fail with ErrUnsafePath.
	badSegments := []string{
		"backend-lead.",
		"backend-lead..",
		"CON",
		"con",
		"PRN",
		"AUX",
		"NUL",
		"NUL.txt",
		"COM1",
		"com9.log",
		"LPT1",
		"lpt9.tar.gz",
		"CON .txt",
		"seat<1",
		"seat>1",
		`seat"1`,
		"seat|1",
		"seat?1",
		"seat*1",
		"seat\x091",
		"seat\x0a1",
	}
	for _, seg := range badSegments {
		if _, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
			SeatID:     seg,
			Mode:       SuccessionArchive,
			DecisionBy: "ceo",
		}); !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("ExecuteSuccession seatID=%q err = %v, want ErrUnsafePath", seg, err)
		}
		if _, err := svc.GrantArchiveRead(ctx, seg, "backend-lead-20261227T061500Z", "reason"); !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("GrantArchiveRead seatID=%q err = %v, want ErrUnsafePath", seg, err)
		}
		if _, err := svc.GrantArchiveRead(ctx, "backend-lead", seg, "reason"); !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("GrantArchiveRead archiveID=%q err = %v, want ErrUnsafePath", seg, err)
		}
	}

	// 2. Unsafe selective folder paths (trailing dot/space, reserved device names, invalid Windows chars)
	// must fail with ErrUnsafePath before touching the desk.
	badRelPaths := []string{
		"references.",
		"references./go",
		"references/go.",
		"references /go",
		"references /",
		"references/go ",
		"CON",
		"references/NUL",
		"references/com1.txt",
		"LPT9/style.md",
		"prn.md",
		"references/CON .txt",
		"references/a<b.md",
		"references/a>b.md",
		`references/a"b.md`,
		"references/a|b.md",
		"references/a?b.md",
		"references/a*b.md",
		"references/a\x09b.md",
	}
	for _, badPath := range badRelPaths {
		_, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
			SeatID:          "backend-lead",
			Mode:            SuccessionSelective,
			DecisionBy:      "ceo",
			SelectedFolders: []string{badPath},
		})
		if !errors.Is(err, ErrUnsafePath) && !errors.Is(err, ErrInvalidSuccession) {
			t.Fatalf("ExecuteSuccession(selective %q) err = %v, want ErrUnsafePath or ErrInvalidSuccession", badPath, err)
		}
		// Specifically ensure trailing-dot, internal trailing-space, reserved names, and invalid chars hit ErrUnsafePath.
		if strings.TrimSpace(badPath) == badPath && !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("ExecuteSuccession(selective %q) err = %v, want ErrUnsafePath", badPath, err)
		}
	}

	// 3. Valid look-alike names (console.md, internal spaces, leading dotfile) still succeed.
	res, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:          "backend-lead",
		Mode:            SuccessionSelective,
		DecisionBy:      "ceo",
		SelectedFolders: []string{"references/go"},
	})
	if err != nil {
		t.Fatalf("ExecuteSuccession(selective valid): %v", err)
	}
	if _, err := svc.GrantArchiveRead(ctx, "backend-lead", res.ArchiveID, "check safe and unsafe reads"); err != nil {
		t.Fatalf("GrantArchiveRead: %v", err)
	}

	for _, okRel := range []string{"references/console.md", "references/my notes.md", "references/.hidden"} {
		if _, err := svc.ReadArchivedFile(ctx, "backend-lead", res.ArchiveID, okRel); err != nil {
			t.Fatalf("ReadArchivedFile(%q) failed unexpectedly: %v", okRel, err)
		}
	}
	for _, badPath := range badRelPaths {
		if _, err := svc.ReadArchivedFile(ctx, "backend-lead", res.ArchiveID, badPath); err == nil {
			t.Fatalf("ReadArchivedFile(%q) unexpectedly succeeded", badPath)
		}
	}
}

func TestSuccession_RollbackRestoresPredecessorMetadataAfterPartialWrite(t *testing.T) {
	ws, _, svc := setupSuccessionEnv(t)

	const originalMeta = "{\"predecessor\":\"intact-original-payload\"}\n"
	const truncatedMeta = "{\"predec"
	const preservedName = "chat_metadata.predecessor.json"

	deskAbs := filepath.Join(ws, ".office", "desks", "backend-lead")
	archiveAbs := filepath.Join(ws, ".office", "archives", "desks", "backend-lead-partial")
	stagingDeskAbs := filepath.Join(ws, ".office", "desks", ".staging-partial")

	if err := os.MkdirAll(archiveAbs, 0o755); err != nil {
		t.Fatalf("MkdirAll(archiveAbs): %v", err)
	}
	if err := os.MkdirAll(stagingDeskAbs, 0o755); err != nil {
		t.Fatalf("MkdirAll(stagingDeskAbs): %v", err)
	}
	if err := os.WriteFile(filepath.Join(archiveAbs, preservedName), []byte(originalMeta), 0o644); err != nil {
		t.Fatalf("WriteFile(preserved): %v", err)
	}
	if err := os.WriteFile(filepath.Join(archiveAbs, chatMetadataFilename), []byte(truncatedMeta), 0o644); err != nil {
		t.Fatalf("WriteFile(truncated): %v", err)
	}

	// Simulate rollback after writeArchiveChatMetadataInRoot returned (preservedName, false, err)
	// following a partial/failed write to chat_metadata.json.
	if err := svc.rollbackArchiveMove("backend-lead", deskAbs, archiveAbs, stagingDeskAbs, true, preservedName, false); err != nil {
		t.Fatalf("rollbackArchiveMove: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(deskAbs, chatMetadataFilename))
	if err != nil {
		t.Fatalf("ReadFile(restored chat_metadata.json): %v", err)
	}
	if string(got) != originalMeta {
		t.Fatalf("restored chat_metadata.json = %q, want intact predecessor %q", string(got), originalMeta)
	}
	if _, err := os.Lstat(filepath.Join(deskAbs, preservedName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preserved backup %s should not remain after rollback, err = %v", preservedName, err)
	}
	if _, err := os.Lstat(archiveAbs); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archive dir should not remain after rollback, err = %v", err)
	}
	if _, err := os.Lstat(stagingDeskAbs); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging desk dir should not remain after rollback, err = %v", err)
	}
}

func TestSuccession_SelectiveDetachesDeskBeforePartitioning(t *testing.T) {
	ctx := context.Background()
	ws, _, svc := setupSuccessionEnv(t)

	seedDeskFile(t, ws, "backend-lead", "keep/a.md", "keep me")
	seedDeskFile(t, ws, "backend-lead", "old/b.md", "archive me")

	deskAbs := filepath.Join(ws, ".office", "desks", "backend-lead")

	// A validation failure after detaching must restore the desk with no leftover temp dir.
	if _, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:          "backend-lead",
		Mode:            SuccessionSelective,
		DecisionBy:      "ceo",
		SelectedFolders: []string{"does-not-exist"},
	}); !errors.Is(err, ErrInvalidSuccession) {
		t.Fatalf("missing selected folder err = %v, want ErrInvalidSuccession", err)
	}
	if b, err := os.ReadFile(filepath.Join(deskAbs, "old", "b.md")); err != nil || string(b) != "archive me" {
		t.Fatalf("desk not restored after failed validation: (%q, %v)", string(b), err)
	}

	var lateWriteErr error
	hookRan := false
	svc.beforeSelectivePublish = func() {
		hookRan = true
		lateWriteErr = os.WriteFile(filepath.Join(deskAbs, "late.md"), []byte("must not silently vanish"), 0o644)
	}

	res, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:          "backend-lead",
		Mode:            SuccessionSelective,
		DecisionBy:      "ceo",
		SelectedFolders: []string{"keep"},
		HandoverNote:    "detach before partition",
	})
	if err != nil {
		t.Fatalf("ExecuteSuccession(selective): %v", err)
	}
	if !hookRan {
		t.Fatal("beforeSelectivePublish hook did not run")
	}
	if !errors.Is(lateWriteErr, os.ErrNotExist) {
		t.Fatalf("late write to detached deskAbs returned %v, want os.ErrNotExist (no silent loss)", lateWriteErr)
	}

	if b, err := os.ReadFile(filepath.Join(deskAbs, "keep", "a.md")); err != nil || string(b) != "keep me" {
		t.Fatalf("retained keep/a.md = (%q, %v)", string(b), err)
	}
	archiveAbs := filepath.Join(ws, filepath.FromSlash(res.ArchivePath))
	if b, err := os.ReadFile(filepath.Join(archiveAbs, "old", "b.md")); err != nil || string(b) != "archive me" {
		t.Fatalf("archived old/b.md = (%q, %v)", string(b), err)
	}

	desksEntries, err := os.ReadDir(filepath.Join(ws, ".office", "desks"))
	if err != nil {
		t.Fatalf("ReadDir(desks): %v", err)
	}
	for _, entry := range desksEntries {
		if strings.HasPrefix(entry.Name(), ".tmp-") {
			t.Fatalf("unexpected leftover temp entry in desks dir: %s", entry.Name())
		}
	}
}

func TestSuccession_InheritHandoverAtomicWritePreservesContentAndMode(t *testing.T) {
	ctx := context.Background()
	ws, _, svc := setupSuccessionEnv(t)

	const origContent = "# Original Handover\n\nDo not truncate me.\n"
	handoverPath := filepath.Join(ws, ".office", "desks", "backend-lead", handoverFilename)
	if err := os.MkdirAll(filepath.Dir(handoverPath), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(handoverPath, []byte(origContent), 0o600); err != nil {
		t.Fatalf("WriteFile(HANDOVER.md): %v", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(handoverPath, 0o600); err != nil {
			t.Fatalf("Chmod: %v", err)
		}
	}

	// Simulate an atomic write failure (e.g. disk full / I/O error).
	injectedErr := errors.New("simulated disk full")
	var capturedPerm os.FileMode
	svc.writeAtomic = func(_ *os.Root, _ string, _ []byte, perm os.FileMode) error {
		capturedPerm = perm
		return injectedErr
	}

	_, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:       "backend-lead",
		Mode:         SuccessionInherit,
		DecisionBy:   "ceo",
		HandoverNote: "this update must fail without damaging HANDOVER.md",
	})
	if !errors.Is(err, injectedErr) {
		t.Fatalf("ExecuteSuccession(inherit) err = %v, want %v", err, injectedErr)
	}
	if got, readErr := os.ReadFile(handoverPath); readErr != nil || string(got) != origContent {
		t.Fatalf("HANDOVER.md after failed write = (%q, %v), want intact %q", string(got), readErr, origContent)
	}
	if runtime.GOOS != "windows" && capturedPerm != 0o600 {
		t.Fatalf("writeAtomic perm = %o, want 600", capturedPerm)
	}

	// Clear hook and verify normal append uses atomic replacement and preserves mode.
	svc.writeAtomic = nil
	if _, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:       "backend-lead",
		Mode:         SuccessionInherit,
		DecisionBy:   "ceo",
		HandoverNote: "appended safely",
	}); err != nil {
		t.Fatalf("ExecuteSuccession(inherit append): %v", err)
	}
	updated, err := os.ReadFile(handoverPath)
	if err != nil {
		t.Fatalf("ReadFile(updated HANDOVER.md): %v", err)
	}
	if !strings.HasPrefix(string(updated), origContent) || !strings.Contains(string(updated), "appended safely") {
		t.Fatalf("updated HANDOVER.md missing original or appended text: %q", string(updated))
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(handoverPath)
		if err != nil {
			t.Fatalf("Stat(HANDOVER.md): %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("updated HANDOVER.md mode = %o, want 600", info.Mode().Perm())
		}
	}

	// Verify rollbackHandover also uses atomic replacement and preserves mode.
	var rollbackUsedAtomic bool
	var rollbackPerm os.FileMode
	svc.writeAtomic = func(root *os.Root, name string, data []byte, perm os.FileMode) error {
		rollbackUsedAtomic = true
		rollbackPerm = perm
		return writeFileAtomicInRoot(root, name, data, perm)
	}
	if err := svc.rollbackHandover("backend-lead", []byte(origContent), 0o600, true); err != nil {
		t.Fatalf("rollbackHandover: %v", err)
	}
	if !rollbackUsedAtomic {
		t.Fatal("rollbackHandover did not use atomic writer")
	}
	if runtime.GOOS != "windows" && rollbackPerm != 0o600 {
		t.Fatalf("rollbackHandover perm = %o, want 600", rollbackPerm)
	}
	if got, err := os.ReadFile(handoverPath); err != nil || string(got) != origContent {
		t.Fatalf("HANDOVER.md after rollback = (%q, %v), want %q", string(got), err, origContent)
	}
}

func TestSuccession_RejectsConInConOutReservedNames(t *testing.T) {
	for _, bad := range []string{"CONIN$", "CONOUT$", "conin$.txt", "conout$.md"} {
		if err := validateSegment("seat_id", bad); !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("validateSegment(%q) = %v, want ErrUnsafePath", bad, err)
		}
		if _, err := normalizeRelativePath("references/"+bad, false); !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("normalizeRelativePath(%q) = %v, want ErrUnsafePath", bad, err)
		}
	}
}

func findPreservedConflictDir(t *testing.T, desksDir, seatID, errStr string) string {
	t.Helper()
	entries, err := os.ReadDir(desksDir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", desksDir, err)
	}
	prefix := ".conflict-" + seatID + "-"
	var matches []string
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), prefix) {
			matches = append(matches, filepath.Join(desksDir, entry.Name()))
		}
	}
	if len(matches) != 1 {
		t.Fatalf("found %d conflict dirs with prefix %q in %s (want 1); err was: %v", len(matches), prefix, desksDir, errStr)
	}
	if !strings.Contains(errStr, matches[0]) {
		t.Fatalf("error %q did not report preserved conflict path %q", errStr, matches[0])
	}
	return matches[0]
}

func TestSuccession_SelectiveParentCreatingLateWritePreservesBothDesks(t *testing.T) {
	ctx := context.Background()
	ws, _, svc := setupSuccessionEnv(t)

	seedDeskFile(t, ws, "backend-lead", "keep/a.md", "keep me")
	seedDeskFile(t, ws, "backend-lead", "old/b.md", "archive me")

	deskAbs := filepath.Join(ws, ".office", "desks", "backend-lead")
	svc.beforeSelectivePublish = func() {
		// Simulate a parent-creating writer (like KiroClient.WriteTextFile + PathAuthorizer.OpenRootFor)
		// recreating deskAbs while it is detached during selective partitioning.
		if err := os.MkdirAll(filepath.Join(deskAbs, "notes"), 0o755); err != nil {
			t.Errorf("MkdirAll recreated desk: %v", err)
			return
		}
		if err := os.WriteFile(filepath.Join(deskAbs, "notes", "late.md"), []byte("late write survives"), 0o644); err != nil {
			t.Errorf("WriteFile late.md: %v", err)
		}
	}

	_, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:          "backend-lead",
		Mode:            SuccessionSelective,
		DecisionBy:      "ceo",
		SelectedFolders: []string{"keep"},
	})
	if err == nil {
		t.Fatal("expected error when parent-creating writer recreated deskAbs while detached")
	}

	// Original desk must be restored intact at deskAbs (never stranded in .tmp-backup-*).
	if b, readErr := os.ReadFile(filepath.Join(deskAbs, "keep", "a.md")); readErr != nil || string(b) != "keep me" {
		t.Fatalf("original keep/a.md not restored at deskAbs: (%q, %v)", string(b), readErr)
	}
	if b, readErr := os.ReadFile(filepath.Join(deskAbs, "old", "b.md")); readErr != nil || string(b) != "archive me" {
		t.Fatalf("original old/b.md not restored at deskAbs: (%q, %v)", string(b), readErr)
	}

	// The conflicting late write must be preserved and named in the returned error.
	conflictPath := findPreservedConflictDir(t, filepath.Join(ws, ".office", "desks"), "backend-lead", err.Error())
	if b, readErr := os.ReadFile(filepath.Join(conflictPath, "notes", "late.md")); readErr != nil || string(b) != "late write survives" {
		t.Fatalf("late write not preserved at %q: (%q, %v)", conflictPath, string(b), readErr)
	}

	// No hidden .tmp-backup-* or .tmp-desk-* may remain.
	desksEntries, readErr := os.ReadDir(filepath.Join(ws, ".office", "desks"))
	if readErr != nil {
		t.Fatalf("ReadDir(desks): %v", readErr)
	}
	for _, entry := range desksEntries {
		if strings.HasPrefix(entry.Name(), ".tmp-") {
			t.Fatalf("unexpected leftover temp entry in desks dir: %s", entry.Name())
		}
	}
}

func TestSuccession_ArchiveParentCreatingLateWritePreservesBothDesks(t *testing.T) {
	ctx := context.Background()
	ws, _, svc := setupSuccessionEnv(t)

	seedDeskFile(t, ws, "backend-lead", "old/b.md", "archive original")

	deskAbs := filepath.Join(ws, ".office", "desks", "backend-lead")
	svc.beforeArchiveActivate = func() {
		if err := os.MkdirAll(filepath.Join(deskAbs, "notes"), 0o755); err != nil {
			t.Errorf("MkdirAll recreated desk: %v", err)
			return
		}
		if err := os.WriteFile(filepath.Join(deskAbs, "notes", "late.md"), []byte("late archive write"), 0o644); err != nil {
			t.Errorf("WriteFile late.md: %v", err)
		}
	}

	_, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:     "backend-lead",
		Mode:       SuccessionArchive,
		DecisionBy: "ceo",
	})
	if err == nil {
		t.Fatal("expected error when parent-creating writer recreated deskAbs during archive succession")
	}

	if b, readErr := os.ReadFile(filepath.Join(deskAbs, "old", "b.md")); readErr != nil || string(b) != "archive original" {
		t.Fatalf("original old/b.md not restored at deskAbs: (%q, %v)", string(b), readErr)
	}

	conflictPath := findPreservedConflictDir(t, filepath.Join(ws, ".office", "desks"), "backend-lead", err.Error())
	if b, readErr := os.ReadFile(filepath.Join(conflictPath, "notes", "late.md")); readErr != nil || string(b) != "late archive write" {
		t.Fatalf("late write not preserved at %q: (%q, %v)", conflictPath, string(b), readErr)
	}
}

func TestSuccession_SelectiveInFlightRootWriterPreserved(t *testing.T) {
	ctx := context.Background()
	ws, _, svc := setupSuccessionEnv(t)

	seedDeskFile(t, ws, "backend-lead", "keep/a.md", "v1")
	seedDeskFile(t, ws, "backend-lead", "old/b.md", "archive me")

	deskAbs := filepath.Join(ws, ".office", "desks", "backend-lead")
	inflightRoot, err := os.OpenRoot(deskAbs)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer inflightRoot.Close()

	// Simulate an in-flight writer that opened its os.Root before the detach
	// rename; its write follows the inode into backupDeskAbs after partitioning.
	svc.beforeSelectivePublish = func() {
		if f, openErr := inflightRoot.OpenFile("inflight.md", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644); openErr != nil {
			t.Errorf("inflightRoot create inflight.md: %v", openErr)
		} else {
			_, _ = f.Write([]byte("do not drop me"))
			_ = f.Close()
		}
		if f, openErr := inflightRoot.OpenFile("keep/a.md", os.O_WRONLY|os.O_TRUNC, 0o644); openErr != nil {
			t.Errorf("inflightRoot overwrite keep/a.md: %v", openErr)
		} else {
			_, _ = f.Write([]byte("v2"))
			_ = f.Close()
		}
	}

	_, err = svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:          "backend-lead",
		Mode:            SuccessionSelective,
		DecisionBy:      "ceo",
		SelectedFolders: []string{"keep"},
	})
	if err == nil {
		t.Fatal("expected rollback error when in-flight os.Root mutated detached desk")
	}

	// Both the newly created file and the overwritten file must survive at deskAbs.
	if b, readErr := os.ReadFile(filepath.Join(deskAbs, "inflight.md")); readErr != nil || string(b) != "do not drop me" {
		t.Fatalf("inflight.md lost: (%q, %v)", string(b), readErr)
	}
	if b, readErr := os.ReadFile(filepath.Join(deskAbs, "keep", "a.md")); readErr != nil || string(b) != "v2" {
		t.Fatalf("updated keep/a.md lost: (%q, %v)", string(b), readErr)
	}

	// No leftover .tmp-backup-* or uncommitted archive directories.
	desksEntries, readErr := os.ReadDir(filepath.Join(ws, ".office", "desks"))
	if readErr != nil {
		t.Fatalf("ReadDir(desks): %v", readErr)
	}
	for _, entry := range desksEntries {
		if strings.HasPrefix(entry.Name(), ".tmp-") {
			t.Fatalf("unexpected leftover temp entry in desks dir: %s", entry.Name())
		}
	}
}

func TestSuccession_SelectiveRollbackPreservesLateWriteInNewDesk(t *testing.T) {
	ctx := context.Background()
	ws, st, svc := setupSuccessionEnv(t)

	seedDeskFile(t, ws, "backend-lead", "keep/a.md", "keep me")
	seedDeskFile(t, ws, "backend-lead", "old/b.md", "archive me")

	deskAbs := filepath.Join(ws, ".office", "desks", "backend-lead")
	// Simulate a late write landing in the newly activated desk just before
	// store.UpsertSeat fails (closed store).
	svc.beforeSelectiveCommit = func() {
		if err := os.WriteFile(filepath.Join(deskAbs, "new-desk-late.md"), []byte("keep during rollback"), 0o644); err != nil {
			t.Errorf("WriteFile new-desk-late.md: %v", err)
		}
		_ = st.Close()
	}

	_, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:          "backend-lead",
		Mode:            SuccessionSelective,
		DecisionBy:      "ceo",
		SelectedFolders: []string{"keep"},
	})
	if err == nil {
		t.Fatal("expected error when store closed before commit")
	}

	// Original desk restored at deskAbs.
	if b, readErr := os.ReadFile(filepath.Join(deskAbs, "old", "b.md")); readErr != nil || string(b) != "archive me" {
		t.Fatalf("original old/b.md not restored at deskAbs: (%q, %v)", string(b), readErr)
	}

	// Late write to the activated desk must be preserved instead of deleted by RemoveAll.
	conflictPath := findPreservedConflictDir(t, filepath.Join(ws, ".office", "desks"), "backend-lead", err.Error())
	if b, readErr := os.ReadFile(filepath.Join(conflictPath, "new-desk-late.md")); readErr != nil || string(b) != "keep during rollback" {
		t.Fatalf("new-desk-late.md not preserved at %q: (%q, %v)", conflictPath, string(b), readErr)
	}
}

func TestSuccession_WriteFileAtomicPreservesPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits not enforced on Windows")
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer root.Close()

	if err := writeFileAtomicInRoot(root, "mode.md", []byte("hello"), 0o660); err != nil {
		t.Fatalf("writeFileAtomicInRoot: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, "mode.md"))
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o660 {
		t.Fatalf("mode = %o, want 660", got)
	}
}

func TestSuccession_RollbackSeatFailureSurfaced(t *testing.T) {
	modes := []struct {
		name            string
		mode            SuccessionMode
		selectedFolders []string
	}{
		{name: "inherit", mode: SuccessionInherit},
		{name: "archive", mode: SuccessionArchive},
		{name: "selective", mode: SuccessionSelective, selectedFolders: []string{"keep"}},
	}

	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			ws, st, svc := setupSuccessionEnv(t)
			seedDeskFile(t, ws, "backend-lead", "keep/a.md", "keep me")
			seedDeskFile(t, ws, "backend-lead", "old/b.md", "archive me")

			recordErr := errors.New("injected record succession failure")
			rollbackErr := errors.New("injected rollback seat failure")
			upsertCalls := 0
			svc.upsertSeat = func(ctx context.Context, seat store.Seat, actor string) (store.Event, error) {
				upsertCalls++
				if upsertCalls == 2 {
					return store.Event{}, rollbackErr
				}
				return st.UpsertSeat(ctx, seat, actor)
			}
			svc.recordSuccession = func(ctx context.Context, succession store.Succession, actor string) (store.Event, error) {
				return store.Event{}, recordErr
			}

			_, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
				SeatID:          "backend-lead",
				Mode:            tc.mode,
				DecisionBy:      "ceo",
				SelectedFolders: tc.selectedFolders,
				HandoverNote:    "test note",
			})
			if !errors.Is(err, recordErr) {
				t.Fatalf("err = %v, want recordErr", err)
			}
			if !errors.Is(err, rollbackErr) {
				t.Fatalf("err = %v, want rollbackErr joined when rollbackSeat fails", err)
			}
		})
	}
}

func TestSuccession_RollbackHandoverFailureSurfaced(t *testing.T) {
	ctx := context.Background()
	ws, _, svc := setupSuccessionEnv(t)
	seedDeskFile(t, ws, "backend-lead", "HANDOVER.md", "# existing handover\n")

	upsertErr := errors.New("injected upsert failure")
	handoverRollbackErr := errors.New("injected handover rollback failure")
	svc.upsertSeat = func(ctx context.Context, seat store.Seat, actor string) (store.Event, error) {
		return store.Event{}, upsertErr
	}
	writeCalls := 0
	svc.writeAtomic = func(root *os.Root, name string, data []byte, perm os.FileMode) error {
		writeCalls++
		if writeCalls == 2 {
			return handoverRollbackErr
		}
		return writeFileAtomicInRoot(root, name, data, perm)
	}

	_, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:       "backend-lead",
		Mode:         SuccessionInherit,
		DecisionBy:   "ceo",
		HandoverNote: "note that triggers handover write",
	})
	if !errors.Is(err, upsertErr) {
		t.Fatalf("err = %v, want upsertErr", err)
	}
	if !errors.Is(err, handoverRollbackErr) {
		t.Fatalf("err = %v, want handoverRollbackErr joined when rollbackHandover fails", err)
	}
}

func TestSuccession_SelectiveBackupDeleteFailureSurfaced(t *testing.T) {
	ctx := context.Background()
	ws, _, svc := setupSuccessionEnv(t)
	seedDeskFile(t, ws, "backend-lead", "keep/a.md", "keep me")
	seedDeskFile(t, ws, "backend-lead", "old/b.md", "archive me")

	rmErr := errors.New("injected backup remove failure")
	var failedPath string
	svc.removeAll = func(path string) error {
		if strings.Contains(filepath.Base(path), ".tmp-backup-") {
			failedPath = path
			return rmErr
		}
		return os.RemoveAll(path)
	}

	res, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:          "backend-lead",
		Mode:            SuccessionSelective,
		DecisionBy:      "ceo",
		SelectedFolders: []string{"keep"},
	})
	if res.SuccessionID == "" {
		t.Fatalf("expected committed SuccessionResult even when backup delete failed, got %+v", res)
	}
	if !errors.Is(err, rmErr) {
		t.Fatalf("err = %v, want rmErr when backup desk deletion fails", err)
	}
	if failedPath == "" || !strings.Contains(err.Error(), failedPath) {
		t.Fatalf("err = %v, want leftover backup path %q named in error", err, failedPath)
	}
}

func TestSuccession_RollbackDeleteFailureSurfaced(t *testing.T) {
	ctx := context.Background()
	ws, _, svc := setupSuccessionEnv(t)
	seedDeskFile(t, ws, "backend-lead", "keep/a.md", "keep me")
	seedDeskFile(t, ws, "backend-lead", "old/b.md", "archive me")

	upsertErr := errors.New("injected upsert failure")
	rmErr := errors.New("injected rollback remove failure")
	var failedPath string
	svc.upsertSeat = func(ctx context.Context, seat store.Seat, actor string) (store.Event, error) {
		return store.Event{}, upsertErr
	}
	svc.removeAll = func(path string) error {
		if strings.Contains(filepath.Base(path), ".tmp-rollback-") {
			failedPath = path
			return rmErr
		}
		return os.RemoveAll(path)
	}

	_, err := svc.ExecuteSuccession(ctx, SuccessionRequest{
		SeatID:          "backend-lead",
		Mode:            SuccessionSelective,
		DecisionBy:      "ceo",
		SelectedFolders: []string{"keep"},
	})
	if !errors.Is(err, upsertErr) {
		t.Fatalf("err = %v, want upsertErr", err)
	}
	if !errors.Is(err, rmErr) {
		t.Fatalf("err = %v, want rmErr when rollback temp dir deletion fails", err)
	}
	if failedPath == "" || !strings.Contains(err.Error(), failedPath) {
		t.Fatalf("err = %v, want leftover rollback path %q named in error", err, failedPath)
	}
}
