package planner

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"

	"github.com/jbrinkman/kairon/internal/guard"
	"github.com/jbrinkman/kairon/internal/kaironbin"
	"github.com/jbrinkman/kairon/internal/stageoutput"
)

// InvokeGuardName is reported in guard.FailureContext.Guard when the intake
// agent could not be run or exited with an error, so there was no reply to
// check.
const InvokeGuardName = "invoke"

// AgyCommand is the executable the unattended intake agent runs as.
const AgyCommand = "agy"

// AgyArgs returns the agy arguments for one unattended run of agent:
// -p <prompt> --agent <agent> --output-format json --json-schema <stage-output>.
//
// It never passes --trust-all-tools or --dangerously-skip-permissions. An
// unattended run stays bounded by its scoped permissions.
func AgyArgs(agent, prompt string) []string {
	return []string{
		"-p", prompt,
		"--agent", agent,
		"--output-format", "json",
		"--json-schema", stageoutput.JSONSchema(),
	}
}

// AutomatedCommand is the unattended invocation site: the one place that knows
// the run has no human present, so it always selects AgentAutomated. Nothing
// here chooses between agents; the interactive launch sites name their own.
//
// It returns, without starting it, the command for one intake attempt:
// `agy -p <prompt> --agent planner-automated --output-format json --json-schema <stage-output>`
// in dir. The caller owns the process: it starts it, collects standard output
// as the reply, unwraps it with ParseAutomatedReply, and hands the document to
// Boundary.Process. The agent manager runs each attempt this way,
// asynchronously, and owns retries.
func AutomatedCommand(prompt, dir string) *exec.Cmd {
	cmd := exec.Command(AgyCommand, AgyArgs(AgentAutomated, prompt)...)
	cmd.Dir = dir
	cmd.Env = kaironbin.Environ()
	return cmd
}

// agyJSONReply matches the JSON envelope emitted by `agy -p ... --output-format json`.
type agyJSONReply struct {
	Status           string          `json:"status"`
	Response         string          `json:"response"`
	Error            string          `json:"error"`
	StructuredOutput json.RawMessage `json:"structured_output"`
}

// ParseAutomatedReply strips terminal escapes from raw stdout and unwraps an
// `agy --output-format json` envelope when present. A non-SUCCESS envelope
// status returns an error so the caller retries it as an invoke failure. Plain
// YAML or bare JSON stage-output replies pass through unchanged.
func ParseAutomatedReply(raw string) (string, error) {
	stripped := StripANSI(raw)
	trimmed := strings.TrimSpace(stripped)
	if !strings.HasPrefix(trimmed, "{") {
		return stripped, nil
	}

	var env agyJSONReply
	dec := json.NewDecoder(strings.NewReader(trimmed))
	if err := dec.Decode(&env); err != nil {
		return stripped, nil
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return stripped, nil
	}
	if strings.TrimSpace(env.Status) == "" {
		return stripped, nil
	}
	if env.Status != "SUCCESS" {
		if msg := strings.TrimSpace(env.Error); msg != "" {
			return "", fmt.Errorf("agy status %s: %s", env.Status, msg)
		}
		return "", fmt.Errorf("agy status %s", env.Status)
	}
	if so := bytes.TrimSpace(env.StructuredOutput); len(so) > 0 && !bytes.Equal(so, []byte("null")) {
		return string(so), nil
	}
	return env.Response, nil
}

var (
	// csiSequence matches a CSI sequence: colors, cursor moves, erase, and
	// private modes such as ESC[?25l.
	csiSequence = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
	// oscSequence matches an OSC sequence (window title, hyperlinks) ended by
	// BEL or ST.
	oscSequence = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	// charsetSequence matches the two-byte character-set selects ESC ( B and
	// the like.
	charsetSequence = regexp.MustCompile(`\x1b[()][0-9A-Za-z]`)
)

// StripANSI removes terminal escape sequences from s so a stage-output
// document with terminal color bytes still parses cleanly.
func StripANSI(s string) string {
	s = oscSequence.ReplaceAllString(s, "")
	s = csiSequence.ReplaceAllString(s, "")
	return charsetSequence.ReplaceAllString(s, "")
}

// AutomatedPrompt is the one message sent to planner-automated for an attempt.
// It names the issue and the attempt, and on a retry says what was wrong with
// the previous reply. It does not describe the output contract: that lives in
// the planner-shared skill, which the agent loads.
func AutomatedPrompt(repo string, issue int, attempt guard.Attempt, prev *guard.FailureContext) string {
	ref := fmt.Sprintf("%s#%d", repo, issue)
	var sb strings.Builder
	fmt.Fprintf(&sb, "Canonicalize GitHub issue %s. Read it with `gh issue view %d --repo %s`. ", ref, issue, repo)
	fmt.Fprintf(&sb, "Use source.kind github_issue and source.ref %s. Reply with the stage-output document and nothing else.", ref)
	fmt.Fprintf(&sb, "\n\nThis is attempt %d of %d.", attempt.Current, attempt.Max)
	if prev != nil {
		fmt.Fprintf(&sb, " Your previous reply was rejected by the %s check.\nExpected: %s\nActual: %s\nReturn a corrected document.",
			prev.Guard, prev.Expected, prev.Actual)
	}
	return sb.String()
}

// RejectionFailure returns the failure to retry or punch out on for a rejected
// Process result. A rejection always carries a failure; if one is somehow
// missing, a synthesized one keeps the caller from reading the rejection as
// success.
func RejectionFailure(out Result, attempt guard.Attempt) guard.FailureContext {
	if out.Failure != nil {
		return *out.Failure
	}
	return guard.FailureContext{
		Stage:    stageoutput.StagePlanner,
		Guard:    ExtractGuardName,
		Attempt:  attempt,
		Expected: "the reply is exactly one stage-output document and nothing else",
		Actual:   "the reply was rejected without a recorded reason",
	}
}

// InvokeFailure is the failure for an attempt whose agent could not be run or
// exited with an error. It is recoverable: the caller retries it like a
// rejected reply.
func InvokeFailure(attempt guard.Attempt, err error) guard.FailureContext {
	return guard.FailureContext{
		Stage:    stageoutput.StagePlanner,
		Guard:    InvokeGuardName,
		Attempt:  attempt,
		Expected: "the planner agent runs and returns a reply",
		Actual:   err.Error(),
	}
}
