package inference

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestQuotaHelperProcess is a cross-platform fake `agy` subprocess helper.
// It only runs when GO_WANT_QUOTA_HELPER=1 is set in the environment.
func TestQuotaHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_QUOTA_HELPER") != "1" {
		return
	}
	mode := os.Getenv("QUOTA_HELPER_MODE")
	switch mode {
	case "ok":
		// Verify expected argv was passed after "--".
		args := helperArgsAfterSeparator(os.Args)
		if len(args) != 2 || args[0] != "usage" || args[1] != "--json" {
			fmt.Fprintf(os.Stderr, "unexpected args: %v\n", args)
			os.Exit(2)
		}
		fmt.Print(`{"five_hour":{"used_pct":25.0,"reset_at":"2026-12-24T17:00:00Z"},"weekly":{"used_pct":40.0,"reset_at":"2026-12-30T00:00:00Z"}}`)
		os.Exit(0)
	case "fail":
		fmt.Fprint(os.Stderr, "agy: not signed in")
		os.Exit(1)
	case "slow":
		time.Sleep(5 * time.Second)
		os.Exit(0)
	default:
		fmt.Fprintf(os.Stderr, "unknown mode %q\n", mode)
		os.Exit(2)
	}
}

func helperArgsAfterSeparator(argv []string) []string {
	for i, a := range argv {
		if a == "--" {
			return argv[i+1:]
		}
	}
	return nil
}

func helperSubprocessRunner(t *testing.T, mode string) CommandRunner {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	return func(ctx context.Context, _ string, args ...string) ([]byte, error) {
		cmdArgs := append([]string{"-test.run=^TestQuotaHelperProcess$", "--"}, args...)
		cmd := exec.CommandContext(ctx, exe, cmdArgs...)
		cmd.Env = append(os.Environ(),
			"GO_WANT_QUOTA_HELPER=1",
			"QUOTA_HELPER_MODE="+mode,
		)
		return runQuotaCommand(ctx, cmd)
	}
}

func TestParseAgyUsageJSON_ValidShapes(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

	t.Run("used_pct_and_reset_at", func(t *testing.T) {
		raw := []byte(`{
			"five_hour": {"used_pct": 32.5, "reset_at": "2026-12-24T16:30:00Z"},
			"weekly":    {"used_pct": 18.0, "reset_at": "2026-12-31T00:00:00Z"}
		}`)
		snap, err := ParseAgyUsageJSON(raw, now)
		if err != nil {
			t.Fatalf("ParseAgyUsageJSON error = %v", err)
		}
		if snap.FiveHour.UsedPct != 32.5 || snap.FiveHour.RemainingPct != 67.5 {
			t.Errorf("FiveHour = %+v, want used=32.5 rem=67.5", snap.FiveHour)
		}
		if !snap.FiveHour.ResetAt.Equal(time.Date(2026, 12, 24, 16, 30, 0, 0, time.UTC)) {
			t.Errorf("FiveHour.ResetAt = %v", snap.FiveHour.ResetAt)
		}
		if snap.Weekly.UsedPct != 18.0 || snap.Weekly.RemainingPct != 82.0 {
			t.Errorf("Weekly = %+v, want used=18 rem=82", snap.Weekly)
		}
		if !snap.CapturedAt.Equal(now) {
			t.Errorf("CapturedAt = %v, want %v", snap.CapturedAt, now)
		}
	})

	t.Run("remaining_pct_and_reset_in_seconds", func(t *testing.T) {
		raw := []byte(`{
			"status": "SUCCESS",
			"5h": {"left_pct": 70.0, "reset_in_seconds": 7200},
			"7d": {"remaining_pct": 60.0, "resets_in_seconds": 86400}
		}`)
		snap, err := ParseAgyUsageJSON(raw, now)
		if err != nil {
			t.Fatalf("ParseAgyUsageJSON error = %v", err)
		}
		if snap.FiveHour.UsedPct != 30.0 || snap.FiveHour.RemainingPct != 70.0 {
			t.Errorf("FiveHour = %+v, want used=30 rem=70", snap.FiveHour)
		}
		if !snap.FiveHour.ResetAt.Equal(now.Add(2 * time.Hour)) {
			t.Errorf("FiveHour.ResetAt = %v, want %v", snap.FiveHour.ResetAt, now.Add(2*time.Hour))
		}
		if snap.Weekly.UsedPct != 40.0 || snap.Weekly.RemainingPct != 60.0 {
			t.Errorf("Weekly = %+v, want used=40 rem=60", snap.Weekly)
		}
		if !snap.Weekly.ResetAt.Equal(now.Add(24 * time.Hour)) {
			t.Errorf("Weekly.ResetAt = %v, want %v", snap.Weekly.ResetAt, now.Add(24*time.Hour))
		}
	})
}

