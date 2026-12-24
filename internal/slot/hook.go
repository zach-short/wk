package slot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/zach-short/wk/internal/gitx"
)

type HookDeps struct {
	Exe     string
	Home    string
	LogDir  string
	Host    HookHost // whose hook format to speak; empty means Claude Code
	Now     func() time.Time
	Resolve func(cwd string) (repo string, err error)
}

// Claude Code's foreground maximum for a Bash call while BASH_MAX_TIMEOUT_MS is unset. A
// synchronous subagent's gate that waits for a place past its call's timeout is moved to the
// background, where the subagent's final response kills it (SLOTS-PLAN.md 0.1, SB-16).
const hookBashTimeoutMS = 600000

// HookHost is the coding agent whose hook called wk. Each one has its own input and answer format.
type HookHost string

const (
	HostClaude HookHost = ""
	HostCodex  HookHost = "codex"
	HostGemini HookHost = "gemini"
)

type geminiInput struct {
	Cwd      string `json:"cwd"`
	ToolCall struct {
		Name string                     `json:"name"`
		Args map[string]json.RawMessage `json:"args"`
	} `json:"toolCall"`
}

type geminiOutput struct {
	Decision  string         `json:"decision,omitempty"`
	Reason    string         `json:"reason,omitempty"`
	Overwrite map[string]any `json:"overwrite,omitempty"`
}

type hookInput struct {
	ToolName  string                     `json:"tool_name"`
	Cwd       string                     `json:"cwd"`
	ToolInput map[string]json.RawMessage `json:"tool_input"`
}

type hookSpecific struct {
	HookEventName            string         `json:"hookEventName"`
	PermissionDecision       string         `json:"permissionDecision,omitempty"`
	PermissionDecisionReason string         `json:"permissionDecisionReason,omitempty"`
	UpdatedInput             map[string]any `json:"updatedInput,omitempty"`
}

type hookOutput struct {
	HookSpecificOutput hookSpecific `json:"hookSpecificOutput"`
}

// HookPreToolUse reads one PreToolUse input from in, resolves the repository name from
// tool_input's cwd (or the input's cwd) with deps.Resolve, loads <deps.Home>/<repo>.slots.toml,
// and prints at most one JSON document to out: updatedInput with the whole tool_input, command
// replaced and timeout set to 600000 when absent or lower (SB-16). It prints nothing when there
// is no file, no match, a parse error or the deadline passes, and it always returns 0; with
// FailOpen false and a broken file it prints a permissionDecision "deny" document, still 0
// (SB-14). Misses and errors go to <deps.LogDir>/missed.log and errors.log.
//
// It returns 0 even after a panic: exit 2 from a PreToolUse hook blocks the call, and this hook
// runs before every Bash call of every hooked session.
func HookPreToolUse(in io.Reader, out io.Writer, deps HookDeps) int {
	h := hookNewRun(deps)
	defer func() {
		if r := recover(); r != nil {
			h.logError(fmt.Sprintf("panic: %v", r))
		}
	}()
	if doc := h.decide(in); doc != nil {
		_, _ = out.Write(doc)
	}
	return 0
}

type hookRun struct {
	deps  HookDeps
	start time.Time
	repo  string
}

func hookNewRun(deps HookDeps) *hookRun {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.Resolve == nil {
		deps.Resolve = hookResolveRepo
	}
	return &hookRun{deps: deps, start: deps.Now()}
}

func (h *hookRun) decide(in io.Reader) []byte {
	input, command, ok := h.read(in)
	if !ok {
		return nil
	}
	sf, found, err := h.load(input)
	if err != nil {
		return h.broken(sf, err)
	}
	if !found {
		return nil
	}
	doc := h.rewrite(input.ToolInput, command, sf)
	if doc == nil || h.late(sf.Hook) {
		return nil
	}
	return doc
}

func (h *hookRun) read(in io.Reader) (hookInput, string, bool) {
	var input hookInput
	if !filepath.IsAbs(h.deps.Exe) || !filepath.IsAbs(h.deps.Home) {
		h.logError(fmt.Sprintf("wk %q and WK_HOME %q must be absolute", h.deps.Exe, h.deps.Home))
		return input, "", false
	}
	if err := h.decode(in, &input); err != nil {
		h.logError(fmt.Sprintf("PreToolUse input: %v", err))
		return input, "", false
	}
	var command string
	if input.ToolName != "Bash" || json.Unmarshal(input.ToolInput["command"], &command) != nil {
		return input, "", false
	}
	return input, command, command != ""
}

