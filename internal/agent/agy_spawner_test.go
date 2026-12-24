package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jbrinkman/kairon/internal/boundary"
	"github.com/jbrinkman/kairon/internal/config"
	"github.com/jbrinkman/kairon/internal/github/githubtest"
	"github.com/jbrinkman/kairon/internal/planner/plannertest"
	"github.com/jbrinkman/kairon/internal/provenance"
)

// TestHelperProcess acts as a cross-platform fake `agy` subprocess for tests
// without needing a real `agy` binary or POSIX shell.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	defer os.Exit(0)

	switch os.Getenv("FAKE_AGY_MODE") {
	case "worker-stream":
		// Verify the spawned argv contains real agy flags and a readable --settings file.
		var origArgs []string
		if raw := os.Getenv("FAKE_AGY_ORIG_ARGS"); raw != "" {
			if err := json.Unmarshal([]byte(raw), &origArgs); err != nil {
				fmt.Fprintf(os.Stderr, "bad FAKE_AGY_ORIG_ARGS: %v\n", err)
				os.Exit(2)
			}
			settingsIdx := slices.Index(origArgs, "--settings")
			if settingsIdx < 0 || settingsIdx+1 >= len(origArgs) {
				fmt.Fprintf(os.Stderr, "missing --settings in worker argv: %v\n", origArgs)
				os.Exit(2)
			}
			if _, err := os.Stat(origArgs[settingsIdx+1]); err != nil {
				fmt.Fprintf(os.Stderr, "unreadable --settings file %q: %v\n", origArgs[settingsIdx+1], err)
				os.Exit(2)
			}
			for _, flag := range []string{"--output-format", "--agent", "--model", "--effort", "-p"} {
				if idx := slices.Index(origArgs, flag); idx < 0 || idx+1 >= len(origArgs) {
					fmt.Fprintf(os.Stderr, "missing %s in worker argv: %v\n", flag, origArgs)
					os.Exit(2)
				}
			}
		}
		fmt.Println(`{"event":"init","conversation_id":"conv-42","init":{"model":"gemini-4-neon-medium","agent":"krew-lead"}}`)
		fmt.Println(`{"event":"step_update","conversation_id":"conv-42","step_update":{"step_index":1,"state":"ACTIVE","step_type":"tool_call","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"path":"go.mod"}},"usage":{"input_tokens":50,"output_tokens":10}}}`)
		fmt.Println(`{"event":"step_update","conversation_id":"conv-42","step_update":{"step_index":2,"state":"DONE","step_type":"agent_response","text_delta":"Implemented worker fix","duration_seconds":0.25}}`)
		fmt.Fprintln(os.Stderr, "worker stderr note")
		fmt.Println(`{"event":"result","conversation_id":"conv-42","result":{"conversation_id":"conv-42","status":"SUCCESS","response":"Implemented worker fix"}}`)
		// Emit a trailing step_update with no newline to verify worker CaptureWriter.Flush().
		fmt.Print(`{"event":"step_update","conversation_id":"conv-42","step_update":{"step_index":3,"state":"DONE","step_type":"checkpoint"}}`)
	case "intake-json-success":
		env := map[string]any{
			"conversation_id": "intake-conv-1",
			"status":          "SUCCESS",
			"response":        "",
			"structured_output": map[string]any{
				"schema_version": 1,
				"stage":          "planner",
				"result":         "canonical",
				"source": map[string]any{
					"kind": "github_issue",
					"ref":  fmt.Sprintf("%s#%d", testRepo, testIssue),
				},
				"generated": "2026-10-21T12:00:00Z",
				"body":      plannertest.ValidBody("Dependencies: none"),
			},
		}
		raw, err := json.Marshal(env)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Println(string(raw))
	case "intake-json-error":
		fmt.Println(`{"conversation_id":"","status":"ERROR","response":"","error":"unknown model slug"}`)
	default:
		fmt.Fprintln(os.Stderr, "unknown FAKE_AGY_MODE")
		os.Exit(2)
	}
}