func TestParseAgyUsageJSON_RejectsInvalidInputs(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	badCases := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"malformed_json", "{not-json"},
		{"trailing_garbage", `{"five_hour":{"used_pct":10,"reset_at":"2026-12-24T17:00:00Z"},"weekly":{"used_pct":10,"reset_at":"2026-12-30T00:00:00Z"}} extra`},
		{"error_status", `{"status":"ERROR","error":"auth expired"}`},
		{"missing_weekly", `{"five_hour":{"used_pct":10,"reset_at":"2026-12-24T17:00:00Z"}}`},
		{"missing_five_hour", `{"weekly":{"used_pct":10,"reset_at":"2026-12-30T00:00:00Z"}}`},
		{"negative_used_pct", `{"five_hour":{"used_pct":-1,"reset_at":"2026-12-24T17:00:00Z"},"weekly":{"used_pct":10,"reset_at":"2026-12-30T00:00:00Z"}}`},
		{"over_100_pct", `{"five_hour":{"used_pct":101,"reset_at":"2026-12-24T17:00:00Z"},"weekly":{"used_pct":10,"reset_at":"2026-12-30T00:00:00Z"}}`},
		{"contradictory_used_and_remaining", `{"five_hour":{"used_pct":40,"remaining_pct":40,"reset_at":"2026-12-24T17:00:00Z"},"weekly":{"used_pct":10,"reset_at":"2026-12-30T00:00:00Z"}}`},
		{"missing_pct", `{"five_hour":{"reset_at":"2026-12-24T17:00:00Z"},"weekly":{"used_pct":10,"reset_at":"2026-12-30T00:00:00Z"}}`},
		{"missing_reset", `{"five_hour":{"used_pct":10},"weekly":{"used_pct":10,"reset_at":"2026-12-30T00:00:00Z"}}`},
		{"bad_reset_timestamp", `{"five_hour":{"used_pct":10,"reset_at":"not-a-time"},"weekly":{"used_pct":10,"reset_at":"2026-12-30T00:00:00Z"}}`},
		{"negative_reset_seconds", `{"five_hour":{"used_pct":10,"reset_in_seconds":-5},"weekly":{"used_pct":10,"reset_at":"2026-12-30T00:00:00Z"}}`},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseAgyUsageJSON([]byte(tc.raw), now); err == nil {
				t.Errorf("ParseAgyUsageJSON(%s) = nil error, want error", tc.name)
			}
		})
	}
}

