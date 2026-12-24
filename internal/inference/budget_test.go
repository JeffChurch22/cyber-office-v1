package inference

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDefaultBudgetConfig_AndValidation(t *testing.T) {
	cfg := DefaultBudgetConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("DefaultBudgetConfig().Validate() = %v", err)
	}
	if cfg.FiveHourReservePct != 10 || cfg.WeeklyReservePct != 10 {
		t.Errorf("reserves = (%v, %v), want (10, 10)", cfg.FiveHourReservePct, cfg.WeeklyReservePct)
	}
	if cfg.PaidOveragesEnabled {
		t.Error("PaidOveragesEnabled must be false by default")
	}
	if cfg.SoftBrakePct != 70 || cfg.DrainBrakePct != 90 || cfg.ParkBrakePct != 100 {
		t.Errorf("brakes = (%v, %v, %v), want (70, 90, 100)", cfg.SoftBrakePct, cfg.DrainBrakePct, cfg.ParkBrakePct)
	}
	wantSlices := map[Department]DepartmentBudget{
		DeptBackend:       {SlicePct: 35, Protected: false},
		DeptFrontend:      {SlicePct: 30, Protected: false},
		DeptQA:            {SlicePct: 15, Protected: true},
		DeptChartersAudit: {SlicePct: 10, Protected: false},
		DeptBoss:          {SlicePct: 10, Protected: false},
	}
	if len(cfg.Departments) != len(wantSlices) {
		t.Fatalf("len(Departments) = %d, want %d", len(cfg.Departments), len(wantSlices))
	}
	for dept, want := range wantSlices {
		if got := cfg.Departments[dept]; got != want {
			t.Errorf("Departments[%q] = %+v, want %+v", dept, got, want)
		}
	}

	// Invalid configs are rejected.
	badConfigs := map[string]func(*BudgetConfig){
		"negative_reserve": func(c *BudgetConfig) { c.FiveHourReservePct = -1 },
		"reserve_100":      func(c *BudgetConfig) { c.WeeklyReservePct = 100 },
		"nan_reserve":      func(c *BudgetConfig) { c.FiveHourReservePct = math.NaN() },
		"slices_not_100":   func(c *BudgetConfig) { c.Departments[DeptBackend] = DepartmentBudget{SlicePct: 40} },
		"zero_slice":       func(c *BudgetConfig) { c.Departments[DeptBoss] = DepartmentBudget{SlicePct: 0} },
		"blank_dept":       func(c *BudgetConfig) { c.Departments[" "] = DepartmentBudget{SlicePct: 1} },
		"bad_brakes":       func(c *BudgetConfig) { c.SoftBrakePct = 95 },
		"negative_ticket":  func(c *BudgetConfig) { c.PerTicketCapUSD = -0.01 },
		"inf_seat":         func(c *BudgetConfig) { c.PerSeatCapUSD = math.Inf(1) },
	}
	for name, mutate := range badConfigs {
		t.Run(name, func(t *testing.T) {
			c := DefaultBudgetConfig()
			mutate(&c)
			if err := c.Validate(); err == nil {
				t.Errorf("%s: Validate() = nil, want error", name)
			}
		})
	}
}

func TestDownTierModel(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		changed bool
	}{
		{"gemini-4-neon-high", "gemini-4-hydrogen-high", true},
		{"gemini-4-neon-medium", "gemini-4-hydrogen-medium", true},
		{"gemini-4-neon", "gemini-4-hydrogen", true},
		{"gemini-4-hydrogen-medium", "gemini-helium-medium", true},
		{"gemini-4-hydrogen-low", "gemini-helium-low", true},
		{"gemini-4-hydrogen", "gemini-helium", true},
		{"gemini-helium-low", "gemini-helium-low", false},
		{"gemini-4-carbon-high", "gemini-4-carbon-high", false},
		{"unknown-model", "unknown-model", false},
	}
	for _, tc := range cases {
		got, changed := DownTierModel(tc.in)
		if got != tc.want || changed != tc.changed {
			t.Errorf("DownTierModel(%q) = (%q, %v), want (%q, %v)", tc.in, got, changed, tc.want, tc.changed)
		}
	}
}