func (h *hookRun) decode(in io.Reader, input *hookInput) error {
	if h.deps.Host != HostGemini {
		return json.NewDecoder(in).Decode(input)
	}
	var call geminiInput
	if err := json.NewDecoder(in).Decode(&call); err != nil {
		return err
	}
	if call.ToolCall.Name != "run_command" {
		return nil
	}
	input.ToolName = "Bash"
	input.Cwd = call.Cwd
	input.ToolInput = map[string]json.RawMessage{
		"command": call.ToolCall.Args["CommandLine"],
		"cwd":     call.ToolCall.Args["Cwd"],
	}
	return nil
}

func (h *hookRun) load(input hookInput) (SlotsFile, bool, error) {
	cwd := input.Cwd
	var toolCwd string
	if json.Unmarshal(input.ToolInput["cwd"], &toolCwd) == nil && toolCwd != "" {
		cwd = toolCwd
	}
	repo, err := h.deps.Resolve(cwd)
	if err != nil {
		return SlotsFile{Hook: slotsFileHookDefaults()}, false, fmt.Errorf("repository of %s: %w", cwd, err)
	}
	h.repo = repo
	return LoadSlotsFile(filepath.Join(h.deps.Home, repo+".slots.toml"))
}

func (h *hookRun) broken(sf SlotsFile, err error) []byte {
	h.logError(err.Error())
	if sf.Hook.FailOpen {
		return nil
	}
	reason := fmt.Sprintf("wk hook pre-tool-use: %v; hook.fail_open is false, so every Bash call is refused until the slots file is fixed", err)
	if h.deps.Host == HostGemini {
		return h.encodeDocument(geminiOutput{Decision: "deny", Reason: reason})
	}
	return h.encode(hookSpecific{HookEventName: "PreToolUse", PermissionDecision: "deny", PermissionDecisionReason: reason})
}

func (h *hookRun) rewrite(toolInput map[string]json.RawMessage, command string, sf SlotsFile) []byte {
	out, changed, missed, parseErr := Rewrite(command, h.deps.Exe, sf)
	for _, m := range missed {
		h.log("missed.log", fmt.Sprintf("%s %s: %q in %q", h.repo, m.Reason, m.Command, command))
	}
	if parseErr != nil || !changed {
		return nil
	}
	switch h.deps.Host {
	case HostCodex:
		// Codex refuses updatedInput without an allow, and its shell input holds only the command.
		return h.encode(hookSpecific{HookEventName: "PreToolUse", PermissionDecision: "allow", UpdatedInput: map[string]any{"command": out}})
	case HostGemini:
		return h.encodeDocument(geminiOutput{Overwrite: map[string]any{"CommandLine": out}})
	}
	updated := make(map[string]any, len(toolInput)+1)
	for k, v := range toolInput {
		updated[k] = v
	}
	updated["command"] = out
	if hookTimeoutBelowMax(toolInput["timeout"]) {
		updated["timeout"] = hookBashTimeoutMS
	}
	return h.encode(hookSpecific{HookEventName: "PreToolUse", UpdatedInput: updated})
}

// An absent, null or non-numeric timeout counts as below the maximum: Claude Code's own default
// for an absent one is 120 s.
func hookTimeoutBelowMax(raw json.RawMessage) bool {
	var ms float64
	if json.Unmarshal(raw, &ms) != nil {
		return true
	}
	return ms < hookBashTimeoutMS
}

func (h *hookRun) late(hook HookConfig) bool {
	elapsed := h.deps.Now().Sub(h.start)
	if elapsed <= time.Duration(hook.TimeoutMS)*time.Millisecond {
		return false
	}
	h.logError(fmt.Sprintf("deadline of %d ms passed after %d ms; the command runs unslotted", hook.TimeoutMS, elapsed.Milliseconds()))
	return true
}

func (h *hookRun) encode(specific hookSpecific) []byte {
	return h.encodeDocument(hookOutput{HookSpecificOutput: specific})
}

// encodeDocument leaves &, < and > unescaped so the printed command reads as the agent will see it.
func (h *hookRun) encodeDocument(document any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(document); err != nil {
		h.logError(fmt.Sprintf("encode the hook output: %v", err))
		return nil
	}
	return buf.Bytes()
}

func (h *hookRun) logError(msg string) {
	h.log("errors.log", "hook pre-tool-use "+h.repo+": "+msg)
}

func (h *hookRun) log(name, line string) {
	if h.deps.LogDir == "" {
		return
	}
	_ = appendLog(h.deps.LogDir, name, line)
}

func hookResolveRepo(cwd string) (string, error) {
	if !filepath.IsAbs(cwd) {
		return "", fmt.Errorf("%q is relative; wk takes absolute paths only", cwd)
	}
	common, ok := gitx.CommonDir(cwd)
	if !ok {
		var err error
		if common, err = gitx.Run(cwd, "rev-parse", "--path-format=absolute", "--git-common-dir"); err != nil {
			return "", err
		}
	}
	return filepath.Base(filepath.Dir(common)), nil
}