func TestWeightedTokens(t *testing.T) {
	prices := DefaultPriceTable()
	u := Usage{
		InputTokens:     1000,
		CacheReadTokens: 1000,
		OutputTokens:    1000, // includes 600 thinking tokens
		ThinkingTokens:  600,
	}
	// Carbon: 1000*4 + 1000*0.20 + 1000*20 = 24200 weighted units (thinking not double-counted).
	gotCarbon := WeightedTokens("gemini-4-carbon-high", u, prices)
	if math.Abs(gotCarbon-24200) > 1e-6 {
		t.Errorf("WeightedTokens(carbon) = %v, want 24200", gotCarbon)
	}
	// With ThinkingCountsAsOutput=false, only 400 visible output tokens count.
	noThink := PriceTable{
		"gemini-4-carbon-high": {InputUSDPerMTok: 4, OutputUSDPerMTok: 20, CachedInputUSDPerMTok: 0.20, ThinkingCountsAsOutput: BoolPtr(false)},
	}
	gotNoThink := WeightedTokens("gemini-4-carbon-high", u, noThink)
	if math.Abs(gotNoThink-12200) > 1e-6 {
		t.Errorf("WeightedTokens(carbon, no thinking) = %v, want 12200", gotNoThink)
	}
	// Hydrogen is cheaper than Carbon for identical tokens.
	gotHydrogen := WeightedTokens("gemini-4-hydrogen-medium", u, prices)
	if !(gotHydrogen > 0 && gotHydrogen < gotCarbon) {
		t.Errorf("WeightedTokens(hydrogen) = %v, want (0, %v)", gotHydrogen, gotCarbon)
	}
	// Unknown model still produces positive fallback weighted burn (without double-counting thinking).
	gotUnknown := WeightedTokens("unknown-model", u, prices)
	wantUnknown := 1000.0 + 50.0 + 5000.0
	if math.Abs(gotUnknown-wantUnknown) > 1e-6 {
		t.Errorf("WeightedTokens(unknown) = %v, want %v", gotUnknown, wantUnknown)
	}
	// Negative token counts or thinking > output yield 0.
	if got := WeightedTokens("gemini-4-carbon-high", Usage{InputTokens: -5}, prices); got != 0 {
		t.Errorf("WeightedTokens(negative) = %v, want 0", got)
	}
	if got := WeightedTokens("gemini-4-carbon-high", Usage{OutputTokens: 100, ThinkingTokens: 200}, prices); got != 0 {
		t.Errorf("WeightedTokens(thinking > output) = %v, want 0", got)
	}
}

