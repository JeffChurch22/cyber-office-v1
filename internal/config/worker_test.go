package config

import (
	"os"
	"slices"
	"testing"
)

func TestEffectiveWorkerSeatDefaultsAndOverrides(t *testing.T) {
	t.Parallel()

	var nilCfg *Config
	if got := nilCfg.EffectiveWorkerRole(); got != DefaultWorkerRole {
		t.Errorf("nil EffectiveWorkerRole = %q, want %q", got, DefaultWorkerRole)
	}
	seat := nilCfg.EffectiveWorkerSeat("")
	if seat.Model != DefaultWorkerModel || seat.Effort != DefaultWorkerEffort || len(seat.PermissionsAllow) != 0 {
		t.Errorf("nil EffectiveWorkerSeat = %+v, want defaults", seat)
	}

	cfg := &Config{
		Worker: WorkerConfig{
			Role:             "backend-lead",
			Model:            "gemini-4-neon-medium",
			Effort:           "medium",
			PermissionsAllow: []string{"command(git)", "command(go)"},
			Seats: map[string]WorkerSeatConfig{
				"backend-lead": {
					Model:            "gemini-4-carbon-high",
					Effort:           "high",
					PermissionsAllow: []string{"command(git)", "command(go test)"},
				},
			},
		},
	}

	if DefaultWorkerModel != "gemini-4-neon-medium" {
		t.Errorf("DefaultWorkerModel = %q, want gemini-4-neon-medium", DefaultWorkerModel)
	}
	if got := cfg.EffectiveWorkerRole(); got != "backend-lead" {
		t.Errorf("EffectiveWorkerRole = %q, want backend-lead", got)
	}
	got := cfg.EffectiveWorkerSeat("")
	if got.Model != "gemini-4-carbon-high" || got.Effort != "high" {
		t.Errorf("seat model/effort = %q/%q, want gemini-4-carbon-high/high", got.Model, got.Effort)
	}
	wantRules := []string{"command(git)", "command(go test)"}
	if !slices.Equal(got.PermissionsAllow, wantRules) {
		t.Errorf("seat permissions = %v, want %v", got.PermissionsAllow, wantRules)
	}

	// Mutating the returned slice must not alter cfg.
	got.PermissionsAllow[0] = "mutated"
	if cfg.Worker.Seats["backend-lead"].PermissionsAllow[0] != "command(git)" {
		t.Error("EffectiveWorkerSeat returned a slice aliased to Config")
	}

	// Unconfigured seat falls back to worker-level defaults.
	other := cfg.EffectiveWorkerSeat("qa-verifier")
	if other.Model != "gemini-4-neon-medium" || other.Effort != "medium" {
		t.Errorf("fallback seat = %+v, want worker defaults", other)
	}
	if !slices.Equal(other.PermissionsAllow, []string{"command(git)", "command(go)"}) {
		t.Errorf("fallback permissions = %v, want worker defaults", other.PermissionsAllow)
	}
}

func TestValidatePermissionRule(t *testing.T) {
	t.Parallel()

	valid := []string{
		"read_file(/tmp/in.yaml)",
		"write_file(/worktrees/issue-42)",
		"command(git)",
		"command(regex:go (test|vet|build))",
		"unsandboxed(git push)",
		"read_url(github.com)",
		"execute_url(localhost)",
		"mcp(linter/check)",
		"mcp(linter/*)",
	}
	for _, r := range valid {
		if err := ValidatePermissionRule(r); err != nil {
			t.Errorf("ValidatePermissionRule(%q) = %v, want nil", r, err)
		}
	}

	invalid := []string{
		"",
		"   ",
		"*",
		"--dangerously-skip-permissions",
		"--trust-all-tools",
		"command()",
		"command(*)",
		"command(**)",
		"command(regex:)",
		"command(regex:.*)",
		"command(regex:.+)",
		"command(regex:^.*$)",
		"command(regex:[\\s\\S]*)",
		"command(regex:(git|.*))",
		"read_file(*)",
		"read_file(**)",
		"read_file(/)",
		"read_file(/*)",
		"read_file(/**)",
		"read_file(C:/)",
		"read_file(~)",
		"read_file(~/)",
		"read_file(./*)",
		"read_file(/tmp/a)b)",
		"write_file(*)",
		"write_file(**)",
		"write_file(/)",
		"write_file(/tmp/a\ncommand(rm))",
		"unsandboxed(*)",
		"unsandboxed(sh)",
		"unsandboxed(/bin/sh)",
		"unsandboxed(bash)",
		"unsandboxed(sudo)",
		"unsandboxed(env)",
		"unsandboxed(powershell)",
		"unsandboxed(cmd.exe)",
		"read_url(*)",
		"read_url(**)",
		"execute_url(**)",
		"mcp(*)",
		"mcp(*/*)",
		"mcp(**)",
		"unknown(foo)",
		"git status",
		"command(git",
		"command(git)\n",
	}
	for _, r := range invalid {
		if err := ValidatePermissionRule(r); err == nil {
			t.Errorf("ValidatePermissionRule(%q) = nil, want error", r)
		}
	}
}

func TestLoadWorkerConfigAndRejectsWildcard(t *testing.T) {
	t.Run("valid worker seat config loads", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		if err := os.MkdirAll(".kairon", 0o755); err != nil {
			t.Fatal(err)
		}
		yamlCfg := `repo: "owner/repo"
worker:
  role: "backend-lead"
  model: "gemini-4-neon-medium"
  effort: "medium"
  seats:
    backend-lead:
      model: "gemini-4-carbon-high"
      effort: "high"
      permissions_allow:
        - "command(git)"
        - "command(go test)"
`
		if err := os.WriteFile(".kairon/config.yaml", []byte(yamlCfg), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		seat := cfg.EffectiveWorkerSeat("")
		if cfg.EffectiveWorkerRole() != "backend-lead" || seat.Model != "gemini-4-carbon-high" || seat.Effort != "high" {
			t.Errorf("loaded seat = role=%q %+v", cfg.EffectiveWorkerRole(), seat)
		}
	})

	t.Run("wildcard permission rule fails Load", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		if err := os.MkdirAll(".kairon", 0o755); err != nil {
			t.Fatal(err)
		}
		yamlCfg := `repo: "owner/repo"
worker:
  permissions_allow:
    - "command(*)"
`
		if err := os.WriteFile(".kairon/config.yaml", []byte(yamlCfg), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(); err == nil {
			t.Fatal("Load succeeded with blanket wildcard permission rule, want error")
		}
	})

	t.Run("dangerously_skip_permissions fails Load", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		if err := os.MkdirAll(".kairon", 0o755); err != nil {
			t.Fatal(err)
		}
		yamlCfg := `repo: "owner/repo"
worker:
  dangerously_skip_permissions: true
`
		if err := os.WriteFile(".kairon/config.yaml", []byte(yamlCfg), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(); err == nil {
			t.Fatal("Load succeeded with dangerously_skip_permissions: true, want error")
		}
	})
}
