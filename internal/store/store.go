package store

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// DefaultDBPath is the standard path for the Cyber Office SQLite database.
var DefaultDBPath = filepath.Join(".office", "office.db")

const (
	// Fixed-width UTC RFC3339Nano format so SQLite text comparisons match exact time order.
	timeLayout = "2006-01-02T15:04:05.000000000Z"

	defaultBusyTimeoutMS = 10000
	defaultReadPoolMin   = 4

	// Default upper bound on how long past expires_at an expired merge claim
	// whose owner PID still appears alive is protected from reclamation/pruning.
	defaultMaxMergeClaimLiveOwnerGrace = 2 * time.Minute
)

var (
	// ErrNotFound is returned when a requested row does not exist.
	ErrNotFound = errors.New("store: record not found")
	// ErrInvalidInput is returned when a caller passes missing or invalid fields.
	ErrInvalidInput = errors.New("store: invalid input")
	// ErrCEOOnly is returned when a CEO-only action is attempted by another actor.
	ErrCEOOnly = errors.New("store: action requires ceo actor")
	// ErrConflict is returned when an atomic state transition violates a uniqueness or lock rule.
	ErrConflict = errors.New("store: state conflict")
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Store wraps the SQLite database connections for Cyber Office state and events.
// Writes serialize through writeDB (one connection with immediate transactions)
// while reads run concurrently through readDB in WAL mode.
type Store struct {
	path    string
	writeDB *sql.DB
	readDB  *sql.DB
	now     func() time.Time

	policyMu                 sync.RWMutex
	mergeClaimOwnerAlive     func(pid int) bool
	mergeClaimLiveOwnerGrace time.Duration
}

// SetMergeClaimOwnerPolicy configures the process-liveness check and optional
// maximum grace window past expires_at used when deciding whether an expired
// handoff_merge_claims row may be reclaimed or pruned. When maxGrace <= 0, the
// default cap (defaultMaxMergeClaimLiveOwnerGrace) is applied.
func (s *Store) SetMergeClaimOwnerPolicy(isOwnerAlive func(pid int) bool, maxGrace time.Duration) {
	if s == nil {
		return
	}
	s.policyMu.Lock()
	s.mergeClaimOwnerAlive = isOwnerAlive
	s.mergeClaimLiveOwnerGrace = maxGrace
	s.policyMu.Unlock()
}

func (s *Store) mergeClaimOwnerPolicy() (func(pid int) bool, time.Duration) {
	if s == nil {
		return nil, 0
	}
	s.policyMu.RLock()
	fn := s.mergeClaimOwnerAlive
	grace := s.mergeClaimLiveOwnerGrace
	s.policyMu.RUnlock()
	return fn, grace
}

type migration struct {
	version int
	name    string
	sql     string
}

// Open opens or creates the SQLite database at path, creates missing parent
// folders, turns on WAL mode, foreign keys, and busy timeout, and applies all
// embedded SQL migrations.
func Open(ctx context.Context, path string) (*Store, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: database path is required", ErrInvalidInput)
	}

	inMemory := trimmed == ":memory:"
	resolvedPath := trimmed
	if !inMemory {
		absPath, err := filepath.Abs(trimmed)
		if err != nil {
			return nil, fmt.Errorf("store: resolve path %q: %w", trimmed, err)
		}
		if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
			return nil, fmt.Errorf("store: create parent directory: %w", err)
		}
		resolvedPath = absPath
	}

	writeDSN := buildDSN(resolvedPath, inMemory, false)
	writeDB, err := sql.Open("sqlite", writeDSN)
	if err != nil {
		return nil, fmt.Errorf("store: open write connection: %w", err)
	}
	// A single write connection avoids intra-process write lock contention.
	writeDB.SetMaxOpenConns(1)
	writeDB.SetMaxIdleConns(1)
	writeDB.SetConnMaxLifetime(0)

	if err := writeDB.PingContext(ctx); err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("store: ping write connection: %w", err)
	}

	st := &Store{
		path:    resolvedPath,
		writeDB: writeDB,
		readDB:  writeDB,
		now:     func() time.Time { return time.Now().UTC() },
	}

	if err := st.Migrate(ctx); err != nil {
		_ = writeDB.Close()
		return nil, err
	}

	if !inMemory {
		readDSN := buildDSN(resolvedPath, false, true)
		readDB, err := sql.Open("sqlite", readDSN)
		if err != nil {
			_ = writeDB.Close()
			return nil, fmt.Errorf("store: open read connection: %w", err)
		}
		maxReaders := runtime.NumCPU()
		if maxReaders < defaultReadPoolMin {
			maxReaders = defaultReadPoolMin
		}
		readDB.SetMaxOpenConns(maxReaders)
		readDB.SetMaxIdleConns(defaultReadPoolMin)
		readDB.SetConnMaxLifetime(0)

		if err := readDB.PingContext(ctx); err != nil {
			_ = readDB.Close()
			_ = writeDB.Close()
			return nil, fmt.Errorf("store: ping read connection: %w", err)
		}
		st.readDB = readDB
	}

	return st, nil
}