func TestQuotaPoller_SubprocessCrossPlatform(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

	t.Run("success", func(t *testing.T) {
		poller := NewQuotaPoller(
			WithQuotaRunner(helperSubprocessRunner(t, "ok")),
			WithQuotaClock(func() time.Time { return now }),
		)
		snap, err := poller.Poll(context.Background())
		if err != nil {
			t.Fatalf("Poll() error = %v", err)
		}
		if snap.FiveHour.UsedPct != 25.0 || snap.Weekly.UsedPct != 40.0 {
			t.Errorf("snap = %+v, want 5h=25 weekly=40", snap)
		}
	})

	t.Run("nonzero_exit_includes_stderr", func(t *testing.T) {
		poller := NewQuotaPoller(
			WithQuotaRunner(helperSubprocessRunner(t, "fail")),
			WithQuotaClock(func() time.Time { return now }),
		)
		_, err := poller.Poll(context.Background())
		if err == nil || !strings.Contains(err.Error(), "not signed in") {
			t.Fatalf("Poll() err = %v, want stderr context", err)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		poller := NewQuotaPoller(
			WithQuotaRunner(helperSubprocessRunner(t, "slow")),
			WithQuotaTimeout(100*time.Millisecond),
		)
		_, err := poller.Poll(context.Background())
		if !errors.Is(err, ErrTimeout) {
			t.Fatalf("Poll() err = %v, want ErrTimeout", err)
		}
	})
}

func TestQuotaPoller_CalibratesRunwayETA(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	fiveHourReset := now.Add(4 * time.Hour)
	weeklyReset := now.Add(5 * 24 * time.Hour)

	var (
		mu       sync.Mutex
		response string
	)
	poller := NewQuotaPoller(
		WithQuotaClock(func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		}),
		WithQuotaRunner(func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name != "agy" || len(args) != 2 || args[0] != "usage" || args[1] != "--json" {
				return nil, fmt.Errorf("unexpected command: %s %v", name, args)
			}
			mu.Lock()
			defer mu.Unlock()
			return []byte(response), nil
		}),
		WithQuotaPriceTable(DefaultPriceTable()),
	)

	// Poll 1 at t=0: 20% of 5h used (80% left), 10% of weekly used (90% left).
	response = fmt.Sprintf(`{"five_hour":{"used_pct":20,"reset_at":%q},"weekly":{"used_pct":10,"reset_at":%q}}`,
		fiveHourReset.Format(time.RFC3339), weeklyReset.Format(time.RFC3339))
	if _, err := poller.Poll(context.Background()); err != nil {
		t.Fatalf("Poll 1: %v", err)
	}
	est, ok := poller.Runway()
	if !ok {
		t.Fatal("Runway() = false after Poll 1")
	}
	if est.FiveHour.HasETA {
		t.Errorf("expected HasETA=false on first sample, got %+v", est.FiveHour)
	}
	if est.FiveHour.ResetIn != 4*time.Hour {
		t.Errorf("ResetIn = %v, want 4h", est.FiveHour.ResetIn)
	}

	// Burn 1M Neon input tokens (= 3,000,000 weighted units) over 30 minutes.
	poller.RecordUsage("gemini-4-neon-medium", Usage{InputTokens: 1_000_000})

	// Poll 2 at t=+30m: 5h jumps 20% -> 40% (+20% in 0.5h = 40%/hr; 60% left -> empty in 1.5h < reset in 3.5h!).
	// Weekly jumps 10% -> 12% (+2% in 0.5h = 4%/hr; 88% left -> empty in 22h < reset in 119.5h).
	mu.Lock()
	now = now.Add(30 * time.Minute)
	response = fmt.Sprintf(`{"five_hour":{"used_pct":40,"reset_at":%q},"weekly":{"used_pct":12,"reset_at":%q}}`,
		fiveHourReset.Format(time.RFC3339), weeklyReset.Format(time.RFC3339))
	mu.Unlock()
	if _, err := poller.Poll(context.Background()); err != nil {
		t.Fatalf("Poll 2: %v", err)
	}

	est, ok = poller.Runway()
	if !ok {
		t.Fatal("Runway() = false after Poll 2")
	}
	if !est.FiveHour.HasETA {
		t.Fatal("FiveHour.HasETA = false, want true")
	}
	if math.Abs(est.FiveHour.PctPerHour-40.0) > 1e-6 {
		t.Errorf("FiveHour.PctPerHour = %v, want 40", est.FiveHour.PctPerHour)
	}
	if est.FiveHour.EmptyIn != 90*time.Minute {
		t.Errorf("FiveHour.EmptyIn = %v, want 1h30m", est.FiveHour.EmptyIn)
	}
	if est.FiveHour.ResetIn != 210*time.Minute {
		t.Errorf("FiveHour.ResetIn = %v, want 3h30m", est.FiveHour.ResetIn)
	}
	if !est.FiveHour.WillExhaustEarly {
		t.Error("FiveHour.WillExhaustEarly = false, want true (1h30m < 3h30m)")
	}
	// Calibration: 3,000,000 weighted tokens / 20% = 150,000 tokens per 1%.
	if math.Abs(est.FiveHour.TokensPerPct-150_000) > 1e-3 {
		t.Errorf("FiveHour.TokensPerPct = %v, want 150000", est.FiveHour.TokensPerPct)
	}
	// Usable left above 10% reserve floor: 60% - 10% = 50%.
	if math.Abs(est.FiveHour.UsableLeftPct-50.0) > 1e-6 {
		t.Errorf("FiveHour.UsableLeftPct = %v, want 50", est.FiveHour.UsableLeftPct)
	}

	// Poll 3 at t=+45m (15m later): 5h % did not tick yet (still 40%),
	// but 500k Neon input tokens (1,500,000 weighted units = 10% at 150k/%) were burned in 0.25h => 40%/hr.
	poller.RecordUsage("gemini-4-neon-medium", Usage{InputTokens: 500_000})
	mu.Lock()
	now = now.Add(15 * time.Minute)
	response = fmt.Sprintf(`{"five_hour":{"used_pct":40,"reset_at":%q},"weekly":{"used_pct":12,"reset_at":%q}}`,
		fiveHourReset.Format(time.RFC3339), weeklyReset.Format(time.RFC3339))
	mu.Unlock()
	if _, err := poller.Poll(context.Background()); err != nil {
		t.Fatalf("Poll 3: %v", err)
	}
	est, _ = poller.Runway()
	if !est.FiveHour.HasETA {
		t.Fatal("expected calibrated token burn to produce ETA even when % did not tick")
	}
	if math.Abs(est.FiveHour.PctPerHour-40.0) > 1e-6 {
		t.Errorf("calibrated PctPerHour = %v, want 40", est.FiveHour.PctPerHour)
	}

	// Poll 3b at t=+60m (15m later): another 500k Neon input tokens (total 3M since t=+30m),
	// and real 5h % ticks 40% -> 60% (+20% over 30m). TokensPerPct must stay unbiased at 150,000.
	poller.RecordUsage("gemini-4-neon-medium", Usage{InputTokens: 500_000})
	mu.Lock()
	now = now.Add(15 * time.Minute)
	response = fmt.Sprintf(`{"five_hour":{"used_pct":60,"reset_at":%q},"weekly":{"used_pct":14,"reset_at":%q}}`,
		fiveHourReset.Format(time.RFC3339), weeklyReset.Format(time.RFC3339))
	mu.Unlock()
	if _, err := poller.Poll(context.Background()); err != nil {
		t.Fatalf("Poll 3b: %v", err)
	}
	est, _ = poller.Runway()
	if math.Abs(est.FiveHour.TokensPerPct-150_000) > 1e-3 {
		t.Errorf("after sub-tick + real tick, TokensPerPct = %v, want unbiased 150000", est.FiveHour.TokensPerPct)
	}
	if math.Abs(est.FiveHour.PctPerHour-40.0) > 1e-6 {
		t.Errorf("after sub-tick + real tick, PctPerHour = %v, want 40", est.FiveHour.PctPerHour)
	}

	// Poll 4: 5h window resets (new ResetAt, UsedPct drops to 5%).
	// Burn rate resets cleanly (no negative rate), while TokensPerPct calibration is preserved.
	mu.Lock()
	now = now.Add(4 * time.Hour)
	newReset := now.Add(5 * time.Hour)
	response = fmt.Sprintf(`{"five_hour":{"used_pct":5,"reset_at":%q},"weekly":{"used_pct":50,"reset_at":%q}}`,
		newReset.Format(time.RFC3339), weeklyReset.Format(time.RFC3339))
	mu.Unlock()
	if _, err := poller.Poll(context.Background()); err != nil {
		t.Fatalf("Poll 4: %v", err)
	}
	est, _ = poller.Runway()
	if est.FiveHour.PctPerHour < 0 || est.FiveHour.HasETA {
		t.Errorf("after window reset, expected clean baseline without negative rate: %+v", est.FiveHour)
	}
	if math.Abs(est.FiveHour.TokensPerPct-150_000) > 1e-3 {
		t.Errorf("expected TokensPerPct calibration preserved across reset, got %v", est.FiveHour.TokensPerPct)
	}
}

