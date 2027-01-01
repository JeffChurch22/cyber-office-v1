package office

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jbrinkman/kairon/internal/store"
	"github.com/jbrinkman/kairon/internal/territory"
)

const (
	ceoActor             = "ceo"
	deskRelPrefix        = ".office/desks"
	archiveDeskRelPrefix = ".office/archives/desks"
	handoverFilename     = "HANDOVER.md"
	chatMetadataFilename = "chat_metadata.json"
	archiveTimeLayout    = "20060102T150405Z"

	// EventArchiveReadGranted is appended to SQLite events when CEO grants archive read access.
	EventArchiveReadGranted = "archive.read_granted"
	// EventArchiveRead is appended to SQLite events for every authorized archive read or listing.
	EventArchiveRead = "archive.read"
	// EventArchiveReadDenied is appended to SQLite events when an ungranted archive read is blocked.
	EventArchiveReadDenied = "archive.read_denied"
)

var (
	// ErrCEOApprovalRequired is returned when a non-CEO actor attempts succession.
	ErrCEOApprovalRequired = errors.New("office: succession requires ceo approval")
	// ErrArchiveReadDenied is returned when a seat tries to read an archive without a logged grant.
	ErrArchiveReadDenied = errors.New("office: archive read permission denied")
	// ErrInvalidSuccession is returned when a succession or grant request has invalid fields.
	ErrInvalidSuccession = errors.New("office: invalid succession request")
	// ErrArchiveNotFound is returned when a referenced desk archive does not exist.
	ErrArchiveNotFound = errors.New("office: archive not found")
	// ErrUnsafePath is returned when a path or filesystem entry violates workspace confinement.
	ErrUnsafePath = errors.New("office: unsafe path")
)

// SuccessionMode controls how a predecessor agent's desk and conversation are handled.
type SuccessionMode string

const (
	SuccessionInherit   SuccessionMode = "inherit"
	SuccessionArchive   SuccessionMode = "archive"
	SuccessionSelective SuccessionMode = "selective"
)

// SuccessionRequest describes a CEO-approved permanent seat replacement.
type SuccessionRequest struct {
	SeatID            string
	Mode              SuccessionMode
	DecisionBy        string
	SelectedFolders   []string
	HandoverNote      string
	NewConversationID string
	NewModel          string
}

// SuccessionResult reports the persisted outcome of ExecuteSuccession.
type SuccessionResult struct {
	SuccessionID      string         `json:"succession_id"`
	SeatID            string         `json:"seat_id"`
	Mode              SuccessionMode `json:"mode"`
	DecisionBy        string         `json:"decision_by"`
	OldConversationID string         `json:"old_conversation_id"`
	NewConversationID string         `json:"new_conversation_id"`
	DeskPath          string         `json:"desk_path"`
	ArchiveID         string         `json:"archive_id,omitempty"`
	ArchivePath       string         `json:"archive_path,omitempty"`
	SelectedFolders   []string       `json:"selected_folders,omitempty"`
	HandoverNote      string         `json:"handover_note,omitempty"`
	CreatedAt         time.Time      `json:"created_at"`
	EventSeq          int64          `json:"event_seq"`
}

// SuccessionOption configures optional dependencies on SuccessionService.
type SuccessionOption func(*SuccessionService)

// WithClock overrides the service clock (used for deterministic tests).
func WithClock(now func() time.Time) SuccessionOption {
	return func(s *SuccessionService) {
		if now != nil {
			s.now = now
		}
	}
}

// WithIDGenerator overrides unique ID generation (used for deterministic tests).
func WithIDGenerator(gen func() string) SuccessionOption {
	return func(s *SuccessionService) {
		if gen != nil {
			s.newID = gen
		}
	}
}

type archiveGrantKey struct {
	seatID         string
	archiveID      string
	conversationID string
}

// SuccessionService executes permanent agent succession modes and audits archive reads.
type SuccessionService struct {
	workspaceRoot string
	store         *store.Store
	now           func() time.Time
	newID         func() string

	execMu       sync.Mutex
	grantMu      sync.Mutex
	lastGrantSeq int64
	grants       map[archiveGrantKey]ArchiveReadGrant

	// Optional test hooks (nil in production).
	beforeArchiveActivate  func()
	beforeSelectivePublish func()
	beforeSelectiveCommit  func()
	writeAtomic            func(root *os.Root, name string, data []byte, perm os.FileMode) error
	removeAll              func(path string) error
	upsertSeat             func(ctx context.Context, seat store.Seat, actor string) (store.Event, error)
	recordSuccession       func(ctx context.Context, succession store.Succession, actor string) (store.Event, error)
}