// Close closes the read and write database pools.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	var errs []error
	if s.readDB != nil && s.readDB != s.writeDB {
		if err := s.readDB.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if s.writeDB != nil {
		if err := s.writeDB.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Path returns the resolved database path.
func (s *Store) Path() string {
	return s.path
}

// Migrate runs every embedded SQL migration that has not yet been recorded in
// schema_migrations. Running it more than once is safe and leaves data intact.
func (s *Store) Migrate(ctx context.Context) error {
	migs, err := loadMigrations()
	if err != nil {
		return err
	}

	if err := s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			CREATE TABLE IF NOT EXISTS schema_migrations (
				version    INTEGER PRIMARY KEY,
				name       TEXT NOT NULL,
				applied_at TEXT NOT NULL
			);
		`)
		return err
	}); err != nil {
		return fmt.Errorf("store: ensure schema_migrations: %w", err)
	}

	for _, m := range migs {
		if err := s.withTx(ctx, func(tx *sql.Tx) error {
			var existing int
			err := tx.QueryRowContext(
				ctx,
				`SELECT version FROM schema_migrations WHERE version = ?`,
				m.version,
			).Scan(&existing)
			if err == nil {
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("check migration %d: %w", m.version, err)
			}

			if _, err := tx.ExecContext(ctx, m.sql); err != nil {
				return fmt.Errorf("apply migration %s: %w", m.name, err)
			}
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
				m.version,
				m.name,
				formatTime(s.now()),
			); err != nil {
				return fmt.Errorf("record migration %s: %w", m.name, err)
			}
			return nil
		}); err != nil {
			return fmt.Errorf("store: migrate %s: %w", m.name, err)
		}
	}

	return nil
}

// SchemaVersion returns the highest applied migration version, or 0 if none.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var version sql.NullInt64
	err := s.readDB.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migrations`).Scan(&version)
	if err != nil {
		return 0, fmt.Errorf("store: read schema version: %w", err)
	}
	if !version.Valid {
		return 0, nil
	}
	return int(version.Int64), nil
}

func buildDSN(path string, inMemory, readOnly bool) string {
	q := url.Values{}
	q.Set("_busy_timeout", strconv.Itoa(defaultBusyTimeoutMS))
	q.Set("_foreign_keys", "on")

	if readOnly {
		q.Set("_query_only", "on")
	} else {
		if !inMemory {
			q.Set("_journal_mode", "WAL")
			q.Set("_synchronous", "NORMAL")
		}
		q.Set("_txlock", "immediate")
	}

	if inMemory {
		return ":memory:?" + q.Encode()
	}

	u := url.URL{
		Scheme:   "file",
		Path:     fileURIPath(path),
		RawQuery: q.Encode(),
	}
	return u.String()
}

// fileURIPath turns a filesystem path into a file URI path.
// Drive-letter paths get a leading "/" so SQLite sees file:///C:/... instead
// of reading "C:" as the URI authority.
func fileURIPath(path string) string {
	p := filepath.ToSlash(path)
	if len(p) >= 2 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) &&
		p[1] == ':' && (len(p) == 2 || p[2] == '/') {
		return "/" + p
	}
	return p
}