func fakeAgyHelperCmd(mode string) *exec.Cmd {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	cmd := exec.Command(exe, "-test.run=TestHelperProcess", "--")
	cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1", "FAKE_AGY_MODE="+mode)
	return cmd
}

type testSettingsFile struct {
	AgentMode               string `json:"agentMode"`
	ToolPermission          string `json:"toolPermission"`
	AllowNonWorkspaceAccess bool   `json:"allowNonWorkspaceAccess"`
	Permissions             struct {
		Allow []string `json:"allow"`
	} `json:"permissions"`
}

func readSettingsFromArgs(t *testing.T, cmd *exec.Cmd) (string, testSettingsFile) {
	t.Helper()
	idx := slices.Index(cmd.Args, "--settings")
	if idx < 0 || idx+1 >= len(cmd.Args) || strings.TrimSpace(cmd.Args[idx+1]) == "" {
		t.Fatalf("argv missing --settings <path>: %v", cmd.Args)
	}
	settingsPath := cmd.Args[idx+1]
	info, err := os.Stat(settingsPath)
	if err != nil {
		t.Fatalf("stat settings file %q: %v", settingsPath, err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("settings file mode = %v, want 0600", info.Mode().Perm())
	}
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("read settings file: %v", err)
	}
	var settings testSettingsFile
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatalf("unmarshal settings file: %v", err)
	}
	return settingsPath, settings
}

func TestSpawn_UsesAgyStreamJSONWithModelEffortAndScopedPermissions(t *testing.T) {
	b := newBoundaryHarness(t, admitted(testIssue))
	if _, err := b.m.Spawn(testIssue, testRepo); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	cmd := b.onlyCmd(t)

	if len(cmd.Args) == 0 || cmd.Args[0] != "agy" {
		t.Fatalf("argv[0] = %q, want %q (full argv: %v)", cmd.Args[0], "agy", cmd.Args)
	}
	for _, forbidden := range []string{"kiro-cli", "chat", "--trust-all-tools", "--dangerously-skip-permissions"} {
		if slices.Contains(cmd.Args, forbidden) {
			t.Errorf("argv contains forbidden %q: %v", forbidden, cmd.Args)
		}
	}
	for _, flag := range []string{"--output-format", "--agent", "--model", "--effort", "--settings", "-p"} {
		idx := slices.Index(cmd.Args, flag)
		if idx < 0 || idx+1 >= len(cmd.Args) || strings.TrimSpace(cmd.Args[idx+1]) == "" {
			t.Errorf("argv missing non-empty %s value: %v", flag, cmd.Args)
		}
	}
	if idx := slices.Index(cmd.Args, "--output-format"); idx >= 0 && cmd.Args[idx+1] != "stream-json" {
		t.Errorf("--output-format = %q, want stream-json", cmd.Args[idx+1])
	}
	if idx := slices.Index(cmd.Args, "--agent"); idx >= 0 && cmd.Args[idx+1] != KindImplementation {
		t.Errorf("--agent = %q, want %q", cmd.Args[idx+1], KindImplementation)
	}
	if idx := slices.Index(cmd.Args, "--model"); idx >= 0 && cmd.Args[idx+1] != config.DefaultWorkerModel {
		t.Errorf("--model = %q, want %q", cmd.Args[idx+1], config.DefaultWorkerModel)
	}
	if _, ok := envValue(cmd, "KAIRON_PERMISSIONS_FILE"); ok {
		t.Error("KAIRON_PERMISSIONS_FILE env var should be replaced by --settings flag")
	}

	_, settings := readSettingsFromArgs(t, cmd)
	if settings.AgentMode != "" || settings.ToolPermission != "request-review" || settings.AllowNonWorkspaceAccess {
		t.Errorf("unexpected worker settings posture: %+v", settings)
	}
	if len(settings.Permissions.Allow) == 0 {
		t.Fatalf("permissions.allow is empty")
	}
	inputPath, _ := envValue(cmd, "KAIRON_INPUT_DOCUMENT")
	wantInputRule := "read_file(" + inputPath + ")"
	if !slices.Contains(settings.Permissions.Allow, wantInputRule) {
		t.Errorf("permissions.allow = %v, missing %q", settings.Permissions.Allow, wantInputRule)
	}
}