func TestBudgetLedger_Layer1_GlobalReserveFloorAndPaidOverages(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

	t.Run("blocks_when_5h_hits_10pct_reserve", func(t *testing.T) {
		ledger, err := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return now }))
		if err != nil {
			t.Fatalf("NewBudgetLedger: %v", err)
		}
		if err := ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: now,
			FiveHour:   QuotaWindow{UsedPct: 90, RemainingPct: 10, ResetAt: now.Add(2 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: now.Add(72 * time.Hour)},
		}); err != nil {
			t.Fatalf("UpdateQuota: %v", err)
		}
		dec, err := ledger.EvaluateStart(StartRequest{
			Department:     DeptBackend,
			RequestedModel: "gemini-4-neon-medium",
			Routine:        true,
		})
		if err != nil {
			t.Fatalf("EvaluateStart: %v", err)
		}
		if dec.Allowed || !dec.ReserveFloorHit || dec.Brake != BrakePark || dec.UsingPaidOverage {
			t.Errorf("decision = %+v, want Allowed=false ReserveFloorHit=true Brake=park UsingPaidOverage=false", dec)
		}
		// Reserve floor deliberately blocks InFlight jobs too when paid overages are off.
		decInFlight, _ := ledger.EvaluateStart(StartRequest{
			Department:     DeptBackend,
			RequestedModel: "gemini-4-neon-medium",
			InFlight:       true,
		})
		if decInFlight.Allowed || !decInFlight.ReserveFloorHit {
			t.Errorf("in-flight at reserve floor = %+v, want blocked", decInFlight)
		}
	})

	t.Run("blocks_when_weekly_hits_10pct_reserve", func(t *testing.T) {
		ledger, err := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return now }))
		if err != nil {
			t.Fatalf("NewBudgetLedger: %v", err)
		}
		if err := ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: now,
			FiveHour:   QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: now.Add(4 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 91, RemainingPct: 9, ResetAt: now.Add(48 * time.Hour)},
		}); err != nil {
			t.Fatalf("UpdateQuota: %v", err)
		}
		dec, err := ledger.EvaluateStart(StartRequest{Department: DeptQA, RequestedModel: "gemini-4-neon-medium"})
		if err != nil {
			t.Fatalf("EvaluateStart: %v", err)
		}
		if dec.Allowed || !dec.ReserveFloorHit || dec.Brake != BrakePark {
			t.Errorf("decision = %+v, want blocked by weekly reserve floor", dec)
		}
	})

	t.Run("paid_overages_opt_in_allows_past_floor", func(t *testing.T) {
		cfg := DefaultBudgetConfig()
		cfg.PaidOveragesEnabled = true
		ledger, err := NewBudgetLedger(cfg, WithBudgetClock(func() time.Time { return now }))
		if err != nil {
			t.Fatalf("NewBudgetLedger: %v", err)
		}
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: now,
			FiveHour:   QuotaWindow{UsedPct: 95, RemainingPct: 5, ResetAt: now.Add(1 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: now.Add(72 * time.Hour)},
		})
		dec, err := ledger.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-4-neon-medium"})
		if err != nil {
			t.Fatalf("EvaluateStart: %v", err)
		}
		if !dec.Allowed || !dec.UsingPaidOverage || !dec.ReserveFloorHit {
			t.Errorf("decision = %+v, want Allowed=true UsingPaidOverage=true ReserveFloorHit=true", dec)
		}
	})

	t.Run("recorded_consumption_hits_global_reserve_and_reconciles", func(t *testing.T) {
		ledger, err := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return now }))
		if err != nil {
			t.Fatalf("NewBudgetLedger: %v", err)
		}
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: now,
			FiveHour:   QuotaWindow{UsedPct: 89, RemainingPct: 11, ResetAt: now.Add(2 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: now.Add(72 * time.Hour)},
		})
		// Record 2% run with empty department; global remaining drops 11% -> 9% (hits 10% floor).
		if _, err := ledger.RecordRun(RunRecord{
			RunID:            "global-burn-1",
			Model:            "gemini-4-neon-medium",
			Usage:            Usage{InputTokens: 100},
			FiveHourQuotaPct: 2,
		}); err != nil {
			t.Fatalf("RecordRun: %v", err)
		}
		dec, _ := ledger.EvaluateStart(StartRequest{Department: DeptQA, RequestedModel: "gemini-4-neon-medium"})
		if dec.Allowed || !dec.ReserveFloorHit {
			t.Errorf("after 2%% recorded burn from 11%% remaining, decision = %+v, want blocked by reserve floor", dec)
		}
		// New snapshot confirms 9% remaining (2% rise from 89%->91%); must reconcile without double-counting to 7%.
		// If we test at 12% -> 2% -> 10% (1% rise observed: 11% remaining - 1% pending = 10% floor) vs 9% observed (0 pending):
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: now.Add(time.Minute),
			FiveHour:   QuotaWindow{UsedPct: 91, RemainingPct: 9, ResetAt: now.Add(2 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: now.Add(72 * time.Hour)},
		})
		// Rollover clears pending consumption.
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: now.Add(3 * time.Hour),
			FiveHour:   QuotaWindow{UsedPct: 0, RemainingPct: 100, ResetAt: now.Add(8 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: now.Add(72 * time.Hour)},
		})
		// Even better: test explicit non-double-count reconciliation with 15% remaining -> 4% burn -> 11% snapshot.
		ledger2, _ := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return now }))
		_ = ledger2.UpdateQuota(QuotaSnapshot{
			CapturedAt: now,
			FiveHour:   QuotaWindow{UsedPct: 85, RemainingPct: 15, ResetAt: now.Add(2 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: now.Add(72 * time.Hour)},
		})
		_, _ = ledger2.RecordRun(RunRecord{RunID: "burn-4", Department: DeptBackend, Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 4})
		_ = ledger2.UpdateQuota(QuotaSnapshot{
			CapturedAt: now.Add(time.Minute),
			FiveHour:   QuotaWindow{UsedPct: 89, RemainingPct: 11, ResetAt: now.Add(2 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: now.Add(72 * time.Hour)},
		})
		decOK, _ := ledger2.EvaluateStart(StartRequest{Department: DeptQA, RequestedModel: "gemini-4-neon-medium"})
		if !decOK.Allowed || decOK.ReserveFloorHit {
			t.Errorf("reconciled 11%% remaining was double-counted: %+v", decOK)
		}
	})

	t.Run("missing_and_stale_quota_fail_closed", func(t *testing.T) {
		clock := now
		ledger, err := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return clock }))
		if err != nil {
			t.Fatalf("NewBudgetLedger: %v", err)
		}
		// No snapshot loaded -> new start denied with QuotaStale; in-flight allowed.
		decMissing, _ := ledger.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-4-neon-medium"})
		if decMissing.Allowed || decMissing.Brake != BrakePark || !decMissing.QuotaStale {
			t.Errorf("missing quota new start = %+v, want blocked with QuotaStale=true", decMissing)
		}
		decMissingInFlight, _ := ledger.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-4-neon-medium", InFlight: true})
		if !decMissingInFlight.Allowed {
			t.Errorf("missing quota in-flight = %+v, want allowed", decMissingInFlight)
		}
		// Load fresh snapshot -> allowed.
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: clock,
			FiveHour:   QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: clock.Add(4 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: clock.Add(96 * time.Hour)},
		})
		decFresh, _ := ledger.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-4-neon-medium"})
		if !decFresh.Allowed {
			t.Errorf("fresh quota = %+v, want allowed", decFresh)
		}
		// Advance past 5m default max age -> stale new start blocked with QuotaStale; in-flight allowed.
		clock = clock.Add(6 * time.Minute)
		decStale, _ := ledger.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-4-neon-medium"})
		if decStale.Allowed || decStale.Brake != BrakePark || !decStale.QuotaStale {
			t.Errorf("stale quota new start = %+v, want blocked with QuotaStale=true", decStale)
		}
		decStaleInFlight, _ := ledger.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-4-neon-medium", InFlight: true})
		if !decStaleInFlight.Allowed {
			t.Errorf("stale quota in-flight = %+v, want allowed", decStaleInFlight)
		}
		// Opt-in AllowMissingQuota lets missing quota proceed while negative MaxQuotaAge is rejected.
		cfgAllow := DefaultBudgetConfig()
		cfgAllow.AllowMissingQuota = true
		ledgerAllow, err := NewBudgetLedger(cfgAllow, WithBudgetClock(func() time.Time { return clock }))
		if err != nil {
			t.Fatalf("NewBudgetLedger(AllowMissingQuota): %v", err)
		}
		if decAllow, _ := ledgerAllow.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-4-neon-medium"}); !decAllow.Allowed {
			t.Errorf("AllowMissingQuota decision = %+v, want allowed", decAllow)
		}
		cfgNegAge := DefaultBudgetConfig()
		cfgNegAge.MaxQuotaAge = -time.Second
		if err := cfgNegAge.Validate(); err == nil {
			t.Error("Validate(negative MaxQuotaAge) = nil, want error")
		}
	})
}

