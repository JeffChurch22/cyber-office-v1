package inference

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	sliceSumTolerance = 1e-6
	// DefaultMaxQuotaAge is the maximum age of a quota snapshot before
	// EvaluateStart treats quota state as stale and blocks new starts.
	DefaultMaxQuotaAge = 5 * time.Minute
)

// Department identifies a Cyber Office department in the Layer-2 budget ledger.
type Department string

const (
	DeptBackend       Department = "backend"
	DeptFrontend      Department = "frontend"
	DeptQA            Department = "qa"
	DeptChartersAudit Department = "charters-audit"
	DeptBoss          Department = "boss"
)

// BrakeLevel is the soft-brake stage active for a department or request.
type BrakeLevel string

const (
	BrakeNormal   BrakeLevel = "normal"
	BrakeDownTier BrakeLevel = "down_tier"
	BrakeDrain    BrakeLevel = "drain"
	BrakePark     BrakeLevel = "park"
)

var (
	ErrUnknownDepartment   = errors.New("budget: unknown department")
	ErrProtectedDepartment = errors.New("budget: cannot borrow quota from protected department")
	ErrBorrowNotApproved   = errors.New("budget: cross-department borrow knock is not approved")
	ErrInsufficientSlice   = errors.New("budget: lending department has insufficient unused slice")
)

// DepartmentBudget configures one department's share of the usable quota pool.
type DepartmentBudget struct {
	SlicePct  float64 `yaml:"slice_pct" json:"slice_pct"`
	Protected bool    `yaml:"protected,omitempty" json:"protected,omitempty"`
}

// BudgetConfig configures the 3-layer budget ledger and department brakes.
type BudgetConfig struct {
	FiveHourReservePct  float64                         `yaml:"five_hour_reserve_pct" json:"five_hour_reserve_pct"`
	WeeklyReservePct    float64                         `yaml:"weekly_reserve_pct" json:"weekly_reserve_pct"`
	Departments         map[Department]DepartmentBudget `yaml:"departments" json:"departments"`
	PerTicketCapUSD     float64                         `yaml:"per_ticket_cap_usd,omitempty" json:"per_ticket_cap_usd,omitempty"`
	PerSeatCapUSD       float64                         `yaml:"per_seat_cap_usd,omitempty" json:"per_seat_cap_usd,omitempty"`
	SoftBrakePct        float64                         `yaml:"soft_brake_pct" json:"soft_brake_pct"`
	DrainBrakePct       float64                         `yaml:"drain_brake_pct" json:"drain_brake_pct"`
	ParkBrakePct        float64                         `yaml:"park_brake_pct" json:"park_brake_pct"`
	MaxQuotaAge         time.Duration                   `yaml:"max_quota_age,omitempty" json:"max_quota_age,omitempty"`
	AllowMissingQuota   bool                            `yaml:"allow_missing_quota,omitempty" json:"allow_missing_quota,omitempty"`
	PaidOveragesEnabled bool                            `yaml:"paid_overages_enabled" json:"paid_overages_enabled"`
}

// DefaultBudgetConfig returns a fresh copy of the default CO-006 3-layer
// budget settings: 10% 5-hour and weekly reserve floors, department slices
// summing to 100% (with protected QA), 70%/90%/100% brakes, and paid overages off.
func DefaultBudgetConfig() BudgetConfig {
	return BudgetConfig{
		FiveHourReservePct: 10,
		WeeklyReservePct:   10,
		Departments: map[Department]DepartmentBudget{
			DeptBackend:       {SlicePct: 35, Protected: false},
			DeptFrontend:      {SlicePct: 30, Protected: false},
			DeptQA:            {SlicePct: 15, Protected: true},
			DeptChartersAudit: {SlicePct: 10, Protected: false},
			DeptBoss:          {SlicePct: 10, Protected: false},
		},
		SoftBrakePct:        70,
		DrainBrakePct:       90,
		ParkBrakePct:        100,
		MaxQuotaAge:         DefaultMaxQuotaAge,
		AllowMissingQuota:   false,
		PaidOveragesEnabled: false,
	}
}

// Validate checks reserve floors, department slices, brake thresholds, and caps.
func (c BudgetConfig) Validate() error {
	for _, f := range []struct {
		name string
		v    float64
	}{
		{"five_hour_reserve_pct", c.FiveHourReservePct},
		{"weekly_reserve_pct", c.WeeklyReservePct},
	} {
		if math.IsNaN(f.v) || math.IsInf(f.v, 0) || f.v < 0 || f.v >= 100 {
			return fmt.Errorf("budget: %s must be finite and in [0, 100) (got %v)", f.name, f.v)
		}
	}
	if c.MaxQuotaAge < 0 {
		return fmt.Errorf("budget: max_quota_age must not be negative (got %v)", c.MaxQuotaAge)
	}
	for _, f := range []struct {
		name string
		v    float64
	}{
		{"per_ticket_cap_usd", c.PerTicketCapUSD},
		{"per_seat_cap_usd", c.PerSeatCapUSD},
	} {
		if math.IsNaN(f.v) || math.IsInf(f.v, 0) || f.v < 0 {
			return fmt.Errorf("budget: %s must be finite and non-negative (got %v)", f.name, f.v)
		}
	}
	for _, f := range []struct {
		name string
		v    float64
	}{
		{"soft_brake_pct", c.SoftBrakePct},
		{"drain_brake_pct", c.DrainBrakePct},
		{"park_brake_pct", c.ParkBrakePct},
	} {
		if math.IsNaN(f.v) || math.IsInf(f.v, 0) || f.v <= 0 || f.v > 100 {
			return fmt.Errorf("budget: %s must be finite and in (0, 100] (got %v)", f.name, f.v)
		}
	}
	if !(c.SoftBrakePct < c.DrainBrakePct && c.DrainBrakePct < c.ParkBrakePct) {
		return fmt.Errorf("budget: brakes must satisfy soft (%v) < drain (%v) < park (%v)",
			c.SoftBrakePct, c.DrainBrakePct, c.ParkBrakePct)
	}
	if len(c.Departments) == 0 {
		return errors.New("budget: departments must not be empty")
	}
	names := make([]string, 0, len(c.Departments))
	for d := range c.Departments {
		names = append(names, string(d))
	}
	sort.Strings(names)

	var sum float64
	for _, name := range names {
		if name == "" || strings.TrimSpace(name) != name {
			return fmt.Errorf("budget: invalid department name %q", name)
		}
		b := c.Departments[Department(name)]
		if math.IsNaN(b.SlicePct) || math.IsInf(b.SlicePct, 0) || b.SlicePct <= 0 || b.SlicePct > 100 {
			return fmt.Errorf("budget: department %q slice_pct must be finite and in (0, 100] (got %v)", name, b.SlicePct)
		}
		sum += b.SlicePct
	}
	if math.Abs(sum-100) > sliceSumTolerance {
		return fmt.Errorf("budget: department slices must sum to 100%% (got %.4f%%)", sum)
	}
	return nil
}