// NewSuccessionService creates a validated SuccessionService rooted at workspaceRoot.
func NewSuccessionService(workspaceRoot string, st *store.Store, opts ...SuccessionOption) (*SuccessionService, error) {
	if strings.TrimSpace(workspaceRoot) == "" {
		return nil, fmt.Errorf("%w: workspace root is required", ErrInvalidSuccession)
	}
	if st == nil {
		return nil, fmt.Errorf("%w: store is required", ErrInvalidSuccession)
	}

	absRoot, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve workspace root: %v", ErrInvalidSuccession, err)
	}
	resolvedRoot, err := territory.ResolveRealPath(absRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid workspace root %q: %v", ErrUnsafePath, workspaceRoot, err)
	}
	info, err := os.Lstat(resolvedRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: stat workspace root %q: %v", ErrInvalidSuccession, workspaceRoot, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 || !info.IsDir() {
		return nil, fmt.Errorf("%w: workspace root %q is not a real directory", ErrUnsafePath, workspaceRoot)
	}

	s := &SuccessionService{
		workspaceRoot: resolvedRoot,
		store:         st,
		now:           func() time.Time { return time.Now().UTC() },
		newID:         defaultRandomID,
		grants:        make(map[archiveGrantKey]ArchiveReadGrant),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// ArchiveReadGrant records CEO permission for a seat to read a specific archived desk.
type ArchiveReadGrant struct {
	GrantID        string    `json:"grant_id"`
	SeatID         string    `json:"seat_id"`
	ArchiveID      string    `json:"archive_id"`
	ConversationID string    `json:"conversation_id,omitempty"`
	Reason         string    `json:"reason"`
	GrantedBy      string    `json:"granted_by"`
	GrantedAt      time.Time `json:"granted_at"`
	EventSeq       int64     `json:"event_seq,omitempty"`
}

// ArchiveReadEvent is the JSON payload recorded on archive.read and archive.read_denied events.
type ArchiveReadEvent struct {
	SeatID         string    `json:"seat_id"`
	ArchiveID      string    `json:"archive_id"`
	ConversationID string    `json:"conversation_id,omitempty"`
	Action         string    `json:"action"` // "read" or "list"
	Path           string    `json:"path"`
	Bytes          int       `json:"bytes,omitempty"`
	Reason         string    `json:"reason,omitempty"`
	ReadAt         time.Time `json:"read_at"`
}

// GrantArchiveRead grants seatID read access to archiveID for a logged reason.
// The grant is persisted as an immutable archive.read_granted event in SQLite
// and scoped to seatID's current conversation_id so future succession rotations
// require a fresh permission grant.
func (s *SuccessionService) GrantArchiveRead(ctx context.Context, seatID, archiveID, reason string) (ArchiveReadGrant, error) {
	if s == nil {
		return ArchiveReadGrant{}, fmt.Errorf("%w: succession service is nil", ErrInvalidSuccession)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ArchiveReadGrant{}, err
	}
	if err := validateSegment("seat_id", seatID); err != nil {
		return ArchiveReadGrant{}, err
	}
	if err := validateSegment("archive_id", archiveID); err != nil {
		return ArchiveReadGrant{}, err
	}
	trimmedReason := strings.TrimSpace(reason)
	if trimmedReason == "" {
		return ArchiveReadGrant{}, fmt.Errorf("%w: archive read grant reason is required", ErrInvalidSuccession)
	}

	seat, err := s.store.GetSeat(ctx, seatID)
	if err != nil {
		return ArchiveReadGrant{}, fmt.Errorf("office: load seat %q: %w", seatID, err)
	}

	archiveRoot, err := s.openSafeDir([]string{".office", "archives", "desks", archiveID})
	if errors.Is(err, os.ErrNotExist) {
		return ArchiveReadGrant{}, fmt.Errorf("%w: %q", ErrArchiveNotFound, archiveID)
	}
	if err != nil {
		return ArchiveReadGrant{}, err
	}
	_ = archiveRoot.Close()

	grant := ArchiveReadGrant{
		GrantID:        "grant-" + s.nextID(),
		SeatID:         seatID,
		ArchiveID:      archiveID,
		ConversationID: seat.ConversationID,
		Reason:         trimmedReason,
		GrantedBy:      ceoActor,
		GrantedAt:      s.now().UTC(),
	}

	ev, err := s.store.AppendEvent(ctx, EventArchiveReadGranted, "archive", archiveID, ceoActor, grant)
	if err != nil {
		return ArchiveReadGrant{}, fmt.Errorf("office: log archive read grant: %w", err)
	}
	grant.EventSeq = ev.Seq
	return grant, nil
}

// HasArchiveReadGrant reports whether seatID currently holds a logged read grant for archiveID.
func (s *SuccessionService) HasArchiveReadGrant(ctx context.Context, seatID, archiveID string) (bool, error) {
	if s == nil {
		return false, fmt.Errorf("%w: succession service is nil", ErrInvalidSuccession)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := validateSegment("seat_id", seatID); err != nil {
		return false, err
	}
	if err := validateSegment("archive_id", archiveID); err != nil {
		return false, err
	}

	seat, err := s.store.GetSeat(ctx, seatID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("office: load seat %q: %w", seatID, err)
	}

	return s.hasGrantForConversation(ctx, seatID, archiveID, seat.ConversationID)
}

// ReadArchivedFile reads a single regular file inside archiveID for seatID after
// verifying a logged GrantArchiveRead permission grant, and logs the read to
// SQLite events before returning the bytes.
func (s *SuccessionService) ReadArchivedFile(ctx context.Context, seatID, archiveID, relPath string) ([]byte, error) {
	if s == nil {
		return nil, fmt.Errorf("%w: succession service is nil", ErrInvalidSuccession)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateSegment("seat_id", seatID); err != nil {
		return nil, err
	}
	if err := validateSegment("archive_id", archiveID); err != nil {
		return nil, err
	}
	normPath, err := normalizeRelativePath(relPath, false)
	if err != nil {
		return nil, err
	}

	convID, err := s.requireArchiveGrant(ctx, seatID, archiveID, "read", normPath)
	if err != nil {
		return nil, err
	}

	archiveRoot, err := s.openSafeDir([]string{".office", "archives", "desks", archiveID})
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %q", ErrArchiveNotFound, archiveID)
	}
	if err != nil {
		return nil, err
	}
	defer archiveRoot.Close()

	if err := verifyNoSymlinkSegments(archiveRoot, normPath); err != nil {
		return nil, err
	}

	f, err := archiveRoot.Open(normPath)
	if err != nil {
		return nil, err
	}
	info, statErr := f.Stat()
	if statErr != nil {
		_ = f.Close()
		return nil, fmt.Errorf("office: stat archived file %q: %w", normPath, statErr)
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("%w: archived path %q is not a regular file", ErrUnsafePath, normPath)
	}
	data, readErr := io.ReadAll(f)
	_ = f.Close()
	if readErr != nil {
		return nil, fmt.Errorf("office: read archived file %q: %w", normPath, readErr)
	}

	// Commit the audit log event before returning bytes so an unlogged read never leaks data.
	if _, err := s.store.AppendEvent(ctx, EventArchiveRead, "archive", archiveID, seatID, ArchiveReadEvent{
		SeatID:         seatID,
		ArchiveID:      archiveID,
		ConversationID: convID,
		Action:         "read",
		Path:           normPath,
		Bytes:          len(data),
		ReadAt:         s.now().UTC(),
	}); err != nil {
		return nil, fmt.Errorf("office: log archive read: %w", err)
	}
	return data, nil
}

// ListArchivedFiles returns sorted slash-separated relative file paths inside
// archiveID for seatID after verifying a logged GrantArchiveRead grant, and logs
// the listing to SQLite events.
func (s *SuccessionService) ListArchivedFiles(ctx context.Context, seatID, archiveID string) ([]string, error) {
	if s == nil {
		return nil, fmt.Errorf("%w: succession service is nil", ErrInvalidSuccession)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateSegment("seat_id", seatID); err != nil {
		return nil, err
	}
	if err := validateSegment("archive_id", archiveID); err != nil {
		return nil, err
	}

	convID, err := s.requireArchiveGrant(ctx, seatID, archiveID, "list", ".")
	if err != nil {
		return nil, err
	}

	archiveRoot, err := s.openSafeDir([]string{".office", "archives", "desks", archiveID})
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %q", ErrArchiveNotFound, archiveID)
	}
	if err != nil {
		return nil, err
	}
	defer archiveRoot.Close()

	files, err := collectRootFiles(archiveRoot, ".")
	if err != nil {
		return nil, err
	}
	sort.Strings(files)

	if _, err := s.store.AppendEvent(ctx, EventArchiveRead, "archive", archiveID, seatID, ArchiveReadEvent{
		SeatID:         seatID,
		ArchiveID:      archiveID,
		ConversationID: convID,
		Action:         "list",
		Path:           ".",
		ReadAt:         s.now().UTC(),
	}); err != nil {
		return nil, fmt.Errorf("office: log archive list: %w", err)
	}
	return files, nil
}

func (s *SuccessionService) requireArchiveGrant(ctx context.Context, seatID, archiveID, action, relPath string) (string, error) {
	seat, err := s.store.GetSeat(ctx, seatID)
	if errors.Is(err, store.ErrNotFound) {
		denyErr := fmt.Errorf("%w: seat %q is not authorized to read archive %q", ErrArchiveReadDenied, seatID, archiveID)
		if _, logErr := s.store.AppendEvent(ctx, EventArchiveReadDenied, "archive", archiveID, seatID, ArchiveReadEvent{
			SeatID:    seatID,
			ArchiveID: archiveID,
			Action:    action,
			Path:      relPath,
			Reason:    "unknown_seat",
			ReadAt:    s.now().UTC(),
		}); logErr != nil {
			return "", errors.Join(denyErr, fmt.Errorf("office: log archive read denied: %w", logErr))
		}
		return "", denyErr
	}
	if err != nil {
		return "", fmt.Errorf("office: load seat %q: %w", seatID, err)
	}

	ok, err := s.hasGrantForConversation(ctx, seatID, archiveID, seat.ConversationID)
	if err != nil {
		return "", err
	}
	if !ok {
		denyErr := fmt.Errorf("%w: seat %q has no logged GrantArchiveRead for archive %q", ErrArchiveReadDenied, seatID, archiveID)
		if _, logErr := s.store.AppendEvent(ctx, EventArchiveReadDenied, "archive", archiveID, seatID, ArchiveReadEvent{
			SeatID:         seatID,
			ArchiveID:      archiveID,
			ConversationID: seat.ConversationID,
			Action:         action,
			Path:           relPath,
			Reason:         "missing_grant",
			ReadAt:         s.now().UTC(),
		}); logErr != nil {
			return "", errors.Join(denyErr, fmt.Errorf("office: log archive read denied: %w", logErr))
		}
		return "", denyErr
	}
	return seat.ConversationID, nil
}

func (s *SuccessionService) hasGrantForConversation(ctx context.Context, seatID, archiveID, convID string) (bool, error) {
	s.grantMu.Lock()
	defer s.grantMu.Unlock()

	if err := s.syncGrantsLocked(ctx); err != nil {
		return false, err
	}
	_, ok := s.grants[archiveGrantKey{
		seatID:         seatID,
		archiveID:      archiveID,
		conversationID: convID,
	}]
	return ok, nil
}

func (s *SuccessionService) syncGrantsLocked(ctx context.Context) error {
	events, err := s.store.EventsSinceSeq(ctx, s.lastGrantSeq)
	if err != nil {
		return fmt.Errorf("office: replay archive grants: %w", err)
	}
	for _, ev := range events {
		if ev.EventType == EventArchiveReadGranted && ev.Actor == ceoActor {
			var g ArchiveReadGrant
			if unmarshalErr := json.Unmarshal(ev.Payload, &g); unmarshalErr == nil &&
				g.SeatID != "" && g.ArchiveID != "" && g.GrantedBy == ceoActor {
				g.EventSeq = ev.Seq
				s.grants[archiveGrantKey{
					seatID:         g.SeatID,
					archiveID:      g.ArchiveID,
					conversationID: g.ConversationID,
				}] = g
			}
		}
		if ev.Seq > s.lastGrantSeq {
			s.lastGrantSeq = ev.Seq
		}
	}
	return nil
}

func verifyNoSymlinkSegments(root *os.Root, normSlashPath string) error {
	parts := strings.Split(normSlashPath, "/")
	cur := ""
	for i, seg := range parts {
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		info, err := root.Lstat(cur)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 {
			return fmt.Errorf("%w: symlink or irregular entry %q not permitted", ErrUnsafePath, cur)
		}
		if i < len(parts)-1 {
			if !info.IsDir() {
				return fmt.Errorf("%w: intermediate segment %q is not a directory", ErrUnsafePath, cur)
			}
			continue
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%w: target %q is not a regular file", ErrUnsafePath, cur)
		}
	}
	return nil
}

func (s *SuccessionService) doRemoveAll(path string) error {
	if s.removeAll != nil {
		return s.removeAll(path)
	}
	return os.RemoveAll(path)
}

func (s *SuccessionService) doUpsertSeat(ctx context.Context, seat store.Seat, actor string) (store.Event, error) {
	if s.upsertSeat != nil {
		return s.upsertSeat(ctx, seat, actor)
	}
	return s.store.UpsertSeat(ctx, seat, actor)
}

func (s *SuccessionService) doRecordSuccession(ctx context.Context, succession store.Succession, actor string) (store.Event, error) {
	if s.recordSuccession != nil {
		return s.recordSuccession(ctx, succession, actor)
	}
	return s.store.RecordSuccession(ctx, succession, actor)
}

func (s *SuccessionService) removeDirReportingPath(label, path string) error {
	if err := s.doRemoveAll(path); err != nil {
		return fmt.Errorf("office: failed to remove %s (left at %s): %w", label, path, err)
	}
	return nil
}

func (s *SuccessionService) rollbackSeat(ctx context.Context, seat store.Seat) error {
	rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := s.doUpsertSeat(rbCtx, seat, ceoActor); err != nil {
		return fmt.Errorf("office: rollback seat %q: %w", seat.ID, err)
	}
	return nil
}

func collectRootFiles(root *os.Root, relDir string) ([]string, error) {
	f, err := root.Open(relDir)
	if err != nil {
		return nil, fmt.Errorf("office: open archive dir %q: %w", relDir, err)
	}
	entries, readErr := f.ReadDir(-1)
	_ = f.Close()
	if readErr != nil {
		return nil, fmt.Errorf("office: read archive dir %q: %w", relDir, readErr)
	}

	var out []string
	for _, entry := range entries {
		child := entry.Name()
		if relDir != "." {
			child = relDir + "/" + child
		}
		info, statErr := root.Lstat(child)
		if statErr != nil {
			return nil, fmt.Errorf("office: stat archive entry %q: %w", child, statErr)
		}
		mode := info.Mode()
		if mode&os.ModeSymlink != 0 || mode&os.ModeIrregular != 0 {
			return nil, fmt.Errorf("%w: symlink or irregular entry %q not permitted", ErrUnsafePath, child)
		}
		if info.IsDir() {
			sub, err := collectRootFiles(root, child)
			if err != nil {
				return nil, err
			}
			out = append(out, sub...)
			continue
		}
		if !mode.IsRegular() {
			return nil, fmt.Errorf("%w: non-regular archive entry %q not permitted", ErrUnsafePath, child)
		}
		out = append(out, child)
	}
	return out, nil
}

// ExecuteSuccession runs a CEO-approved succession for a permanent seat.
func (s *SuccessionService) ExecuteSuccession(ctx context.Context, req SuccessionRequest) (SuccessionResult, error) {
	if s == nil {
		return SuccessionResult{}, fmt.Errorf("%w: succession service is nil", ErrInvalidSuccession)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return SuccessionResult{}, err
	}
	if req.DecisionBy != ceoActor {
		return SuccessionResult{}, fmt.Errorf("%w: actor %q is not allowed", ErrCEOApprovalRequired, req.DecisionBy)
	}
	if err := validateSegment("seat_id", req.SeatID); err != nil {
		return SuccessionResult{}, err
	}
	if !isValidMode(req.Mode) {
		return SuccessionResult{}, fmt.Errorf("%w: unknown succession mode %q", ErrInvalidSuccession, req.Mode)
	}
	if req.Mode != SuccessionSelective && len(req.SelectedFolders) > 0 {
		return SuccessionResult{}, fmt.Errorf("%w: selected_folders is only valid for selective mode", ErrInvalidSuccession)
	}
	if req.Mode == SuccessionInherit && strings.TrimSpace(req.NewConversationID) != "" {
		return SuccessionResult{}, fmt.Errorf("%w: inherit mode preserves conversation_id and cannot set new_conversation_id", ErrInvalidSuccession)
	}

	s.execMu.Lock()
	defer s.execMu.Unlock()

	seat, err := s.store.GetSeat(ctx, req.SeatID)
	if err != nil {
		return SuccessionResult{}, fmt.Errorf("office: load seat %q: %w", req.SeatID, err)
	}
	if seat.Kind != "permanent" {
		return SuccessionResult{}, fmt.Errorf("%w: seat %q has kind %q, expected permanent", ErrInvalidSuccession, req.SeatID, seat.Kind)
	}

	now := s.now().UTC()
	successionID := "succ-" + s.nextID()
	deskRel := deskRelPrefix + "/" + req.SeatID

	switch req.Mode {
	case SuccessionInherit:
		return s.executeInherit(ctx, seat, req, successionID, deskRel, now)
	case SuccessionArchive:
		return s.executeArchive(ctx, seat, req, successionID, deskRel, now)
	case SuccessionSelective:
		return s.executeSelective(ctx, seat, req, successionID, deskRel, now)
	default:
		return SuccessionResult{}, fmt.Errorf("%w: unknown succession mode %q", ErrInvalidSuccession, req.Mode)
	}
}

func (s *SuccessionService) executeInherit(
	ctx context.Context,
	seat store.Seat,
	req SuccessionRequest,
	successionID, deskRel string,
	now time.Time,
) (SuccessionResult, error) {
	if err := s.ensureDirSegments([]string{".office", "desks", req.SeatID}); err != nil {
		return SuccessionResult{}, err
	}
	if err := s.validateDeskTree(req.SeatID); err != nil {
		return SuccessionResult{}, err
	}

	handoverNote := strings.TrimSpace(req.HandoverNote)
	var prevHandover []byte
	prevHandoverPerm := os.FileMode(0o644)
	hadPrevHandover := false

	if handoverNote != "" {
		var err error
		prevHandover, prevHandoverPerm, hadPrevHandover, err = s.writeOrAppendHandover(req.SeatID, handoverData{
			SeatID:            req.SeatID,
			SuccessionID:      successionID,
			Mode:              SuccessionInherit,
			Timestamp:         now,
			OldConversationID: seat.ConversationID,
			NewConversationID: seat.ConversationID,
			HandoverNote:      handoverNote,
		}, true)
		if err != nil {
			return SuccessionResult{}, err
		}
	}

	updatedSeat := seat
	updatedSeat.DeskPath = deskRel
	if strings.TrimSpace(req.NewModel) != "" {
		updatedSeat.Model = strings.TrimSpace(req.NewModel)
	}

	if _, err := s.doUpsertSeat(ctx, updatedSeat, ceoActor); err != nil {
		var rbHandoverErr error
		if handoverNote != "" {
			rbHandoverErr = s.rollbackHandover(req.SeatID, prevHandover, prevHandoverPerm, hadPrevHandover)
		}
		return SuccessionResult{}, errors.Join(fmt.Errorf("office: update seat %q: %w", req.SeatID, err), rbHandoverErr)
	}

	ev, err := s.doRecordSuccession(ctx, store.Succession{
		ID:                  successionID,
		SeatID:              req.SeatID,
		Mode:                string(SuccessionInherit),
		DecisionBy:          ceoActor,
		OldConversationID:   seat.ConversationID,
		NewConversationID:   seat.ConversationID,
		ArchivePath:         "",
		SelectedFoldersJSON: json.RawMessage(`[]`),
		HandoverNote:        handoverNote,
	}, ceoActor)
	if err != nil {
		rbSeatErr := s.rollbackSeat(ctx, seat)
		var rbHandoverErr error
		if handoverNote != "" {
			rbHandoverErr = s.rollbackHandover(req.SeatID, prevHandover, prevHandoverPerm, hadPrevHandover)
		}
		return SuccessionResult{}, errors.Join(fmt.Errorf("office: record succession %q: %w", successionID, err), rbSeatErr, rbHandoverErr)
	}

	return SuccessionResult{
		SuccessionID:      successionID,
		SeatID:            req.SeatID,
		Mode:              SuccessionInherit,
		DecisionBy:        ceoActor,
		OldConversationID: seat.ConversationID,
		NewConversationID: seat.ConversationID,
		DeskPath:          deskRel,
		HandoverNote:      handoverNote,
		CreatedAt:         now,
		EventSeq:          ev.Seq,
	}, nil
}

type archiveChatMetadata struct {
	SuccessionID      string         `json:"succession_id"`
	SeatID            string         `json:"seat_id"`
	Role              string         `json:"role"`
	Department        string         `json:"department"`
	Mode              SuccessionMode `json:"mode"`
	OldConversationID string         `json:"old_conversation_id"`
	NewConversationID string         `json:"new_conversation_id"`
	SelectedFolders   []string       `json:"selected_folders"`
	HandoverNote      string         `json:"handover_note,omitempty"`
	ArchivedAt        time.Time      `json:"archived_at"`
}

func (s *SuccessionService) executeArchive(
	ctx context.Context,
	seat store.Seat,
	req SuccessionRequest,
	successionID, deskRel string,
	now time.Time,
) (SuccessionResult, error) {
	newConvID, err := s.resolveRotatedConversationID(ctx, req.SeatID, seat.ConversationID, req.NewConversationID)
	if err != nil {
		return SuccessionResult{}, err
	}

	if err := s.ensureDirSegments([]string{".office", "desks"}); err != nil {
		return SuccessionResult{}, err
	}
	if err := s.ensureDirSegments([]string{".office", "archives", "desks"}); err != nil {
		return SuccessionResult{}, err
	}
	if err := s.validateDeskTree(req.SeatID); err != nil {
		return SuccessionResult{}, err
	}

	archiveID, err := s.nextArchiveID(req.SeatID, now)
	if err != nil {
		return SuccessionResult{}, err
	}
	archiveRel := archiveDeskRelPrefix + "/" + archiveID
	handoverNote := strings.TrimSpace(req.HandoverNote)

	deskAbs := filepath.Join(s.workspaceRoot, ".office", "desks", req.SeatID)
	archiveAbs := filepath.Join(s.workspaceRoot, ".office", "archives", "desks", archiveID)
	stagingDeskName := ".tmp-desk-" + s.nextID()
	stagingDeskAbs := filepath.Join(s.workspaceRoot, ".office", "desks", stagingDeskName)

	// Stage the clean desk with HANDOVER.md before moving the old desk.
	if err := s.stageCleanDesk(stagingDeskName, handoverData{
		SeatID:            req.SeatID,
		SuccessionID:      successionID,
		Mode:              SuccessionArchive,
		Timestamp:         now,
		OldConversationID: seat.ConversationID,
		NewConversationID: newConvID,
		ArchiveID:         archiveID,
		HandoverNote:      handoverNote,
	}); err != nil {
		return SuccessionResult{}, errors.Join(err, s.removeDirReportingPath("staging desk", stagingDeskAbs))
	}

	deskExisted, err := pathExistsNoFollow(deskAbs)
	if err != nil {
		return SuccessionResult{}, errors.Join(fmt.Errorf("office: inspect desk %q: %w", req.SeatID, err), s.removeDirReportingPath("staging desk", stagingDeskAbs))
	}

	if deskExisted {
		if err := os.Rename(deskAbs, archiveAbs); err != nil {
			return SuccessionResult{}, errors.Join(fmt.Errorf("office: move desk to archive %q: %w", archiveID, err), s.removeDirReportingPath("staging desk", stagingDeskAbs))
		}
	} else {
		if err := os.Mkdir(archiveAbs, 0o755); err != nil {
			return SuccessionResult{}, errors.Join(fmt.Errorf("office: create archive %q: %w", archiveID, err), s.removeDirReportingPath("staging desk", stagingDeskAbs))
		}
	}

	preservedMetaName, wroteMeta, err := s.writeArchiveChatMetadata(archiveID, archiveChatMetadata{
		SuccessionID:      successionID,
		SeatID:            req.SeatID,
		Role:              seat.Role,
		Department:        seat.Department,
		Mode:              SuccessionArchive,
		OldConversationID: seat.ConversationID,
		NewConversationID: newConvID,
		SelectedFolders:   []string{},
		HandoverNote:      handoverNote,
		ArchivedAt:        now,
	})
	if err != nil {
		rbErr := s.rollbackArchiveMove(req.SeatID, deskAbs, archiveAbs, stagingDeskAbs, deskExisted, preservedMetaName, wroteMeta)
		return SuccessionResult{}, errors.Join(err, rbErr)
	}

	if s.beforeArchiveActivate != nil {
		s.beforeArchiveActivate()
	}

	stagedSnap, err := snapshotDir(stagingDeskAbs)
	if err != nil {
		rbErr := s.rollbackArchiveMove(req.SeatID, deskAbs, archiveAbs, stagingDeskAbs, deskExisted, preservedMetaName, wroteMeta)
		return SuccessionResult{}, errors.Join(fmt.Errorf("office: snapshot staged desk %q: %w", req.SeatID, err), rbErr)
	}

	if err := os.Rename(stagingDeskAbs, deskAbs); err != nil {
		rbErr := s.rollbackArchiveMove(req.SeatID, deskAbs, archiveAbs, stagingDeskAbs, deskExisted, preservedMetaName, wroteMeta)
		return SuccessionResult{}, errors.Join(fmt.Errorf("office: activate clean desk %q: %w", req.SeatID, err), rbErr)
	}

	updatedSeat := seat
	updatedSeat.DeskPath = deskRel
	updatedSeat.ConversationID = newConvID
	if strings.TrimSpace(req.NewModel) != "" {
		updatedSeat.Model = strings.TrimSpace(req.NewModel)
	}

	if _, err := s.doUpsertSeat(ctx, updatedSeat, ceoActor); err != nil {
		rbErr := s.rollbackActivatedArchive(req.SeatID, deskAbs, archiveAbs, deskExisted, preservedMetaName, wroteMeta, stagedSnap)
		return SuccessionResult{}, errors.Join(fmt.Errorf("office: update seat %q: %w", req.SeatID, err), rbErr)
	}

	ev, err := s.doRecordSuccession(ctx, store.Succession{
		ID:                  successionID,
		SeatID:              req.SeatID,
		Mode:                string(SuccessionArchive),
		DecisionBy:          ceoActor,
		OldConversationID:   seat.ConversationID,
		NewConversationID:   newConvID,
		ArchivePath:         archiveRel,
		SelectedFoldersJSON: json.RawMessage(`[]`),
		HandoverNote:        handoverNote,
	}, ceoActor)
	if err != nil {
		rbSeatErr := s.rollbackSeat(ctx, seat)
		rbErr := s.rollbackActivatedArchive(req.SeatID, deskAbs, archiveAbs, deskExisted, preservedMetaName, wroteMeta, stagedSnap)
		return SuccessionResult{}, errors.Join(fmt.Errorf("office: record succession %q: %w", successionID, err), rbSeatErr, rbErr)
	}

	return SuccessionResult{
		SuccessionID:      successionID,
		SeatID:            req.SeatID,
		Mode:              SuccessionArchive,
		DecisionBy:        ceoActor,
		OldConversationID: seat.ConversationID,
		NewConversationID: newConvID,
		DeskPath:          deskRel,
		ArchiveID:         archiveID,
		ArchivePath:       archiveRel,
		HandoverNote:      handoverNote,
		CreatedAt:         now,
		EventSeq:          ev.Seq,
	}, nil
}

func (s *SuccessionService) executeSelective(
	ctx context.Context,
	seat store.Seat,
	req SuccessionRequest,
	successionID, deskRel string,
	now time.Time,
) (SuccessionResult, error) {
	selectedFolders, err := normalizeSelectedFolders(req.SelectedFolders)
	if err != nil {
		return SuccessionResult{}, err
	}
	newConvID, err := s.resolveRotatedConversationID(ctx, req.SeatID, seat.ConversationID, req.NewConversationID)
	if err != nil {
		return SuccessionResult{}, err
	}

	if err := s.ensureDirSegments([]string{".office", "desks"}); err != nil {
		return SuccessionResult{}, err
	}
	if err := s.ensureDirSegments([]string{".office", "archives", "desks"}); err != nil {
		return SuccessionResult{}, err
	}

	archiveID, err := s.nextArchiveID(req.SeatID, now)
	if err != nil {
		return SuccessionResult{}, err
	}
	archiveRel := archiveDeskRelPrefix + "/" + archiveID
	handoverNote := strings.TrimSpace(req.HandoverNote)

	deskAbs := filepath.Join(s.workspaceRoot, ".office", "desks", req.SeatID)
	archiveAbs := filepath.Join(s.workspaceRoot, ".office", "archives", "desks", archiveID)
	stagingDeskName := ".tmp-desk-" + s.nextID()
	stagingDeskAbs := filepath.Join(s.workspaceRoot, ".office", "desks", stagingDeskName)
	stagingArchiveName := ".tmp-archive-" + s.nextID()
	stagingArchiveAbs := filepath.Join(s.workspaceRoot, ".office", "archives", "desks", stagingArchiveName)
	backupDeskName := ".tmp-backup-" + s.nextID()
	backupDeskAbs := filepath.Join(s.workspaceRoot, ".office", "desks", backupDeskName)

	cleanupStaging := func() error {
		return errors.Join(
			s.removeDirReportingPath("staging desk", stagingDeskAbs),
			s.removeDirReportingPath("staging archive", stagingArchiveAbs),
		)
	}

	deskInfo, statErr := os.Lstat(deskAbs)
	if errors.Is(statErr, os.ErrNotExist) {
		return SuccessionResult{}, fmt.Errorf("%w: seat %q desk does not exist for selective folders %v", ErrInvalidSuccession, req.SeatID, selectedFolders)
	}
	if statErr != nil {
		return SuccessionResult{}, fmt.Errorf("office: inspect desk %q: %w", req.SeatID, statErr)
	}
	if deskInfo.Mode()&os.ModeSymlink != 0 || deskInfo.Mode()&os.ModeIrregular != 0 || !deskInfo.IsDir() {
		return SuccessionResult{}, fmt.Errorf("%w: desk %q is not a real directory", ErrUnsafePath, req.SeatID)
	}

	// Atomically detach the live desk before validating or partitioning so
	// concurrent path-based writes to deskAbs cannot slip into backupDeskAbs
	// after partitioning and be silently deleted.
	if err := os.Rename(deskAbs, backupDeskAbs); err != nil {
		return SuccessionResult{}, fmt.Errorf("office: detach desk %q for selective partition: %w", req.SeatID, err)
	}
	restoreDesk := func() error {
		conflictAbs, err := s.restoreDetachedDesk(req.SeatID, deskAbs, backupDeskAbs)
		if err != nil {
			if conflictAbs != "" {
				return fmt.Errorf("%w (conflicting desk preserved at %s)", err, conflictAbs)
			}
			return err
		}
		if conflictAbs != "" {
			return fmt.Errorf("office: conflicting writes to desk %q during succession were preserved at %s", req.SeatID, conflictAbs)
		}
		return nil
	}

	if err := s.validateDeskTree(backupDeskName); err != nil {
		return SuccessionResult{}, errors.Join(err, restoreDesk())
	}
	if err := s.verifySelectedFoldersExist(backupDeskName, selectedFolders); err != nil {
		return SuccessionResult{}, errors.Join(err, restoreDesk())
	}

	backupSnap, err := s.partitionDeskSelective(backupDeskName, stagingDeskName, stagingArchiveName, selectedFolders, handoverData{
		SeatID:            req.SeatID,
		SuccessionID:      successionID,
		Mode:              SuccessionSelective,
		Timestamp:         now,
		OldConversationID: seat.ConversationID,
		NewConversationID: newConvID,
		ArchiveID:         archiveID,
		SelectedFolders:   selectedFolders,
		HandoverNote:      handoverNote,
	}, archiveChatMetadata{
		SuccessionID:      successionID,
		SeatID:            req.SeatID,
		Role:              seat.Role,
		Department:        seat.Department,
		Mode:              SuccessionSelective,
		OldConversationID: seat.ConversationID,
		NewConversationID: newConvID,
		SelectedFolders:   selectedFolders,
		HandoverNote:      handoverNote,
		ArchivedAt:        now,
	})
	if err != nil {
		return SuccessionResult{}, errors.Join(err, cleanupStaging(), restoreDesk())
	}

	if s.beforeSelectivePublish != nil {
		s.beforeSelectivePublish()
	}

	stagedSnap, err := snapshotDir(stagingDeskAbs)
	if err != nil {
		return SuccessionResult{}, errors.Join(fmt.Errorf("office: snapshot selective staged desk %q: %w", req.SeatID, err), cleanupStaging(), restoreDesk())
	}

	if err := os.Rename(stagingArchiveAbs, archiveAbs); err != nil {
		return SuccessionResult{}, errors.Join(fmt.Errorf("office: publish archive %q: %w", archiveID, err), cleanupStaging(), restoreDesk())
	}
	if err := os.Rename(stagingDeskAbs, deskAbs); err != nil {
		rmArchiveErr := s.removeDirReportingPath("uncommitted archive", archiveAbs)
		return SuccessionResult{}, errors.Join(fmt.Errorf("office: activate selective desk %q: %w", req.SeatID, err), rmArchiveErr, cleanupStaging(), restoreDesk())
	}

	// Verify no in-flight os.Root-anchored writer mutated backupDeskAbs after
	// partitioning copied it (before committing the DB transition).
	if changed, cmpErr := dirDiffersFromSnapshot(backupDeskAbs, backupSnap); cmpErr != nil || changed {
		rbErr := s.rollbackActivatedDesk(req.SeatID, deskAbs, backupDeskAbs, stagedSnap)
		var rmArchiveErr error
		if rbErr == nil {
			rmArchiveErr = s.removeDirReportingPath("uncommitted archive", archiveAbs)
		}
		if cmpErr != nil {
			return SuccessionResult{}, errors.Join(fmt.Errorf("office: verify detached desk %q before commit: %w", req.SeatID, cmpErr), rbErr, rmArchiveErr)
		}
		return SuccessionResult{}, errors.Join(fmt.Errorf("office: detected concurrent writes to detached desk %q during selective succession; rolled back to preserve all writes", req.SeatID), rbErr, rmArchiveErr)
	}

	selectedJSON, err := json.Marshal(selectedFolders)
	if err != nil {
		rbErr := s.rollbackActivatedDesk(req.SeatID, deskAbs, backupDeskAbs, stagedSnap)
		var rmArchiveErr error
		if rbErr == nil {
			rmArchiveErr = s.removeDirReportingPath("uncommitted archive", archiveAbs)
		}
		return SuccessionResult{}, errors.Join(fmt.Errorf("office: marshal selected folders: %w", err), rbErr, rmArchiveErr)
	}

	if s.beforeSelectiveCommit != nil {
		s.beforeSelectiveCommit()
	}

	updatedSeat := seat
	updatedSeat.DeskPath = deskRel
	updatedSeat.ConversationID = newConvID
	if strings.TrimSpace(req.NewModel) != "" {
		updatedSeat.Model = strings.TrimSpace(req.NewModel)
	}

	if _, err := s.doUpsertSeat(ctx, updatedSeat, ceoActor); err != nil {
		rbErr := s.rollbackActivatedDesk(req.SeatID, deskAbs, backupDeskAbs, stagedSnap)
		var rmArchiveErr error
		if rbErr == nil {
			rmArchiveErr = s.removeDirReportingPath("uncommitted archive", archiveAbs)
		}
		return SuccessionResult{}, errors.Join(fmt.Errorf("office: update seat %q: %w", req.SeatID, err), rbErr, rmArchiveErr)
	}

	ev, err := s.doRecordSuccession(ctx, store.Succession{
		ID:                  successionID,
		SeatID:              req.SeatID,
		Mode:                string(SuccessionSelective),
		DecisionBy:          ceoActor,
		OldConversationID:   seat.ConversationID,
		NewConversationID:   newConvID,
		ArchivePath:         archiveRel,
		SelectedFoldersJSON: json.RawMessage(selectedJSON),
		HandoverNote:        handoverNote,
	}, ceoActor)
	if err != nil {
		rbSeatErr := s.rollbackSeat(ctx, seat)
		rbErr := s.rollbackActivatedDesk(req.SeatID, deskAbs, backupDeskAbs, stagedSnap)
		var rmArchiveErr error
		if rbErr == nil {
			rmArchiveErr = s.removeDirReportingPath("uncommitted archive", archiveAbs)
		}
		return SuccessionResult{}, errors.Join(fmt.Errorf("office: record succession %q: %w", successionID, err), rbSeatErr, rbErr, rmArchiveErr)
	}

	res := SuccessionResult{
		SuccessionID:      successionID,
		SeatID:            req.SeatID,
		Mode:              SuccessionSelective,
		DecisionBy:        ceoActor,
		OldConversationID: seat.ConversationID,
		NewConversationID: newConvID,
		DeskPath:          deskRel,
		ArchiveID:         archiveID,
		ArchivePath:       archiveRel,
		SelectedFolders:   selectedFolders,
		HandoverNote:      handoverNote,
		CreatedAt:         now,
		EventSeq:          ev.Seq,
	}

	// Final safety check before deleting backupDeskAbs: if an in-flight writer
	// mutated the detached directory during the DB calls, preserve it instead
	// of deleting it silently.
	if changed, cmpErr := dirDiffersFromSnapshot(backupDeskAbs, backupSnap); cmpErr != nil || changed {
		preservedPath := s.preserveConflictPath(req.SeatID, filepath.Dir(deskAbs))
		if renErr := os.Rename(backupDeskAbs, preservedPath); renErr != nil {
			preservedPath = backupDeskAbs
		}
		if cmpErr != nil {
			return res, fmt.Errorf("office: succession %q committed, but detached desk verification failed (preserved at %s): %w", successionID, preservedPath, cmpErr)
		}
		return res, fmt.Errorf("office: succession %q committed, but late writes detected in detached desk (preserved at %s)", successionID, preservedPath)
	}

	if rmErr := s.doRemoveAll(backupDeskAbs); rmErr != nil {
		return res, fmt.Errorf("office: succession %q committed, but failed to remove detached backup desk (left at %s): %w", successionID, backupDeskAbs, rmErr)
	}

	return res, nil
}

func (s *SuccessionService) verifySelectedFoldersExist(seatID string, selected []string) error {
	deskRoot, err := s.openSafeDir([]string{".office", "desks", seatID})
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: seat %q desk does not exist for selective folders %v", ErrInvalidSuccession, seatID, selected)
	}
	if err != nil {
		return err
	}
	defer deskRoot.Close()

	for _, rel := range selected {
		info, statErr := deskRoot.Lstat(rel)
		if errors.Is(statErr, os.ErrNotExist) {
			return fmt.Errorf("%w: selected folder %q not found in desk %q", ErrInvalidSuccession, rel, seatID)
		}
		if statErr != nil {
			return fmt.Errorf("office: inspect selected folder %q: %w", rel, statErr)
		}
		if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 {
			return fmt.Errorf("%w: selected path %q is a symlink or irregular entry", ErrUnsafePath, rel)
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("%w: selected path %q is not a directory or regular file", ErrUnsafePath, rel)
		}
	}
	return nil
}

func (s *SuccessionService) partitionDeskSelective(
	seatID, stagingDeskName, stagingArchiveName string,
	selected []string,
	handover handoverData,
	meta archiveChatMetadata,
) (map[string]fileFingerprint, error) {
	desksRoot, err := s.openSafeDir([]string{".office", "desks"})
	if err != nil {
		return nil, err
	}
	defer desksRoot.Close()

	archivesRoot, err := s.openSafeDir([]string{".office", "archives", "desks"})
	if err != nil {
		return nil, err
	}
	defer archivesRoot.Close()

	srcRoot, err := desksRoot.OpenRoot(seatID)
	if err != nil {
		return nil, fmt.Errorf("office: open desk %q: %w", seatID, err)
	}
	defer srcRoot.Close()

	if err := desksRoot.Mkdir(stagingDeskName, 0o755); err != nil {
		return nil, fmt.Errorf("office: create selective staging desk: %w", err)
	}
	dstDeskRoot, err := desksRoot.OpenRoot(stagingDeskName)
	if err != nil {
		return nil, fmt.Errorf("office: open selective staging desk: %w", err)
	}
	defer dstDeskRoot.Close()

	if err := archivesRoot.Mkdir(stagingArchiveName, 0o755); err != nil {
		return nil, fmt.Errorf("office: create selective staging archive: %w", err)
	}
	dstArchiveRoot, err := archivesRoot.OpenRoot(stagingArchiveName)
	if err != nil {
		return nil, fmt.Errorf("office: open selective staging archive: %w", err)
	}
	defer dstArchiveRoot.Close()

	snap := make(map[string]fileFingerprint)
	if err := copyPartitionedTree(srcRoot, dstDeskRoot, dstArchiveRoot, ".", selected, snap); err != nil {
		return nil, err
	}

	// Write HANDOVER.md into the new desk (preserving selected HANDOVER.md if present).
	if info, statErr := dstDeskRoot.Lstat(handoverFilename); statErr == nil && info.Mode().IsRegular() {
		if handover.HandoverNote != "" {
			f, openErr := dstDeskRoot.Open(handoverFilename)
			if openErr != nil {
				return nil, fmt.Errorf("office: open carried-over %s: %w", handoverFilename, openErr)
			}
			prev, readErr := io.ReadAll(f)
			_ = f.Close()
			if readErr != nil {
				return nil, fmt.Errorf("office: read carried-over %s: %w", handoverFilename, readErr)
			}
			updated := string(prev) + formatHandoverAppendSection(handover)
			perm := info.Mode().Perm()
			if perm == 0 {
				perm = 0o644
			}
			if err := writeFileInRoot(dstDeskRoot, handoverFilename, []byte(updated), perm); err != nil {
				return nil, fmt.Errorf("office: update carried-over %s: %w", handoverFilename, err)
			}
		}
	} else {
		if err := writeFileInRoot(dstDeskRoot, handoverFilename, []byte(formatHandoverMarkdown(handover)), 0o644); err != nil {
			return nil, fmt.Errorf("office: write selective %s: %w", handoverFilename, err)
		}
	}

	// Write chat_metadata.json into the staged archive (preserving any archived predecessor copy).
	if _, _, err := writeArchiveChatMetadataInRoot(dstArchiveRoot, meta); err != nil {
		return nil, err
	}
	return snap, nil
}

func copyPartitionedTree(srcRoot, dstDeskRoot, dstArchiveRoot *os.Root, relDir string, selected []string, snap map[string]fileFingerprint) error {
	dirFile, err := srcRoot.Open(relDir)
	if err != nil {
		return fmt.Errorf("office: open desk dir %q: %w", relDir, err)
	}
	entries, readErr := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if readErr != nil {
		return fmt.Errorf("office: read desk dir %q: %w", relDir, readErr)
	}

	for _, entry := range entries {
		child := entry.Name()
		if relDir != "." {
			child = relDir + "/" + child
		}
		info, statErr := srcRoot.Lstat(child)
		if statErr != nil {
			return fmt.Errorf("office: stat desk entry %q: %w", child, statErr)
		}
		mode := info.Mode()
		if mode&os.ModeSymlink != 0 || mode&os.ModeIrregular != 0 {
			return fmt.Errorf("%w: symlink or irregular entry %q not permitted", ErrUnsafePath, child)
		}

		if info.IsDir() {
			if snap != nil {
				snap[child] = fileFingerprint{isDir: true}
			}
			switch {
			case isSelectedPath(child, selected):
				if err := mkdirAllInRoot(dstDeskRoot, child); err != nil {
					return err
				}
			case isAncestorOfSelected(child, selected):
				// Wait until children are inspected so empty ghost folders are not created in archive.
			default:
				if err := mkdirAllInRoot(dstArchiveRoot, child); err != nil {
					return err
				}
			}
			if err := copyPartitionedTree(srcRoot, dstDeskRoot, dstArchiveRoot, child, selected, snap); err != nil {
				return err
			}
			continue
		}

		if !mode.IsRegular() {
			return fmt.Errorf("%w: non-regular file %q not permitted", ErrUnsafePath, child)
		}

		targetRoot := dstArchiveRoot
		if isSelectedPath(child, selected) {
			targetRoot = dstDeskRoot
		}
		fp, err := copyFileBetweenRoots(srcRoot, targetRoot, child, mode.Perm())
		if err != nil {
			return err
		}
		if snap != nil {
			snap[child] = fp
		}
	}
	return nil
}

func mkdirAllInRoot(root *os.Root, relSlash string) error {
	if relSlash == "" || relSlash == "." {
		return nil
	}
	parts := strings.Split(relSlash, "/")
	cur := ""
	for _, seg := range parts {
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		info, err := root.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			if mkErr := root.Mkdir(cur, 0o755); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
				return fmt.Errorf("office: create dir %q: %w", cur, mkErr)
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("office: inspect dir %q: %w", cur, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("%w: path %q is not a directory", ErrUnsafePath, cur)
		}
	}
	return nil
}

type fileFingerprint struct {
	size  int64
	sum   [32]byte
	isDir bool
}

func snapshotDir(dirAbs string) (map[string]fileFingerprint, error) {
	root, err := os.OpenRoot(dirAbs)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	snap := make(map[string]fileFingerprint)
	if err := walkSnapshot(root, ".", snap); err != nil {
		return nil, err
	}
	return snap, nil
}

func walkSnapshot(root *os.Root, relDir string, snap map[string]fileFingerprint) error {
	dirFile, err := root.Open(relDir)
	if err != nil {
		return err
	}
	entries, readErr := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if readErr != nil {
		return readErr
	}
	for _, entry := range entries {
		child := entry.Name()
		if relDir != "." {
			child = relDir + "/" + child
		}
		info, statErr := root.Lstat(child)
		if statErr != nil {
			return statErr
		}
		mode := info.Mode()
		if mode&os.ModeSymlink != 0 || mode&os.ModeIrregular != 0 {
			return fmt.Errorf("%w: symlink or irregular entry %q not permitted", ErrUnsafePath, child)
		}
		if info.IsDir() {
			snap[child] = fileFingerprint{isDir: true}
			if err := walkSnapshot(root, child, snap); err != nil {
				return err
			}
			continue
		}
		if !mode.IsRegular() {
			return fmt.Errorf("%w: non-regular file %q not permitted", ErrUnsafePath, child)
		}
		f, openErr := root.Open(child)
		if openErr != nil {
			return openErr
		}
		h := sha256.New()
		n, copyErr := io.Copy(h, f)
		_ = f.Close()
		if copyErr != nil {
			return copyErr
		}
		var sum [32]byte
		copy(sum[:], h.Sum(nil))
		snap[child] = fileFingerprint{size: n, sum: sum}
	}
	return nil
}

func dirDiffersFromSnapshot(dirAbs string, want map[string]fileFingerprint) (bool, error) {
	got, err := snapshotDir(dirAbs)
	if err != nil {
		return false, err
	}
	if len(got) != len(want) {
		return true, nil
	}
	for k, w := range want {
		g, ok := got[k]
		if !ok || g != w {
			return true, nil
		}
	}
	return false, nil
}

func copyFileBetweenRoots(srcRoot, dstRoot *os.Root, relSlash string, perm os.FileMode) (fileFingerprint, error) {
	if idx := strings.LastIndex(relSlash, "/"); idx > 0 {
		if err := mkdirAllInRoot(dstRoot, relSlash[:idx]); err != nil {
			return fileFingerprint{}, err
		}
	}
	src, err := srcRoot.Open(relSlash)
	if err != nil {
		return fileFingerprint{}, fmt.Errorf("office: open source %q: %w", relSlash, err)
	}
	defer src.Close()

	if perm == 0 {
		perm = 0o644
	} else {
		perm |= 0o600
	}
	dst, err := dstRoot.OpenFile(relSlash, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return fileFingerprint{}, fmt.Errorf("office: create destination %q: %w", relSlash, err)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), src)
	if err != nil {
		_ = dst.Close()
		return fileFingerprint{}, fmt.Errorf("office: copy %q: %w", relSlash, err)
	}
	if err := dst.Close(); err != nil {
		return fileFingerprint{}, fmt.Errorf("office: close destination %q: %w", relSlash, err)
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return fileFingerprint{size: n, sum: sum}, nil
}

func normalizeSelectedFolders(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: selective mode requires at least one selected folder", ErrInvalidSuccession)
	}
	caseInsensitive := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		norm, err := normalizeRelativePath(item, true)
		if err != nil {
			return nil, err
		}
		key := norm
		if caseInsensitive {
			key = strings.ToLower(norm)
		}
		if seen[key] {
			return nil, fmt.Errorf("%w: duplicate selected folder %q", ErrInvalidSuccession, item)
		}
		seen[key] = true
		out = append(out, norm)
	}
	return out, nil
}