func TestBudgetLedger_Layer2_GraduatedBrakesAndBorrows(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	ledger, err := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewBudgetLedger: %v", err)
	}
	if err := ledger.UpdateQuota(QuotaSnapshot{
		CapturedAt: now,
		FiveHour:   QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: now.Add(4 * time.Hour)},
		Weekly:     QuotaWindow{UsedPct: 5, RemainingPct: 95, ResetAt: now.Add(96 * time.Hour)},
	}); err != nil {
		t.Fatalf("UpdateQuota: %v", err)
	}

	// Backend slice is 35% of 90% usable pool = 31.5% of total 5h window.
	// 1) Under 70% (< 22.05%): Normal.
	_, err = ledger.RecordRun(RunRecord{
		RunID: "r1", Department: DeptBackend, SeatID: "be-1", TicketID: "CO-006",
		Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 1000, OutputTokens: 500},
		FiveHourQuotaPct: 20.0, // 63.49% of 31.5%
	})
	if err != nil {
		t.Fatalf("RecordRun r1: %v", err)
	}
	dec, err := ledger.EvaluateStart(StartRequest{
		Department: DeptBackend, RequestedModel: "gemini-4-neon-medium", Routine: true, CurrentConcurrency: 4,
	})
	if err != nil {
		t.Fatalf("EvaluateStart normal: %v", err)
	}
	if !dec.Allowed || dec.Brake != BrakeNormal || dec.EffectiveModel != "gemini-4-neon-medium" || dec.DownTiered || dec.RecommendedMaxJobs != 4 {
		t.Errorf("normal decision = %+v", dec)
	}

	// 2) Reach >= 70% of slice (22.05% of 5h): Down-tier routine work + cut concurrency by 1.
	_, err = ledger.RecordRun(RunRecord{
		RunID: "r2", Department: DeptBackend, SeatID: "be-1", TicketID: "CO-006",
		Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 1000},
		FiveHourQuotaPct: 2.5, // total 22.5 / 31.5 = 71.43%
	})
	if err != nil {
		t.Fatalf("RecordRun r2: %v", err)
	}
	dec, err = ledger.EvaluateStart(StartRequest{
		Department: DeptBackend, RequestedModel: "gemini-4-neon-medium", Routine: true, CurrentConcurrency: 4,
	})
	if err != nil {
		t.Fatalf("EvaluateStart 70pct: %v", err)
	}
	if !dec.Allowed || dec.Brake != BrakeDownTier || dec.EffectiveModel != "gemini-4-hydrogen-medium" || !dec.DownTiered || dec.RecommendedMaxJobs != 3 {
		t.Errorf("70%% routine decision = %+v", dec)
	}
	// Routine Hydrogen drops further to Helium.
	decHelium, _ := ledger.EvaluateStart(StartRequest{
		Department: DeptBackend, RequestedModel: "gemini-4-hydrogen-medium", Routine: true, CurrentConcurrency: 1,
	})
	if decHelium.EffectiveModel != "gemini-helium-medium" || !decHelium.DownTiered || decHelium.RecommendedMaxJobs != 1 {
		t.Errorf("70%% hydrogen->helium decision = %+v", decHelium)
	}
	// Non-routine task keeps its model at 70% while still cutting parallel jobs by 1.
	decNonRoutine, _ := ledger.EvaluateStart(StartRequest{
		Department: DeptBackend, RequestedModel: "gemini-4-neon-high", Routine: false, CurrentConcurrency: 3,
	})
	if decNonRoutine.EffectiveModel != "gemini-4-neon-high" || decNonRoutine.DownTiered || decNonRoutine.RecommendedMaxJobs != 2 {
		t.Errorf("70%% non-routine decision = %+v", decNonRoutine)
	}

	// 3) Reach >= 90% of slice (28.35% of 5h): Drain in-flight only (no new starts).
	_, _ = ledger.RecordRun(RunRecord{
		RunID: "r3", Department: DeptBackend, SeatID: "be-1", TicketID: "CO-006",
		Model: "gemini-4-hydrogen-medium", Usage: Usage{InputTokens: 1000},
		FiveHourQuotaPct: 6.5, // total 29.0 / 31.5 = 92.06%
	})
	decNew, _ := ledger.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-4-hydrogen-medium", InFlight: false})
	if decNew.Allowed || decNew.Brake != BrakeDrain {
		t.Errorf("90%% new start = %+v, want Allowed=false Brake=drain", decNew)
	}
	decInFlight, _ := ledger.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-4-hydrogen-medium", InFlight: true})
	if !decInFlight.Allowed || decInFlight.Brake != BrakeDrain {
		t.Errorf("90%% in-flight = %+v, want Allowed=true Brake=drain", decInFlight)
	}

	// Out-of-order snapshot and small downward % correction in same window must NOT clear drain brake.
	if err := ledger.UpdateQuota(QuotaSnapshot{
		CapturedAt: now.Add(-time.Minute),
		FiveHour:   QuotaWindow{UsedPct: 5, RemainingPct: 95, ResetAt: now.Add(4 * time.Hour)},
		Weekly:     QuotaWindow{UsedPct: 5, RemainingPct: 95, ResetAt: now.Add(96 * time.Hour)},
	}); err == nil {
		t.Fatal("UpdateQuota(older) = nil, want error")
	}
	if err := ledger.UpdateQuota(QuotaSnapshot{
		CapturedAt: now.Add(time.Minute),
		FiveHour:   QuotaWindow{UsedPct: 9, RemainingPct: 91, ResetAt: now.Add(4 * time.Hour)},
		Weekly:     QuotaWindow{UsedPct: 5, RemainingPct: 95, ResetAt: now.Add(96 * time.Hour)},
	}); err != nil {
		t.Fatalf("UpdateQuota(small correction): %v", err)
	}
	decStillDrain, _ := ledger.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-4-hydrogen-medium"})
	if decStillDrain.Allowed || decStillDrain.Brake != BrakeDrain {
		t.Errorf("after delayed/correction snapshot, decision = %+v, want still draining", decStillDrain)
	}

	// 4) Reach >= 100% of slice (31.5% of 5h): Park new starts until reset or approved borrow knock.
	_, _ = ledger.RecordRun(RunRecord{
		RunID: "r4", Department: DeptBackend, SeatID: "be-1", TicketID: "CO-006",
		Model: "gemini-helium-low", Usage: Usage{InputTokens: 1000},
		FiveHourQuotaPct: 3.0, // total 32.0 / 31.5 = 101.59%
	})
	decParked, _ := ledger.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-helium-low"})
	if decParked.Allowed || decParked.Brake != BrakePark || !decParked.BorrowRequired {
		t.Errorf("100%% parked = %+v, want Allowed=false Brake=park BorrowRequired=true", decParked)
	}

	// 5) Borrow rules: empty ID fails; unapproved fails; protected QA fails; excessive borrow fails; approved from Frontend succeeds!
	if err := ledger.ApproveBorrow(BorrowRequest{
		ID: " ", From: DeptFrontend, To: DeptBackend, Window: QuotaWindowFiveHour, AmountPct: 5, Approved: true, ApprovedBy: "boss",
	}); err == nil {
		t.Error("blank borrow ID err = nil, want error")
	}
	if err := ledger.ApproveBorrow(BorrowRequest{
		ID: "b1", From: DeptFrontend, To: DeptBackend, Window: QuotaWindowFiveHour, AmountPct: 10, Approved: false,
	}); !errors.Is(err, ErrBorrowNotApproved) {
		t.Errorf("unapproved borrow err = %v, want ErrBorrowNotApproved", err)
	}
	if err := ledger.ApproveBorrow(BorrowRequest{
		ID: "b2", From: DeptQA, To: DeptBackend, Window: QuotaWindowFiveHour, AmountPct: 5, Approved: true, ApprovedBy: "boss",
	}); !errors.Is(err, ErrProtectedDepartment) {
		t.Errorf("QA borrow err = %v, want ErrProtectedDepartment", err)
	}
	if err := ledger.ApproveBorrow(BorrowRequest{
		ID: "b3", From: DeptFrontend, To: DeptBackend, Window: QuotaWindowFiveHour, AmountPct: 31, Approved: true, ApprovedBy: "boss",
	}); !errors.Is(err, ErrInsufficientSlice) {
		t.Errorf("over-slice borrow err = %v, want ErrInsufficientSlice", err)
	}
	// Approved borrow of 15 slice points from Frontend (30 -> 15) to Backend (35 -> 50 = 45% of 5h window).
	// Backend utilization drops from 32/31.5 (101.6%) to 32/45 (71.1%) -> unparked (down-tier)!
	b4 := BorrowRequest{
		ID: "b4", From: DeptFrontend, To: DeptBackend, Window: QuotaWindowFiveHour, AmountPct: 15, Approved: true, ApprovedBy: "boss",
	}
	if err := ledger.ApproveBorrow(b4); err != nil {
		t.Fatalf("approved borrow from Frontend failed: %v", err)
	}
	// Retrying the same borrow ID must be idempotent (no double-borrow).
	if err := ledger.ApproveBorrow(b4); err != nil {
		t.Fatalf("retried borrow b4 failed: %v", err)
	}
	if got := len(ledger.Borrows()); got != 1 {
		t.Errorf("len(Borrows) after retry = %d, want 1", got)
	}
	decUnparked, _ := ledger.EvaluateStart(StartRequest{
		Department: DeptBackend, RequestedModel: "gemini-4-neon-medium", Routine: true, CurrentConcurrency: 2,
	})
	if !decUnparked.Allowed || decUnparked.Brake != BrakeDownTier {
		t.Errorf("after borrow decision = %+v, want Allowed=true Brake=down_tier", decUnparked)
	}

	// 6) 5-hour window rollover resets Backend usage and prunes borrows cleanly.
	now = now.Add(5 * time.Hour)
	if err := ledger.UpdateQuota(QuotaSnapshot{
		CapturedAt: now,
		FiveHour:   QuotaWindow{UsedPct: 0, RemainingPct: 100, ResetAt: now.Add(5 * time.Hour)},
		Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: now.Add(91 * time.Hour)},
	}); err != nil {
		t.Fatalf("UpdateQuota rollover: %v", err)
	}
	if got := len(ledger.Borrows()); got != 0 {
		t.Errorf("len(Borrows) after 5h rollover = %d, want 0", got)
	}
	decAfterReset, _ := ledger.EvaluateStart(StartRequest{
		Department: DeptBackend, RequestedModel: "gemini-4-neon-medium", Routine: true, CurrentConcurrency: 4,
	})
	if !decAfterReset.Allowed || decAfterReset.Brake != BrakeNormal || decAfterReset.DepartmentUtilPct != 0 {
		t.Errorf("after reset decision = %+v, want normal with 0%% util", decAfterReset)
	}
}