func TestSpawn_PerSeatModelEffortAndCustomPermissionsAllow(t *testing.T) {
	b := newBoundaryHarness(t, admitted(testIssue))
	b.m.config.Worker = config.WorkerConfig{
		Role: "backend-lead",
		Seats: map[string]config.WorkerSeatConfig{
			"backend-lead": {
				Model:            "gemini-4-carbon-high",
				Effort:           "high",
				PermissionsAllow: []string{"command(git)", "command(go test)"},
			},
		},
	}

	if _, err := b.m.Spawn(testIssue, testRepo); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	cmd := b.onlyCmd(t)

	for _, pair := range [][2]string{
		{"--agent", "backend-lead"},
		{"--model", "gemini-4-carbon-high"},
		{"--effort", "high"},
	} {
		idx := slices.Index(cmd.Args, pair[0])
		if idx < 0 || idx+1 >= len(cmd.Args) || cmd.Args[idx+1] != pair[1] {
			t.Errorf("argv missing %s %q: %v", pair[0], pair[1], cmd.Args)
		}
	}

	_, settings := readSettingsFromArgs(t, cmd)
	inputPath, _ := envValue(cmd, "KAIRON_INPUT_DOCUMENT")
	want := []string{"read_file(" + inputPath + ")", "command(git)", "command(go test)"}
	if !slices.Equal(settings.Permissions.Allow, want) {
		t.Errorf("permissions.allow = %v, want %v", settings.Permissions.Allow, want)
	}
}

func TestSpawn_RejectsUnsafeWorktreeAndInputPaths(t *testing.T) {
	for name, tc := range map[string]struct {
		worktreePath string
		inputPath    string
	}{
		"worktree paren":   {worktreePath: "/tmp/wt)inject", inputPath: "/tmp/in.yaml"},
		"worktree newline": {worktreePath: "/tmp/wt\ncommand(rm)", inputPath: "/tmp/in.yaml"},
		"input paren":      {worktreePath: "/tmp/wt", inputPath: "/tmp/in)inject.yaml"},
		"input newline":    {worktreePath: "/tmp/wt", inputPath: "/tmp/in\n.yaml"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			m := NewManager(&config.Config{})
			_, err := m.agentCommand(testIssue, testRepo, "wt", tc.worktreePath, tc.inputPath, os.Stdout)
			if !errors.Is(err, ErrInvalidPermissionRule) {
				t.Fatalf("agentCommand err = %v, want ErrInvalidPermissionRule", err)
			}
			if exists(permissionsDocumentPath(testIssue)) {
				t.Error("permissions file created for unsafe path")
			}
		})
	}
}

func TestSpawn_BlocksDangerouslySkipPermissionsOutsideTestSandbox(t *testing.T) {
	b := newBoundaryHarness(t, admitted(testIssue))
	worktreeCreated := false
	b.m.createWorktree = func(name string) (string, error) {
		worktreeCreated = true
		return t.TempDir(), nil
	}
	b.m.config.Worker.DangerouslySkipPermissions = true

	_, err := b.m.Spawn(testIssue, testRepo)
	if !errors.Is(err, ErrDangerousPermissionsBlocked) {
		t.Fatalf("Spawn err = %v, want ErrDangerousPermissionsBlocked", err)
	}
	if len(b.cmds) != 0 {
		t.Errorf("started %d commands when dangerous permissions were blocked", len(b.cmds))
	}
	if worktreeCreated {
		t.Error("worktree was created before worker config validation rejected dangerously_skip_permissions")
	}
	if exists(inputDocumentPath(testIssue)) {
		t.Error("input document left behind after blocked spawn")
	}
	if exists(permissionsDocumentPath(testIssue)) {
		t.Error("permissions document left behind after blocked spawn")
	}
	select {
	case issue := <-b.removed:
		t.Errorf("unexpectedly removed worktree for issue %d on pre-worktree config error", issue)
	default:
	}
}