func normalizeRelativePath(raw string, allowTrailingSlash bool) (string, error) {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return "", fmt.Errorf("%w: path %q cannot be empty or have surrounding whitespace", ErrInvalidSuccession, raw)
	}
	if strings.ContainsRune(raw, '\x00') {
		return "", fmt.Errorf("%w: path contains NUL byte", ErrUnsafePath)
	}
	if hasRootOrVolumePrefix(raw) || filepath.IsAbs(raw) {
		return "", fmt.Errorf("%w: path %q must be relative inside desk or archive", ErrUnsafePath, raw)
	}
	if strings.ContainsRune(raw, ':') {
		return "", fmt.Errorf("%w: path %q contains invalid character ':'", ErrUnsafePath, raw)
	}

	slash := filepath.ToSlash(raw)
	if allowTrailingSlash {
		slash = strings.TrimRight(slash, "/")
		if slash == "" {
			return "", fmt.Errorf("%w: path %q cannot be empty", ErrInvalidSuccession, raw)
		}
	}
	if strings.HasSuffix(slash, "/") {
		return "", fmt.Errorf("%w: path %q cannot end with a slash", ErrInvalidSuccession, raw)
	}

	parts := strings.Split(slash, "/")
	for _, seg := range parts {
		if reason := unsafeSegmentReason(seg); reason != "" {
			return "", fmt.Errorf("%w: path %q contains unsafe segment %q (%s)", ErrUnsafePath, raw, seg, reason)
		}
	}
	return strings.Join(parts, "/"), nil
}