func TestBudgetLedger_Layer2_PaidOveragesAllowsAt90PctDrain(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	cfg := DefaultBudgetConfig()
	cfg.PaidOveragesEnabled = true
	ledger, err := NewBudgetLedger(cfg, WithBudgetClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewBudgetLedger: %v", err)
	}
	_ = ledger.UpdateQuota(QuotaSnapshot{
		CapturedAt: now,
		FiveHour:   QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: now.Add(4 * time.Hour)},
		Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: now.Add(96 * time.Hour)},
	})
	_, _ = ledger.RecordRun(RunRecord{
		RunID: "drain-run", Department: DeptBackend, Model: "gemini-4-hydrogen-medium",
		Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 29.0, // 92% of 31.5%
	})
	dec, _ := ledger.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-4-hydrogen-medium"})
	if !dec.Allowed || !dec.UsingPaidOverage || dec.Brake != BrakeDrain {
		t.Errorf("90%% drain with PaidOveragesEnabled = %+v, want Allowed=true UsingPaidOverage=true Brake=drain", dec)
	}
}

func TestBudgetLedger_Layer3_TicketAndSeatCapsAndShadowCostLogs(t *testing.T) {
	now := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	var logBuf bytes.Buffer

	cfg := DefaultBudgetConfig()
	cfg.PerTicketCapUSD = 24.0
	cfg.PerSeatCapUSD = 40.0

	// Wire a calibrated poller so RecordRun can also auto-attribute quota % from tokens.
	// 100M Carbon input tokens = 400M weighted units for 10% => 40M weighted units per 1%.
	poller := NewQuotaPoller(WithQuotaClock(func() time.Time { return now }))
	_ = poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now,
		FiveHour:   QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: now.Add(4 * time.Hour)},
		Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: now.Add(96 * time.Hour)},
	})
	poller.RecordUsage("gemini-4-carbon-high", Usage{InputTokens: 100_000_000})
	snap2 := QuotaSnapshot{
		CapturedAt: now.Add(30 * time.Minute),
		FiveHour:   QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: now.Add(4 * time.Hour)},
		Weekly:     QuotaWindow{UsedPct: 12, RemainingPct: 88, ResetAt: now.Add(96 * time.Hour)},
	}
	_ = poller.ObserveSnapshot(snap2)
	now = now.Add(30 * time.Minute)

	ledger, err := NewBudgetLedger(
		cfg,
		WithBudgetPriceTable(DefaultPriceTable()),
		WithBudgetLogWriter(&logBuf),
		WithBudgetClock(func() time.Time { return now }),
		WithBudgetPoller(poller),
	)
	if err != nil {
		t.Fatalf("NewBudgetLedger: %v", err)
	}
	if err := ledger.UpdateQuota(snap2); err != nil {
		t.Fatalf("UpdateQuota: %v", err)
	}

	// Run 1: Carbon high (1M input = $4, 1M cached = $0.20, 1M output incl. 100k thinking = $20) => $24.20.
	entry1, err := ledger.RecordRun(RunRecord{
		RunID:      "run-1",
		Department: DeptBackend,
		SeatID:     "seat-staff-1",
		TicketID:   "CO-006",
		Model:      "gemini-4-carbon-high",
		Usage:      Usage{InputTokens: 1_000_000, CacheReadTokens: 1_000_000, OutputTokens: 1_000_000, ThinkingTokens: 100_000},
	})
	if err != nil {
		t.Fatalf("RecordRun run-1: %v", err)
	}
	want1 := 4.0 + 0.20 + 20.0
	if !entry1.CostKnown || math.Abs(entry1.ShadowCostUSD-want1) > 1e-9 {
		t.Errorf("entry1 = %+v, want known USD=%v", entry1, want1)
	}
	// Retrying the same RunID must return the existing entry without double-counting or double-logging.
	dup1, err := ledger.RecordRun(RunRecord{
		RunID:      "run-1",
		Department: DeptBackend,
		SeatID:     "seat-staff-1",
		TicketID:   "CO-006",
		Model:      "gemini-4-carbon-high",
		Usage:      Usage{InputTokens: 1_000_000, CacheReadTokens: 1_000_000, OutputTokens: 1_000_000, ThinkingTokens: 100_000},
	})
	if err != nil || dup1.ShadowCostUSD != entry1.ShadowCostUSD {
		t.Errorf("duplicate RecordRun = (%+v, %v), want idempotent %+v", dup1, err, entry1)
	}
	// Poller calibration derived positive 5h quota %.
	if entry1.FiveHourQuotaPct <= 0 {
		t.Errorf("expected auto-calibrated FiveHourQuotaPct > 0, got %v", entry1.FiveHourQuotaPct)
	}

	// Ticket CO-006 ($24.20 >= $24 cap) is now capped; another ticket CO-007 on the same seat is still allowed.
	decTicketCap, _ := ledger.EvaluateStart(StartRequest{
		Department: DeptBackend, TicketID: "CO-006", SeatID: "seat-staff-1", RequestedModel: "gemini-4-neon-medium",
	})
	if decTicketCap.Allowed || !decTicketCap.TicketCapHit || decTicketCap.Brake != BrakePark {
		t.Errorf("ticket cap decision = %+v, want Allowed=false TicketCapHit=true", decTicketCap)
	}
	decOtherTicket, _ := ledger.EvaluateStart(StartRequest{
		Department: DeptBackend, TicketID: "CO-007", SeatID: "seat-staff-1", RequestedModel: "gemini-4-neon-medium",
	})
	if !decOtherTicket.Allowed {
		t.Errorf("CO-007 should still be allowed: %+v", decOtherTicket)
	}

	// Run 2 on CO-007 (same seat): Neon medium (1M input = $3, 1M output = $15 => $18).
	// Seat total becomes $24.20 + $18.00 = $42.20 >= $40 seat cap!
	_, err = ledger.RecordRun(RunRecord{
		RunID:      "run-2",
		Department: DeptBackend,
		SeatID:     "seat-staff-1",
		TicketID:   "CO-007",
		Model:      "gemini-4-neon-medium",
		Usage:      Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000},
	})
	if err != nil {
		t.Fatalf("RecordRun run-2: %v", err)
	}
	decSeatCap, _ := ledger.EvaluateStart(StartRequest{
		Department: DeptBackend, TicketID: "CO-008", SeatID: "seat-staff-1", RequestedModel: "gemini-4-hydrogen-medium",
	})
	if decSeatCap.Allowed || !decSeatCap.SeatCapHit || decSeatCap.Brake != BrakePark {
		t.Errorf("seat cap decision = %+v, want Allowed=false SeatCapHit=true", decSeatCap)
	}

	// Run 3 with unknown model: CostKnown=false, ShadowCostUSD=0, counted in UnknownCostRuns,
	// and trips configured ticket/seat caps so unpriced runs cannot bypass caps.
	entry3, err := ledger.RecordRun(RunRecord{
		RunID:      "run-3",
		Department: DeptFrontend,
		SeatID:     "seat-fe-1",
		TicketID:   "CO-009",
		Model:      "mystery-model",
		Usage:      Usage{InputTokens: 500, OutputTokens: 200},
	})
	if err != nil {
		t.Fatalf("RecordRun run-3: %v", err)
	}
	if entry3.CostKnown || entry3.ShadowCostUSD != 0 {
		t.Errorf("unknown model entry = %+v, want CostKnown=false USD=0", entry3)
	}
	decUnknownCap, _ := ledger.EvaluateStart(StartRequest{
		Department: DeptFrontend, TicketID: "CO-009", SeatID: "seat-fe-1", RequestedModel: "gemini-4-neon-medium",
	})
	if decUnknownCap.Allowed || !decUnknownCap.TicketCapHit || !decUnknownCap.SeatCapHit {
		t.Errorf("unknown-cost run did not trip ticket/seat caps: %+v", decUnknownCap)
	}

	// Verify per-run, per-seat, per-ticket, per-department rollups & JSONL log output.
	if got := len(ledger.Runs()); got != 3 {
		t.Errorf("len(Runs) = %d, want 3", got)
	}
	if got := ledger.TicketCost("CO-006"); got.Runs != 1 || math.Abs(got.ShadowCostUSD-24.20) > 1e-9 {
		t.Errorf("TicketCost(CO-006) = %+v", got)
	}
	if got := ledger.SeatCost("seat-staff-1"); got.Runs != 2 || math.Abs(got.ShadowCostUSD-42.20) > 1e-9 {
		t.Errorf("SeatCost(seat-staff-1) = %+v", got)
	}
	if got := ledger.DepartmentCost(DeptBackend); got.Runs != 2 || math.Abs(got.ShadowCostUSD-42.20) > 1e-9 {
		t.Errorf("DepartmentCost(backend) = %+v", got)
	}
	if got := ledger.DepartmentCost(DeptFrontend); got.Runs != 1 || got.UnknownCostRuns != 1 || got.ShadowCostUSD != 0 {
		t.Errorf("DepartmentCost(frontend) = %+v", got)
	}
	summary := ledger.Summary()
	if summary.Total.Runs != 3 || summary.Total.UnknownCostRuns != 1 || math.Abs(summary.Total.ShadowCostUSD-42.20) > 1e-9 {
		t.Errorf("Summary.Total = %+v", summary.Total)
	}

	// Verify JSONL log lines.
	lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("JSONL lines = %d, want 3:\n%s", len(lines), logBuf.String())
	}
	var decoded ShadowCostEntry
	if err := json.Unmarshal([]byte(lines[0]), &decoded); err != nil {
		t.Fatalf("decode JSONL line 0: %v", err)
	}
	if decoded.RunID != "run-1" || decoded.Department != DeptBackend || decoded.SeatID != "seat-staff-1" || decoded.TicketID != "CO-006" {
		t.Errorf("decoded JSONL line 0 = %+v", decoded)
	}

	// Per-ticket / per-seat cap validation rejects negative/NaN.
	if err := ledger.SetTicketCap("CO-010", -1); err == nil {
		t.Error("SetTicketCap(-1) = nil, want error")
	}
	if err := ledger.SetSeatCap("seat-1", math.NaN()); err == nil {
		t.Error("SetSeatCap(NaN) = nil, want error")
	}
}

