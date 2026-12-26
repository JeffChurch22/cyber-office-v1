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
	writes        int
	failAt        int
	failUntil     int
	partialPrefix bool
	buf           bytes.Buffer
}

func (w *failingLogWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == w.failAt || w.writes <= w.failUntil {
		if w.partialPrefix {
			n := len(p) / 2
			_, _ = w.buf.Write(p[:n]) // simulate partial write
			return n, errors.New("disk full")
		}
		return 0, errors.New("disk full")
	}
	return w.buf.Write(p)
}

func TestBudgetLedger_RecordRun_PartialWriteRetryDoesNotDoubleCountOrDoubleLog(t *testing.T) {
	now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)

	t.Run("partial_write_retry_completes_valid_jsonl", func(t *testing.T) {
		fw := &failingLogWriter{failAt: 1, partialPrefix: true}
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
		entry, err := ledger.RecordRun(rec)
		if err != nil {
			t.Fatalf("retry RecordRun unexpected error: %v", err)
		}
		if !entry.CostKnown || entry.ShadowCostUSD != 3.0 {
			t.Errorf("entry = %+v, want $3.0", entry)
		}
		if got := fw.writes; got != 2 {
			t.Errorf("log writer called %d times, want 2", got)
		}
		if got := ledger.DepartmentCost(DeptBackend); got.Runs != 1 || got.ShadowCostUSD != 3.0 {
			t.Errorf("DepartmentCost = %+v, want 1 run $3.0", got)
		}
		lines := strings.Split(strings.TrimSpace(fw.buf.String()), "\n")
		if len(lines) != 1 {
			t.Fatalf("JSONL lines = %d, want 1:\n%s", len(lines), fw.buf.String())
		}
		var decoded ShadowCostEntry
		if err := json.Unmarshal([]byte(lines[0]), &decoded); err != nil {
			t.Fatalf("JSONL line invalid after retry: %v\nraw=%q", err, lines[0])
		}
		if decoded.RunID != "retry-1" {
			t.Errorf("decoded RunID = %q, want retry-1", decoded.RunID)
		}
	})

	t.Run("zero_byte_failure_reports_error_until_recovered", func(t *testing.T) {
		fw := &failingLogWriter{failUntil: 2}
		ledger, err := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return now }), WithBudgetLogWriter(fw))
		if err != nil {
			t.Fatalf("NewBudgetLedger: %v", err)
		}
		rec := RunRecord{
			RunID: "retry-zero", Department: DeptBackend, SeatID: "s1", TicketID: "t1",
			Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 1_000_000}, FiveHourQuotaPct: 2,
		}
		if _, err := ledger.RecordRun(rec); err == nil {
			t.Fatal("first RecordRun expected error")
		}
		if _, err := ledger.RecordRun(rec); err == nil {
			t.Fatal("second RecordRun while writer still fails returned nil, want error")
		}
		if _, err := ledger.RecordRun(rec); err != nil {
			t.Fatalf("third RecordRun after recovery = %v, want nil", err)
		}
		if got := ledger.DepartmentCost(DeptBackend); got.Runs != 1 || got.ShadowCostUSD != 3.0 {
			t.Errorf("DepartmentCost = %+v, want 1 run $3.0", got)
		}
		lines := strings.Split(strings.TrimSpace(fw.buf.String()), "\n")
		if len(lines) != 1 {
			t.Fatalf("JSONL lines = %d, want 1:\n%s", len(lines), fw.buf.String())
		}
		var decoded ShadowCostEntry
		if err := json.Unmarshal([]byte(lines[0]), &decoded); err != nil {
			t.Fatalf("JSONL invalid: %v", err)
		}
	})

	t.Run("partial_write_then_distinct_run_preserves_valid_jsonl", func(t *testing.T) {
		fw := &failingLogWriter{failAt: 1, partialPrefix: true}
		ledger, err := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return now }), WithBudgetLogWriter(fw))
		if err != nil {
			t.Fatalf("NewBudgetLedger: %v", err)
		}
		if _, err := ledger.RecordRun(RunRecord{
			RunID: "r-part-1", Department: DeptBackend, Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 1_000_000},
		}); err == nil {
			t.Fatal("r-part-1 expected error")
		}
		if _, err := ledger.RecordRun(RunRecord{
			RunID: "r-part-2", Department: DeptBackend, Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 1_000_000},
		}); err != nil {
			t.Fatalf("r-part-2 after recovery = %v, want nil", err)
		}
		lines := strings.Split(strings.TrimSpace(fw.buf.String()), "\n")
		if len(lines) != 2 {
			t.Fatalf("JSONL lines = %d, want 2:\n%s", len(lines), fw.buf.String())
		}
		wantIDs := []string{"r-part-1", "r-part-2"}
		for i, line := range lines {
			var decoded ShadowCostEntry
			if err := json.Unmarshal([]byte(line), &decoded); err != nil {
				t.Fatalf("line %d invalid JSONL: %v\nraw=%q", i, err, line)
			}
			if decoded.RunID != wantIDs[i] {
				t.Errorf("line %d RunID = %q, want %q", i, decoded.RunID, wantIDs[i])
			}
		}
	})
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

