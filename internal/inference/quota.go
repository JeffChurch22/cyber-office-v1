package inference

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	defaultQuotaPollTimeout   = 15 * time.Second
	defaultQuotaReservePct    = 10.0
	maxQuotaStdoutBytes       = 1 << 20 // 1 MiB
	maxQuotaStderrBytes       = 64 << 10
	quotaCalibrationEMAAlpha  = 0.5
	quotaPctSumTolerance      = 0.5
	maxSafeDurationSeconds    = float64(math.MaxInt64/int64(time.Second)) - 1
	fallbackOutputTokenWeight = 5.0
	windowRolloverMinJump     = 5 * time.Minute
)

// QuotaWindowKind identifies one of the quota windows reported by `agy usage --json`.
type QuotaWindowKind string

const (
	QuotaWindowFiveHour QuotaWindowKind = "five_hour"
	QuotaWindowWeekly   QuotaWindowKind = "weekly"
	QuotaWindowBoth     QuotaWindowKind = "both"
)

// ErrStaleSnapshot is returned when a snapshot's CapturedAt precedes the latest accepted snapshot.
var ErrStaleSnapshot = errors.New("quota: snapshot captured_at precedes latest accepted snapshot")

// QuotaWindow holds one quota window's usage percentages and reset timestamp.
type QuotaWindow struct {
	UsedPct      float64   `json:"used_pct"`
	RemainingPct float64   `json:"remaining_pct"`
	ResetAt      time.Time `json:"reset_at"`
}

// Validate checks that percentages are finite in [0, 100], consistent with
// each other, and that ResetAt is set.
func (w QuotaWindow) Validate() error {
	if math.IsNaN(w.UsedPct) || math.IsInf(w.UsedPct, 0) || w.UsedPct < 0 || w.UsedPct > 100 {
		return fmt.Errorf("quota: used_pct must be between 0 and 100 (got %v)", w.UsedPct)
	}
	if math.IsNaN(w.RemainingPct) || math.IsInf(w.RemainingPct, 0) || w.RemainingPct < 0 || w.RemainingPct > 100 {
		return fmt.Errorf("quota: remaining_pct must be between 0 and 100 (got %v)", w.RemainingPct)
	}
	if math.Abs((w.UsedPct+w.RemainingPct)-100) > quotaPctSumTolerance {
		return fmt.Errorf("quota: used_pct (%v) + remaining_pct (%v) must sum to 100", w.UsedPct, w.RemainingPct)
	}
	if w.ResetAt.IsZero() {
		return errors.New("quota: reset_at must not be zero")
	}
	return nil
}

// QuotaSnapshot is one parsed reading from `agy usage --json`.
type QuotaSnapshot struct {
	CapturedAt time.Time   `json:"captured_at"`
	FiveHour   QuotaWindow `json:"five_hour"`
	Weekly     QuotaWindow `json:"weekly"`
}

// Validate checks both quota windows in the snapshot.
func (s QuotaSnapshot) Validate() error {
	if err := s.FiveHour.Validate(); err != nil {
		return fmt.Errorf("five_hour: %w", err)
	}
	if err := s.Weekly.Validate(); err != nil {
		return fmt.Errorf("weekly: %w", err)
	}
	return nil
}

// WindowRunway is the calibrated burn-rate and runway estimate for one window.
type WindowRunway struct {
	UsedPct          float64       `json:"used_pct"`
	RemainingPct     float64       `json:"remaining_pct"`
	UsableLeftPct    float64       `json:"usable_left_pct"`
	ResetAt          time.Time     `json:"reset_at"`
	ResetIn          time.Duration `json:"reset_in"`
	EmptyIn          time.Duration `json:"empty_in"`
	HasETA           bool          `json:"has_eta"`
	WillExhaustEarly bool          `json:"will_exhaust_early"`
	PctPerHour       float64       `json:"pct_per_hour"`
	TokensPerPct     float64       `json:"tokens_per_pct"`
}