type failingLogWriter struct {
	writes int
	failAt int
	buf    bytes.Buffer
}

func (w *failingLogWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == w.failAt {
		_, _ = w.buf.Write(p[:len(p)/2]) // simulate partial write
		return len(p) / 2, errors.New("disk full")
	}
	return w.buf.Write(p)
}

func TestBudgetLedger_RecordRun_PartialWriteRetryDoesNotDoubleCountOrDoubleLog(t *testing.T) {
	now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	fw := &failingLogWriter{failAt: 1}
	ledger, err := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return now }), WithBudgetLogWriter(fw))
	if err != nil {
		t.Fatalf("NewBudgetLedger: %v", err)
	}
	rec := RunRecord{
		RunID: "retry-1", Department: DeptBackend, SeatID: "s1", TicketID: "t1",
		Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 1_000_000}, FiveHourQuotaPct: 2,
	}
	if _, err := ledger.RecordRun(rec); err == nil {
		t.Fatal("first RecordRun expected log write error")
	}
	// Retry after partial write must not double-log or double-count.
	entry, err := ledger.RecordRun(rec)
	if err != nil {
		t.Fatalf("retry RecordRun unexpected error: %v", err)
	}
	if !entry.CostKnown || entry.ShadowCostUSD != 3.0 {
		t.Errorf("entry = %+v, want $3.0", entry)
	}
	if got := fw.writes; got != 1 {
		t.Errorf("log writer called %d times, want 1", got)
	}
	if got := ledger.DepartmentCost(DeptBackend); got.Runs != 1 || got.ShadowCostUSD != 3.0 {
		t.Errorf("DepartmentCost = %+v, want 1 run $3.0", got)
	}
}