func TestQuotaPoller_ExhaustedAndRaceSafety(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	poller := NewQuotaPoller(WithQuotaClock(func() time.Time { return now }))

	err := poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now,
		FiveHour:   QuotaWindow{UsedPct: 100, RemainingPct: 0, ResetAt: now.Add(2 * time.Hour)},
		Weekly:     QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: now.Add(48 * time.Hour)},
	})
	if err != nil {
		t.Fatalf("ObserveSnapshot: %v", err)
	}
	est, ok := poller.Runway()
	if !ok {
		t.Fatal("Runway = false")
	}
	if !est.FiveHour.HasETA || est.FiveHour.EmptyIn != 0 || !est.FiveHour.WillExhaustEarly {
		t.Errorf("exhausted 5h window = %+v, want HasETA=true EmptyIn=0 WillExhaustEarly=true", est.FiveHour)
	}

	// Concurrent reads and usage recording must be race-free.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				poller.RecordUsage("gemini-4-hydrogen-medium", Usage{InputTokens: 100, OutputTokens: 50})
				_, _ = poller.Latest()
				_, _ = poller.Runway()
			}
		}()
	}
	wg.Wait()
}

func TestQuotaPoller_RejectsOutOfOrderSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	reset5h := now.Add(4 * time.Hour)
	resetWeekly := now.Add(96 * time.Hour)
	poller := NewQuotaPoller(WithQuotaClock(func() time.Time { return now }))

	_ = poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now,
		FiveHour:   QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: reset5h},
		Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: resetWeekly},
	})
	poller.RecordUsage("gemini-4-neon-medium", Usage{InputTokens: 1_000_000})
	_ = poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now.Add(30 * time.Minute),
		FiveHour:   QuotaWindow{UsedPct: 40, RemainingPct: 60, ResetAt: reset5h},
		Weekly:     QuotaWindow{UsedPct: 12, RemainingPct: 88, ResetAt: resetWeekly},
	})
	beforeEst, _ := poller.Runway()

	// Delayed snapshot captured earlier (12:15) with lower UsedPct must be rejected without mutating state.
	err := poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now.Add(15 * time.Minute),
		FiveHour:   QuotaWindow{UsedPct: 25, RemainingPct: 75, ResetAt: reset5h},
		Weekly:     QuotaWindow{UsedPct: 11, RemainingPct: 89, ResetAt: resetWeekly},
	})
	if err == nil {
		t.Fatal("ObserveSnapshot(older) = nil, want error")
	}
	latest, ok := poller.Latest()
	if !ok || latest.FiveHour.UsedPct != 40 || !latest.CapturedAt.Equal(now.Add(30*time.Minute)) {
		t.Errorf("older snapshot mutated Latest: %+v", latest)
	}
	afterEst, _ := poller.Runway()
	if afterEst.FiveHour.PctPerHour != beforeEst.FiveHour.PctPerHour || afterEst.FiveHour.TokensPerPct != beforeEst.FiveHour.TokensPerPct {
		t.Errorf("older snapshot mutated calibration: before=%+v after=%+v", beforeEst.FiveHour, afterEst.FiveHour)
	}
}