func hasRootOrVolumePrefix(p string) bool {
	if p == "" {
		return false
	}
	if p[0] == '/' || p[0] == '\\' {
		return true
	}
	if filepath.VolumeName(p) != "" {
		return true
	}
	if len(p) >= 2 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' {
		return true
	}
	return false
}

func isSelectedPath(rel string, selected []string) bool {
	caseInsensitive := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
	for _, sel := range selected {
		if pathEqual(rel, sel, caseInsensitive) || pathHasPrefix(rel, sel+"/", caseInsensitive) {
			return true
		}
	}
	return false
}

func isAncestorOfSelected(rel string, selected []string) bool {
	caseInsensitive := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
	prefix := rel + "/"
	for _, sel := range selected {
		if pathHasPrefix(sel, prefix, caseInsensitive) {
			return true
		}
	}
	return false
}

func pathEqual(a, b string, caseInsensitive bool) bool {
	if caseInsensitive {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func pathHasPrefix(s, prefix string, caseInsensitive bool) bool {
	if len(s) < len(prefix) {
		return false
	}
	if caseInsensitive {
		return strings.EqualFold(s[:len(prefix)], prefix)
	}
	return strings.HasPrefix(s, prefix)
}

func (s *SuccessionService) resolveRotatedConversationID(ctx context.Context, seatID, oldConvID, requested string) (string, error) {
	used, err := s.usedConversationIDs(ctx, seatID, oldConvID)
	if err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(requested)
	if trimmed != "" {
		if used[trimmed] {
			return "", fmt.Errorf("%w: new_conversation_id %q was already used by seat %q", ErrInvalidSuccession, trimmed, seatID)
		}
		return trimmed, nil
	}
	for range 8 {
		candidate := "conv-" + seatID + "-" + s.nextID()
		if !used[candidate] {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%w: failed to generate distinct conversation_id", ErrInvalidSuccession)
}

func (s *SuccessionService) usedConversationIDs(ctx context.Context, seatID, currentConvID string) (map[string]bool, error) {
	used := make(map[string]bool)
	if currentConvID != "" {
		used[currentConvID] = true
	}

	records, err := s.store.ListSuccessionsBySeat(ctx, seatID)
	if err != nil {
		return nil, fmt.Errorf("office: list prior successions for %q: %w", seatID, err)
	}
	for _, sc := range records {
		if sc.OldConversationID != "" {
			used[sc.OldConversationID] = true
		}
		if sc.NewConversationID != "" {
			used[sc.NewConversationID] = true
		}
	}

	s.grantMu.Lock()
	defer s.grantMu.Unlock()
	if err := s.syncGrantsLocked(ctx); err != nil {
		return nil, err
	}
	for k := range s.grants {
		if k.seatID == seatID && k.conversationID != "" {
			used[k.conversationID] = true
		}
	}
	return used, nil
}

func (s *SuccessionService) nextArchiveID(seatID string, now time.Time) (string, error) {
	archivesRoot, err := s.openSafeDir([]string{".office", "archives", "desks"})
	if err != nil {
		return "", err
	}
	defer archivesRoot.Close()

	base := seatID + "-" + now.UTC().Format(archiveTimeLayout)
	if _, err := archivesRoot.Lstat(base); errors.Is(err, os.ErrNotExist) {
		return base, nil
	} else if err != nil {
		return "", fmt.Errorf("office: check archive id %q: %w", base, err)
	}

	for n := 2; n <= 10000; n++ {
		candidate := fmt.Sprintf("%s-%d", base, n)
		if _, err := archivesRoot.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
			return candidate, nil
		} else if err != nil {
			return "", fmt.Errorf("office: check archive id %q: %w", candidate, err)
		}
	}
	return fmt.Sprintf("%s-%s", base, s.nextID()), nil
}

func (s *SuccessionService) stageCleanDesk(stagingDirName string, d handoverData) error {
	desksRoot, err := s.openSafeDir([]string{".office", "desks"})
	if err != nil {
		return err
	}
	defer desksRoot.Close()

	if err := desksRoot.Mkdir(stagingDirName, 0o755); err != nil {
		return fmt.Errorf("office: create staging desk: %w", err)
	}
	stageRoot, err := desksRoot.OpenRoot(stagingDirName)
	if err != nil {
		return fmt.Errorf("office: open staging desk: %w", err)
	}
	defer stageRoot.Close()

	if err := writeFileInRoot(stageRoot, handoverFilename, []byte(formatHandoverMarkdown(d)), 0o644); err != nil {
		return fmt.Errorf("office: write staged %s: %w", handoverFilename, err)
	}
	return nil
}

// writeArchiveChatMetadata writes chat_metadata.json inside an archive directory.
// If the predecessor desk already contained a chat_metadata.json file, that file
// is preserved under a non-colliding chat_metadata.predecessor*.json name first.
func (s *SuccessionService) writeArchiveChatMetadata(archiveID string, meta archiveChatMetadata) (string, bool, error) {
	archiveRoot, err := s.openSafeDir([]string{".office", "archives", "desks", archiveID})
	if err != nil {
		return "", false, err
	}
	defer archiveRoot.Close()
	return writeArchiveChatMetadataInRoot(archiveRoot, meta)
}

func writeArchiveChatMetadataInRoot(archiveRoot *os.Root, meta archiveChatMetadata) (string, bool, error) {
	preservedName := ""
	var err error
	if info, statErr := archiveRoot.Lstat(chatMetadataFilename); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 || !info.Mode().IsRegular() {
			return "", false, fmt.Errorf("%w: existing %s in archive is not a regular file", ErrUnsafePath, chatMetadataFilename)
		}
		preservedName, err = reservePredecessorMetadataName(archiveRoot)
		if err != nil {
			return "", false, err
		}
		if err := copyFileWithinRoot(archiveRoot, chatMetadataFilename, preservedName, info.Mode().Perm()); err != nil {
			_ = archiveRoot.Remove(preservedName)
			return "", false, fmt.Errorf("office: preserve predecessor %s: %w", chatMetadataFilename, err)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", false, fmt.Errorf("office: inspect %s in archive: %w", chatMetadataFilename, statErr)
	}

	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return preservedName, false, fmt.Errorf("office: marshal chat metadata: %w", err)
	}
	raw = append(raw, '\n')
	if err := writeFileAtomicInRoot(archiveRoot, chatMetadataFilename, raw, 0o644); err != nil {
		return preservedName, false, fmt.Errorf("office: write %s: %w", chatMetadataFilename, err)
	}
	return preservedName, true, nil
}

func reservePredecessorMetadataName(root *os.Root) (string, error) {
	const base = "chat_metadata.predecessor.json"
	if _, err := root.Lstat(base); errors.Is(err, os.ErrNotExist) {
		return base, nil
	} else if err != nil {
		return "", err
	}
	for n := 2; n <= 1000; n++ {
		candidate := fmt.Sprintf("chat_metadata.predecessor-%d.json", n)
		if _, err := root.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
			return candidate, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("%w: could not reserve predecessor metadata filename", ErrInvalidSuccession)
}

func copyFileWithinRoot(root *os.Root, srcName, dstName string, perm os.FileMode) error {
	src, err := root.Open(srcName)
	if err != nil {
		return err
	}
	defer src.Close()

	if perm == 0 {
		perm = 0o644
	} else {
		perm |= 0o600
	}
	dst, err := root.OpenFile(dstName, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return err
	}
	return dst.Close()
}

func (s *SuccessionService) preserveConflictPath(seatID, parentDir string) string {
	return filepath.Join(parentDir, ".conflict-"+seatID+"-"+s.nextID())
}

// restoreDetachedDesk moves detachedAbs back to deskAbs without silently
// discarding errors or overwriting a desk path recreated by a concurrent writer.
func (s *SuccessionService) restoreDetachedDesk(seatID, deskAbs, detachedAbs string) (string, error) {
	var conflictAbs string
	if _, statErr := os.Lstat(deskAbs); statErr == nil {
		conflictAbs = s.preserveConflictPath(seatID, filepath.Dir(deskAbs))
		if renErr := os.Rename(deskAbs, conflictAbs); renErr != nil {
			return "", fmt.Errorf("office: preserve conflicting desk %q before restoring %q: %w", deskAbs, detachedAbs, renErr)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", fmt.Errorf("office: inspect desk %q before restoring %q: %w", deskAbs, detachedAbs, statErr)
	}

	if err := os.Rename(detachedAbs, deskAbs); err != nil {
		return conflictAbs, fmt.Errorf("office: restore detached desk from %q to %q: %w", detachedAbs, deskAbs, err)
	}
	return conflictAbs, nil
}

// rollbackActivatedDesk moves the newly activated desk aside (instead of
// deleting late writes), restores detachedAbs to deskAbs, and cleans up the
// staged tree only if no concurrent writes modified it.
func (s *SuccessionService) rollbackActivatedDesk(seatID, deskAbs, detachedAbs string, stagedSnap map[string]fileFingerprint) error {
	stagedOutAbs := filepath.Join(filepath.Dir(deskAbs), ".tmp-rollback-"+s.nextID())
	if err := os.Rename(deskAbs, stagedOutAbs); err != nil {
		return fmt.Errorf("office: move activated desk %q aside for rollback (original preserved at %s): %w", deskAbs, detachedAbs, err)
	}

	conflictAbs, restoreErr := s.restoreDetachedDesk(seatID, deskAbs, detachedAbs)
	var errs []error
	if restoreErr != nil {
		errs = append(errs, restoreErr, fmt.Errorf("office: rolled-back desk preserved at %s", stagedOutAbs))
		if conflictAbs != "" {
			errs = append(errs, fmt.Errorf("office: conflicting desk preserved at %s", conflictAbs))
		}
		return errors.Join(errs...)
	}
	if conflictAbs != "" {
		errs = append(errs, fmt.Errorf("office: conflicting writes to desk %q during rollback were preserved at %s", seatID, conflictAbs))
	}

	changed, cmpErr := dirDiffersFromSnapshot(stagedOutAbs, stagedSnap)
	if cmpErr != nil || changed {
		preservedPath := s.preserveConflictPath(seatID, filepath.Dir(deskAbs))
		if renErr := os.Rename(stagedOutAbs, preservedPath); renErr != nil {
			preservedPath = stagedOutAbs
		}
		if cmpErr != nil {
			errs = append(errs, fmt.Errorf("office: verify rolled-back desk (preserved at %s): %w", preservedPath, cmpErr))
		} else {
			errs = append(errs, fmt.Errorf("office: late writes to activated desk %q during rollback were preserved at %s", seatID, preservedPath))
		}
		return errors.Join(errs...)
	}

	if rmErr := s.removeDirReportingPath("rolled-back desk", stagedOutAbs); rmErr != nil {
		errs = append(errs, rmErr)
	}
	return errors.Join(errs...)
}

func (s *SuccessionService) rollbackActivatedArchive(seatID, deskAbs, archiveAbs string, deskExisted bool, preservedMetaName string, wroteMeta bool, stagedSnap map[string]fileFingerprint) error {
	stagedOutAbs := filepath.Join(filepath.Dir(deskAbs), ".tmp-rollback-"+s.nextID())
	if err := os.Rename(deskAbs, stagedOutAbs); err != nil {
		return fmt.Errorf("office: move activated desk %q aside for rollback (archive preserved at %s): %w", deskAbs, archiveAbs, err)
	}

	rbErr := s.rollbackArchiveMove(seatID, deskAbs, archiveAbs, "", deskExisted, preservedMetaName, wroteMeta)
	var errs []error
	if rbErr != nil {
		errs = append(errs, rbErr, fmt.Errorf("office: rolled-back desk preserved at %s", stagedOutAbs))
		return errors.Join(errs...)
	}

	changed, cmpErr := dirDiffersFromSnapshot(stagedOutAbs, stagedSnap)
	if cmpErr != nil || changed {
		preservedPath := s.preserveConflictPath(seatID, filepath.Dir(deskAbs))
		if renErr := os.Rename(stagedOutAbs, preservedPath); renErr != nil {
			preservedPath = stagedOutAbs
		}
		if cmpErr != nil {
			errs = append(errs, fmt.Errorf("office: verify rolled-back desk (preserved at %s): %w", preservedPath, cmpErr))
		} else {
			errs = append(errs, fmt.Errorf("office: late writes to activated desk %q during rollback were preserved at %s", seatID, preservedPath))
		}
		return errors.Join(errs...)
	}

	if rmErr := s.removeDirReportingPath("rolled-back desk", stagedOutAbs); rmErr != nil {
		return rmErr
	}
	return nil
}

func (s *SuccessionService) rollbackArchiveMove(seatID, deskAbs, archiveAbs, stagingDeskAbs string, deskExisted bool, preservedMetaName string, wroteMeta bool) error {
	var errs []error
	if stagingDeskAbs != "" {
		if rmErr := s.removeDirReportingPath("staging desk", stagingDeskAbs); rmErr != nil {
			errs = append(errs, rmErr)
		}
	}
	if deskExisted {
		if preservedMetaName != "" {
			preservedPath := filepath.Join(archiveAbs, preservedMetaName)
			metaPath := filepath.Join(archiveAbs, chatMetadataFilename)
			// Always restore the intact predecessor backup rather than deleting it,
			// so a partial write before an error can never leave a damaged file behind.
			if err := os.Rename(preservedPath, metaPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				if remErr := os.Remove(metaPath); remErr != nil && !errors.Is(remErr, os.ErrNotExist) {
					errs = append(errs, fmt.Errorf("office: remove partial metadata %q before restore: %w", metaPath, remErr))
				}
				if retryErr := os.Rename(preservedPath, metaPath); retryErr != nil && !errors.Is(retryErr, os.ErrNotExist) {
					errs = append(errs, fmt.Errorf("office: restore predecessor metadata from %q to %q: %w", preservedPath, metaPath, retryErr))
				}
			}
		} else if wroteMeta {
			metaPath := filepath.Join(archiveAbs, chatMetadataFilename)
			if remErr := os.Remove(metaPath); remErr != nil && !errors.Is(remErr, os.ErrNotExist) {
				errs = append(errs, fmt.Errorf("office: remove written metadata %q: %w", metaPath, remErr))
			}
		}
		conflictAbs, err := s.restoreDetachedDesk(seatID, deskAbs, archiveAbs)
		if err != nil {
			if conflictAbs != "" {
				errs = append(errs, fmt.Errorf("%w (conflicting desk preserved at %s)", err, conflictAbs))
			} else {
				errs = append(errs, err)
			}
		} else if conflictAbs != "" {
			errs = append(errs, fmt.Errorf("office: conflicting writes to desk %q during archive rollback were preserved at %s", seatID, conflictAbs))
		}
		return errors.Join(errs...)
	}
	if rmErr := s.removeDirReportingPath("uncommitted archive", archiveAbs); rmErr != nil {
		errs = append(errs, rmErr)
	}
	return errors.Join(errs...)
}

func pathExistsNoFollow(p string) (bool, error) {
	_, err := os.Lstat(p)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

type handoverData struct {
	SeatID            string
	SuccessionID      string
	Mode              SuccessionMode
	Timestamp         time.Time
	OldConversationID string
	NewConversationID string
	ArchiveID         string
	SelectedFolders   []string
	HandoverNote      string
}

func formatHandoverMarkdown(d handoverData) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Seat Handover: %s\n\n", d.SeatID)
	fmt.Fprintf(&b, "- **Succession ID:** %s\n", d.SuccessionID)
	fmt.Fprintf(&b, "- **Mode:** %s\n", d.Mode)
	fmt.Fprintf(&b, "- **Timestamp (UTC):** %s\n", d.Timestamp.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "- **Previous Conversation ID:** %s\n", d.OldConversationID)
	fmt.Fprintf(&b, "- **Current Conversation ID:** %s\n", d.NewConversationID)
	if d.ArchiveID != "" {
		fmt.Fprintf(&b, "- **Predecessor Archive ID:** %s (requires CEO `GrantArchiveRead` permission to access)\n", d.ArchiveID)
	}
	if len(d.SelectedFolders) > 0 {
		fmt.Fprintf(&b, "- **Carried-Over Folders:** %s\n", strings.Join(d.SelectedFolders, ", "))
	}
	b.WriteString("\n## Handover Note\n\n")
	if strings.TrimSpace(d.HandoverNote) != "" {
		b.WriteString(strings.TrimSpace(d.HandoverNote))
	} else {
		b.WriteString("No additional handover note provided.")
	}
	b.WriteString("\n")
	return b.String()
}

func formatHandoverAppendSection(d handoverData) string {
	var b strings.Builder
	b.WriteString("\n---\n\n")
	fmt.Fprintf(&b, "## Handover Update (%s, %s)\n\n", d.Timestamp.UTC().Format(time.RFC3339), d.SuccessionID)
	fmt.Fprintf(&b, "- **Mode:** %s\n", d.Mode)
	fmt.Fprintf(&b, "- **Conversation ID:** %s\n\n", d.NewConversationID)
	b.WriteString(strings.TrimSpace(d.HandoverNote))
	b.WriteString("\n")
	return b.String()
}

func (s *SuccessionService) writeFileAtomic(root *os.Root, name string, data []byte, perm os.FileMode) error {
	if s.writeAtomic != nil {
		return s.writeAtomic(root, name, data, perm)
	}
	return writeFileAtomicInRoot(root, name, data, perm)
}

func (s *SuccessionService) writeOrAppendHandover(seatID string, d handoverData, appendIfExists bool) ([]byte, os.FileMode, bool, error) {
	root, err := s.openSafeDir([]string{".office", "desks", seatID})
	if err != nil {
		return nil, 0, false, err
	}
	defer root.Close()

	var prev []byte
	perm := os.FileMode(0o644)
	existed := false
	info, err := root.Lstat(handoverFilename)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 || !info.Mode().IsRegular() {
			return nil, 0, false, fmt.Errorf("%w: %s is not a regular file", ErrUnsafePath, handoverFilename)
		}
		if p := info.Mode().Perm(); p != 0 {
			perm = p
		}
		f, openErr := root.Open(handoverFilename)
		if openErr != nil {
			return nil, 0, false, fmt.Errorf("office: read existing %s: %w", handoverFilename, openErr)
		}
		prev, err = io.ReadAll(f)
		_ = f.Close()
		if err != nil {
			return nil, 0, false, fmt.Errorf("office: read existing %s: %w", handoverFilename, err)
		}
		existed = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, 0, false, fmt.Errorf("office: inspect %s: %w", handoverFilename, err)
	}

	var content string
	if existed && appendIfExists {
		content = string(prev) + formatHandoverAppendSection(d)
	} else {
		content = formatHandoverMarkdown(d)
	}

	if err := s.writeFileAtomic(root, handoverFilename, []byte(content), perm); err != nil {
		return nil, 0, false, fmt.Errorf("office: write %s: %w", handoverFilename, err)
	}
	return prev, perm, existed, nil
}

func (s *SuccessionService) rollbackHandover(seatID string, prev []byte, perm os.FileMode, existed bool) error {
	root, err := s.openSafeDir([]string{".office", "desks", seatID})
	if err != nil {
		return fmt.Errorf("office: rollback handover for %q: %w", seatID, err)
	}
	defer root.Close()
	if existed {
		if perm == 0 {
			perm = 0o644
		}
		if err := s.writeFileAtomic(root, handoverFilename, prev, perm); err != nil {
			return fmt.Errorf("office: rollback handover %s for %q: %w", handoverFilename, seatID, err)
		}
		return nil
	}
	if err := root.Remove(handoverFilename); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("office: remove handover %s during rollback for %q: %w", handoverFilename, seatID, err)
	}
	return nil
}

func writeFileInRoot(root *os.Root, name string, data []byte, perm os.FileMode) error {
	f, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// writeFileAtomicInRoot writes data to a unique temporary file inside root and
// renames it into place so a failed or partial write never damages an existing file.
func writeFileAtomicInRoot(root *os.Root, name string, data []byte, perm os.FileMode) error {
	var tmpName string
	var f *os.File
	for range 16 {
		var buf [8]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return fmt.Errorf("generate temp filename: %w", err)
		}
		candidate := fmt.Sprintf("%s.tmp-%s", name, hex.EncodeToString(buf[:]))
		opened, err := root.OpenFile(candidate, os.O_CREATE|os.O_WRONLY|os.O_EXCL, perm)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		tmpName = candidate
		f = opened
		break
	}
	if f == nil {
		return fmt.Errorf("could not create unique temp file for %q", name)
	}
	cleanup := func() { _ = root.Remove(tmpName) }
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		cleanup()
		return err
	}
	if runtime.GOOS != "windows" {
		if err := f.Chmod(perm); err != nil {
			_ = f.Close()
			cleanup()
			return err
		}
	}
	if err := f.Close(); err != nil {
		cleanup()
		return err
	}
	if err := root.Rename(tmpName, name); err != nil {
		cleanup()
		return err
	}
	return nil
}

// ensureDirSegments creates each segment under workspaceRoot one level at a time
// through os.Root, failing closed if any segment is a symlink, irregular entry,
// or non-directory.
func (s *SuccessionService) ensureDirSegments(segments []string) error {
	cur, err := s.openWorkspaceRoot()
	if err != nil {
		return err
	}
	defer func() {
		if cur != nil {
			_ = cur.Close()
		}
	}()

	for _, seg := range segments {
		info, statErr := cur.Lstat(seg)
		if errors.Is(statErr, os.ErrNotExist) {
			if mkErr := cur.Mkdir(seg, 0o755); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
				return fmt.Errorf("office: create directory segment %q: %w", seg, mkErr)
			}
			info, statErr = cur.Lstat(seg)
		}
		if statErr != nil {
			return fmt.Errorf("office: inspect directory segment %q: %w", seg, statErr)
		}
		if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 || !info.IsDir() {
			return fmt.Errorf("%w: directory segment %q is not a real directory", ErrUnsafePath, seg)
		}
		next, openErr := cur.OpenRoot(seg)
		if openErr != nil {
			return fmt.Errorf("office: open directory segment %q: %w", seg, openErr)
		}
		_ = cur.Close()
		cur = next
	}
	return nil
}