// DownTierModel drops a routine Gemini 4 model one step down the ladder:
// Neon -> Hydrogen -> Helium. It returns the model unchanged and false when no
// lower routine tier applies.
func DownTierModel(model string) (string, bool) {
	switch {
	case model == "gemini-4-neon":
		return "gemini-4-hydrogen", true
	case strings.HasPrefix(model, "gemini-4-neon-"):
		return "gemini-4-hydrogen-" + strings.TrimPrefix(model, "gemini-4-neon-"), true
	case model == "gemini-4-hydrogen":
		return "gemini-helium", true
	case strings.HasPrefix(model, "gemini-4-hydrogen-"):
		return "gemini-helium-" + strings.TrimPrefix(model, "gemini-4-hydrogen-"), true
	default:
		return model, false
	}
}

// StartRequest asks the ledger whether a job may start (or continue) and which
// model and parallel-job limit to use.
type StartRequest struct {
	Department         Department
	TicketID           string
	SeatID             string
	RequestedModel     string
	Routine            bool
	CurrentConcurrency int
	InFlight           bool
}

// StartDecision is the ledger's enforcement verdict for a StartRequest.
type StartDecision struct {
	Allowed            bool       `json:"allowed"`
	Brake              BrakeLevel `json:"brake"`
	EffectiveModel     string     `json:"effective_model"`
	DownTiered         bool       `json:"down_tiered"`
	RecommendedMaxJobs int        `json:"recommended_max_jobs"`
	DepartmentUtilPct  float64    `json:"department_util_pct"`
	ReserveFloorHit    bool       `json:"reserve_floor_hit,omitempty"`
	QuotaStale         bool       `json:"quota_stale,omitempty"`
	TicketCapHit       bool       `json:"ticket_cap_hit,omitempty"`
	SeatCapHit         bool       `json:"seat_cap_hit,omitempty"`
	BorrowRequired     bool       `json:"borrow_required,omitempty"`
	UsingPaidOverage   bool       `json:"using_paid_overage,omitempty"`
	Reason             string     `json:"reason,omitempty"`
}

// BorrowRequest represents a cross-department budget-borrow knock.
// AmountPct is measured in slice percentage points of the usable quota pool.
type BorrowRequest struct {
	ID         string          `json:"id"`
	From       Department      `json:"from"`
	To         Department      `json:"to"`
	Window     QuotaWindowKind `json:"window"`
	AmountPct  float64         `json:"amount_pct"`
	Reason     string          `json:"reason,omitempty"`
	Approved   bool            `json:"approved"`
	ApprovedBy string          `json:"approved_by,omitempty"`
}

// RunRecord describes one completed inference run to record in the ledger.
type RunRecord struct {
	Timestamp        time.Time
	RunID            string
	Department       Department
	SeatID           string
	TicketID         string
	Model            string
	Usage            Usage
	FiveHourQuotaPct float64
	WeeklyQuotaPct   float64
}

// ShadowCostEntry is the logged shadow USD cost entry for one run.
type ShadowCostEntry struct {
	Timestamp        time.Time  `json:"timestamp"`
	RunID            string     `json:"run_id"`
	Department       Department `json:"department"`
	SeatID           string     `json:"seat_id"`
	TicketID         string     `json:"ticket_id"`
	Model            string     `json:"model"`
	Usage            Usage      `json:"usage"`
	ShadowCostUSD    float64    `json:"shadow_cost_usd"`
	CostKnown        bool       `json:"cost_known"`
	FiveHourQuotaPct float64    `json:"five_hour_quota_pct,omitempty"`
	WeeklyQuotaPct   float64    `json:"weekly_quota_pct,omitempty"`
}

// CostTotals aggregates shadow USD costs and tokens for a seat, ticket, or department.
type CostTotals struct {
	Runs            int     `json:"runs"`
	ShadowCostUSD   float64 `json:"shadow_cost_usd"`
	UnknownCostRuns int     `json:"unknown_cost_runs,omitempty"`
	InputTokens     int     `json:"input_tokens"`
	CacheReadTokens int     `json:"cache_read_tokens"`
	OutputTokens    int     `json:"output_tokens"`
	ThinkingTokens  int     `json:"thinking_tokens"`
}