func TestQuotaPoller_SmallDownwardPctCorrectionDoesNotRollover(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	reset5h := now.Add(4 * time.Hour)
	resetWeekly := now.Add(96 * time.Hour)
	poller := NewQuotaPoller(WithQuotaClock(func() time.Time { return now }))

	_ = poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now,
		FiveHour:   QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: reset5h},
		Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: resetWeekly},
	})
	poller.RecordUsage("gemini-4-neon-medium", Usage{InputTokens: 1_000_000})
	_ = poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now.Add(30 * time.Minute),
		FiveHour:   QuotaWindow{UsedPct: 40, RemainingPct: 60, ResetAt: reset5h},
		Weekly:     QuotaWindow{UsedPct: 12, RemainingPct: 88, ResetAt: resetWeekly},
	})
	// Burn 1M Neon input tokens (3M weighted units) before a small downward % adjustment in the SAME reset window.
	poller.RecordUsage("gemini-4-neon-medium", Usage{InputTokens: 1_000_000})
	if err := poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now.Add(35 * time.Minute),
		FiveHour:   QuotaWindow{UsedPct: 39, RemainingPct: 61, ResetAt: reset5h},
		Weekly:     QuotaWindow{UsedPct: 12, RemainingPct: 88, ResetAt: resetWeekly},
	}); err != nil {
		t.Fatalf("ObserveSnapshot correction: %v", err)
	}
	// Next tick climbs 39 -> 49 (+10%); calibration must still be active and pctPerHour non-negative.
	if err := poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now.Add(45 * time.Minute),
		FiveHour:   QuotaWindow{UsedPct: 49, RemainingPct: 51, ResetAt: reset5h},
		Weekly:     QuotaWindow{UsedPct: 12, RemainingPct: 88, ResetAt: resetWeekly},
	}); err != nil {
		t.Fatalf("ObserveSnapshot after correction: %v", err)
	}
	est, _ := poller.Runway()
	if est.FiveHour.PctPerHour <= 0 {
		t.Errorf("expected positive PctPerHour after correction+tick, got %+v", est.FiveHour)
	}
	// Because 3M weighted units were preserved instead of wiped as a rollover,
	// EMA updates from 150k using 3M/10% = 300k -> 225k!
	if math.Abs(est.FiveHour.TokensPerPct-225_000) > 1e-3 {
		t.Errorf("TokensPerPct = %v, want 225000 (downward correction wiped tokensSinceTick?)", est.FiveHour.TokensPerPct)
	}
}