// openSafeDir descends from workspaceRoot through existing segments via os.Root,
// verifying every segment is a real directory (not a symlink or irregular entry).
func (s *SuccessionService) openSafeDir(segments []string) (*os.Root, error) {
	cur, err := s.openWorkspaceRoot()
	if err != nil {
		return nil, err
	}

	for _, seg := range segments {
		info, statErr := cur.Lstat(seg)
		if statErr != nil {
			_ = cur.Close()
			return nil, statErr
		}
		if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 || !info.IsDir() {
			_ = cur.Close()
			return nil, fmt.Errorf("%w: segment %q is not a real directory", ErrUnsafePath, seg)
		}
		next, openErr := cur.OpenRoot(seg)
		_ = cur.Close()
		if openErr != nil {
			return nil, fmt.Errorf("office: open directory segment %q: %w", seg, openErr)
		}
		cur = next
	}
	return cur, nil
}

func (s *SuccessionService) openWorkspaceRoot() (*os.Root, error) {
	info, err := os.Lstat(s.workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("office: inspect workspace root: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 || !info.IsDir() {
		return nil, fmt.Errorf("%w: workspace root is not a real directory", ErrUnsafePath)
	}
	root, err := os.OpenRoot(s.workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("office: open workspace root: %w", err)
	}
	return root, nil
}

// validateDeskTree checks that every file and folder inside a seat's desk is a
// regular file or real directory (no symlinks, junctions, FIFOs, or sockets).
func (s *SuccessionService) validateDeskTree(seatID string) error {
	root, err := s.openSafeDir([]string{".office", "desks", seatID})
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	return validateRootTree(root, ".")
}

func validateRootTree(root *os.Root, relDir string) error {
	f, err := root.Open(relDir)
	if err != nil {
		return fmt.Errorf("office: open dir %q: %w", relDir, err)
	}
	entries, readErr := f.ReadDir(-1)
	_ = f.Close()
	if readErr != nil {
		return fmt.Errorf("office: read dir %q: %w", relDir, readErr)
	}

	for _, entry := range entries {
		child := entry.Name()
		if relDir != "." {
			child = relDir + "/" + child
		}
		info, statErr := root.Lstat(child)
		if statErr != nil {
			return fmt.Errorf("office: stat %q: %w", child, statErr)
		}
		mode := info.Mode()
		if mode&os.ModeSymlink != 0 || mode&os.ModeIrregular != 0 {
			return fmt.Errorf("%w: symlink or irregular entry %q not permitted", ErrUnsafePath, child)
		}
		if info.IsDir() {
			if err := validateRootTree(root, child); err != nil {
				return err
			}
			continue
		}
		if !mode.IsRegular() {
			return fmt.Errorf("%w: non-regular file %q not permitted", ErrUnsafePath, child)
		}
	}
	return nil
}

func (s *SuccessionService) nextID() string {
	if s.newID != nil {
		if id := strings.TrimSpace(s.newID()); id != "" {
			return id
		}
	}
	return defaultRandomID()
}

func defaultRandomID() string {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		panic(fmt.Sprintf("office: crypto/rand failed: %v", err))
	}
	return hex.EncodeToString(buf[:])
}