func TestBudgetLedger_ResetAtJitterDoesNotRollover(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	ledger, err := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewBudgetLedger: %v", err)
	}
	snap1, err := ParseAgyUsageJSON([]byte(`{"five_hour":{"used_pct":10,"reset_in_seconds":14400},"weekly":{"used_pct":5,"reset_in_seconds":345600}}`), now)
	if err != nil {
		t.Fatalf("ParseAgyUsageJSON snap1: %v", err)
	}
	if err := ledger.UpdateQuota(snap1); err != nil {
		t.Fatalf("UpdateQuota snap1: %v", err)
	}
	if _, err := ledger.RecordRun(RunRecord{
		RunID: "drain-1", Department: DeptBackend, Model: "gemini-4-hydrogen-medium",
		Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 29.0, // 92.1% of 31.5% slice
	}); err != nil {
		t.Fatalf("RecordRun: %v", err)
	}
	if err := ledger.ApproveBorrow(BorrowRequest{
		ID: "b-jitter", From: DeptFrontend, To: DeptBackend, Window: QuotaWindowFiveHour,
		AmountPct: 2, Approved: true, ApprovedBy: "boss",
	}); err != nil {
		t.Fatalf("ApproveBorrow: %v", err)
	}
	// Backend slice is now 37% of 90% = 33.3%; 29/33.3 = 87.1% (or use 30.7% => 92.2% drain).
	if _, err := ledger.RecordRun(RunRecord{
		RunID: "drain-2", Department: DeptBackend, Model: "gemini-4-hydrogen-medium",
		Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 1.7, // 30.7 / 33.3 = 92.2%
	}); err != nil {
		t.Fatalf("RecordRun 2: %v", err)
	}

	// Same-window poll captured 10s later where relative reset_in_seconds rounds up by +1s.
	snap2, err := ParseAgyUsageJSON([]byte(`{"five_hour":{"used_pct":10,"reset_in_seconds":14391},"weekly":{"used_pct":5,"reset_in_seconds":345591}}`), now.Add(10*time.Second))
	if err != nil {
		t.Fatalf("ParseAgyUsageJSON snap2: %v", err)
	}
	if err := ledger.UpdateQuota(snap2); err != nil {
		t.Fatalf("UpdateQuota snap2: %v", err)
	}
	dec, err := ledger.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-4-hydrogen-medium"})
	if err != nil {
		t.Fatalf("EvaluateStart: %v", err)
	}
	if dec.Allowed || dec.Brake != BrakeDrain {
		t.Errorf("ResetAt +1s jitter cleared drain brake: %+v", dec)
	}
	if got := len(ledger.Borrows()); got != 1 {
		t.Errorf("ResetAt +1s jitter wiped borrows: len=%d, want 1", got)
	}
}