func (t *CostTotals) add(entry ShadowCostEntry) {
	t.Runs++
	if entry.CostKnown {
		t.ShadowCostUSD += entry.ShadowCostUSD
	} else {
		t.UnknownCostRuns++
	}
	t.InputTokens += entry.Usage.InputTokens
	t.CacheReadTokens += entry.Usage.CacheReadTokens
	t.OutputTokens += entry.Usage.OutputTokens
	t.ThinkingTokens += entry.Usage.ThinkingTokens
}

// LedgerSummary is a point-in-time rollup across all runs, departments, tickets, and seats.
type LedgerSummary struct {
	Total        CostTotals                `json:"total"`
	ByDepartment map[Department]CostTotals `json:"by_department"`
	ByTicket     map[string]CostTotals     `json:"by_ticket"`
	BySeat       map[string]CostTotals     `json:"by_seat"`
}

// BudgetLedgerOption configures a BudgetLedger.
type BudgetLedgerOption func(*BudgetLedger)

// WithBudgetPriceTable sets the price table used to compute shadow USD costs.
func WithBudgetPriceTable(prices PriceTable) BudgetLedgerOption {
	return func(l *BudgetLedger) {
		l.prices = prices
	}
}

// WithBudgetLogWriter sets a writer receiving one JSON line per recorded run.
func WithBudgetLogWriter(w io.Writer) BudgetLedgerOption {
	return func(l *BudgetLedger) {
		l.logWriter = w
	}
}

// WithBudgetClock overrides the wall clock used when RunRecord.Timestamp is zero.
func WithBudgetClock(now func() time.Time) BudgetLedgerOption {
	return func(l *BudgetLedger) {
		if now != nil {
			l.now = now
		}
	}
}

// WithBudgetPoller links a QuotaPoller so calibrated TokensPerPct can convert
// recorded token usage into estimated department quota percentage automatically.
// BudgetLedger only reads calibration from the poller; callers remain
// responsible for calling poller.RecordUsage to avoid double-counting.
func WithBudgetPoller(poller *QuotaPoller) BudgetLedgerOption {
	return func(l *BudgetLedger) {
		l.poller = poller
	}
}

type pendingBurn struct {
	ts  time.Time
	pct float64
}

// BudgetLedger enforces the 3-layer quota budget, graduated department brakes,
// cross-department borrow knocks, and shadow USD cost logging.
type BudgetLedger struct {
	mu        sync.Mutex
	cfg       BudgetConfig
	prices    PriceTable
	logWriter io.Writer
	now       func() time.Time
	poller    *QuotaPoller

	hasQuota            bool
	quota               QuotaSnapshot
	pending5h           []pendingBurn
	pendingWeekly       []pendingBurn
	fiveHourWindowStart time.Time
	weeklyWindowStart   time.Time

	fiveHourUsed     map[Department]float64
	weeklyUsed       map[Department]float64
	fiveHourBorrowed map[Department]float64
	weeklyBorrowed   map[Department]float64
	borrows          []BorrowRequest
	seenBorrowIDs    map[string]struct{}
	pendingLog       []byte

	ticketCaps map[string]float64
	seatCaps   map[string]float64

	runs        []ShadowCostEntry
	seenRunIDs  map[string]ShadowCostEntry
	totalCost   CostTotals
	deptCosts   map[Department]CostTotals
	ticketCosts map[string]CostTotals
	seatCosts   map[string]CostTotals
}

// NewBudgetLedger validates cfg and constructs a BudgetLedger.
func NewBudgetLedger(cfg BudgetConfig, opts ...BudgetLedgerOption) (*BudgetLedger, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	// Copy Departments map so caller mutations cannot race with the ledger.
	depts := make(map[Department]DepartmentBudget, len(cfg.Departments))
	for k, v := range cfg.Departments {
		depts[k] = v
	}
	cfg.Departments = depts

	l := &BudgetLedger{
		cfg:              cfg,
		prices:           DefaultPriceTable(),
		now:              time.Now,
		fiveHourUsed:     make(map[Department]float64),
		weeklyUsed:       make(map[Department]float64),
		fiveHourBorrowed: make(map[Department]float64),
		weeklyBorrowed:   make(map[Department]float64),
		seenBorrowIDs:    make(map[string]struct{}),
		ticketCaps:       make(map[string]float64),
		seatCaps:         make(map[string]float64),
		seenRunIDs:       make(map[string]ShadowCostEntry),
		deptCosts:        make(map[Department]CostTotals),
		ticketCosts:      make(map[string]CostTotals),
		seatCosts:        make(map[string]CostTotals),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(l)
		}
	}
	return l, nil
}