func TestQuotaPoller_RunwayAgesBetweenPolls(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	reset5h := now.Add(4 * time.Hour)
	resetWeekly := now.Add(96 * time.Hour)
	poller := NewQuotaPoller(WithQuotaClock(func() time.Time { return now }))

	_ = poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now,
		FiveHour:   QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: reset5h},
		Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: resetWeekly},
	})
	now = now.Add(30 * time.Minute)
	_ = poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now,
		FiveHour:   QuotaWindow{UsedPct: 40, RemainingPct: 60, ResetAt: reset5h}, // 40%/hr => EmptyIn 1h30m, ResetIn 3h30m
		Weekly:     QuotaWindow{UsedPct: 12, RemainingPct: 88, ResetAt: resetWeekly},
	})

	// Advance clock by 20 minutes without polling again.
	now = now.Add(20 * time.Minute)
	est, ok := poller.Runway()
	if !ok {
		t.Fatal("Runway = false")
	}
	if est.FiveHour.ResetIn != 190*time.Minute {
		t.Errorf("ResetIn = %v, want 3h10m (aged by 20m)", est.FiveHour.ResetIn)
	}
	if est.FiveHour.EmptyIn != 70*time.Minute {
		t.Errorf("EmptyIn = %v, want 1h10m (aged by 20m)", est.FiveHour.EmptyIn)
	}
}

func TestQuotaPoller_ResetAtJitterDoesNotRollover(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	reset5h := now.Add(4 * time.Hour)
	resetWeekly := now.Add(96 * time.Hour)
	poller := NewQuotaPoller(WithQuotaClock(func() time.Time { return now }))

	_ = poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now,
		FiveHour:   QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: reset5h},
		Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: resetWeekly},
	})
	poller.RecordUsage("gemini-4-neon-medium", Usage{InputTokens: 1_000_000})
	_ = poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now.Add(30 * time.Minute),
		FiveHour:   QuotaWindow{UsedPct: 40, RemainingPct: 60, ResetAt: reset5h},
		Weekly:     QuotaWindow{UsedPct: 12, RemainingPct: 88, ResetAt: resetWeekly},
	})

	// Burn 500k Neon input tokens (1.5M weighted = 10% at 150k/%) over 15m -> 40%/hr.
	// Relative reset_in_seconds jitter (+1s) inside the same window must not wipe calibration or accumulators.
	poller.RecordUsage("gemini-4-neon-medium", Usage{InputTokens: 500_000})
	if err := poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now.Add(45 * time.Minute),
		FiveHour:   QuotaWindow{UsedPct: 40, RemainingPct: 60, ResetAt: reset5h.Add(time.Second)},
		Weekly:     QuotaWindow{UsedPct: 12, RemainingPct: 88, ResetAt: resetWeekly.Add(time.Second)},
	}); err != nil {
		t.Fatalf("ObserveSnapshot(jitter): %v", err)
	}
	est, _ := poller.Runway()
	if !est.FiveHour.HasETA || math.Abs(est.FiveHour.PctPerHour-40.0) > 1e-6 || math.Abs(est.FiveHour.TokensPerPct-150_000) > 1e-3 {
		t.Errorf("ResetAt +1s jitter wiped calibration/burn rate: %+v", est.FiveHour)
	}

	// Another 500k (total 3M since t=+30m) and +20% tick at +60m: TokensPerPct stays unbiased at 150,000.
	poller.RecordUsage("gemini-4-neon-medium", Usage{InputTokens: 500_000})
	if err := poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now.Add(60 * time.Minute),
		FiveHour:   QuotaWindow{UsedPct: 60, RemainingPct: 40, ResetAt: reset5h.Add(2 * time.Second)},
		Weekly:     QuotaWindow{UsedPct: 12, RemainingPct: 88, ResetAt: resetWeekly.Add(time.Second)},
	}); err != nil {
		t.Fatalf("ObserveSnapshot(tick after jitter): %v", err)
	}
	if est, _ = poller.Runway(); math.Abs(est.FiveHour.TokensPerPct-150_000) > 1e-3 {
		t.Errorf("ResetAt jitter wiped tokensSinceTick (got TokensPerPct=%v, want 150000)", est.FiveHour.TokensPerPct)
	}

	// Small +1s jitter right after prev.ResetAt with usage recorded and no usage drop must not roll over.
	poller.RecordUsage("gemini-4-neon-medium", Usage{InputTokens: 500_000})
	atReset := reset5h.Add(3 * time.Second)
	if err := poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: atReset,
		FiveHour:   QuotaWindow{UsedPct: 60, RemainingPct: 40, ResetAt: atReset},
		Weekly:     QuotaWindow{UsedPct: 12, RemainingPct: 88, ResetAt: resetWeekly.Add(time.Second)},
	}); err != nil {
		t.Fatalf("ObserveSnapshot(atReset jitter): %v", err)
	}
	if est, _ = poller.Runway(); !est.FiveHour.HasETA {
		t.Errorf("atReset +1s jitter without usage drop wiped calibration: %+v", est.FiveHour)
	}

	// Past prev.ResetAt with a usage drop rolls over even on a small ResetAt advance.
	if err := poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: atReset.Add(time.Second),
		FiveHour:   QuotaWindow{UsedPct: 5, RemainingPct: 95, ResetAt: atReset.Add(2 * time.Second)},
		Weekly:     QuotaWindow{UsedPct: 12, RemainingPct: 88, ResetAt: resetWeekly.Add(time.Second)},
	}); err != nil {
		t.Fatalf("ObserveSnapshot(post-reset drop): %v", err)
	}
	if est, _ = poller.Runway(); est.FiveHour.HasETA || math.Abs(est.FiveHour.TokensPerPct-150_000) > 1e-3 {
		t.Errorf("expected post-reset drop to reset burn rate while keeping TokensPerPct: %+v", est.FiveHour)
	}
}