func TestBudgetLedger_StaleQuotaInFlightStillEnforcesReserveFloor(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	clock := now
	ledger, err := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return clock }))
	if err != nil {
		t.Fatalf("NewBudgetLedger: %v", err)
	}
	if err := ledger.UpdateQuota(QuotaSnapshot{
		CapturedAt: clock,
		FiveHour:   QuotaWindow{UsedPct: 95, RemainingPct: 5, ResetAt: clock.Add(2 * time.Hour)},
		Weekly:     QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: clock.Add(72 * time.Hour)},
	}); err != nil {
		t.Fatalf("UpdateQuota: %v", err)
	}

	// Advance past 5m DefaultMaxQuotaAge without a new snapshot.
	clock = clock.Add(6 * time.Minute)
	dec, err := ledger.EvaluateStart(StartRequest{
		Department: DeptBackend, RequestedModel: "gemini-4-neon-medium", InFlight: true,
	})
	if err != nil {
		t.Fatalf("EvaluateStart: %v", err)
	}
	if dec.Allowed || !dec.ReserveFloorHit || dec.Brake != BrakePark || !dec.QuotaStale {
		t.Errorf("stale quota + InFlight at 5%% remaining = %+v, want Allowed=false ReserveFloorHit=true Brake=park QuotaStale=true", dec)
	}

	// PaidOveragesEnabled still overrides the reserve floor when stale.
	cfgPaid := DefaultBudgetConfig()
	cfgPaid.PaidOveragesEnabled = true
	ledgerPaid, _ := NewBudgetLedger(cfgPaid, WithBudgetClock(func() time.Time { return clock }))
	_ = ledgerPaid.UpdateQuota(QuotaSnapshot{
		CapturedAt: now,
		FiveHour:   QuotaWindow{UsedPct: 95, RemainingPct: 5, ResetAt: now.Add(2 * time.Hour)},
		Weekly:     QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: now.Add(72 * time.Hour)},
	})
	decPaid, _ := ledgerPaid.EvaluateStart(StartRequest{
		Department: DeptBackend, RequestedModel: "gemini-4-neon-medium", InFlight: true,
	})
	if !decPaid.Allowed || !decPaid.UsingPaidOverage || !decPaid.ReserveFloorHit {
		t.Errorf("stale + InFlight + PaidOveragesEnabled = %+v, want allowed via paid overage with ReserveFloorHit=true", decPaid)
	}
}