func TestRetryAgent_ConfigErrorPreservesWorktree(t *testing.T) {
	t.Chdir(t.TempDir())
	for name, mutate := range map[string]func(*config.WorkerConfig){
		"dangerously_skip_permissions": func(w *config.WorkerConfig) { w.DangerouslySkipPermissions = true },
		"invalid permission rule":      func(w *config.WorkerConfig) { w.PermissionsAllow = []string{"command(**)"} },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := &config.Config{Repo: testRepo, Label: testLabel, MaxRetries: 2}
			mutate(&cfg.Worker)
			removed := false
			m := NewManagerWithOptions(cfg, Options{
				RetryDelay: func(int) time.Duration { return 0 },
			})
			m.removeWorktree = func(issue, pid int) error {
				removed = true
				return nil
			}
			m.admit = func(repo string, issue int) (boundary.Result, error) {
				t.Error("admit called on deterministic worker config error")
				return boundary.Result{}, errors.New("should not be called")
			}
			a := &Agent{
				ID:          "agent-42",
				IssueNumber: testIssue,
				Kind:        KindImplementation,
				Status:      StatusRunning,
				RetryCount:  1,
			}
			m.agents[a.ID] = a
			m.slots[testIssue] = struct{}{}

			m.retryAgent(a)

			if removed {
				t.Error("retryAgent removed the worktree on a deterministic config error")
			}
			if a.Status != StatusFailed {
				t.Errorf("agent.Status = %q, want failed", a.Status)
			}
		})
	}
}

func TestSpawn_AllowsDangerouslySkipPermissionsOnlyInTestSandbox(t *testing.T) {
	b := newBoundaryHarness(t, admitted(testIssue))
	b.m.testSandbox = true
	b.m.config.Worker.DangerouslySkipPermissions = true

	if _, err := b.m.Spawn(testIssue, testRepo); err != nil {
		t.Fatalf("Spawn in test sandbox: %v", err)
	}
	cmd := b.onlyCmd(t)
	if !slices.Contains(cmd.Args, "--dangerously-skip-permissions") {
		t.Errorf("expected --dangerously-skip-permissions in test sandbox argv: %v", cmd.Args)
	}
}

func TestSpawn_RejectsBlanketWildcardPermissionRule(t *testing.T) {
	b := newBoundaryHarness(t, admitted(testIssue))
	b.m.config.Worker.PermissionsAllow = []string{"command(*)"}

	_, err := b.m.Spawn(testIssue, testRepo)
	if !errors.Is(err, ErrInvalidPermissionRule) {
		t.Fatalf("Spawn err = %v, want ErrInvalidPermissionRule", err)
	}
	if len(b.cmds) != 0 {
		t.Errorf("started %d commands with invalid permission rule", len(b.cmds))
	}
}

func TestValidateWorkerArgsAlwaysRejectsTrustAllTools(t *testing.T) {
	t.Parallel()
	if err := validateWorkerArgs([]string{"--trust-all-tools"}, true); !errors.Is(err, ErrInvalidPermissionRule) {
		t.Errorf("validateWorkerArgs(--trust-all-tools, testSandbox=true) = %v, want ErrInvalidPermissionRule", err)
	}
	if err := validateWorkerArgs([]string{"--dangerously-skip-permissions"}, false); !errors.Is(err, ErrDangerousPermissionsBlocked) {
		t.Errorf("validateWorkerArgs(--dangerously-skip-permissions, testSandbox=false) = %v, want ErrDangerousPermissionsBlocked", err)
	}
	if err := validateWorkerArgs([]string{"--dangerously-skip-permissions"}, true); err != nil {
		t.Errorf("validateWorkerArgs(--dangerously-skip-permissions, testSandbox=true) = %v, want nil", err)
	}
}

