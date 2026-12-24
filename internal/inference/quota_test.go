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
		OutputTokens:    1000,
		ThinkingTokens:  1000,
	}
	// Carbon: 1000*4 + 1000*0.20 + 2000*20 = 44200 weighted units.
	gotCarbon := WeightedTokens("gemini-4-carbon-high", u, prices)
	if math.Abs(gotCarbon-44200) > 1e-6 {
		t.Errorf("WeightedTokens(carbon) = %v, want 44200", gotCarbon)
	}
	// Hydrogen is cheaper than Carbon for identical tokens.
	gotHydrogen := WeightedTokens("gemini-4-hydrogen-medium", u, prices)
	if !(gotHydrogen > 0 && gotHydrogen < gotCarbon) {
		t.Errorf("WeightedTokens(hydrogen) = %v, want (0, %v)", gotHydrogen, gotCarbon)
	}
	// Unknown model still produces positive fallback weighted burn.
	gotUnknown := WeightedTokens("unknown-model", u, prices)
	wantUnknown := 1000.0 + 50.0 + 10000.0
	if math.Abs(gotUnknown-wantUnknown) > 1e-6 {
		t.Errorf("WeightedTokens(unknown) = %v, want %v", gotUnknown, wantUnknown)
	}
	// Negative token counts yield 0.
	if got := WeightedTokens("gemini-4-carbon-high", Usage{InputTokens: -5}, prices); got != 0 {
		t.Errorf("WeightedTokens(negative) = %v, want 0", got)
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