// UpdateQuota applies a new QuotaSnapshot, resetting per-department counters
// and cross-department borrows when windowRolledOver detects a new window.
// Snapshots whose CapturedAt precedes the latest accepted snapshot return
// ErrStaleSnapshot without mutating ledger state. Pending burn entries whose
// timestamps precede the incoming snapshot's CapturedAt are retired across
// first-snapshot, in-window, and rollover updates so both double-counting and
// phantom overestimates clear on a covering snapshot, while runs at or after
// CapturedAt remain pending. On rollover, the new window starts at the prior
// ResetAt (clamped to CapturedAt on early rollovers and never moving before the
// current window start), and recorded runs at or after that start remain
// charged to their department slice.
func (l *BudgetLedger) UpdateQuota(snap QuotaSnapshot) error {
	if err := snap.Validate(); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	if snap.CapturedAt.IsZero() {
		snap.CapturedAt = l.now()
	}
	if l.hasQuota {
		if snap.CapturedAt.Before(l.quota.CapturedAt) {
			return fmt.Errorf("%w: got %s, latest %s", ErrStaleSnapshot,
				snap.CapturedAt.Format(time.RFC3339Nano), l.quota.CapturedAt.Format(time.RFC3339Nano))
		}
		if windowRolledOver(l.quota.FiveHour, snap.FiveHour, snap.CapturedAt) {
			start := rolloverWindowStart(l.quota.FiveHour.ResetAt, snap.CapturedAt, l.fiveHourWindowStart)
			l.rolloverWindowLocked(QuotaWindowFiveHour, start, snap.CapturedAt)
		} else {
			l.pending5h = prunePendingBefore(l.pending5h, snap.CapturedAt)
		}
		if windowRolledOver(l.quota.Weekly, snap.Weekly, snap.CapturedAt) {
			start := rolloverWindowStart(l.quota.Weekly.ResetAt, snap.CapturedAt, l.weeklyWindowStart)
			l.rolloverWindowLocked(QuotaWindowWeekly, start, snap.CapturedAt)
		} else {
			l.pendingWeekly = prunePendingBefore(l.pendingWeekly, snap.CapturedAt)
		}
	} else {
		// First snapshot establishes the baseline; keep runs at or after CapturedAt pending.
		l.pending5h = prunePendingBefore(l.pending5h, snap.CapturedAt)
		l.pendingWeekly = prunePendingBefore(l.pendingWeekly, snap.CapturedAt)
	}
	l.quota = snap
	l.hasQuota = true
	return nil
}

// ResetWindow resets department quota usage, pending post-snapshot burn, and
// borrows for window.
func (l *BudgetLedger) ResetWindow(window QuotaWindowKind) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.resetWindowLocked(window, l.now())
}

func rolloverWindowStart(prevResetAt, capturedAt, currentStart time.Time) time.Time {
	start := prevResetAt
	if start.IsZero() || capturedAt.Before(start) {
		start = capturedAt
	}
	if !currentStart.IsZero() && start.Before(currentStart) {
		start = currentStart
	}
	return start
}

func (l *BudgetLedger) rolloverWindowLocked(window QuotaWindowKind, windowStart, capturedAt time.Time) {
	switch window {
	case QuotaWindowFiveHour:
		kept := prunePendingBefore(l.pending5h, capturedAt)
		l.resetWindowLocked(window, windowStart)
		l.pending5h = kept
		for _, r := range l.runs {
			if r.Department != "" && r.FiveHourQuotaPct > 0 && !r.Timestamp.Before(windowStart) {
				l.fiveHourUsed[r.Department] += r.FiveHourQuotaPct
			}
		}
	case QuotaWindowWeekly:
		kept := prunePendingBefore(l.pendingWeekly, capturedAt)
		l.resetWindowLocked(window, windowStart)
		l.pendingWeekly = kept
		for _, r := range l.runs {
			if r.Department != "" && r.WeeklyQuotaPct > 0 && !r.Timestamp.Before(windowStart) {
				l.weeklyUsed[r.Department] += r.WeeklyQuotaPct
			}
		}
	}
}

func (l *BudgetLedger) resetWindowLocked(window QuotaWindowKind, at time.Time) {
	switch window {
	case QuotaWindowFiveHour:
		clear(l.fiveHourUsed)
		clear(l.fiveHourBorrowed)
		l.pending5h = nil
		l.fiveHourWindowStart = at
	case QuotaWindowWeekly:
		clear(l.weeklyUsed)
		clear(l.weeklyBorrowed)
		l.pendingWeekly = nil
		l.weeklyWindowStart = at
	case QuotaWindowBoth:
		clear(l.fiveHourUsed)
		clear(l.fiveHourBorrowed)
		l.pending5h = nil
		l.fiveHourWindowStart = at
		clear(l.weeklyUsed)
		clear(l.weeklyBorrowed)
		l.pendingWeekly = nil
		l.weeklyWindowStart = at
	}
	l.pruneBorrowsLocked(window)
}

func sumPendingBurn(entries []pendingBurn) float64 {
	var total float64
	for _, e := range entries {
		total += e.pct
	}
	return total
}