func isValidMode(mode SuccessionMode) bool {
	switch mode {
	case SuccessionInherit, SuccessionArchive, SuccessionSelective:
		return true
	default:
		return false
	}
}

func validateSegment(field, value string) error {
	if value == "" || strings.TrimSpace(value) != value {
		return fmt.Errorf("%w: %s %q cannot be empty or have surrounding whitespace", ErrInvalidSuccession, field, value)
	}
	if reason := unsafeSegmentReason(value); reason != "" {
		return fmt.Errorf("%w: %s %q %s", ErrUnsafePath, field, value, reason)
	}
	return nil
}

func unsafeSegmentReason(seg string) string {
	if seg == "" || seg == "." || seg == ".." {
		return "must be a single safe path segment"
	}
	if strings.ContainsAny(seg, `/\:<>|?*"`) {
		return "contains forbidden path character"
	}
	for _, r := range seg {
		if r < 0x20 {
			return "contains control character"
		}
	}
	if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
		return "must not end with a dot or space"
	}
	if isWindowsReservedName(seg) {
		return "is a Windows reserved device name"
	}
	return ""
}

func isWindowsReservedName(seg string) bool {
	base := seg
	if idx := strings.IndexByte(base, '.'); idx >= 0 {
		base = base[:idx]
	}
	base = strings.TrimRight(base, " ")
	switch strings.ToUpper(base) {
	case "CON", "CONIN$", "CONOUT$", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}