// RunwayEstimate pairs the 5-hour and weekly runway estimates.
type RunwayEstimate struct {
	CapturedAt time.Time    `json:"captured_at"`
	FiveHour   WindowRunway `json:"five_hour"`
	Weekly     WindowRunway `json:"weekly"`
}

// CommandRunner executes a command and returns stdout bytes.
type CommandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

// QuotaPollerOption configures a QuotaPoller.
type QuotaPollerOption func(*QuotaPoller)

type windowCalibration struct {
	lastTickAt      time.Time
	tokensSinceTick float64
	tokensSincePoll float64
	tokensPerPct    float64
	pctPerSec       float64
}

// QuotaPoller polls `agy usage --json`, calibrates weighted token burn against
// real percentage drops, and estimates time-to-empty vs. time-to-reset.
type QuotaPoller struct {
	mu                 sync.Mutex
	runner             CommandRunner
	now                func() time.Time
	prices             PriceTable
	timeout            time.Duration
	fiveHourReservePct float64
	weeklyReservePct   float64

	hasLatest bool
	latest    QuotaSnapshot
	fiveHour  windowCalibration
	weekly    windowCalibration
}

// WithQuotaRunner overrides the command runner used to invoke `agy usage --json`.
func WithQuotaRunner(r CommandRunner) QuotaPollerOption {
	return func(p *QuotaPoller) {
		if r != nil {
			p.runner = r
		}
	}
}

// WithQuotaClock overrides the wall clock used by the poller.
func WithQuotaClock(now func() time.Time) QuotaPollerOption {
	return func(p *QuotaPoller) {
		if now != nil {
			p.now = now
		}
	}
}

// WithQuotaPriceTable sets the price table used to weight token burn.
func WithQuotaPriceTable(prices PriceTable) QuotaPollerOption {
	return func(p *QuotaPoller) {
		p.prices = prices
	}
}

// WithQuotaReserveFloors sets the 5-hour and weekly global reserve floors (%).
// Out-of-range or non-finite values are ignored in favor of the defaults.
func WithQuotaReserveFloors(fiveHourPct, weeklyPct float64) QuotaPollerOption {
	return func(p *QuotaPoller) {
		if !math.IsNaN(fiveHourPct) && !math.IsInf(fiveHourPct, 0) && fiveHourPct >= 0 && fiveHourPct < 100 {
			p.fiveHourReservePct = fiveHourPct
		}
		if !math.IsNaN(weeklyPct) && !math.IsInf(weeklyPct, 0) && weeklyPct >= 0 && weeklyPct < 100 {
			p.weeklyReservePct = weeklyPct
		}
	}
}

// WithQuotaTimeout bounds each `agy usage --json` command execution.
func WithQuotaTimeout(d time.Duration) QuotaPollerOption {
	return func(p *QuotaPoller) {
		if d > 0 {
			p.timeout = d
		}
	}
}

// NewQuotaPoller returns a QuotaPoller configured with defaults and opts.
func NewQuotaPoller(opts ...QuotaPollerOption) *QuotaPoller {
	p := &QuotaPoller{
		runner:             defaultQuotaRunner,
		now:                time.Now,
		prices:             DefaultPriceTable(),
		timeout:            defaultQuotaPollTimeout,
		fiveHourReservePct: defaultQuotaReservePct,
		weeklyReservePct:   defaultQuotaReservePct,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	return p
}

func defaultQuotaRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	return runQuotaCommand(ctx, cmd)
}

type cappedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	rem := b.limit - b.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			b.buf.Write(p[:rem])
			b.overflow = true
		} else {
			b.buf.Write(p)
		}
	} else if len(p) > 0 {
		b.overflow = true
	}
	return len(p), nil
}