func TestBudgetLedger_PendingBurnReconciliationAndOldWindowRun(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

	t.Run("overestimate_retires_after_covering_snapshot", func(t *testing.T) {
		ledger, _ := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return now }))
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: now,
			FiveHour:   QuotaWindow{UsedPct: 80, RemainingPct: 20, ResetAt: now.Add(2 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: now.Add(72 * time.Hour)},
		})
		_, _ = ledger.RecordRun(RunRecord{
			Timestamp: now, RunID: "est-15", Model: "gemini-4-neon-medium",
			Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 15,
		})
		if dec, _ := ledger.EvaluateStart(StartRequest{Department: DeptQA, RequestedModel: "gemini-4-neon-medium"}); dec.Allowed || !dec.ReserveFloorHit {
			t.Fatalf("expected temporary reserve block at 20-15=5%%, got %+v", dec)
		}
		// Covering snapshot arrives 1m later with actual delta +1 (19% remaining, not 5%).
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: now.Add(time.Minute),
			FiveHour:   QuotaWindow{UsedPct: 81, RemainingPct: 19, ResetAt: now.Add(2 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: now.Add(72 * time.Hour)},
		})
		decAfter, _ := ledger.EvaluateStart(StartRequest{Department: DeptQA, RequestedModel: "gemini-4-neon-medium"})
		if !decAfter.Allowed || decAfter.ReserveFloorHit {
			t.Errorf("phantom overestimate was not retired by covering snapshot: %+v", decAfter)
		}
	})

	t.Run("snapshot_captured_before_run_does_not_subtract_from_later_run", func(t *testing.T) {
		ledger, _ := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return now }))
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: now,
			FiveHour:   QuotaWindow{UsedPct: 87, RemainingPct: 13, ResetAt: now.Add(2 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: now.Add(72 * time.Hour)},
		})
		// Run completes at t+2m (after snap2's capture at t+1m) and records before snap2 is applied.
		_, _ = ledger.RecordRun(RunRecord{
			Timestamp: now.Add(2 * time.Minute), RunID: "later-run", Model: "gemini-4-neon-medium",
			Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 2,
		})
		// Delayed snap2 captured at t+1m (12% remaining) cannot include the t+2m run.
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: now.Add(time.Minute),
			FiveHour:   QuotaWindow{UsedPct: 88, RemainingPct: 12, ResetAt: now.Add(2 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: now.Add(72 * time.Hour)},
		})
		dec, _ := ledger.EvaluateStart(StartRequest{Department: DeptQA, RequestedModel: "gemini-4-neon-medium"})
		if dec.Allowed || !dec.ReserveFloorHit {
			t.Errorf("snap2 captured before run subtracted from later run: %+v (want blocked at 12-2=10%%)", dec)
		}
	})

	t.Run("late_old_window_run_does_not_charge_new_window_department", func(t *testing.T) {
		clock := now
		ledger, _ := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return clock }))
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: now,
			FiveHour:   QuotaWindow{UsedPct: 50, RemainingPct: 50, ResetAt: now.Add(5 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: now.Add(96 * time.Hour)},
		})
		// 5h window rolls over at now+5h; weekly stays in the same window.
		clock = now.Add(5 * time.Hour)
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: clock,
			FiveHour:   QuotaWindow{UsedPct: 0, RemainingPct: 100, ResetAt: now.Add(10 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: now.Add(96 * time.Hour)},
		})
		// Late run from the previous 5h window arrives after rollover.
		_, _ = ledger.RecordRun(RunRecord{
			Timestamp: now.Add(4*time.Hour + 59*time.Minute), RunID: "old-win",
			Department: DeptBackend, Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 100},
			FiveHourQuotaPct: 25, WeeklyQuotaPct: 1,
		})
		dec, _ := ledger.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-4-neon-medium"})
		// 5h should stay 0%; weekly is 1 / 31.5 = 3.17% (NOT 25 / 31.5 = 79.4%).
		if !dec.Allowed || dec.Brake != BrakeNormal || dec.DepartmentUtilPct > 10 {
			t.Errorf("old-window run charged new 5h window slice: %+v", dec)
		}

		// Same-window delayed run (after rollover at 5h01m, recorded after snap3 at 5h05m)
		// still charges Backend's 5h department slice without adding to global pending burn.
		clock = now.Add(5*time.Hour + 5*time.Minute)
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: clock,
			FiveHour:   QuotaWindow{UsedPct: 80, RemainingPct: 20, ResetAt: now.Add(10 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: now.Add(96 * time.Hour)},
		})
		_, _ = ledger.RecordRun(RunRecord{
			Timestamp: now.Add(5*time.Hour + time.Minute), RunID: "same-win-delayed",
			Department: DeptBackend, Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 100},
			FiveHourQuotaPct: 15,
		})
		decDelayed, _ := ledger.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-4-neon-medium"})
		if decDelayed.ReserveFloorHit {
			t.Errorf("same-window pre-snapshot run polluted global pending burn: %+v", decDelayed)
		}
		if decDelayed.DepartmentUtilPct < 40 {
			t.Errorf("same-window delayed run did not charge department slice: %+v", decDelayed)
		}
	})

	t.Run("first_snapshot_retains_post_capture_pending_burn", func(t *testing.T) {
		// Pre-capture burn (5 pts at t+0m) must be pruned when the first snapshot
		// (captured at t+1m) arrives; post-capture burn (2 pts at t+2m) must stay pending.
		ledger, _ := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return now }))
		_, _ = ledger.RecordRun(RunRecord{
			Timestamp: now, RunID: "pre-first-5h", Model: "gemini-4-neon-medium",
			Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 5, WeeklyQuotaPct: 5,
		})
		_, _ = ledger.RecordRun(RunRecord{
			Timestamp: now.Add(2 * time.Minute), RunID: "post-first-5h", Model: "gemini-4-neon-medium",
			Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 2, WeeklyQuotaPct: 1,
		})
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: now.Add(time.Minute),
			FiveHour:   QuotaWindow{UsedPct: 88, RemainingPct: 12, ResetAt: now.Add(4 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: now.Add(96 * time.Hour)},
		})
		dec5h, _ := ledger.EvaluateStart(StartRequest{Department: DeptQA, RequestedModel: "gemini-4-neon-medium"})
		if dec5h.Allowed || !dec5h.ReserveFloorHit {
			t.Errorf("first snapshot discarded post-capture 5h pending burn: %+v (want blocked at 12-2=10%%)", dec5h)
		}

		// Verify pre-capture burn is pruned (13-2=11% allowed, not 13-7=6% blocked)
		// and weekly post-capture burn still hits the reserve floor (11-1=10% blocked).
		ledgerPre, _ := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return now }))
		_, _ = ledgerPre.RecordRun(RunRecord{
			Timestamp: now, RunID: "pre-first-wk", Model: "gemini-4-neon-medium",
			Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 5, WeeklyQuotaPct: 5,
		})
		_, _ = ledgerPre.RecordRun(RunRecord{
			Timestamp: now.Add(2 * time.Minute), RunID: "post-first-wk", Model: "gemini-4-neon-medium",
			Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 2, WeeklyQuotaPct: 1,
		})
		_ = ledgerPre.UpdateQuota(QuotaSnapshot{
			CapturedAt: now.Add(time.Minute),
			FiveHour:   QuotaWindow{UsedPct: 87, RemainingPct: 13, ResetAt: now.Add(4 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 88, RemainingPct: 12, ResetAt: now.Add(96 * time.Hour)},
		})
		decOK, _ := ledgerPre.EvaluateStart(StartRequest{Department: DeptQA, RequestedModel: "gemini-4-neon-medium"})
		if !decOK.Allowed || decOK.ReserveFloorHit {
			t.Errorf("first snapshot double-counted pre-capture burn: %+v (want allowed at 5h=11%%, weekly=11%%)", decOK)
		}

		ledgerWk, _ := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return now }))
		_, _ = ledgerWk.RecordRun(RunRecord{
			Timestamp: now.Add(2 * time.Minute), RunID: "post-first-wk-hit", Model: "gemini-4-neon-medium",
			Usage: Usage{InputTokens: 100}, WeeklyQuotaPct: 2,
		})
		_ = ledgerWk.UpdateQuota(QuotaSnapshot{
			CapturedAt: now.Add(time.Minute),
			FiveHour:   QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: now.Add(4 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 88, RemainingPct: 12, ResetAt: now.Add(96 * time.Hour)},
		})
		decWk, _ := ledgerWk.EvaluateStart(StartRequest{Department: DeptQA, RequestedModel: "gemini-4-neon-medium"})
		if decWk.Allowed || !decWk.ReserveFloorHit {
			t.Errorf("first snapshot discarded post-capture weekly pending burn: %+v (want blocked at 12-2=10%%)", decWk)
		}
	})

	t.Run("rollover_retains_post_capture_pending_burn_and_dept_usage", func(t *testing.T) {
		resetAt := now.Add(4 * time.Hour)
		weeklyResetAt := now.Add(96 * time.Hour)
		ledger, _ := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return resetAt.Add(6 * time.Minute) }))
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: now,
			FiveHour:   QuotaWindow{UsedPct: 80, RemainingPct: 20, ResetAt: resetAt},
			Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: weeklyResetAt},
		})
		// Old-window run (excluded from new window), gap run (dept only), post-capture run (pending + dept).
		_, _ = ledger.RecordRun(RunRecord{
			Timestamp: resetAt.Add(-time.Minute), RunID: "old-5h", Department: DeptBackend,
			Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 20,
		})
		_, _ = ledger.RecordRun(RunRecord{
			Timestamp: resetAt.Add(2 * time.Minute), RunID: "gap-5h", Department: DeptBackend,
			Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 5,
		})
		_, _ = ledger.RecordRun(RunRecord{
			Timestamp: resetAt.Add(6 * time.Minute), RunID: "post-cap-5h", Department: DeptBackend,
			Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 2,
		})
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: resetAt.Add(5 * time.Minute),
			FiveHour:   QuotaWindow{UsedPct: 88, RemainingPct: 12, ResetAt: resetAt.Add(5 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: weeklyResetAt},
		})
		dec, _ := ledger.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-4-neon-medium"})
		if dec.Allowed || !dec.ReserveFloorHit {
			t.Errorf("rollover discarded post-capture 5h pending burn: %+v (want blocked at 12-2=10%%)", dec)
		}
		wantUtil := (7.0 / 31.5) * 100
		if math.Abs(dec.DepartmentUtilPct-wantUtil) > 1e-6 {
			t.Errorf("rollover DepartmentUtilPct = %v, want %v (gap 5 + post-capture 2, excluding old 20)", dec.DepartmentUtilPct, wantUtil)
		}

		// Department brake fires from post-capture + gap runs when global reserve is clear.
		ledgerBrake, _ := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return resetAt.Add(6 * time.Minute) }))
		_ = ledgerBrake.UpdateQuota(QuotaSnapshot{
			CapturedAt: now,
			FiveHour:   QuotaWindow{UsedPct: 80, RemainingPct: 20, ResetAt: resetAt},
			Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: weeklyResetAt},
		})
		_, _ = ledgerBrake.RecordRun(RunRecord{
			Timestamp: resetAt.Add(2 * time.Minute), RunID: "gap-brake", Department: DeptBackend,
			Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 5,
		})
		_, _ = ledgerBrake.RecordRun(RunRecord{
			Timestamp: resetAt.Add(6 * time.Minute), RunID: "post-brake", Department: DeptBackend,
			Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 24,
		})
		_ = ledgerBrake.UpdateQuota(QuotaSnapshot{
			CapturedAt: resetAt.Add(5 * time.Minute),
			FiveHour:   QuotaWindow{UsedPct: 5, RemainingPct: 95, ResetAt: resetAt.Add(5 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: weeklyResetAt},
		})
		decBrake, _ := ledgerBrake.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-4-neon-medium"})
		if decBrake.Allowed || decBrake.Brake != BrakeDrain {
			t.Errorf("rollover discarded post-capture dept brake: %+v (want drain at 29/31.5=92.1%%)", decBrake)
		}

		// Weekly rollover retains post-capture pending burn and department attribution.
		ledgerWk, _ := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return weeklyResetAt.Add(6 * time.Minute) }))
		_ = ledgerWk.UpdateQuota(QuotaSnapshot{
			CapturedAt: now,
			FiveHour:   QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: weeklyResetAt.Add(4 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 80, RemainingPct: 20, ResetAt: weeklyResetAt},
		})
		_, _ = ledgerWk.RecordRun(RunRecord{
			Timestamp: weeklyResetAt.Add(-time.Minute), RunID: "old-wk", Department: DeptFrontend,
			Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 100}, WeeklyQuotaPct: 15,
		})
		_, _ = ledgerWk.RecordRun(RunRecord{
			Timestamp: weeklyResetAt.Add(6 * time.Minute), RunID: "post-cap-wk", Department: DeptFrontend,
			Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 100}, WeeklyQuotaPct: 2,
		})
		_ = ledgerWk.UpdateQuota(QuotaSnapshot{
			CapturedAt: weeklyResetAt.Add(5 * time.Minute),
			FiveHour:   QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: weeklyResetAt.Add(4 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 88, RemainingPct: 12, ResetAt: weeklyResetAt.Add(7 * 24 * time.Hour)},
		})
		decWk, _ := ledgerWk.EvaluateStart(StartRequest{Department: DeptFrontend, RequestedModel: "gemini-4-neon-medium"})
		if decWk.Allowed || !decWk.ReserveFloorHit {
			t.Errorf("weekly rollover discarded post-capture pending burn: %+v (want blocked at 12-2=10%%)", decWk)
		}
		wantWkUtil := (2.0 / 27.0) * 100
		if math.Abs(decWk.DepartmentUtilPct-wantWkUtil) > 1e-6 {
			t.Errorf("weekly rollover DepartmentUtilPct = %v, want %v", decWk.DepartmentUtilPct, wantWkUtil)
		}
	})

	t.Run("run_between_reset_and_first_post_reset_poll_charges_department", func(t *testing.T) {
		resetAt := now.Add(4 * time.Hour)
		weeklyResetAt := now.Add(96 * time.Hour)
		clock := resetAt.Add(6 * time.Minute)
		ledger, _ := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return clock }))
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: now,
			FiveHour:   QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: resetAt},
			Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: weeklyResetAt},
		})
		// First post-reset poll arrives 5m after reset.
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: resetAt.Add(5 * time.Minute),
			FiveHour:   QuotaWindow{UsedPct: 30, RemainingPct: 70, ResetAt: resetAt.Add(5 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: weeklyResetAt},
		})
		// Delayed run from 1m after reset (before the poll) must charge Backend's new 5h slice
		// without adding to global pending burn.
		_, _ = ledger.RecordRun(RunRecord{
			Timestamp: resetAt.Add(time.Minute), RunID: "gap-delayed-5h", Department: DeptBackend,
			Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 30,
		})
		// Genuinely prior-window run (1m before reset) must not charge Frontend.
		_, _ = ledger.RecordRun(RunRecord{
			Timestamp: resetAt.Add(-time.Minute), RunID: "prior-5h", Department: DeptFrontend,
			Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 25,
		})
		decBE, _ := ledger.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-4-neon-medium"})
		if decBE.Allowed || decBE.Brake != BrakeDrain || decBE.ReserveFloorHit {
			t.Errorf("gap 5h run decision = %+v, want drain without ReserveFloorHit", decBE)
		}
		decFE, _ := ledger.EvaluateStart(StartRequest{Department: DeptFrontend, RequestedModel: "gemini-4-neon-medium"})
		if !decFE.Allowed || decFE.DepartmentUtilPct != 0 {
			t.Errorf("prior 5h run charged Frontend: %+v", decFE)
		}

		// Same boundary behavior for weekly rollover.
		clock = weeklyResetAt.Add(6 * time.Minute)
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: weeklyResetAt.Add(5 * time.Minute),
			FiveHour:   QuotaWindow{UsedPct: 30, RemainingPct: 70, ResetAt: resetAt.Add(5 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 30, RemainingPct: 70, ResetAt: weeklyResetAt.Add(7 * 24 * time.Hour)},
		})
		_, _ = ledger.RecordRun(RunRecord{
			Timestamp: weeklyResetAt.Add(time.Minute), RunID: "gap-delayed-wk", Department: DeptFrontend,
			Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 100}, WeeklyQuotaPct: 25,
		})
		_, _ = ledger.RecordRun(RunRecord{
			Timestamp: weeklyResetAt.Add(-time.Minute), RunID: "prior-wk", Department: DeptBoss,
			Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 100}, WeeklyQuotaPct: 10,
		})
		decFEWk, _ := ledger.EvaluateStart(StartRequest{Department: DeptFrontend, RequestedModel: "gemini-4-neon-medium"})
		if decFEWk.Allowed || decFEWk.Brake != BrakeDrain || decFEWk.ReserveFloorHit {
			t.Errorf("gap weekly run decision = %+v, want drain without ReserveFloorHit (25/27=92.6%%)", decFEWk)
		}
		decBoss, _ := ledger.EvaluateStart(StartRequest{Department: DeptBoss, RequestedModel: "gemini-4-neon-medium"})
		if !decBoss.Allowed || decBoss.DepartmentUtilPct != 0 {
			t.Errorf("prior weekly run charged Boss: %+v", decBoss)
		}
	})

	t.Run("early_rollover_anchors_window_start_at_captured_at", func(t *testing.T) {
		resetAt := now.Add(4 * time.Hour)
		earlyCap := resetAt.Add(-10 * time.Minute)
		ledger, _ := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return earlyCap.Add(time.Minute) }))
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: now,
			FiveHour:   QuotaWindow{UsedPct: 50, RemainingPct: 50, ResetAt: resetAt},
			Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: now.Add(96 * time.Hour)},
		})
		// ResetAt jumps forward by >= 5m before prev.ResetAt passes.
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: earlyCap,
			FiveHour:   QuotaWindow{UsedPct: 0, RemainingPct: 100, ResetAt: earlyCap.Add(5 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: now.Add(96 * time.Hour)},
		})
		_, _ = ledger.RecordRun(RunRecord{
			Timestamp: earlyCap.Add(-time.Minute), RunID: "early-prior", Department: DeptFrontend,
			Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 10,
		})
		_, _ = ledger.RecordRun(RunRecord{
			Timestamp: earlyCap.Add(time.Minute), RunID: "early-current", Department: DeptBackend,
			Model: "gemini-4-neon-medium", Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 10,
		})
		decFE, _ := ledger.EvaluateStart(StartRequest{Department: DeptFrontend, RequestedModel: "gemini-4-neon-medium"})
		if decFE.DepartmentUtilPct != 0 {
			t.Errorf("pre-early-rollover run charged Frontend: %+v", decFE)
		}
		decBE, _ := ledger.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-4-neon-medium"})
		wantBE := (10.0 / 31.5) * 100
		if math.Abs(decBE.DepartmentUtilPct-wantBE) > 1e-6 {
			t.Errorf("post-early-rollover run DepartmentUtilPct = %v, want %v", decBE.DepartmentUtilPct, wantBE)
		}
	})
}