func TestWorkerFakeSubprocessCapturesStepUpdatesAndPreservesRawLog(t *testing.T) {
	b := newBoundaryHarness(t, admitted(testIssue))
	var ran *exec.Cmd
	b.m.start = func(cmd *exec.Cmd) error {
		origJSON, err := json.Marshal(cmd.Args)
		if err != nil {
			return err
		}
		helper := fakeAgyHelperCmd("worker-stream")
		cmd.Path = helper.Path
		cmd.Args = helper.Args
		cmd.Env = append(cmd.Env, "GO_WANT_HELPER_PROCESS=1", "FAKE_AGY_MODE=worker-stream", "FAKE_AGY_ORIG_ARGS="+string(origJSON))
		cmd.Err = nil
		if err := cmd.Start(); err != nil {
			return err
		}
		ran = cmd
		return nil
	}

	a, err := b.m.Spawn(testIssue, testRepo)
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if code := b.m.waitAgent(a, ran); code != 0 {
		t.Fatalf("waitAgent exit code = %d, want 0", code)
	}

	events := b.m.GetStepUpdates()
	if len(events) != 3 {
		t.Fatalf("got %d step_update events, want 3 (including flushed trailing line without newline): %+v", len(events), events)
	}
	if events[0].ToolName != "read_file" || events[0].StepIndex != 1 {
		t.Errorf("events[0] = %+v, want step 1 read_file", events[0])
	}
	if events[1].TextDelta != "Implemented worker fix" || events[1].StepIndex != 2 {
		t.Errorf("events[1] = %+v, want step 2 text_delta", events[1])
	}
	if events[2].StepType != "checkpoint" || events[2].StepIndex != 3 {
		t.Errorf("events[2] = %+v, want flushed step 3 checkpoint", events[2])
	}

	lines := b.m.GetOutputLines()
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "Implemented worker fix") || !strings.Contains(joined, "worker stderr note") {
		t.Errorf("OutputCapture lines missing expected text:\n%s", joined)
	}

	rawLog, err := os.ReadFile(filepath.Join(".kairon", "logs", fmt.Sprintf("issue-%d.log", testIssue)))
	if err != nil {
		t.Fatalf("read raw log: %v", err)
	}
	logText := string(rawLog)
	for _, want := range []string{
		`"event":"init"`,
		`"event":"step_update"`,
		`"tool_name":"read_file"`,
		`"event":"result"`,
		"worker stderr note",
	} {
		if !strings.Contains(logText, want) {
			t.Errorf("raw log missing %q:\n%s", want, logText)
		}
	}
}

func TestIntakeFakeAgyJSONEnvelopePassesBoundaryHashCheckBeforeWorktree(t *testing.T) {
	t.Chdir(t.TempDir())
	gh := githubtest.New()
	gh.Put(testIssue, "Export is slow", handWritten, testLabel)

	cfg := &config.Config{Repo: testRepo, Label: testLabel, MaxRetries: 1}
	worktreeCreated := false
	var spawnedCmd *exec.Cmd
	m := NewManagerWithOptions(cfg, Options{
		GitHub:        gh,
		IntakeCommand: func(string) *exec.Cmd { return fakeAgyHelperCmd("intake-json-success") },
		RetryDelay:    func(int) time.Duration { return 0 },
		CreateWorktree: func(name string) (string, error) {
			worktreeCreated = true
			return t.TempDir(), nil
		},
		StartAgent: func(cmd *exec.Cmd) error {
			spawnedCmd = cmd
			return nil
		},
		MonitorAgent: func(*Agent, *exec.Cmd) {},
	})

	valRes := m.Validate(context.Background(), testIssue)
	if valRes.Status != ValidateFinished || valRes.Intake.Outcome != IntakeCommitted {
		t.Fatalf("Validate = %+v, want committed", valRes)
	}
	if worktreeCreated {
		t.Fatal("worktree was created during intake before boundary admission")
	}

	body := gh.Get(testIssue).Body
	if got := provenance.Classify(body); got != provenance.StateValid {
		t.Fatalf("committed body classified as %v, want valid", got)
	}
	adm, err := boundary.Boundary{Reader: gh, Label: testLabel}.Admit(testRepo, testIssue)
	if err != nil || adm.Outcome != boundary.OutcomeAdmitted {
		t.Fatalf("boundary.Admit = %+v, err=%v; want admitted", adm, err)
	}

	// Now Spawn verifies boundary hash before creating a worktree and starts agy.
	if _, err := m.Spawn(testIssue, testRepo); err != nil {
		t.Fatalf("Spawn after intake: %v", err)
	}
	if !worktreeCreated {
		t.Error("worktree was not created after boundary admission")
	}
	if spawnedCmd == nil || len(spawnedCmd.Args) == 0 || spawnedCmd.Args[0] != "agy" {
		t.Fatalf("spawnedCmd = %v, want agy", spawnedCmd)
	}
	if _, ok := envValue(spawnedCmd, "KAIRON_INPUT_DOCUMENT"); !ok {
		t.Error("KAIRON_INPUT_DOCUMENT missing from spawned worker env")
	}
}