func runQuotaCommand(ctx context.Context, cmd *exec.Cmd) ([]byte, error) {
	cmd.WaitDelay = agyCLIWaitDelay
	setProcessGroup(cmd)
	stdout := &cappedBuffer{limit: maxQuotaStdoutBytes}
	stderr := &cappedBuffer{limit: maxQuotaStderrBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err := runCommandWithGroupCleanup(ctx, cmd)
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("%w: agy usage --json timed out: %v", ErrTimeout, ctx.Err())
		}
		return nil, fmt.Errorf("agy usage --json canceled: %w", ctx.Err())
	}
	if err != nil {
		msg := strings.TrimSpace(stderr.buf.String())
		if msg != "" {
			return nil, fmt.Errorf("agy usage --json failed: %w: %s", err, msg)
		}
		return nil, fmt.Errorf("agy usage --json failed: %w", err)
	}
	if stdout.overflow {
		return nil, fmt.Errorf("agy usage --json output exceeded %d bytes", maxQuotaStdoutBytes)
	}
	return stdout.buf.Bytes(), nil
}

type rawQuotaWindow struct {
	UsedPct          *float64 `json:"used_pct"`
	PercentUsed      *float64 `json:"percent_used"`
	UsedPercent      *float64 `json:"used_percent"`
	RemainingPct     *float64 `json:"remaining_pct"`
	LeftPct          *float64 `json:"left_pct"`
	PercentRemaining *float64 `json:"percent_remaining"`
	PercentLeft      *float64 `json:"percent_left"`
	ResetAt          string   `json:"reset_at"`
	ResetsAt         string   `json:"resets_at"`
	ResetInSeconds   *float64 `json:"reset_in_seconds"`
	ResetsInSeconds  *float64 `json:"resets_in_seconds"`
}

type rawAgyUsagePayload struct {
	Status       string          `json:"status"`
	Error        string          `json:"error"`
	CapturedAt   string          `json:"captured_at"`
	FiveHour     *rawQuotaWindow `json:"five_hour"`
	Window5h     *rawQuotaWindow `json:"window_5h"`
	Short5h      *rawQuotaWindow `json:"5h"`
	Weekly       *rawQuotaWindow `json:"weekly"`
	WindowWeekly *rawQuotaWindow `json:"window_weekly"`
	Short7d      *rawQuotaWindow `json:"7d"`
	Usage        *struct {
		FiveHour     *rawQuotaWindow `json:"five_hour"`
		Window5h     *rawQuotaWindow `json:"window_5h"`
		Short5h      *rawQuotaWindow `json:"5h"`
		Weekly       *rawQuotaWindow `json:"weekly"`
		WindowWeekly *rawQuotaWindow `json:"window_weekly"`
		Short7d      *rawQuotaWindow `json:"7d"`
	} `json:"usage"`
}