func loadMigrations() ([]migration, error) {
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		return nil, fmt.Errorf("store: read embedded migrations: %w", err)
	}

	seen := make(map[int]string, len(entries))
	migs := make([]migration, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		version, err := parseMigrationVersion(entry.Name())
		if err != nil {
			return nil, err
		}
		if prev, exists := seen[version]; exists {
			return nil, fmt.Errorf("store: duplicate migration version %d (%s and %s)", version, prev, entry.Name())
		}
		raw, err := fs.ReadFile(migrationsFS, "migrations/"+entry.Name())
		if err != nil {
			return nil, fmt.Errorf("store: read migration %s: %w", entry.Name(), err)
		}
		seen[version] = entry.Name()
		migs = append(migs, migration{
			version: version,
			name:    entry.Name(),
			sql:     string(raw),
		})
	}

	sort.Slice(migs, func(i, j int) bool {
		return migs[i].version < migs[j].version
	})
	return migs, nil
}

func parseMigrationVersion(filename string) (int, error) {
	prefix, _, ok := strings.Cut(filename, "_")
	if !ok || prefix == "" {
		return 0, fmt.Errorf("store: invalid migration filename %q", filename)
	}
	v, err := strconv.Atoi(prefix)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("store: invalid migration version in %q", filename)
	}
	return v, nil
}

func (s *Store) withTx(ctx context.Context, fn func(tx *sql.Tx) error) (err error) {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin tx: %w", err)
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	if err = fn(tx); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: commit tx: %w", err)
	}
	return nil
}

func (s *Store) appendEventTx(
	ctx context.Context,
	tx *sql.Tx,
	eventType, entityType, entityID, actor string,
	payload any,
) (Event, error) {
	if strings.TrimSpace(eventType) == "" {
		return Event{}, fmt.Errorf("%w: event_type is required", ErrInvalidInput)
	}
	if strings.TrimSpace(actor) == "" {
		return Event{}, fmt.Errorf("%w: actor is required", ErrInvalidInput)
	}

	rawPayload, err := marshalPayload(payload)
	if err != nil {
		return Event{}, err
	}

	now := s.now().UTC()
	nowStr := formatTime(now)

	res, err := tx.ExecContext(
		ctx,
		`INSERT INTO events (event_type, entity_type, entity_id, actor, payload, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		eventType,
		entityType,
		entityID,
		actor,
		string(rawPayload),
		nowStr,
	)
	if err != nil {
		return Event{}, fmt.Errorf("store: insert event %q: %w", eventType, err)
	}

	seq, err := res.LastInsertId()
	if err != nil {
		return Event{}, fmt.Errorf("store: read event seq: %w", err)
	}

	return Event{
		Seq:        seq,
		EventType:  eventType,
		EntityType: entityType,
		EntityID:   entityID,
		Actor:      actor,
		Payload:    rawPayload,
		CreatedAt:  now,
	}, nil
}

func marshalPayload(payload any) (json.RawMessage, error) {
	if payload == nil {
		return json.RawMessage(`{}`), nil
	}
	if raw, ok := payload.(json.RawMessage); ok {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			return json.RawMessage(`{}`), nil
		}
		if !json.Valid(trimmed) {
			return nil, fmt.Errorf("%w: payload is not valid JSON", ErrInvalidInput)
		}
		return append(json.RawMessage(nil), trimmed...), nil
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("%w: marshal payload: %v", ErrInvalidInput, err)
	}
	return json.RawMessage(data), nil
}

func normalizeJSON(raw json.RawMessage, fallback string) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return fallback, nil
	}
	if !json.Valid(trimmed) {
		return "", fmt.Errorf("%w: invalid JSON field", ErrInvalidInput)
	}
	return string(trimmed), nil
}

func formatTime(t time.Time) string {
	return t.UTC().Format(timeLayout)
}

func parseTime(raw string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("store: parse timestamp %q: %w", raw, err)
	}
	return t.UTC(), nil
}

func nullableString(s string) sql.NullString {
	if strings.TrimSpace(s) == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func nullableTime(t *time.Time) sql.NullString {
	if t == nil || t.IsZero() {
		return sql.NullString{}
	}
	return sql.NullString{String: formatTime(*t), Valid: true}
}

func parseOptionalTime(ns sql.NullString) (*time.Time, error) {
	if !ns.Valid || strings.TrimSpace(ns.String) == "" {
		return nil, nil
	}
	t, err := parseTime(ns.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}