func TestQuotaPoller_DownwardCorrectionClearsTokensSincePoll(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	reset5h := now.Add(4 * time.Hour)
	resetWeekly := now.Add(96 * time.Hour)
	poller := NewQuotaPoller(WithQuotaClock(func() time.Time { return now }))

	_ = poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now,
		FiveHour:   QuotaWindow{UsedPct: 20, RemainingPct: 80, ResetAt: reset5h},
		Weekly:     QuotaWindow{UsedPct: 10, RemainingPct: 90, ResetAt: resetWeekly},
	})
	poller.RecordUsage("gemini-4-neon-medium", Usage{InputTokens: 1_000_000})
	_ = poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now.Add(30 * time.Minute),
		FiveHour:   QuotaWindow{UsedPct: 40, RemainingPct: 60, ResetAt: reset5h},
		Weekly:     QuotaWindow{UsedPct: 12, RemainingPct: 88, ResetAt: resetWeekly},
	})

	// Burn 3M weighted units before a same-window downward % correction.
	poller.RecordUsage("gemini-4-neon-medium", Usage{InputTokens: 1_000_000})
	if err := poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now.Add(35 * time.Minute),
		FiveHour:   QuotaWindow{UsedPct: 39, RemainingPct: 61, ResetAt: reset5h},
		Weekly:     QuotaWindow{UsedPct: 12, RemainingPct: 88, ResetAt: resetWeekly},
	}); err != nil {
		t.Fatalf("ObserveSnapshot(correction): %v", err)
	}

	// Next poll has unchanged % and NO new usage; pre-correction tokens must not leak into PctPerHour.
	if err := poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now.Add(36 * time.Minute),
		FiveHour:   QuotaWindow{UsedPct: 39, RemainingPct: 61, ResetAt: reset5h},
		Weekly:     QuotaWindow{UsedPct: 12, RemainingPct: 88, ResetAt: resetWeekly},
	}); err != nil {
		t.Fatalf("ObserveSnapshot(unchanged): %v", err)
	}
	est, _ := poller.Runway()
	if est.FiveHour.PctPerHour != 0 || est.FiveHour.HasETA {
		t.Errorf("pre-correction tokensSincePoll leaked into unchanged poll: %+v", est.FiveHour)
	}

	// Next upward tick (+10%) must still see preserved tokensSinceTick (3M/10 = 300k, EMA with 150k = 225k).
	if err := poller.ObserveSnapshot(QuotaSnapshot{
		CapturedAt: now.Add(45 * time.Minute),
		FiveHour:   QuotaWindow{UsedPct: 49, RemainingPct: 51, ResetAt: reset5h},
		Weekly:     QuotaWindow{UsedPct: 12, RemainingPct: 88, ResetAt: resetWeekly},
	}); err != nil {
		t.Fatalf("ObserveSnapshot(upward tick): %v", err)
	}
	est, _ = poller.Runway()
	if math.Abs(est.FiveHour.TokensPerPct-225_000) > 1e-3 {
		t.Errorf("TokensPerPct = %v, want 225000 (tokensSinceTick should stay intact)", est.FiveHour.TokensPerPct)
	}
}