// ParseAgyUsageJSON parses stdout from `agy usage --json` into a QuotaSnapshot.
// It accepts either used or remaining percentages and either RFC3339 reset_at
// timestamps or reset_in_seconds offsets relative to now.
func ParseAgyUsageJSON(data []byte, now time.Time) (QuotaSnapshot, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return QuotaSnapshot{}, errors.New("agy usage --json returned empty output")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	var payload rawAgyUsagePayload
	if err := dec.Decode(&payload); err != nil {
		return QuotaSnapshot{}, fmt.Errorf("parse agy usage --json: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return QuotaSnapshot{}, errors.New("parse agy usage --json: unexpected trailing data")
	}
	if payload.Status != "" && !strings.EqualFold(payload.Status, "SUCCESS") {
		return QuotaSnapshot{}, &AgyStatusError{Status: payload.Status, Message: payload.Error}
	}

	capturedAt := now
	if payload.CapturedAt != "" {
		parsed, err := time.Parse(time.RFC3339Nano, payload.CapturedAt)
		if err != nil {
			return QuotaSnapshot{}, fmt.Errorf("parse agy usage captured_at: %w", err)
		}
		capturedAt = parsed
	}
	if capturedAt.IsZero() {
		capturedAt = time.Now().UTC()
	}

	raw5h := firstRawWindow(payload.FiveHour, payload.Window5h, payload.Short5h)
	rawWeekly := firstRawWindow(payload.Weekly, payload.WindowWeekly, payload.Short7d)
	if payload.Usage != nil {
		if raw5h == nil {
			raw5h = firstRawWindow(payload.Usage.FiveHour, payload.Usage.Window5h, payload.Usage.Short5h)
		}
		if rawWeekly == nil {
			rawWeekly = firstRawWindow(payload.Usage.Weekly, payload.Usage.WindowWeekly, payload.Usage.Short7d)
		}
	}
	if raw5h == nil {
		return QuotaSnapshot{}, errors.New("agy usage --json missing five_hour window")
	}
	if rawWeekly == nil {
		return QuotaSnapshot{}, errors.New("agy usage --json missing weekly window")
	}

	fiveHour, err := decodeRawQuotaWindow("five_hour", raw5h, capturedAt)
	if err != nil {
		return QuotaSnapshot{}, err
	}
	weekly, err := decodeRawQuotaWindow("weekly", rawWeekly, capturedAt)
	if err != nil {
		return QuotaSnapshot{}, err
	}
	snap := QuotaSnapshot{
		CapturedAt: capturedAt,
		FiveHour:   fiveHour,
		Weekly:     weekly,
	}
	if err := snap.Validate(); err != nil {
		return QuotaSnapshot{}, err
	}
	return snap, nil
}

func firstRawWindow(candidates ...*rawQuotaWindow) *rawQuotaWindow {
	for _, c := range candidates {
		if c != nil {
			return c
		}
	}
	return nil
}

func firstFloatPtr(candidates ...*float64) *float64 {
	for _, c := range candidates {
		if c != nil {
			return c
		}
	}
	return nil
}

func decodeRawQuotaWindow(label string, raw *rawQuotaWindow, now time.Time) (QuotaWindow, error) {
	usedPtr := firstFloatPtr(raw.UsedPct, raw.PercentUsed, raw.UsedPercent)
	remPtr := firstFloatPtr(raw.RemainingPct, raw.LeftPct, raw.PercentRemaining, raw.PercentLeft)
	if usedPtr == nil && remPtr == nil {
		return QuotaWindow{}, fmt.Errorf("agy usage %s: missing used_pct or remaining_pct", label)
	}

	var used, rem float64
	if usedPtr != nil {
		used = *usedPtr
		if math.IsNaN(used) || math.IsInf(used, 0) || used < 0 || used > 100 {
			return QuotaWindow{}, fmt.Errorf("agy usage %s: used_pct out of range [0,100]: %v", label, used)
		}
	}
	if remPtr != nil {
		rem = *remPtr
		if math.IsNaN(rem) || math.IsInf(rem, 0) || rem < 0 || rem > 100 {
			return QuotaWindow{}, fmt.Errorf("agy usage %s: remaining_pct out of range [0,100]: %v", label, rem)
		}
	}
	switch {
	case usedPtr != nil && remPtr != nil:
		if math.Abs((used+rem)-100) > quotaPctSumTolerance {
			return QuotaWindow{}, fmt.Errorf("agy usage %s: used_pct (%v) and remaining_pct (%v) do not sum to 100", label, used, rem)
		}
	case usedPtr != nil:
		rem = 100 - used
	default:
		used = 100 - rem
	}

	resetStr := raw.ResetAt
	if resetStr == "" {
		resetStr = raw.ResetsAt
	}
	resetSecPtr := firstFloatPtr(raw.ResetInSeconds, raw.ResetsInSeconds)

	var resetAt time.Time
	switch {
	case resetStr != "":
		parsed, err := time.Parse(time.RFC3339Nano, resetStr)
		if err != nil {
			return QuotaWindow{}, fmt.Errorf("agy usage %s: invalid reset_at %q: %w", label, resetStr, err)
		}
		resetAt = parsed
	case resetSecPtr != nil:
		sec := *resetSecPtr
		if math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 0 || sec > maxSafeDurationSeconds {
			return QuotaWindow{}, fmt.Errorf("agy usage %s: invalid reset_in_seconds: %v", label, sec)
		}
		resetAt = now.Add(time.Duration(math.Round(sec * float64(time.Second))))
	default:
		return QuotaWindow{}, fmt.Errorf("agy usage %s: missing reset_at or reset_in_seconds", label)
	}

	return QuotaWindow{
		UsedPct:      used,
		RemainingPct: rem,
		ResetAt:      resetAt,
	}, nil
}

// WeightedTokens converts token usage into price-weighted burn units so heavy
// models (Carbon) and output tokens carry proportionally more weight than
// cached reads or lighter models (Hydrogen/Helium).
//
// It follows the Usage contract: InputTokens excludes CacheReadTokens, and
// OutputTokens includes ThinkingTokens. Negative counts or
// ThinkingTokens > OutputTokens yield 0. For known priced models, units equal
// shadow micro-dollars (USD * 1e6). For unknown or $0 models, it falls back to
// 1:0.05:5 input:cached:output weights.
func WeightedTokens(model string, u Usage, prices PriceTable) float64 {
	if u.InputTokens < 0 || u.OutputTokens < 0 || u.ThinkingTokens < 0 || u.CacheReadTokens < 0 ||
		u.ThinkingTokens > u.OutputTokens {
		return 0
	}
	if u.InputTokens == 0 && u.OutputTokens == 0 && u.ThinkingTokens == 0 && u.CacheReadTokens == 0 {
		return 0
	}
	if p, ok := prices.Lookup(model); ok && p.validate() == nil &&
		(p.InputUSDPerMTok > 0 || p.OutputUSDPerMTok > 0 || p.CachedInputUSDPerMTok > 0) {
		billableOutput := billableOutputTokens(u, p.CountsThinkingAsOutput())
		return float64(u.InputTokens)*p.InputUSDPerMTok +
			float64(u.CacheReadTokens)*p.EffectiveCachedInputUSDPerMTok() +
			float64(billableOutput)*p.OutputUSDPerMTok
	}
	return float64(u.InputTokens) +
		float64(u.CacheReadTokens)*DefaultCachedInputFactor +
		float64(u.OutputTokens)*fallbackOutputTokenWeight
}

// Poll invokes `agy usage --json`, parses the snapshot, and updates burn-rate
// calibration against any token usage recorded since the previous poll.
func (p *QuotaPoller) Poll(ctx context.Context) (QuotaSnapshot, error) {
	pollCtx := ctx
	var cancel context.CancelFunc
	if p.timeout > 0 {
		pollCtx, cancel = context.WithTimeout(ctx, p.timeout)
		defer cancel()
	}
	out, err := p.runner(pollCtx, "agy", "usage", "--json")
	if err != nil {
		return QuotaSnapshot{}, err
	}
	snap, err := ParseAgyUsageJSON(out, p.now())
	if err != nil {
		return QuotaSnapshot{}, err
	}
	if err := p.ObserveSnapshot(snap); err != nil {
		return QuotaSnapshot{}, err
	}
	return snap, nil
}

// ObserveSnapshot validates and records a QuotaSnapshot directly, updating
// burn-rate calibration against the previous snapshot and recorded token burn.
// Snapshots whose CapturedAt precedes the latest accepted snapshot return
// ErrStaleSnapshot without mutating poller state.
func (p *QuotaPoller) ObserveSnapshot(snap QuotaSnapshot) error {
	if err := snap.Validate(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	if snap.CapturedAt.IsZero() {
		snap.CapturedAt = p.now()
	}
	if !p.hasLatest {
		p.latest = snap
		p.hasLatest = true
		p.fiveHour.lastTickAt = snap.CapturedAt
		p.fiveHour.tokensSinceTick = 0
		p.fiveHour.tokensSincePoll = 0
		p.fiveHour.pctPerSec = 0
		p.weekly.lastTickAt = snap.CapturedAt
		p.weekly.tokensSinceTick = 0
		p.weekly.tokensSincePoll = 0
		p.weekly.pctPerSec = 0
		return nil
	}
	if snap.CapturedAt.Before(p.latest.CapturedAt) {
		return fmt.Errorf("%w: got %s, latest %s", ErrStaleSnapshot,
			snap.CapturedAt.Format(time.RFC3339Nano), p.latest.CapturedAt.Format(time.RFC3339Nano))
	}

	dt := snap.CapturedAt.Sub(p.latest.CapturedAt).Seconds()
	updateWindowCalibration(&p.fiveHour, p.latest.FiveHour, snap.FiveHour, snap.CapturedAt, dt)
	updateWindowCalibration(&p.weekly, p.latest.Weekly, snap.Weekly, snap.CapturedAt, dt)
	p.latest = snap
	return nil
}

// windowRolledOver reports whether curr starts a new quota window relative to prev.
// It ignores small ResetAt jitter (such as reset_in_seconds rounding) within the
// same window, rolling over only on a jump >= windowRolloverMinJump or after
// prev.ResetAt passes with a usage drop.
func windowRolledOver(prev, curr QuotaWindow, capturedAt time.Time) bool {
	if !curr.ResetAt.After(prev.ResetAt) {
		return false
	}
	if curr.ResetAt.Sub(prev.ResetAt) >= windowRolloverMinJump {
		return true
	}
	return !capturedAt.Before(prev.ResetAt) && curr.UsedPct < prev.UsedPct
}

func updateWindowCalibration(cal *windowCalibration, prev, curr QuotaWindow, capturedAt time.Time, dtSec float64) {
	if windowRolledOver(prev, curr, capturedAt) {
		cal.lastTickAt = capturedAt
		cal.pctPerSec = 0
		cal.tokensSinceTick = 0
		cal.tokensSincePoll = 0
		return
	}
	if dtSec <= 0 {
		return
	}
	deltaPct := curr.UsedPct - prev.UsedPct
	switch {
	case deltaPct > 0:
		tickDt := dtSec
		if !cal.lastTickAt.IsZero() {
			if d := capturedAt.Sub(cal.lastTickAt).Seconds(); d > 0 {
				tickDt = d
			}
		}
		cal.pctPerSec = deltaPct / tickDt
		if cal.tokensSinceTick > 0 {
			sample := cal.tokensSinceTick / deltaPct
			if cal.tokensPerPct <= 0 {
				cal.tokensPerPct = sample
			} else {
				cal.tokensPerPct = (1-quotaCalibrationEMAAlpha)*cal.tokensPerPct + quotaCalibrationEMAAlpha*sample
			}
		}
		cal.lastTickAt = capturedAt
		cal.tokensSinceTick = 0
		cal.tokensSincePoll = 0
	case deltaPct < 0:
		// Same-window downward % correction: avoid negative burn rates and clear
		// tokensSincePoll so pre-correction tokens do not skew the next poll,
		// while preserving tokensSinceTick and lastTickAt for the next upward tick.
		cal.pctPerSec = 0
		cal.tokensSincePoll = 0
	case cal.tokensPerPct > 0 && cal.tokensSincePoll > 0:
		// Estimate burn rate from calibrated weighted tokens between coarse % ticks,
		// while keeping tokensSinceTick intact until the next real % change.
		estDeltaPct := cal.tokensSincePoll / cal.tokensPerPct
		cal.pctPerSec = estDeltaPct / dtSec
		cal.tokensSincePoll = 0
	default:
		cal.pctPerSec = 0
		cal.tokensSincePoll = 0
	}
}

// RecordUsage records token burn between polls to calibrate weighted tokens
// per 1% of quota for both the 5-hour and weekly windows.
func (p *QuotaPoller) RecordUsage(model string, u Usage) {
	p.mu.Lock()
	wt := WeightedTokens(model, u, p.prices)
	if wt <= 0 {
		p.mu.Unlock()
		return
	}
	p.fiveHour.tokensSinceTick += wt
	p.fiveHour.tokensSincePoll += wt
	p.weekly.tokensSinceTick += wt
	p.weekly.tokensSincePoll += wt
	p.mu.Unlock()
}

// EstimateQuotaPct converts token usage into estimated 5-hour and weekly quota
// percentage points using this poller's own weighting price table and
// calibrated TokensPerPct. Uncalibrated windows return 0.
func (p *QuotaPoller) EstimateQuotaPct(model string, u Usage) (fiveHourPct, weeklyPct float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fiveHour.tokensPerPct <= 0 && p.weekly.tokensPerPct <= 0 {
		return 0, 0
	}
	wt := WeightedTokens(model, u, p.prices)
	if wt <= 0 {
		return 0, 0
	}
	if p.fiveHour.tokensPerPct > 0 {
		fiveHourPct = wt / p.fiveHour.tokensPerPct
	}
	if p.weekly.tokensPerPct > 0 {
		weeklyPct = wt / p.weekly.tokensPerPct
	}
	return fiveHourPct, weeklyPct
}

// Latest returns the most recently observed QuotaSnapshot.
func (p *QuotaPoller) Latest() (QuotaSnapshot, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.latest, p.hasLatest
}

// Runway returns the current calibrated runway estimate (`empty-in` vs `reset-in`)
// for both the 5-hour and weekly windows, aged to the poller clock.
func (p *QuotaPoller) Runway() (RunwayEstimate, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.hasLatest {
		return RunwayEstimate{}, false
	}
	now := p.now()
	if now.Before(p.latest.CapturedAt) {
		now = p.latest.CapturedAt
	}
	return RunwayEstimate{
		CapturedAt: p.latest.CapturedAt,
		FiveHour:   computeWindowRunway(p.latest.CapturedAt, now, p.latest.FiveHour, p.fiveHour, p.fiveHourReservePct),
		Weekly:     computeWindowRunway(p.latest.CapturedAt, now, p.latest.Weekly, p.weekly, p.weeklyReservePct),
	}, true
}

func computeWindowRunway(capturedAt, now time.Time, win QuotaWindow, cal windowCalibration, reservePct float64) WindowRunway {
	resetIn := win.ResetAt.Sub(now)
	if resetIn < 0 {
		resetIn = 0
	}
	usableLeft := win.RemainingPct - reservePct
	if usableLeft < 0 {
		usableLeft = 0
	}
	out := WindowRunway{
		UsedPct:       win.UsedPct,
		RemainingPct:  win.RemainingPct,
		UsableLeftPct: usableLeft,
		ResetAt:       win.ResetAt,
		ResetIn:       resetIn,
		PctPerHour:    cal.pctPerSec * 3600,
		TokensPerPct:  cal.tokensPerPct,
	}
	if win.RemainingPct <= 0 {
		out.HasETA = true
		out.EmptyIn = 0
		out.WillExhaustEarly = resetIn > 0
		return out
	}
	if cal.pctPerSec > 0 {
		elapsed := now.Sub(capturedAt).Seconds()
		if elapsed < 0 {
			elapsed = 0
		}
		projRemaining := win.RemainingPct - cal.pctPerSec*elapsed
		if projRemaining <= 0 {
			out.EmptyIn = 0
		} else {
			emptySec := projRemaining / cal.pctPerSec
			if emptySec > maxSafeDurationSeconds {
				emptySec = maxSafeDurationSeconds
			}
			out.EmptyIn = time.Duration(math.Round(emptySec * float64(time.Second)))
		}
		out.HasETA = true
		out.WillExhaustEarly = out.EmptyIn < resetIn
	}
	return out
}