func prunePendingBefore(entries []pendingBurn, cutoff time.Time) []pendingBurn {
	if len(entries) == 0 {
		return nil
	}
	kept := entries[:0]
	for _, e := range entries {
		if !e.ts.Before(cutoff) {
			kept = append(kept, e)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

func (l *BudgetLedger) pruneBorrowsLocked(window QuotaWindowKind) {
	if window == QuotaWindowBoth {
		l.borrows = nil
		clear(l.seenBorrowIDs)
		return
	}
	kept := l.borrows[:0]
	for _, b := range l.borrows {
		if b.Window == window {
			delete(l.seenBorrowIDs, b.ID)
			continue
		}
		if b.Window == QuotaWindowBoth {
			if window == QuotaWindowFiveHour {
				b.Window = QuotaWindowWeekly
			} else {
				b.Window = QuotaWindowFiveHour
			}
		}
		kept = append(kept, b)
	}
	clear(l.borrows[len(kept):])
	l.borrows = kept
}

// SetTicketCap sets a shadow USD cap override for a specific ticket (0 clears override).
func (l *BudgetLedger) SetTicketCap(ticketID string, capUSD float64) error {
	if strings.TrimSpace(ticketID) == "" {
		return errors.New("budget: ticketID must not be empty")
	}
	if math.IsNaN(capUSD) || math.IsInf(capUSD, 0) || capUSD < 0 {
		return fmt.Errorf("budget: ticket cap must be finite and non-negative (got %v)", capUSD)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if capUSD == 0 {
		delete(l.ticketCaps, ticketID)
	} else {
		l.ticketCaps[ticketID] = capUSD
	}
	return nil
}

// SetSeatCap sets a shadow USD cap override for a specific seat (0 clears override).
func (l *BudgetLedger) SetSeatCap(seatID string, capUSD float64) error {
	if strings.TrimSpace(seatID) == "" {
		return errors.New("budget: seatID must not be empty")
	}
	if math.IsNaN(capUSD) || math.IsInf(capUSD, 0) || capUSD < 0 {
		return fmt.Errorf("budget: seat cap must be finite and non-negative (got %v)", capUSD)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if capUSD == 0 {
		delete(l.seatCaps, seatID)
	} else {
		l.seatCaps[seatID] = capUSD
	}
	return nil
}

// ApproveBorrow applies an approved cross-department budget-borrow knock.
// Protected departments (such as QA) can never be borrowed from. ID must be
// non-empty and unpadded; retrying an active ID is a no-op until all of its
// borrowed windows roll over.
func (l *BudgetLedger) ApproveBorrow(req BorrowRequest) error {
	if strings.TrimSpace(req.ID) == "" || strings.TrimSpace(req.ID) != req.ID {
		return errors.New("budget: borrow id must not be empty or whitespace-padded")
	}
	if !req.Approved {
		return ErrBorrowNotApproved
	}
	if math.IsNaN(req.AmountPct) || math.IsInf(req.AmountPct, 0) || req.AmountPct <= 0 {
		return fmt.Errorf("budget: borrow amount_pct must be finite and positive (got %v)", req.AmountPct)
	}
	if req.From == req.To {
		return errors.New("budget: cannot borrow quota from the same department")
	}
	if req.Window == "" {
		req.Window = QuotaWindowFiveHour
	}
	if req.Window != QuotaWindowFiveHour && req.Window != QuotaWindowWeekly && req.Window != QuotaWindowBoth {
		return fmt.Errorf("budget: invalid borrow window %q", req.Window)
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if _, seen := l.seenBorrowIDs[req.ID]; seen {
		return nil
	}

	fromCfg, ok := l.cfg.Departments[req.From]
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownDepartment, req.From)
	}
	if _, ok := l.cfg.Departments[req.To]; !ok {
		return fmt.Errorf("%w: %q", ErrUnknownDepartment, req.To)
	}
	if fromCfg.Protected {
		return fmt.Errorf("%w: %q", ErrProtectedDepartment, req.From)
	}

	// Validate available unused slice in every requested window before mutating.
	if req.Window == QuotaWindowFiveHour || req.Window == QuotaWindowBoth {
		if req.AmountPct > l.unusedSliceLocked(req.From, QuotaWindowFiveHour)+sliceSumTolerance {
			return fmt.Errorf("%w: %q five_hour", ErrInsufficientSlice, req.From)
		}
	}
	if req.Window == QuotaWindowWeekly || req.Window == QuotaWindowBoth {
		if req.AmountPct > l.unusedSliceLocked(req.From, QuotaWindowWeekly)+sliceSumTolerance {
			return fmt.Errorf("%w: %q weekly", ErrInsufficientSlice, req.From)
		}
	}

	if req.Window == QuotaWindowFiveHour || req.Window == QuotaWindowBoth {
		l.fiveHourBorrowed[req.From] -= req.AmountPct
		l.fiveHourBorrowed[req.To] += req.AmountPct
	}
	if req.Window == QuotaWindowWeekly || req.Window == QuotaWindowBoth {
		l.weeklyBorrowed[req.From] -= req.AmountPct
		l.weeklyBorrowed[req.To] += req.AmountPct
	}
	l.seenBorrowIDs[req.ID] = struct{}{}
	l.borrows = append(l.borrows, req)
	return nil
}

func (l *BudgetLedger) effectiveSliceLocked(dept Department, window QuotaWindowKind) float64 {
	base := l.cfg.Departments[dept].SlicePct
	if window == QuotaWindowWeekly {
		return base + l.weeklyBorrowed[dept]
	}
	return base + l.fiveHourBorrowed[dept]
}

func (l *BudgetLedger) usablePoolPctLocked(window QuotaWindowKind) float64 {
	if window == QuotaWindowWeekly {
		return 100 - l.cfg.WeeklyReservePct
	}
	return 100 - l.cfg.FiveHourReservePct
}

func (l *BudgetLedger) unusedSliceLocked(dept Department, window QuotaWindowKind) float64 {
	effectiveSlice := l.effectiveSliceLocked(dept, window)
	usablePool := l.usablePoolPctLocked(window)
	if usablePool <= 0 {
		return 0
	}
	usedQuotaPct := l.fiveHourUsed[dept]
	if window == QuotaWindowWeekly {
		usedQuotaPct = l.weeklyUsed[dept]
	}
	usedSlicePoints := (usedQuotaPct / usablePool) * 100
	unused := effectiveSlice - usedSlicePoints
	if unused < 0 {
		return 0
	}
	return unused
}

func (l *BudgetLedger) deptUtilPctLocked(dept Department, window QuotaWindowKind) float64 {
	effectiveSlice := l.effectiveSliceLocked(dept, window)
	usablePool := l.usablePoolPctLocked(window)
	budgetQuotaPct := usablePool * (effectiveSlice / 100)
	if budgetQuotaPct <= 0 {
		return 100
	}
	usedQuotaPct := l.fiveHourUsed[dept]
	if window == QuotaWindowWeekly {
		usedQuotaPct = l.weeklyUsed[dept]
	}
	return (usedQuotaPct / budgetQuotaPct) * 100
}

// Borrows returns a copy of active approved cross-department borrow knocks for
// the current window(s). Borrows for a window are pruned when it rolls over.
func (l *BudgetLedger) Borrows() []BorrowRequest {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]BorrowRequest, len(l.borrows))
	copy(out, l.borrows)
	return out
}

func (l *BudgetLedger) isQuotaStaleLocked() bool {
	if !l.hasQuota {
		return true
	}
	maxAge := l.cfg.MaxQuotaAge
	if maxAge == 0 && !l.cfg.AllowMissingQuota {
		maxAge = DefaultMaxQuotaAge
	}
	if maxAge <= 0 {
		return false
	}
	return l.now().Sub(l.quota.CapturedAt) > maxAge
}

// EvaluateStart evaluates Layer 1 (global reserve floor and quota freshness),
// Layer 3 (per-ticket and per-seat shadow USD caps), and Layer 2 (department
// slice and 70%/90%/100% brakes).
//
// Contract notes:
//   - EvaluateStart holds no in-flight reservation between EvaluateStart and
//     RecordRun; callers launching parallel jobs must serialize or reserve
//     capacity above this ledger if strict pre-completion caps are needed.
//   - Missing or stale quota snapshots fail closed for new starts (QuotaStale:
//     true) unless AllowMissingQuota or PaidOveragesEnabled is true. In-flight
//     jobs are allowed to finish during a poller outage only while known quota
//     stays above the reserve floor.
//   - Global reserve floor checks include consumption recorded since the latest
//     snapshot and deliberately block even InFlight jobs (emergency stop) unless
//     PaidOveragesEnabled is true.
//   - When a ticket or seat cap is configured (> 0), any UnknownCostRuns for
//     that ticket or seat trips the cap so unpriced runs cannot bypass caps.
//   - PaidOveragesEnabled overrides the reserve floor, caps, 90% drain brake,
//     and 100% park brake consistently.
func (l *BudgetLedger) EvaluateStart(req StartRequest) (StartDecision, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if _, ok := l.cfg.Departments[req.Department]; !ok {
		return StartDecision{}, fmt.Errorf("%w: %q", ErrUnknownDepartment, req.Department)
	}

	util5h := l.deptUtilPctLocked(req.Department, QuotaWindowFiveHour)
	utilWeekly := l.deptUtilPctLocked(req.Department, QuotaWindowWeekly)
	util := util5h
	if utilWeekly > util {
		util = utilWeekly
	}

	dec := StartDecision{
		Allowed:            true,
		Brake:              BrakeNormal,
		EffectiveModel:     req.RequestedModel,
		RecommendedMaxJobs: max(0, req.CurrentConcurrency),
		DepartmentUtilPct:  util,
	}

	// Layer 1: Quota freshness and global reserve floor (default 10% of 5h and weekly).
	quotaStale := l.isQuotaStaleLocked()
	if quotaStale && !l.cfg.AllowMissingQuota && !req.InFlight {
		dec.QuotaStale = true
		dec.Brake = BrakePark
		reason := "quota snapshot missing"
		if l.hasQuota {
			reason = "quota snapshot stale"
		}
		if l.cfg.PaidOveragesEnabled {
			dec.Allowed = true
			dec.UsingPaidOverage = true
			dec.Reason = reason + "; proceeding via paid overage"
			return dec, nil
		}
		dec.Allowed = false
		dec.RecommendedMaxJobs = 0
		dec.Reason = reason + "; pause new starts until a fresh poll arrives"
		return dec, nil
	}
	if l.hasQuota {
		eff5hRem := l.quota.FiveHour.RemainingPct - sumPendingBurn(l.pending5h)
		effWeeklyRem := l.quota.Weekly.RemainingPct - sumPendingBurn(l.pendingWeekly)
		hit5h := eff5hRem <= l.cfg.FiveHourReservePct
		hitWeekly := effWeeklyRem <= l.cfg.WeeklyReservePct
		if hit5h || hitWeekly {
			dec.ReserveFloorHit = true
			if quotaStale && !l.cfg.AllowMissingQuota {
				dec.QuotaStale = true
			}
			dec.Brake = BrakePark
			windowName := "5-hour"
			if !hit5h && hitWeekly {
				windowName = "weekly"
			} else if hit5h && hitWeekly {
				windowName = "5-hour and weekly"
			}
			if l.cfg.PaidOveragesEnabled {
				dec.Allowed = true
				dec.UsingPaidOverage = true
				dec.Reason = fmt.Sprintf("global %s reserve floor hit; proceeding via paid overage", windowName)
				return dec, nil
			}
			dec.Allowed = false
			dec.RecommendedMaxJobs = 0
			dec.Reason = fmt.Sprintf("global %s reserve floor reached; paid overages are off", windowName)
			return dec, nil
		}
	}

	// Layer 3: Per-ticket and per-seat shadow USD caps (fail closed on unknown-cost runs).
	var ticketUnknown, seatUnknown bool
	if req.TicketID != "" {
		capUSD := l.cfg.PerTicketCapUSD
		if override, ok := l.ticketCaps[req.TicketID]; ok {
			capUSD = override
		}
		tot := l.ticketCosts[req.TicketID]
		if capUSD > 0 && (tot.ShadowCostUSD >= capUSD || tot.UnknownCostRuns > 0) {
			dec.TicketCapHit = true
			ticketUnknown = tot.UnknownCostRuns > 0 && tot.ShadowCostUSD < capUSD
		}
	}
	if req.SeatID != "" {
		capUSD := l.cfg.PerSeatCapUSD
		if override, ok := l.seatCaps[req.SeatID]; ok {
			capUSD = override
		}
		tot := l.seatCosts[req.SeatID]
		if capUSD > 0 && (tot.ShadowCostUSD >= capUSD || tot.UnknownCostRuns > 0) {
			dec.SeatCapHit = true
			seatUnknown = tot.UnknownCostRuns > 0 && tot.ShadowCostUSD < capUSD
		}
	}
	if dec.TicketCapHit || dec.SeatCapHit {
		dec.Brake = BrakePark
		if l.cfg.PaidOveragesEnabled {
			dec.Allowed = true
			dec.UsingPaidOverage = true
			dec.Reason = "shadow cost cap hit; proceeding via paid overage"
			return dec, nil
		}
		dec.Allowed = false
		dec.RecommendedMaxJobs = 0
		switch {
		case ticketUnknown || seatUnknown:
			dec.Reason = "unknown-cost run(s) prevent confirming shadow-cost cap"
		case dec.TicketCapHit && dec.SeatCapHit:
			dec.Reason = "ticket and seat shadow-cost caps reached"
		case dec.TicketCapHit:
			dec.Reason = fmt.Sprintf("ticket %q shadow-cost cap reached", req.TicketID)
		default:
			dec.Reason = fmt.Sprintf("seat %q shadow-cost cap reached", req.SeatID)
		}
		return dec, nil
	}

	// Layer 2: Department graduated brakes (70% down-tier, 90% drain, 100% park).
	switch {
	case util >= l.cfg.ParkBrakePct:
		dec.Brake = BrakePark
		dec.RecommendedMaxJobs = 0
		if req.InFlight {
			dec.Allowed = true
			dec.Reason = "department at 100% slice; finishing in-flight job only"
			return dec, nil
		}
		if l.cfg.PaidOveragesEnabled {
			dec.Allowed = true
			dec.UsingPaidOverage = true
			dec.Reason = "department at 100% slice; proceeding via paid overage"
			return dec, nil
		}
		dec.Allowed = false
		dec.BorrowRequired = true
		dec.Reason = "department slice exhausted; pause new starts until reset or approved borrow knock"
		return dec, nil

	case util >= l.cfg.DrainBrakePct:
		dec.Brake = BrakeDrain
		dec.RecommendedMaxJobs = 0
		if req.InFlight {
			dec.Allowed = true
			dec.Reason = "department at 90% slice; finishing in-flight job"
			return dec, nil
		}
		if l.cfg.PaidOveragesEnabled {
			dec.Allowed = true
			dec.UsingPaidOverage = true
			dec.Reason = "department at 90% slice; proceeding via paid overage"
			return dec, nil
		}
		dec.Allowed = false
		dec.Reason = "department at 90% slice; drain in-flight jobs only (no new starts)"
		return dec, nil

	case util >= l.cfg.SoftBrakePct:
		dec.Brake = BrakeDownTier
		dec.Allowed = true
		if req.Routine {
			dec.EffectiveModel, dec.DownTiered = DownTierModel(req.RequestedModel)
		}
		if req.CurrentConcurrency > 1 {
			dec.RecommendedMaxJobs = req.CurrentConcurrency - 1
		} else if req.CurrentConcurrency == 1 {
			dec.RecommendedMaxJobs = 1
		} else {
			dec.RecommendedMaxJobs = 0
		}
		dec.Reason = "department at 70% slice; down-tier routine work and cut concurrency by 1"
		return dec, nil

	default:
		return dec, nil
	}
}

func (l *BudgetLedger) flushPendingLogLocked() error {
	for len(l.pendingLog) > 0 {
		n, err := l.logWriter.Write(l.pendingLog)
		if n < 0 {
			n = 0
		}
		if n > len(l.pendingLog) {
			n = len(l.pendingLog)
		}
		if n > 0 {
			l.pendingLog = l.pendingLog[n:]
		}
		if err != nil {
			if len(l.pendingLog) == 0 {
				l.pendingLog = nil
			} else if n > 0 {
				// Compact tail so repeated partial writes do not retain consumed prefix.
				l.pendingLog = append([]byte(nil), l.pendingLog...)
			}
			return fmt.Errorf("budget: write shadow cost log: %w", err)
		}
		if n == 0 {
			return fmt.Errorf("budget: write shadow cost log: %w", io.ErrShortWrite)
		}
	}
	l.pendingLog = nil
	return nil
}

// RecordRun computes shadow USD cost for rec, commits in-memory rollups and
// quota consumption (deduplicated by non-empty RunID), and writes a JSONL log
// line if a writer is configured.
//
// In-memory state is committed before writing to logWriter so a retry after a
// partial or failed log write does not double-count cost or quota. Unwritten
// JSONL bytes stay buffered in pendingLog and are flushed on retry or before
// the next record so lines stay valid and complete.
func (l *BudgetLedger) RecordRun(rec RunRecord) (ShadowCostEntry, error) {
	if rec.Usage.InputTokens < 0 || rec.Usage.OutputTokens < 0 ||
		rec.Usage.ThinkingTokens < 0 || rec.Usage.CacheReadTokens < 0 {
		return ShadowCostEntry{}, errors.New("budget: token counts must not be negative")
	}
	if rec.Usage.ThinkingTokens > rec.Usage.OutputTokens {
		return ShadowCostEntry{}, errors.New("budget: thinking_tokens must not exceed output_tokens")
	}
	if math.IsNaN(rec.FiveHourQuotaPct) || math.IsInf(rec.FiveHourQuotaPct, 0) || rec.FiveHourQuotaPct < 0 {
		return ShadowCostEntry{}, fmt.Errorf("budget: five_hour_quota_pct must be finite and non-negative (got %v)", rec.FiveHourQuotaPct)
	}
	if math.IsNaN(rec.WeeklyQuotaPct) || math.IsInf(rec.WeeklyQuotaPct, 0) || rec.WeeklyQuotaPct < 0 {
		return ShadowCostEntry{}, fmt.Errorf("budget: weekly_quota_pct must be finite and non-negative (got %v)", rec.WeeklyQuotaPct)
	}

	// Convert using the poller's own weighting basis before acquiring ledger lock.
	var est5hPct, estWeeklyPct float64
	if l.poller != nil && (rec.FiveHourQuotaPct == 0 || rec.WeeklyQuotaPct == 0) {
		est5hPct, estWeeklyPct = l.poller.EstimateQuotaPct(rec.Model, rec.Usage)
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if rec.RunID != "" {
		if prev, exists := l.seenRunIDs[rec.RunID]; exists {
			if l.logWriter != nil && len(l.pendingLog) > 0 {
				if err := l.flushPendingLogLocked(); err != nil {
					return prev, err
				}
			}
			return prev, nil
		}
	}

	if rec.Department != "" {
		if _, ok := l.cfg.Departments[rec.Department]; !ok {
			return ShadowCostEntry{}, fmt.Errorf("%w: %q", ErrUnknownDepartment, rec.Department)
		}
	}

	ts := rec.Timestamp
	if ts.IsZero() {
		ts = l.now()
	}

	cost := l.prices.Cost(rec.Model, rec.Usage)
	fiveHourPct := rec.FiveHourQuotaPct
	weeklyPct := rec.WeeklyQuotaPct
	if fiveHourPct == 0 {
		fiveHourPct = est5hPct
	}
	if weeklyPct == 0 {
		weeklyPct = estWeeklyPct
	}

	entry := ShadowCostEntry{
		Timestamp:        ts,
		RunID:            rec.RunID,
		Department:       rec.Department,
		SeatID:           rec.SeatID,
		TicketID:         rec.TicketID,
		Model:            rec.Model,
		Usage:            rec.Usage,
		ShadowCostUSD:    cost.USD,
		CostKnown:        cost.Known,
		FiveHourQuotaPct: fiveHourPct,
		WeeklyQuotaPct:   weeklyPct,
	}

	var line []byte
	if l.logWriter != nil {
		var err error
		line, err = json.Marshal(entry)
		if err != nil {
			return ShadowCostEntry{}, fmt.Errorf("budget: marshal shadow cost log: %w", err)
		}
		line = append(line, '\n')
	}

	// Commit in-memory state first so a partial log write cannot cause a retry to double-count.
	l.runs = append(l.runs, entry)
	if rec.RunID != "" {
		l.seenRunIDs[rec.RunID] = entry
	}
	l.totalCost.add(entry)
	if !l.hasQuota || !ts.Before(l.quota.CapturedAt) {
		if fiveHourPct > 0 {
			l.pending5h = append(l.pending5h, pendingBurn{ts: ts, pct: fiveHourPct})
		}
		if weeklyPct > 0 {
			l.pendingWeekly = append(l.pendingWeekly, pendingBurn{ts: ts, pct: weeklyPct})
		}
	}
	if rec.Department != "" {
		tot := l.deptCosts[rec.Department]
		tot.add(entry)
		l.deptCosts[rec.Department] = tot
		if l.fiveHourWindowStart.IsZero() || !ts.Before(l.fiveHourWindowStart) {
			l.fiveHourUsed[rec.Department] += fiveHourPct
		}
		if l.weeklyWindowStart.IsZero() || !ts.Before(l.weeklyWindowStart) {
			l.weeklyUsed[rec.Department] += weeklyPct
		}
	}
	if rec.TicketID != "" {
		tot := l.ticketCosts[rec.TicketID]
		tot.add(entry)
		l.ticketCosts[rec.TicketID] = tot
	}
	if rec.SeatID != "" {
		tot := l.seatCosts[rec.SeatID]
		tot.add(entry)
		l.seatCosts[rec.SeatID] = tot
	}

	if l.logWriter != nil {
		l.pendingLog = append(l.pendingLog, line...)
		if err := l.flushPendingLogLocked(); err != nil {
			return entry, err
		}
	}
	return entry, nil
}

// Runs returns a copy of all logged ShadowCostEntry records.
func (l *BudgetLedger) Runs() []ShadowCostEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]ShadowCostEntry, len(l.runs))
	copy(out, l.runs)
	return out
}