func TestBudgetLedger_BorrowIDsPrunedAndBothWindowDowngrade(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

	t.Run("reuse_borrow_id_after_rollover", func(t *testing.T) {
		ledger, _ := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return now }))
		b1 := BorrowRequest{
			ID: "b1", From: DeptFrontend, To: DeptBackend, Window: QuotaWindowFiveHour,
			AmountPct: 10, Approved: true, ApprovedBy: "boss",
		}
		if err := ledger.ApproveBorrow(b1); err != nil {
			t.Fatalf("ApproveBorrow initial: %v", err)
		}
		// Resetting the unrelated weekly window must keep b1 active and deduplicated.
		ledger.ResetWindow(QuotaWindowWeekly)
		if err := ledger.ApproveBorrow(b1); err != nil {
			t.Fatalf("ApproveBorrow retry after unrelated reset: %v", err)
		}
		if got := len(ledger.Borrows()); got != 1 {
			t.Fatalf("len(Borrows) after weekly reset = %d, want 1", got)
		}

		// Resetting the 5h window prunes b1 and its seen ID so b1 can be approved again next window.
		ledger.ResetWindow(QuotaWindowFiveHour)
		if got := len(ledger.Borrows()); got != 0 {
			t.Fatalf("len(Borrows) after 5h reset = %d, want 0", got)
		}
		if err := ledger.ApproveBorrow(b1); err != nil {
			t.Fatalf("ApproveBorrow next window: %v", err)
		}
		if got := len(ledger.Borrows()); got != 1 {
			t.Fatalf("len(Borrows) after re-approval = %d, want 1", got)
		}
		// Backend slice should be 35 + 10 = 45% of 90% = 40.5%; 20.25% used => 50% util.
		_, _ = ledger.RecordRun(RunRecord{
			RunID: "u1", Department: DeptBackend, Model: "gemini-4-neon-medium",
			Usage: Usage{InputTokens: 100}, FiveHourQuotaPct: 20.25,
		})
		_ = ledger.UpdateQuota(QuotaSnapshot{
			CapturedAt: now,
			FiveHour:   QuotaWindow{UsedPct: 20.25, RemainingPct: 79.75, ResetAt: now.Add(4 * time.Hour)},
			Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: now.Add(96 * time.Hour)},
		})
		dec, _ := ledger.EvaluateStart(StartRequest{Department: DeptBackend, RequestedModel: "gemini-4-neon-medium"})
		if math.Abs(dec.DepartmentUtilPct-50.0) > 1e-6 {
			t.Errorf("DepartmentUtilPct = %v, want 50.0 (re-approved borrow not applied)", dec.DepartmentUtilPct)
		}
	})

	t.Run("both_window_borrow_downgrades_then_prunes", func(t *testing.T) {
		ledger, _ := NewBudgetLedger(DefaultBudgetConfig(), WithBudgetClock(func() time.Time { return now }))
		bBoth := BorrowRequest{
			ID: "b-both", From: DeptFrontend, To: DeptBackend, Window: QuotaWindowBoth,
			AmountPct: 10, Approved: true, ApprovedBy: "boss",
		}
		if err := ledger.ApproveBorrow(bBoth); err != nil {
			t.Fatalf("ApproveBorrow(both): %v", err)
		}

		// Reset 5h only: record must downgrade to weekly and remain deduplicated while weekly is active.
		ledger.ResetWindow(QuotaWindowFiveHour)
		borrows := ledger.Borrows()
		if len(borrows) != 1 || borrows[0].Window != QuotaWindowWeekly {
			t.Fatalf("after 5h reset, Borrows() = %+v, want single QuotaWindowWeekly borrow", borrows)
		}
		if err := ledger.ApproveBorrow(bBoth); err != nil {
			t.Fatalf("retry while weekly still active: %v", err)
		}
		if got := len(ledger.Borrows()); got != 1 {
			t.Fatalf("retry duplicated borrow: %+v", ledger.Borrows())
		}

		// Reset weekly: borrow and its seen ID are now fully removed.
		ledger.ResetWindow(QuotaWindowWeekly)
		if got := ledger.Borrows(); len(got) != 0 {
			t.Fatalf("after both windows reset, Borrows() = %+v, want empty", got)
		}
		if err := ledger.ApproveBorrow(bBoth); err != nil {
			t.Fatalf("re-approve after both windows reset: %v", err)
		}
		if got := ledger.Borrows(); len(got) != 1 || got[0].Window != QuotaWindowBoth {
			t.Fatalf("re-approved both borrow = %+v, want single QuotaWindowBoth", got)
		}
	})
}