func TestIntakeFakeAgyJSONErrorRetriesAndPunchesOut(t *testing.T) {
	t.Chdir(t.TempDir())
	gh := githubtest.New()
	gh.Put(testIssue, "Export is slow", handWritten, testLabel)

	cfg := &config.Config{Repo: testRepo, Label: testLabel, MaxRetries: 1}
	m := NewManagerWithOptions(cfg, Options{
		GitHub:        gh,
		IntakeCommand: func(string) *exec.Cmd { return fakeAgyHelperCmd("intake-json-error") },
		RetryDelay:    func(int) time.Duration { return 0 },
	})

	res := m.Validate(context.Background(), testIssue)
	if res.Status != ValidateFinished || res.Intake.Outcome != IntakePunchedOut {
		t.Fatalf("Validate = %+v, want punched out", res)
	}
	if res.Intake.Attempts != 2 || res.Intake.Failure == nil || res.Intake.Failure.Guard != "invoke" {
		t.Fatalf("Failure = %+v (attempts=%d), want invoke guard after 2 attempts", res.Intake.Failure, res.Intake.Attempts)
	}
	if !strings.Contains(res.Intake.Failure.Actual, "status ERROR") || !strings.Contains(res.Intake.Failure.Actual, intakeLogPath(testIssue)) {
		t.Errorf("Failure.Actual = %q, want status ERROR and local log path", res.Intake.Failure.Actual)
	}
	if strings.Contains(res.Intake.Failure.Actual, "unknown model slug") {
		t.Errorf("Failure.Actual leaked raw provider error text: %q", res.Intake.Failure.Actual)
	}
	for _, c := range gh.Get(testIssue).Comments {
		if strings.Contains(c.Body, "unknown model slug") {
			t.Errorf("GitHub issue comment leaked raw provider error text: %q", c.Body)
		}
	}
	rawLog, err := os.ReadFile(intakeLogPath(testIssue))
	if err != nil {
		t.Fatalf("read intake log: %v", err)
	}
	if !strings.Contains(string(rawLog), "unknown model slug") {
		t.Errorf("operator intake log missing provider error detail:\n%s", string(rawLog))
	}
}

func TestPunchOutAndCleanupRemovePermissionsFile(t *testing.T) {
	for name, run := range map[string]func(h *harness){
		"punchOut": func(h *harness) {
			h.m.punchOut(h.agent.ID, testIssue, h.agent.RunID, h.m.implementationFailure(testIssue, 2, "boom"))
		},
		"performCleanup": func(h *harness) {
			h.m.performCleanup(testIssue, os.Getpid())
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, 3, 3, true)
			p := permissionsDocumentPath(testIssue)
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(`{"permissions":{"allow":[]}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			run(h)
			if exists(p) {
				t.Error("permissions file not removed")
			}
		})
	}
}