// DepartmentCost returns shadow cost totals for dept.
func (l *BudgetLedger) DepartmentCost(dept Department) CostTotals {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.deptCosts[dept]
}

// TicketCost returns shadow cost totals for ticketID.
func (l *BudgetLedger) TicketCost(ticketID string) CostTotals {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ticketCosts[ticketID]
}

// SeatCost returns shadow cost totals for seatID.
func (l *BudgetLedger) SeatCost(seatID string) CostTotals {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seatCosts[seatID]
}

// Summary returns a snapshot copy of shadow cost rollups across all runs,
// departments, tickets, and seats.
func (l *BudgetLedger) Summary() LedgerSummary {
	l.mu.Lock()
	defer l.mu.Unlock()

	byDept := make(map[Department]CostTotals, len(l.deptCosts))
	for k, v := range l.deptCosts {
		byDept[k] = v
	}
	byTicket := make(map[string]CostTotals, len(l.ticketCosts))
	for k, v := range l.ticketCosts {
		byTicket[k] = v
	}
	bySeat := make(map[string]CostTotals, len(l.seatCosts))
	for k, v := range l.seatCosts {
		bySeat[k] = v
	}
	return LedgerSummary{
		Total:        l.totalCost,
		ByDepartment: byDept,
		ByTicket:     byTicket,
		BySeat:       bySeat,
	}
}