func TestBudgetLedger_UsesPollerWeightingBasisForQuotaConversion(t *testing.T) {
	now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	poller := NewQuotaPoller(WithQuotaClock(func() time.Time { return now })) // default Carbon input = $4/M
	_ = poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now,
		FiveHour:   QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: now.Add(4 * time.Hour)},
		Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: now.Add(96 * time.Hour)},
	})
	poller.RecordUsage("gemini-4-carbon-high", Usage{InputTokens: 1_000_000}) // 4M weighted units
	_ = poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now.Add(10 * time.Minute),
		FiveHour:   QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: now.Add(4 * time.Hour)}, // +10% => 400k units/%
		Weekly:     QuotaWindow{UsedPct: 12, RemainingPct: 88, ResetAt: now.Add(96 * time.Hour)},
	})

	// Ledger overrides Carbon input price to $1/M (independent shadow USD pricing).
	ledgerPrices := PriceTable{
		"gemini-4-carbon-high": {InputUSDPerMTok: 1, OutputUSDPerMTok: 5},
	}
	ledger, err := NewBudgetLedger(
		DefaultBudgetConfig(),
		WithBudgetClock(func() time.Time { return now.Add(10 * time.Minute) }),
		WithBudgetPriceTable(ledgerPrices),
		WithBudgetPoller(poller),
	)
	if err != nil {
		t.Fatalf("NewBudgetLedger: %v", err)
	}
	entry, err := ledger.RecordRun(RunRecord{
		RunID: "basis-1", Department: DeptBackend, Model: "gemini-4-carbon-high",
		Usage: Usage{InputTokens: 1_000_000},
	})
	if err != nil {
		t.Fatalf("RecordRun: %v", err)
	}
	if math.Abs(entry.ShadowCostUSD-1.0) > 1e-9 {
		t.Errorf("ShadowCostUSD = %v, want 1.0 (ledger override)", entry.ShadowCostUSD)
	}
	if math.Abs(entry.FiveHourQuotaPct-10.0) > 1e-6 {
		t.Errorf("FiveHourQuotaPct = %v, want 10.0 (poller weighting basis)", entry.FiveHourQuotaPct)
	}
}

func TestBudgetLedger_ConcurrentAccessRaceFree(t *testing.T) {
	now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	ledger, err := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewBudgetLedger: %v", err)
	}
	_ = ledger.UpdateQuota(QuotaSnapshot{
		CapturedAt: now,
		FiveHour:   QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: now.Add(4 * time.Hour)},
		Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: now.Add(96 * time.Hour)},
	})
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for range 20 {
				_, _ = ledger.RecordRun(RunRecord{
					RunID:            "r",
					Department:       DeptBackend,
					SeatID:           "s1",
					TicketID:         "t1",
					Model:            "gemini-4-hydrogen-medium",
					Usage:            Usage{InputTokens: 1000, OutputTokens: 200},
					FiveHourQuotaPct: 0.05,
				})
				_, _ = ledger.EvaluateStart(StartRequest{
					Department:         DeptBackend,
					TicketID:           "t1",
					SeatID:             "s1",
					RequestedModel:     "gemini-4-neon-medium",
					Routine:            true,
					CurrentConcurrency: 4,
				})
				_ = ledger.Summary()
			}
			_ = id
		}(i)
	}
	wg.Wait()
}
