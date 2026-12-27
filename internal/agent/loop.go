package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yottadynamics/yottacode/internal/adapter"
	"github.com/yottadynamics/yottacode/internal/contextwindow"
	"github.com/yottadynamics/yottacode/internal/permissions"
	"github.com/yottadynamics/yottacode/internal/syncutil"
	"github.com/yottadynamics/yottacode/internal/worktree"
)

// interruptedToolResult is the synthetic tool_result content injected for
// every tool_use left orphaned when a batch aborts early — a
// user-initiated cancel, a context deadline, or any other error
// executeToolCall(s) returns (e.g. the approval-decisions channel closing
// out from under a pending prompt) — whether because the call was queued
// in the same batch but never executed, or because it started but was
// killed mid-flight. Every provider rejects an assistant message whose
// tool_use blocks lack matching tool_result entries on the next request
// — some (like the Codex/openai-auth backend) reject it immediately and
// unrecoverably — so this content goes in the history before Turn
// returns, regardless of why the batch aborted. The string is also what
// the model sees on the next turn, hence the plain English wording.
const interruptedToolResult = "interrupted by user"

// Streamer is the slice of the adapter the loop actually depends on. Defining
// it here (instead of pulling in the concrete *adapter.Adapter) lets tests
// substitute a scripted implementation without standing up an HTTP server.
type Streamer interface {
	ChatStream(ctx context.Context, messages []adapter.Message, tools []adapter.Tool) <-chan adapter.StreamEvent
}

// LoopConfig is the value-typed configuration for one or more agent turns.
// Channels are passed separately to Turn so the same config can drive a
// streaming session across many turns without rewiring.
type LoopConfig struct {
	Adapter Streamer
	// RefreshModel updates the adapter and context budget before a round.
	// LockRequestState, when set, serializes that refresh and the prompt
	// and tool snapshot with frontend mode changes. Its returned unlock
	// function is called before compaction, file reads or provider I/O.
	RefreshModel     func(*LoopConfig)
	LockRequestState func() func()
	Registry         *Registry
	// Permissions gates every tool call against project-local rules
	// loaded from .yottacode/permissions.json (committable) and
	// .yottacode/permissions.local.json (gitignored). Optional: nil
	// disables rule matching and falls through to the tool's own
	// RequiresApproval policy.
	Permissions *permissions.Permissions
	// BypassPermissions is the internal name for the user-facing
	// --yolo flag.
	// Skip every approval prompt, run silently. DANGEROUS —
	// model-emitted commands execute without a human in the loop.
	// Explicit `deny` rules in permissions.json still refuse the call
	// (bypass is "skip prompts," not "ignore my policy"). Use only
	// in trusted CI / scripted contexts.
	BypassPermissions bool
	Cwd               *CwdRef
	MaxIterations     int
	// PlanMode is the shared plan-mode flag the TUI flips via /plan or
	// Shift+Tab. nil disables plan mode entirely (oneshot; tests). When
	// set and Active, the loop prepends a plan-mode addendum to the
	// system prompt on every request and gates mutating tools through
	// PlanModeGate before approval evaluation. Pointer-shared so a TUI
	// flip takes effect on the next iteration with no reconfiguration.
	PlanMode *PlanModeState

	// LoopControl is the shared signal for the /loop self-stop tool. When set
	// and IsActive (the current turn is a /loop prose iteration), the loop
	// advertises the loop_control tool so the model can end its own loop once
	// the loop's stated goal is met. nil disables the tool entirely (oneshot;
	// subagents; tests). Pointer-shared with the TUI, which sets the per-turn
	// active flag and consumes a stop request at turn end.
	LoopControl *LoopControlState

	// AutoMode is the shared auto-mode flag the TUI flips via
	// Shift+Tab, the plan-card [A] hotkey, or the --permission-mode
	// auto startup flag. When active, the loop auto-approves
	// non-safety-floor tool calls (no modal) so the model can
	// implement a multi-step plan without per-edit friction.
	// run_bash, git mutations, the browser file-boundary tools
	// (browser_upload/browser_download), and browser_navigate to anywhere
	// but loopback remain in the safety floor — see
	// IsAutoModeSafetyFloor / IsAutoModeSafetyFloorCall.
	AutoMode *AutoModeState

	// YoloMode is the unrestricted toggle — auto-approves ALL tool
	// calls including the safety floor, and raises the iteration cap to
	// a generous but finite budget (see yoloIterationCap) so a runaway
	// model still terminates instead of looping forever. Explicit Deny
	// rules in permissions.json still win. Intended for unattended
	// long-running implementations where the user has decided no further
	// oversight is needed. Mutually exclusive with AutoMode and PlanMode
	// at the TUI layer.
	YoloMode *YoloModeState

	// FixedIterationCap pins the effective iteration budget to
	// MaxIterations exactly, bypassing the auto-mode 4× multiplier and
	// the yolo expansion. Subagents set this: a child inherits the
	// parent's AutoMode/YoloMode pointers so its *approval* behavior
	// matches the parent (writes don't block under auto, etc.), but its
	// iteration budget must stay bounded — the user opted into "let the
	// parent run unattended," not "let the parent spawn child loops with
	// 4×/unbounded budgets." Without this the shared mode pointers leak
	// the multiplier into children (see childIterationCap). Default
	// false: top-level loops keep the mode-scaled budget.
	FixedIterationCap bool

	// BackgroundApprovalPolicy, when non-nil, is the deterministic approval
	// policy for an unattended background child. It runs before yolo / auto /
	// permissions Allow can auto-approve a tool, so background workers cannot
	// inherit the parent's broad approval modes by accident. The policy returns
	// (decision, note, handled). handled=false means "not a background-gated
	// tool; continue with the normal approval chain". handled=true with Deny
	// returns note as the tool result; handled=true with AllowOnce emits an
	// ApprovalAuto event using note as the Source and executes the tool.
	//
	// Dispatch supplies a scoped policy that allows worktree-confined file
	// writes and run_tests while denying shell/git/network mutations. Standalone
	// background Agent runs use a conservative policy that denies every tool
	// requiring approval, keeping GA background delegation read-only by default.
	BackgroundApprovalPolicy func(tool Tool, argsJSON string) (Decision, string, bool)

	// Checkpoints, when non-nil, receives pre-image snapshot
	// requests for every Mutator tool call. nil disables checkpoint
	// capture entirely — oneshot and tests pass nil. The TUI builds
	// a *checkpoint.Store and attaches it; see internal/tui/run.go.
	// Implementations must be safe under concurrent SnapshotPath
	// calls within a turn.
	Checkpoints CheckpointWriter

	// MutationLocks, when non-nil, serializes Mutator tool calls that
	// target the same file across this session and every subagent it
	// spawns (the parent and its children share one pointer — see
	// runChild). nil (oneshot without subagents; tests) disables the
	// guard: there is only ever one tool call in flight, so nothing to
	// serialize against. See MutationLockRegistry's doc comment for why
	// this exists.
	MutationLocks *MutationLockRegistry

	// AccessOwner identifies this loop in MutationLocks' stale-read tracking.
	// A subagent's loop sets its task id; the parent leaves it empty ("main").
	// Only non-main owners are blocked from overwriting a file another owner
	// changed after they read it — see MutationLockRegistry.CheckStale.
	AccessOwner string

	// UserMessages, when non-nil, is checked (non-blocking) after
	// each tool round completes. If a message is pending, it's
	// appended to history as a RoleUser message using the original
	// enqueue timestamp, then the loop continues — the next
	// streamIteration sees the user's input alongside the tool results.
	// This lets the TUI inject additive instructions ("also check the
	// tests") without cancelling the active turn.
	UserMessages <-chan UserMessage

	// PrepareUserMessage, when non-nil, is applied to a queued message's
	// text at delivery time, on the loop's goroutine (so file reads never
	// touch the UI goroutine). The TUI uses it to resolve @file
	// references in steering messages typed mid-turn.
	PrepareUserMessage func(msg UserMessage) PreparedUser

	// HistoryLock, when non-nil, serializes this loop's mutations and
	// snapshots of the history slice against concurrent reads on another
	// goroutine. The TUI sets it to the session's lock: its bubbletea
	// Update goroutine reads m.sess.Messages (live token estimate,
	// /context, system-prompt edits) while this loop appends to the same
	// slice on its own goroutine — without it that's a data race that can
	// torn-read or, on an append-triggered reallocation, crash. nil
	// (oneshot, subagents, tests) means the history is owned by a single
	// goroutine and needs no locking. The lock is only ever held across
	// in-memory slice work — never across a network or channel op — so it
	// cannot stall the turn.
	HistoryLock *syncutil.Mutex

	// Compaction, when non-nil, enables in-loop history compaction:
	// once the running history approaches Window, the loop summarizes
	// its older middle messages in place and continues with a compacted
	// history. This is the ONLY context management a subagent has — it
	// runs Turn directly rather than through the TUI's turn-boundary
	// summarizer, so without this a long subagent accumulates until the
	// provider rejects the request. nil disables it; the TUI and oneshot
	// leave it unset and manage context at their own boundaries.
	Compaction *CompactionConfig

	// StreamIdleTimeout aborts a model stream that sends nothing for this long
	// (a live-but-silent server or proxy). 0 uses the default (see
	// DefaultStreamIdleTimeout / StreamIdleTimeoutEnv); negative disables it.
	StreamIdleTimeout time.Duration
}

// UserMessage is an additive user instruction queued while a turn is
// already running. Timestamp is captured at enqueue time (usually when the
// user pressed Enter), not when the loop later gets a safe injection point
// after a tool round, so persisted session chronology stays accurate even
// when a tool runs for a long time before the message is delivered.
type UserMessage struct {
	Content   string
	Timestamp time.Time

	// RestrictRefs marks a message whose text includes pasted content.
	// When set, only the @file references in TypedRefs (the ones the user
	// typed) may resolve outside the working directory; references that
	// appear only inside pasted text stay confined to the project.
	RestrictRefs bool
	TypedRefs    []string
}

// PreparedUser is a queued UserMessage after delivery-time preparation
// (resolving @file references): the model-facing content, any image
// attachments, and the notices to show the user.
type PreparedUser struct {
	Content string
	Images  []adapter.ImageBlock
	Notices []AttachNotice
}

// AttachNotice is one user-visible line about an attachment outcome.
type AttachNotice struct {
	Text  string
	Error bool
}

// CompactionConfig parameterizes in-loop compaction (LoopConfig.Compaction).
type CompactionConfig struct {
	// Window is the model's context window in tokens. <=0 disables.
	Window int
	// Threshold is the fraction of Window at which compaction fires,
	// checked at the top of each iteration. <=0 disables.
	Threshold float64
	// TargetRatio is the share of Window retained verbatim as the recent
	// tail. <=0 uses defaultCompactionTargetRatio; callers should validate
	// user-configured values before building the LoopConfig.
	TargetRatio float64
	// Summarizer streams the one-shot summary call. nil falls back to
	// the loop's own Adapter (cache-safe routing can inject a cheaper
	// model here).
	Summarizer Streamer
	// SummarizerWindow is the context window (tokens) of the Summarizer
	// model. Under cache-safe routing the Summarizer is a cheaper model
	// that may have a SMALLER window than the loop's own model, so the
	// summary call's INPUT must be budgeted against whichever window is
	// smaller — otherwise a middle sized to the (larger) loop window
	// overflows the summarizer and the summary call fails, defeating
	// compaction. 0 means "same as Window" (the summarizer is the loop's
	// own adapter, so the windows match).
	SummarizerWindow int
	// PreCompact snapshots the exact pre-rewrite history. It is called
	// after compaction has proven it can change history but before the
	// replacement is installed. Snapshot failures are reported on the
	// ContextCompacted event and do not block compaction: provider-limit
	// recovery must still work on a full or unavailable disk.
	PreCompact func([]adapter.Message) (string, error)

	// calib learns reported/estimated prompt-size drift (see
	// compaction_calibrate.go). Lives on the shared config pointer so the
	// ratio persists across iterations and turns.
	calib tokenCalibrator
	// warned dedupes the "cannot reduce context" warning until the request
	// size drops back under the trigger.
	warned atomic.Bool
}

// CheckpointWriter is the slice of the checkpoint store the agent loop
// depends on. Defining it here keeps internal/checkpoint out of the
// agent's import surface and lets tests substitute a recording fake.
type CheckpointWriter interface {
	SnapshotPath(sessionID, checkpointID, absPath string) error
}

// checkpointIDKey is the unexported context key carrying the active
// checkpoint id through one Turn. Set by the TUI's startTurn before it
// launches Turn; read by executeToolCall right before each Mutator
// tool runs. Out-of-band so adding the field doesn't change Turn's
// signature.
type checkpointIDKey struct{}

// checkpointSessionKey carries the session id alongside the checkpoint
// id so the snapshot writer doesn't need a separate lookup.
type checkpointSessionKey struct{}

// WithCheckpoint binds a checkpoint id + session id to ctx. The TUI calls
// this immediately after checkpoints.Begin returns, before passing
// ctx into Turn. Returns ctx unchanged when either id is empty so
// callers don't need to special-case nil-checkpoint paths.
func WithCheckpoint(ctx context.Context, sessionID, cpID string) context.Context {
	if cpID == "" || sessionID == "" {
		return ctx
	}
	ctx = context.WithValue(ctx, checkpointIDKey{}, cpID)
	ctx = context.WithValue(ctx, checkpointSessionKey{}, sessionID)
	return ctx
}

// CheckpointFromContext recovers the (sessionID, checkpointID) pair
// stored by WithCheckpoint. Returns empty strings when no checkpoint
// is bound — callers should treat that as "checkpointing disabled."
func CheckpointFromContext(ctx context.Context) (sessionID, cpID string) {
	if v, ok := ctx.Value(checkpointIDKey{}).(string); ok {
		cpID = v
	}
	if v, ok := ctx.Value(checkpointSessionKey{}).(string); ok {
		sessionID = v
	}
	return sessionID, cpID
}

type duplicateReadKey struct{ name, args string }

type duplicateReadState struct {
	lastEpoch int
	count     int
}

// duplicateReadTracker distinguishes idle repeated reads from legitimate
// rechecks after a mutation. State is scoped to one Turn, like failure streaks.
type duplicateReadTracker struct {
	epoch int
	calls map[duplicateReadKey]duplicateReadState
}

type loopState struct {
	iteration                int
	history                  *[]adapter.Message
	toolFailures             map[string]int
	duplicateReads           duplicateReadTracker
	overflowRecoveryAttempts int
}

type toolExecResult struct {
	content        string
	images         []adapter.ImageBlock
	denied         bool
	approvalSource string
	err            error
	latencyMS      int64
}

const (
	continueReasonToolCalls       = "tool_calls"
	continueReasonTruncatedOutput = "truncated_output"
)

const (
	// The second identical failure is already a retry; guide the model before
	// it spends a third tool round repeating the same stale edit request.
	repeatedToolFailureThreshold = 2
	repeatedReadCallThreshold    = 3
)

func repeatedToolFailureKey(toolName, output string) (string, bool) {
	if !strings.HasPrefix(output, "error:") {
		return "", false
	}
	line := output
	if i := strings.IndexAny(line, "\n\r"); i >= 0 {
		line = line[:i]
	}
	return toolName + "\x00" + strings.TrimSpace(line), true
}

// RepeatedToolFailureMarker prefixes the guidance repeatedToolFailureMessage
// appends to a tool result once a failure repeats past the threshold.
// Exported so /usage (internal/tui) can retroactively count these events by
// scanning persisted tool-result content, without either package duplicating
// the literal or /usage needing its own separate tracking.
const RepeatedToolFailureMarker = "repeated tool failure ("

func repeatedToolFailureMessage(toolName, output string, count int) string {
	guidance := "change strategy before retrying"
	switch toolName {
	case "edit_file":
		guidance = "read the current file contents and retry with an exact old_string, or use apply_hashline with fresh anchors"
	case "apply_hashline":
		guidance = "re-read the suggested range with anchors=true, then retry with the current hashline receipt"
	case "apply_diff":
		guidance = "rebuild a valid unified diff with correct file headers and hunk ranges, or make a smaller edit_file change"
	}
	return fmt.Sprintf("%s\n\n%s%d×): %s. Do not submit the same tool call again without fresh evidence", output, RepeatedToolFailureMarker, count, guidance)
}

func applyRepeatedToolFailureGuard(toolName, output string, failures map[string]int) string {
	if failures == nil {
		return output
	}
	key, ok := repeatedToolFailureKey(toolName, output)
	if !ok {
		return output
	}
	failures[key]++
	if failures[key] < repeatedToolFailureThreshold {
		return output
	}
	return repeatedToolFailureMessage(toolName, output, failures[key])
}

// applyRepeatedReadCallGuard appends model-visible guidance after the third
// exact successful read-only call in one mutation epoch. It deliberately does
// not block execution: a read can observe external changes, and exact equality
// alone is not strong enough evidence to discard a result.
func applyRepeatedReadCallGuard(toolName, argsJSON, output string, denied bool, tracker *duplicateReadTracker) string {
	if tracker == nil {
		return output
	}
	failed := denied || strings.HasPrefix(strings.TrimSpace(output), "error:")
	if !IsReadOnlyTool(toolName) {
		if !failed {
			tracker.epoch++
		}
		return output
	}
	if failed {
		return output
	}
	if tracker.calls == nil {
		tracker.calls = make(map[duplicateReadKey]duplicateReadState)
	}
	key := duplicateReadKey{name: toolName, args: argsJSON}
	state, exists := tracker.calls[key]
	if !exists || state.lastEpoch != tracker.epoch {
		tracker.calls[key] = duplicateReadState{lastEpoch: tracker.epoch, count: 1}
		return output
	}
	state.count++
	tracker.calls[key] = state
	if state.count < repeatedReadCallThreshold {
		return output
	}
	return fmt.Sprintf("%s\n\nrepeated read-only tool call (%d×): this exact query already returned usable evidence in the current workspace state. Use the existing result, switch strategy (prefer Code Map/LSP or a narrower query), or finish the task instead of repeating it.", output, state.count)
}

const (
	// yoloIterationMultiplier scales the configured iteration cap for
	// yolo mode (vs auto mode's 4x). Yolo is meant for long unattended
	// runs, so the budget is generous — but finite.
	yoloIterationMultiplier = 20
	// yoloIterationFloor is the minimum yolo budget, so a small
	// --max-iterations doesn't starve an unattended run. With the
	// default cap of 128 this yields a 2560-turn yolo budget,
	// while smaller custom caps still get a sane runaway backstop.
	yoloIterationFloor = 1000
)

// yoloIterationCap returns the finite iteration budget for yolo mode.
// It scales off the user-configurable maxIterations (so /max-iterations
// and --max-iterations still tune it) with a high floor, and guards
// against int overflow on absurd inputs so the loop never wraps to a
// non-positive cap that would silently run zero iterations.
func yoloIterationCap(maxIterations int) int {
	c := yoloIterationFloor
	if maxIterations > 0 {
		scaled := maxIterations * yoloIterationMultiplier
		// scaled/mult == maxIterations only when the multiply didn't
		// overflow; on overflow keep the floor (a safe finite bound).
		if scaled/yoloIterationMultiplier == maxIterations && scaled > c {
			c = scaled
		}
	}
	return c
}

// Turn drives one user-initiated round: it streams an assistant response
// (emitting Reasoning/Content tokens), dispatches any tool calls (with
// approval flow if required), feeds the results back, and loops until the
// assistant produces a tool-free reply or hits MaxIterations.
//
// events is producer-only; Turn never closes it (caller owns lifecycle).
// decisions is consumer-only; Turn reads from it only after emitting an
// ApprovalNeeded event. Cancel ctx to abort cleanly.
//
// history is mutated in place: user message is assumed already appended by
// the caller; Turn appends each assistant reply and tool result.
func Turn(
	ctx context.Context,
	cfg LoopConfig,
	history *[]adapter.Message,
	events chan<- Event,
	decisions <-chan Decision,
) error {
	state := loopState{history: history, toolFailures: map[string]int{}}
	turnStart := time.Now()
	// Effective cap: auto mode quadruples the configured limit
	// because the user explicitly opted into "let this run" — most
	// plan implementations need 100–200 iterations. Yolo mode goes
	// further still but stays finite — a runaway backstop so a
	// confused or adversarial model can't loop forever burning the
	// user's API budget with no escape short of Ctrl+C. Ordinary mode
	// toggles do not change the budget mid-flight; explicit Auto plan
	// approval can extend it once to start implementation.
	effectiveCap := cfg.MaxIterations
	switch {
	case cfg.FixedIterationCap:
		// Subagents: keep MaxIterations exactly, even when the parent's
		// shared AutoMode/YoloMode pointers are active. The mode still
		// governs approvals for the child; only the budget is pinned.
		effectiveCap = cfg.MaxIterations
	case cfg.YoloMode.IsActive():
		effectiveCap = yoloIterationCap(cfg.MaxIterations)
	case cfg.AutoMode.IsActive():
		effectiveCap *= 4
	}
	planAutoBudgetGranted := false
	for state.iteration = 1; state.iteration <= effectiveCap; state.iteration++ {
		if err := send(ctx, events, IterationStart{
			Number: state.iteration,
			Max:    effectiveCap,
		}); err != nil {
			return err
		}

		request := snapshotIterationRequest(&cfg, history)

		// Report live context usage for loops that know their window
		// (subagents set Compaction). The runner forwards this to the task
		// registry so the live dock can show each subagent's context fill.
		// The main TUI/oneshot loops leave Compaction nil and skip this —
		// their status bar tracks context on its own.
		//
		// Include the tool-schema overhead (the cloned toolset rides on
		// every request but isn't in the message slice) so the dock's
		// reported fill matches what the compaction trigger actually
		// measures — otherwise compaction could fire while the dock still
		// looked well under the window.
		if cfg.Compaction != nil && cfg.Compaction.Window > 0 {
			_ = send(ctx, events, ContextUsage{
				Tokens: cfg.Compaction.calib.scale(contextwindow.EstimateTokens(snapshotHistory(cfg, history)) + contextwindow.EstimateToolSchemas(request.tools)),
				Window: cfg.Compaction.Window,
			})
		}

		// Compact older history in place before the next model call when
		// it approaches the window. The top of the iteration is a clean
		// point — every prior tool_use already has its matching
		// tool_result appended — so the rewrite preserves pairing. No-op
		// unless cfg.Compaction is set (subagents opt in; TUI/oneshot
		// manage context themselves).
		if _, err := compactRequest(ctx, cfg, state.history, events, false, &request); err != nil {
			return err
		}

		var final *adapter.Message
		var err error
		for {
			sent := request.messages(snapshotHistory(cfg, state.history))
			final, err = streamIteration(ctx, cfg, sent, request.tools, events)
			if err == nil && final != nil && cfg.Compaction != nil {
				cfg.Compaction.calib.observe(final.Provider+"/"+final.Model, contextwindow.EstimateTokens(sent)+contextwindow.EstimateToolSchemas(request.tools), reportedPromptTokens(final.Usage))
			}
			// Provider context-limit errors are normally pre-stream HTTP
			// rejections. Retry only when no assistant content reached the UI;
			// otherwise a second stream would duplicate already-rendered text.
			// Marker coverage is conservative (OpenAI-compatible/Codex/
			// Anthropic today; Gemini/Ollama may need more strings), and router
			// fallback can surface only the final candidate's error.
			if err != nil && adapter.IsContextOverflow(err) && final == nil && cfg.Compaction != nil && state.overflowRecoveryAttempts < 1 {
				changed, compactErr := compactRequest(ctx, cfg, state.history, events, true, &request)
				if compactErr != nil {
					return compactErr
				}
				state.overflowRecoveryAttempts++
				if changed {
					continue
				}
			}
			break
		}
		if err != nil {
			// Distinguish a user-initiated cancel (Enter / Esc / Ctrl+C
			// fired the parent's turnCancel) from a real adapter error.
			// On cancel we preserve whatever streamed so history stays
			// valid for the follow-up turn the TUI is about to start;
			// on error we keep the existing ErrorEvent path so the
			// failure stays loud. context.Canceled is the user path;
			// context.DeadlineExceeded would also land here if a future
			// per-turn timeout is added.
			if isCancelErr(err) {
				if final != nil {
					final.WallTimeMS = func() *int64 { v := time.Since(turnStart).Milliseconds(); return &v }()
					appendHistory(cfg, state.history, *final)
				}
				partialContent := ""
				if final != nil {
					partialContent = final.Content
				}
				_ = send(context.Background(), events, TurnInterrupted{
					PartialContent: partialContent,
					Explicit:       false,
				})
				return err
			}
			_ = send(ctx, events, ErrorEvent{Err: err})
			return err
		}

		// Normalize tool-call arguments before persisting the assistant turn. The
		// execution path also normalizes, but history is replayed into the next
		// provider request; malformed function-call JSON there can make Responses
		// providers reject the follow-up before the model sees the tool result.
		for i := range final.ToolCalls {
			if tool, ok := cfg.Registry.Get(final.ToolCalls[i].Name); ok {
				final.ToolCalls[i].ArgsJSON = coerceArgsToSchema(final.ToolCalls[i].ArgsJSON, tool.Schema())
			}
		}
		if len(final.ToolCalls) > 0 {
			// Text emitted before tool calls is tool-intent scratch, not a deliberate
			// assistant reply. Keep the durable transcript/history focused on the
			// tool lifecycle events that actually represent this turn.
			final.Content = ""
		}
		appendHistory(cfg, state.history, *final)
		if err := send(ctx, events, AssistantMessage{Message: *final}); err != nil {
			if isCancelErr(err) {
				_ = send(context.Background(), events, TurnInterrupted{
					PartialContent: final.Content,
					Explicit:       false,
				})
			}
			return err
		}

		if len(final.ToolCalls) > 0 {
			if err := send(ctx, events, IterationContinue{
				Number:    state.iteration,
				Reason:    continueReasonToolCalls,
				ToolCalls: len(final.ToolCalls),
			}); err != nil {
				return err
			}
			autoApproved, err := executeToolCalls(ctx, cfg, final.ToolCalls, history, events, decisions, state.toolFailures, &state.duplicateReads)
			if err != nil {
				if isCancelErr(err) {
					// executeToolCalls repairs history for any abort, not
					// just this one, so history is valid either way here.
					// Count how many of the call slice landed as synthetic
					// so the UI can render "N tool calls cancelled" — only
					// meaningful for the cancel-labeled UI event below; a
					// non-cancel error takes the ErrorEvent branch instead.
					orphans := countOrphanedToolResults(snapshotHistory(cfg, history), final.ToolCalls)
					_ = send(context.Background(), events, TurnInterrupted{
						PartialContent: final.Content,
						OrphanedCalls:  orphans,
						Explicit:       false,
					})
					return err
				}
				_ = send(ctx, events, ErrorEvent{Err: err})
				return err
			}
			// Only successful, explicit Auto approval of a plan can grow
			// the turn budget. Apply the normal Auto cap and reserve at
			// least one follow-up, even at a larger (e.g. Yolo) cap.
			if autoApproved && !cfg.FixedIterationCap && !planAutoBudgetGranted {
				planAutoBudgetGranted = true
				effectiveCap = max(effectiveCap, 4*cfg.MaxIterations, state.iteration+1)
			}
			// Between tool rounds: check for a user message queued
			// by the TUI. History is clean (all tool_use entries
			// have matching tool_result), so appending a user
			// message here pairs naturally with the next
			// streamIteration call.
			if cfg.UserMessages != nil {
				select {
				case msg := <-cfg.UserMessages:
					if msg.Content != "" {
						prep := PreparedUser{Content: msg.Content}
						if cfg.PrepareUserMessage != nil {
							prep = cfg.PrepareUserMessage(msg)
						}
						appendHistory(cfg, state.history, adapter.Message{
							Role:      adapter.RoleUser,
							Content:   prep.Content,
							Images:    prep.Images,
							Timestamp: &msg.Timestamp,
						})
						_ = send(ctx, events, UserMessageAppended{Content: msg.Content, Notices: prep.Notices})
					}
				default:
				}
			}

			continue
		}

		if shouldContinueIncomplete(final) {
			if state.iteration == effectiveCap {
				break
			}
			if err := send(ctx, events, IterationContinue{
				Number: state.iteration,
				Reason: continueReasonTruncatedOutput,
			}); err != nil {
				return err
			}
			appendHistory(cfg, state.history, adapter.Message{
				Role:    adapter.RoleUser,
				Content: "Continue exactly where you left off. No recap. No apology.",
			})
			continue
		}

		return send(ctx, events, TurnDone{})
	}
	if err := send(ctx, events, IterCap{Max: effectiveCap}); err != nil {
		return err
	}
	return nil
}

// iterationRequest pins the model-facing prompt and tools before compaction
// can yield to the frontend. Tool execution still uses live permissions.
type iterationRequest struct {
	system, addenda []adapter.Message
	tools           []adapter.Tool
}

func snapshotIterationRequest(cfg *LoopConfig, history *[]adapter.Message) iterationRequest {
	var req iterationRequest
	var planActive bool
	var planPath string
	func() {
		if cfg.LockRequestState != nil {
			defer cfg.LockRequestState()()
		}
		if cfg.RefreshModel != nil {
			cfg.RefreshModel(cfg)
		}
		withHistoryLock(*cfg, func() {
			req.system = append(req.system, (*history)[:leadingSystemCount(*history)]...)
		})
		planActive = cfg.PlanMode.IsActive()
		if planActive {
			planPath = cfg.PlanMode.PlanFile
		}
		loopActive := cfg.LoopControl.IsActive()
		req.tools = cfg.Registry.AsAdapterToolsFiltered(iterationToolFilter(planActive, loopActive))
		if loopActive {
			req.addenda = append(req.addenda, adapter.Message{
				Role:    adapter.RoleSystem,
				Content: fmt.Sprintf(LoopIterationAddendum, cfg.LoopControl.Context()),
			})
		}
	}()
	if planActive {
		req.addenda = append(req.addenda, adapter.Message{
			Role:    adapter.RoleSystem,
			Content: fmt.Sprintf(PlanModeAddendum, planPath, readPlanFileForAddendum(planPath)),
		})
	}
	return req
}

func (r iterationRequest) messages(history []adapter.Message) []adapter.Message {
	// Use the compacted conversation, but never substitute a different
	// role's prompt into this round or its overflow retry.
	tail := history[leadingSystemCount(history):]
	base := append(make([]adapter.Message, 0, len(r.system)+len(tail)), r.system...)
	return insertAfterLeadingSystem(append(base, tail...), r.addenda)
}

func leadingSystemCount(history []adapter.Message) int {
	i := 0
	for i < len(history) && history[i].Role == adapter.RoleSystem {
		i++
	}
	return i
}

func streamIteration(
	ctx context.Context,
	cfg LoopConfig,
	msgs []adapter.Message,
	tools []adapter.Tool,
	events chan<- Event,
) (*adapter.Message, error) {
	// Defensive normalization: never send two assistant turns in a row
	// (Gemini rejects it; Claude 4.6+ treats it as prefill). No-op for an
	// already-alternating history — see mergeAdjacentAssistant.
	msgs = mergeAdjacentAssistant(msgs)
	msgs = repairOrphanedToolCalls(msgs)
	start := time.Now()

	// Stall watchdog: a server (or proxy) that keeps the connection open but
	// stops sending would otherwise hang the turn until the user cancels. The
	// stream gets its own cancelable ctx; the timer is re-armed on every event
	// and cancels only that child ctx, so the parent ctx still distinguishes a
	// user cancel (parent done) from a stall (only the child done).
	idle := resolveStreamIdleTimeout(cfg.StreamIdleTimeout)
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	var stalled atomic.Bool
	stallCh := make(chan struct{}) // closed by the watchdog; never closed when the watchdog is disabled
	var idleTimer *time.Timer
	if idle > 0 {
		idleTimer = time.AfterFunc(idle, func() {
			if stalled.CompareAndSwap(false, true) {
				close(stallCh)
			}
			cancelStream()
		})
		defer idleTimer.Stop()
	}
	// stallErr maps a stream failure to *StreamStalledError when the watchdog
	// (not the user) ended it; otherwise it returns err unchanged.
	stallErr := func(err error) error {
		if stalled.Load() && ctx.Err() == nil {
			return &StreamStalledError{Idle: idle}
		}
		return err
	}
	stream := cfg.Adapter.ChatStream(streamCtx, msgs, tools)

	// firstTokenAt is the wall-clock moment the first visible content or
	// reasoning token arrived — time-to-first-token. Left zero (and
	// TTFTMs left nil on final, below) for a message with no visible
	// streamed token at all — a pure tool-call turn where the provider
	// went straight to EventDone, which reads as "not applicable" rather
	// than a fabricated zero.
	var firstTokenAt time.Time
	// fallbackCount/fallbackReason track adapter.MultiStreamer falling
	// through to a different candidate before this call succeeded — see
	// EventFallback below. Zero/empty in the overwhelmingly common
	// single-provider case.
	var fallbackCount int
	var fallbackReason string

	// Accumulate streamed content tokens into a buffer alongside the
	// normal send. If ctx is cancelled mid-stream (user hit Enter / Esc
	// to interrupt), Turn needs to append a partial assistant message to
	// history so the next turn's request body doesn't reference an
	// orphan tool_use (or, in the simpler case, so the user's
	// interruption preserves what they already saw on screen). Reasoning
	// tokens are NOT accumulated: providers don't echo them back in
	// history, and partial reasoning would just bloat the user message
	// trail without changing what the model sees next turn. Any
	// in-flight tool_use the adapter was mid-building is intentionally
	// dropped — an assistant message with content and no tool_calls is
	// valid for every provider, and the alternative (smuggling out
	// half-parsed JSON args) is fragile.
	var final *adapter.Message
	var contentBuf strings.Builder
recv:
	for {
		var ev adapter.StreamEvent
		select {
		case e, ok := <-stream:
			if !ok {
				break recv
			}
			ev = e
		case <-stallCh:
			// Don't wait for the adapter to notice the cancel: one that ignores
			// ctx while blocked in a read would otherwise hang the loop here.
			return partialAssistantMessage(&contentBuf), stallErr(ctx.Err())
		}
		if idleTimer != nil {
			idleTimer.Reset(idle)
		}
		switch ev.Kind {
		case adapter.EventReasoning:
			if firstTokenAt.IsZero() {
				firstTokenAt = time.Now()
			}
			if err := send(ctx, events, ReasoningToken{Text: ev.Token}); err != nil {
				return partialAssistantMessage(&contentBuf), err
			}
		case adapter.EventTokenDelta:
			if firstTokenAt.IsZero() {
				firstTokenAt = time.Now()
			}
			contentBuf.WriteString(ev.Token)
			if err := send(ctx, events, ContentToken{Text: ev.Token}); err != nil {
				return partialAssistantMessage(&contentBuf), err
			}
		case adapter.EventStreamProgress:
			if err := send(ctx, events, StreamProgress{}); err != nil {
				return partialAssistantMessage(&contentBuf), err
			}
		case adapter.EventProviderTool:
			if err := send(ctx, events, ProviderToolCall{
				ToolName: ev.ProviderToolName,
				Phase:    ev.ProviderToolPhase,
				Detail:   ev.ProviderToolDetail,
			}); err != nil {
				return partialAssistantMessage(&contentBuf), err
			}
		case adapter.EventFallback:
			fallbackCount++
			fallbackReason = ev.FallbackReason
			if err := send(ctx, events, Fallback{
				From:   ev.FallbackFrom,
				To:     ev.FallbackTo,
				Reason: ev.FallbackReason,
				Policy: ev.FallbackPolicy,
			}); err != nil {
				return partialAssistantMessage(&contentBuf), err
			}
		case adapter.EventDone:
			final = ev.Final
		case adapter.EventErr:
			return partialAssistantMessage(&contentBuf), stallErr(ev.Err)
		}
	}
	if final == nil {
		if err := stallErr(nil); err != nil {
			return partialAssistantMessage(&contentBuf), err
		}
		// Stream channel closed without EventDone. If ctx was cancelled
		// the adapter is allowed to bail without emitting Done — treat
		// it as an interrupt and surface whatever we buffered. Otherwise
		// it's an adapter bug; return the existing error so it's loud.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return partialAssistantMessage(&contentBuf), ctxErr
		}
		return nil, errors.New("agent: stream ended without a final message")
	}
	latency := time.Since(start).Milliseconds()
	final.LatencyMS = &latency
	if !firstTokenAt.IsZero() {
		ttft := firstTokenAt.Sub(start).Milliseconds()
		final.TTFTMs = &ttft
	}
	final.FallbackCount = fallbackCount
	if fallbackCount > 0 {
		final.FallbackReason = fallbackReason
	}
	wallTime := time.Since(start).Milliseconds()
	final.WallTimeMS = &wallTime
	return final, nil
}

// insertAfterLeadingSystem adds request-only messages without mutating history.
func insertAfterLeadingSystem(history, extra []adapter.Message) []adapter.Message {
	if len(extra) == 0 {
		return history
	}
	i := leadingSystemCount(history)
	out := make([]adapter.Message, 0, len(history)+len(extra))
	out = append(out, history[:i]...)
	out = append(out, extra...)
	return append(out, history[i:]...)
}

// partialAssistantMessage returns nil when no content has been buffered
// (the cancel landed before the first token), so Turn can distinguish
// "nothing to preserve" from "preserve this partial reply."
func partialAssistantMessage(buf *strings.Builder) *adapter.Message {
	if buf == nil || buf.Len() == 0 {
		return nil
	}
	return &adapter.Message{
		Role:    adapter.RoleAssistant,
		Content: buf.String(),
	}
}

func executeToolCalls(
	ctx context.Context,
	cfg LoopConfig,
	calls []adapter.ToolCall,
	history *[]adapter.Message,
	events chan<- Event,
	decisions <-chan Decision,
	toolFailures map[string]int,
	duplicateReads *duplicateReadTracker,
) (autoApproved bool, turnErr error) {
	for len(calls) > 0 {
		if batch := parallelBatchSize(cfg, calls); batch > 1 {
			results, err := executeToolCallsParallel(ctx, cfg, calls[:batch], events, decisions)
			if err != nil {
				// Preserve completed results and pair unstarted calls with a
				// synthetic marker on ANY abort — cancellation or a genuine
				// error alike. A non-cancel error must repair history just as
				// surely as a cancel does: an unpaired tool_use here isn't
				// just cosmetically wrong, it will 400 the next request
				// against a strict backend (see interruptedToolResult).
				appendToolResultsWithInterrupts(cfg, history, calls[:batch], results)
				appendSyntheticInterrupts(cfg, history, calls[batch:])
				return false, err
			}
			appendToolResults(cfg, history, calls[:batch], results, toolFailures, duplicateReads)
			calls = calls[batch:]
			continue
		}
		tc := calls[0]
		start := time.Now()
		result, images, denied, approvalSource, err := executeToolCall(ctx, cfg, tc, events, decisions)
		if tc.Name == "exit_plan_mode" {
			if plan := cfg.PlanMode.takeApprovedPlan(); plan != nil && err == nil && !denied && approvalSource == "user" && !strings.HasPrefix(result, "error:") {
				autoApproved = autoApproved || plan.auto
				// Keep the approved snapshot in the paired tool result so
				// it accompanies history when the implementer takes over.
				body := plan.body
				if len(body) > planAddendumMaxBytes {
					body = strings.ToValidUTF8(body[:planAddendumMaxBytes], "") + "\n[Plan preview truncated; consult the plan file for the rest.]"
				}
				result += fmt.Sprintf("\n\nApproved plan file: %s\n\n%s", plan.path, body)
			}
		}
		if err != nil {
			// Same reasoning as the parallel branch above: repair on any
			// abort, not just a cancellation.
			appendSyntheticInterrupts(cfg, history, calls)
			return false, err
		}
		result = applyRepeatedToolFailureGuard(tc.Name, result, toolFailures)
		result = applyRepeatedReadCallGuard(tc.Name, tc.ArgsJSON, result, denied, duplicateReads)
		status := "ok"
		if denied || strings.HasPrefix(strings.TrimSpace(result), "error:") {
			status = "error"
		}
		latency := time.Since(start).Milliseconds()
		annotateToolCall(cfg, history, tc.ID, status, latency)
		appendHistory(cfg, history, adapter.Message{
			Role:           adapter.RoleTool,
			Content:        result,
			Images:         images,
			ToolCallID:     tc.ID,
			ApprovalSource: approvalSource,
		})
		if denied {
			// Inform the model; it can choose to ask differently or give up.
		}
		calls = calls[1:]
	}
	return autoApproved, nil
}

func annotateToolCall(cfg LoopConfig, history *[]adapter.Message, callID, status string, latencyMS int64) {
	if callID == "" || history == nil {
		return
	}
	withHistoryLock(cfg, func() {
		annotateToolCallLocked(history, callID, status, latencyMS)
	})
}

// annotateToolCallLocked is the lock-free core of annotateToolCall, for
// callers that already hold cfg.HistoryLock (e.g. appendToolResults, which
// annotates every call in a batch inside a single withHistoryLock closure).
// cfg.HistoryLock.Lock is not reentrant, so calling annotateToolCall (which
// locks again) from inside an already-locked closure deadlocks the turn
// permanently — the goroutine blocks on its own held lock with nothing left
// to release it.
func annotateToolCallLocked(history *[]adapter.Message, callID, status string, latencyMS int64) {
	for i := len(*history) - 1; i >= 0; i-- {
		if (*history)[i].Role != adapter.RoleAssistant {
			continue
		}
		for j := range (*history)[i].ToolCalls {
			if (*history)[i].ToolCalls[j].ID == callID {
				(*history)[i].ToolCalls[j].Status = status
				(*history)[i].ToolCalls[j].LatencyMS = &latencyMS
				return
			}
		}
	}
}

// "interrupted by user" tool_result. Idempotent against already-
// resolved calls is NOT a goal — callers must only pass calls that have
// not yet had a real result appended (the serial path's
// `calls = calls[1:]` shrinks the slice after each real append, and the
// parallel path passes `calls[batch:]` for batches that never started).
func appendSyntheticInterrupts(cfg LoopConfig, history *[]adapter.Message, calls []adapter.ToolCall) {
	withHistoryLock(cfg, func() {
		for _, tc := range calls {
			*history = append(*history, stampNow(adapter.Message{
				Role:       adapter.RoleTool,
				Content:    interruptedToolResult,
				ToolCallID: tc.ID,
			}))
		}
	})
}

// appendToolResultsWithInterrupts is the cancel-aware companion to
// appendToolResults. Workers that completed cleanly (nil err) keep
// their real result; workers that errored or returned empty content
// get the synthetic interrupt marker. The "empty content" check is the
// defensive arm — a worker may have been cancelled inside Execute
// before it produced any output but after recording err. Pairs every
// tool_call with exactly one tool_result so the assistant message
// invariant holds.
func appendToolResultsWithInterrupts(cfg LoopConfig, history *[]adapter.Message, calls []adapter.ToolCall, results []toolExecResult) {
	withHistoryLock(cfg, func() {
		for i, tc := range calls {
			content := results[i].content
			approvalSource := results[i].approvalSource
			if results[i].err != nil || content == "" {
				content = interruptedToolResult
				approvalSource = ""
			}
			*history = append(*history, stampNow(adapter.Message{
				Role:           adapter.RoleTool,
				Content:        content,
				ToolCallID:     tc.ID,
				ApprovalSource: approvalSource,
			}))
		}
	})
}

func parallelBatchSize(cfg LoopConfig, calls []adapter.ToolCall) int {
	n := 0
	for _, tc := range calls {
		tool, ok := cfg.Registry.Get(tc.Name)
		if !ok {
			break
		}
		argsJSON := coerceArgsToSchema(tc.ArgsJSON, tool.Schema())
		if tool.RequiresApproval(argsJSON) || !toolParallelSafe(tool, argsJSON) {
			break
		}
		// In plan mode, blocked calls must hit the serial path so the
		// gate can short-circuit before tool.Execute. Bundling them in
		// a parallel batch would skip the gate entirely (the parallel
		// branch goes straight to Execute via the read-only fast
		// path).
		if cfg.PlanMode.IsActive() {
			if _, blocked := PlanModeGate(tool, argsJSON, cfg.PlanMode.PlanFile); blocked {
				break
			}
		}
		n++
	}
	return n
}

func executeToolCallsParallel(
	ctx context.Context,
	cfg LoopConfig,
	calls []adapter.ToolCall,
	events chan<- Event,
	decisions <-chan Decision,
) ([]toolExecResult, error) {
	results := make([]toolExecResult, len(calls))
	var wg sync.WaitGroup
	errCh := make(chan error, len(calls))
	// One shared lock per batch guards the single decisions channel and
	// the single TUI modal: any worker that needs to prompt the user (a
	// permission Ask, a path-trust elevation, a forwarded subagent
	// approval) acquires it for the duration of that round-trip so two
	// workers can't interleave on the channel. Workers that never prompt
	// run fully in parallel — they never touch the gate.
	gateCtx := WithApprovalGate(ctx, new(syncutil.Mutex))
	for i, tc := range calls {
		wg.Add(1)
		go func(i int, tc adapter.ToolCall) {
			defer wg.Done()
			start := time.Now()
			result, images, denied, approvalSource, err := executeToolCall(gateCtx, cfg, tc, events, decisions)
			results[i] = toolExecResult{content: result, images: images, denied: denied, approvalSource: approvalSource, err: err, latencyMS: time.Since(start).Milliseconds()}
			if err != nil {
				errCh <- err
			}
		}(i, tc)
	}
	wg.Wait()
	// Always return the populated results slice — even on error — so a
	// cancel caller can pair partial successes with their tool_use IDs
	// and synthesize a marker only for the workers that actually
	// errored. Returning (nil, err) would force a synthetic result for
	// every parallel call, including ones that finished cleanly before
	// the cancel landed.
	//
	// Drain every error rather than just the first: a batch can fail in
	// more than one way (e.g. a real tool error alongside a context
	// cancellation), and dropping the rest hides diagnostics.
	close(errCh)
	var errs []error
	for err := range errCh {
		errs = append(errs, err)
	}
	return results, errors.Join(errs...)
}

func appendToolResults(cfg LoopConfig, history *[]adapter.Message, calls []adapter.ToolCall, results []toolExecResult, toolFailures map[string]int, duplicateReads *duplicateReadTracker) {
	withHistoryLock(cfg, func() {
		for i, tc := range calls {
			content := applyRepeatedToolFailureGuard(tc.Name, results[i].content, toolFailures)
			content = applyRepeatedReadCallGuard(tc.Name, tc.ArgsJSON, content, results[i].denied, duplicateReads)
			status := "ok"
			if results[i].denied || strings.HasPrefix(strings.TrimSpace(content), "error:") {
				status = "error"
			}
			annotateToolCallLocked(history, tc.ID, status, results[i].latencyMS)
			*history = append(*history, stampNow(adapter.Message{
				Role:           adapter.RoleTool,
				Content:        content,
				Images:         results[i].images,
				ToolCallID:     tc.ID,
				ApprovalSource: results[i].approvalSource,
			}))
		}
	})
}

func shouldContinueIncomplete(final *adapter.Message) bool {
	if final == nil || len(final.ToolCalls) > 0 || final.Content == "" {
		return false
	}
	switch final.StopReason {
	case "length", "max_output_tokens", "incomplete":
		return true
	default:
		return false
	}
}

// executeToolCall handles one tool invocation. Layered approval flow:
//
//  1. Permissions evaluation (Deny > Ask > Allow) — explicit user
//     rules from the system policy and project permission files. Deny wins
//     even under BypassPermissions; Allow skips the prompt; Ask forces a
//     prompt even if the tool would normally auto-execute.
//  2. BypassPermissions — auto-approve everything else (announced
//     in scrollback so audits stay honest).
//  3. Tool's own RequiresApproval — the pre-existing policy
//     (read-only auto-execute, mutators prompt).
//
// Returns (result, denied, fatalErr). A user-denied call is not a
// fatal error — "denied by user" is reported back to the model so it
// can recover.
// executeToolCall wraps executeToolCallImpl with panic recovery so a bug
// in any tool (or in the approval/permission plumbing around it) degrades
// to a recoverable error result the model can react to, instead of an
// uncaught panic that crashes the whole process — taking every concurrent
// tool call and subagent down with it. This is the single chokepoint for
// every tool invocation: both the serial and parallel paths, on the main
// agent and on every subagent, route through here.
func executeToolCall(
	ctx context.Context,
	cfg LoopConfig,
	tc adapter.ToolCall,
	events chan<- Event,
	decisions <-chan Decision,
) (out string, images []adapter.ImageBlock, denied bool, approvalSource string, err error) {
	if strings.TrimSpace(tc.ID) == "" {
		tc.ID = toolCallID(tc)
	}
	defer func() {
		if r := recover(); r != nil {
			// Mirror the normal tool-error path (see below): surface the
			// failure as the tool_result content with a nil error so the
			// loop continues, and emit the ToolResult event so the TUI
			// closes out the tool card instead of leaving it "running".
			msg := "error: " + panicToError("tool "+tc.Name, r).Error()
			_ = send(ctx, events, ToolResult{ToolCallID: toolCallID(tc), ToolName: tc.Name, Output: msg, Errored: true})
			out, images, denied, approvalSource, err = msg, nil, false, "", nil
		}
	}()
	return executeToolCallImpl(ctx, cfg, tc, events, decisions)
}

var generatedToolCallSequence atomic.Uint64

func toolCallID(tc adapter.ToolCall) string {
	if strings.TrimSpace(tc.ID) != "" {
		return tc.ID
	}
	return fmt.Sprintf("generated-%d-%s", generatedToolCallSequence.Add(1), tc.Name)
}

// this call got permission to run — one of the ApprovalAuto Source
// strings already sent to the events channel ("yolo-mode", "auto-mode",
// "auto-mode-safe-bash", "plan-mode-allow", "plan-mode-block",
// "permissions", "deny-rule", or a background-policy note) for every
// auto-approved or auto-blocked path, or "user" for any outcome that
// actually went through promptForApproval (approved or denied alike —
// deniedResultForMultimodal's own denied bool already distinguishes
// those two, and promptForApproval's finer Decision value — AllowOnce
// vs AllowAlways vs SaveForLater vs DenyAlways — isn't threaded out
// today, so "user" is deliberately coarse rather than guessed at).
// Empty for an error/abort path where no real approval decision was
// ever reached (unknown tool, a channel send failing on a cancelled
// ctx), so the log can tell "nothing decided" from "decided".
func executeToolCallImpl(
	ctx context.Context,
	cfg LoopConfig,
	tc adapter.ToolCall,
	events chan<- Event,
	decisions <-chan Decision,
) (string, []adapter.ImageBlock, bool, string, error) {
	tool, ok := cfg.Registry.Get(tc.Name)
	if !ok {
		return fmt.Sprintf("error: unknown tool %q", tc.Name), nil, false, "", nil
	}
	argsJSON := coerceArgsToSchema(tc.ArgsJSON, tool.Schema())
	normalizedTC := tc
	normalizedTC.ArgsJSON = argsJSON
	preview := tool.PreviewCall(argsJSON)
	var approvalSource string

	// Plan-mode gate runs BEFORE permissions evaluation: explicit deny rules
	// still beat the gate (the model never gets to call a denied tool, plan mode
	// or not), but the gate beats the tool's own RequiresApproval policy.
	if cfg.PlanMode.IsActive() {
		if msg, blocked := PlanModeGate(tool, argsJSON, cfg.PlanMode.PlanFile); blocked {
			_ = send(ctx, events, ApprovalAuto{
				ToolName: tool.Name(), Preview: preview, Source: "plan-mode-block",
			})
			return msg, nil, true, "plan-mode-block", nil
		}
	}

	verdict := permissions.Default
	var verdictRule permissions.Rule
	if cfg.Permissions != nil {
		verdict, verdictRule = cfg.Permissions.EvaluateWithRuleAt(cfg.Cwd.Get(), tool.Name(), argsJSON)
	}

	// Permission Deny always wins, even over plan-mode auto-allow. A user who
	// explicitly denies this tool wants no execution and the normal deny audit
	// event, regardless of malformed arguments.
	if verdict == permissions.Deny {
		_ = send(ctx, events, ApprovalAuto{
			ToolName: tool.Name(), Preview: preview, Source: "deny-rule", RuleSource: verdictRule.Source,
		})
		return "denied by permissions.json deny rule", nil, true, "deny-rule", nil
	}

	// A call whose arguments can never succeed is bounced before any approval
	// prompt: the user should not be asked to approve it, and the model
	// recovers a full approval round trip sooner.
	if pv, ok := tool.(ArgsPrevalidator); ok {
		if perr := pv.PrevalidateArgs(argsJSON); perr != nil {
			msg := "error: " + perr.Error()
			_ = send(ctx, events, ToolStart{ToolCallID: toolCallID(tc), ToolName: tool.Name(), Preview: preview, ArgsJSON: argsJSON})
			_ = send(ctx, events, ToolResult{ToolCallID: toolCallID(tc), ToolName: tool.Name(), Output: msg, Errored: true})
			return msg, nil, false, "", nil
		}
	}

	// Background policy runs before the mode chain so unattended children cannot
	// inherit broad parent auto/yolo approvals. handled=false means the policy has
	// no opinion (typically a read-only tool) and the normal chain below applies.
	if cfg.BackgroundApprovalPolicy != nil {
		if decision, note, handled := cfg.BackgroundApprovalPolicy(tool, argsJSON); handled {
			if decision == Deny {
				_ = send(ctx, events, ApprovalAuto{ToolName: tool.Name(), Preview: preview, Source: note})
				return note, nil, true, note, nil
			}
			if decision == AllowOnce || decision == AllowAlways {
				if err := send(ctx, events, ApprovalAuto{ToolName: tool.Name(), Preview: preview, Source: note}); err != nil {
					return "", nil, false, "", err
				}
				approvalSource = note
				goto approved
			}
			return fmt.Sprintf("invalid background approval decision for %s", tool.Name()), nil, true, "", nil
		}
	}

	// An explicit Ask rule is the user's standing "always confirm this"
	// policy, on the same footing as Deny above — not a suggestion the
	// active mode gets to override. Checked here, ahead of the
	// yolo/plan-mode/auto-mode branches below, so e.g.
	// Ask(["Read(**/.env*)"]) still prompts under --yolo or /auto instead
	// of being silently swallowed by whichever overlay happens to be on.
	// Plan-boundary tools are unaffected (enter/exit_plan_mode have no
	// permission target, so verdict is always Default for them); background
	// workers are unaffected too (already routed above by
	// BackgroundApprovalPolicy, before this check runs).
	if verdict == permissions.Ask {
		if denied, savedForLater, err := promptForApproval(ctx, cfg, tool, normalizedTC, preview, events, decisions); err != nil || denied || savedForLater {
			content, images, d, rerr := deniedResultForMultimodal(tool.Name(), denied, savedForLater, err)
			src := "user"
			if rerr != nil {
				src = ""
			}
			return content, images, d, src, rerr
		}
		approvalSource = "user"
		goto approved
	}

	// Mode-priority approval chain. Order matters:
	//   0. Plan-mode boundary tools: always prompt (the approval is
	//      the TUI's mode-flip handshake — see isPlanBoundaryTool).
	//   1. Yolo: auto-allow every other tool (no safety floor).
	//   2. Plan-mode auto-allow for the plan file.
	//   3. Auto-mode auto-allow for non-floor tools.
	//   4. Default: permissions verdict (Allow only — Ask is handled
	//      above) → tool's own RequiresApproval.
	// ask_user_question is carved out of cases 1 and 3 (yolo/auto-mode)
	// so it falls through to the no-op default path uniformly across
	// every mode: its RequiresApproval is always false, so nothing
	// there blocks Execute — the carve-out only avoids logging a
	// misleading "[yolo-mode]"/"[auto-mode] auto-approved" line for a
	// call that was never actually gated on approval.
	switch {
	case isPlanBoundaryTool(tool.Name()):
		// Without this case, yolo / auto / bypass / a permissions
		// Allow rule would ApprovalAuto an enter/exit_plan_mode call:
		// Execute would report "mode changed" while the TUI never
		// flipped the shared state — the model then plans with no
		// read-only gate behind it, or "implements" while every write
		// is still being blocked. The card is also where the user
		// picks HOW to proceed ([A]uto vs [M]anual on exit), which no
		// auto-approval source can answer.
		if denied, savedForLater, err := promptForApproval(ctx, cfg, tool, normalizedTC, preview, events, decisions); err != nil || denied || savedForLater {
			content, images, d, rerr := deniedResultForMultimodal(tool.Name(), denied, savedForLater, err)
			src := "user"
			if rerr != nil {
				src = ""
			}
			return content, images, d, src, rerr
		}
		approvalSource = "user"
	case cfg.YoloMode.IsActive() && tool.Name() != AskUserQuestionToolName:
		if err := send(ctx, events, ApprovalAuto{
			ToolName: tool.Name(), Preview: preview, Source: "yolo-mode",
		}); err != nil {
			return "", nil, false, "", err
		}
		approvalSource = "yolo-mode"
	case cfg.PlanMode.IsActive() && IsPlanFileWrite(tool.Name(), argsJSON, cfg.PlanMode.PlanFile):
		if err := send(ctx, events, ApprovalAuto{
			ToolName: tool.Name(), Preview: preview, Source: "plan-mode-allow",
		}); err != nil {
			return "", nil, false, "", err
		}
		approvalSource = "plan-mode-allow"
	case cfg.AutoMode.IsActive() && tool.Name() == "run_bash" && IsAutoModeSafeBash(argsJSON, cfg.Cwd):
		if err := send(ctx, events, ApprovalAuto{
			ToolName: tool.Name(), Preview: preview, Source: "auto-mode-safe-bash",
		}); err != nil {
			return "", nil, false, "", err
		}
		approvalSource = "auto-mode-safe-bash"
	case cfg.AutoMode.IsActive() && tool.Name() != AskUserQuestionToolName && !IsAutoModeSafetyFloorCall(tool.Name(), argsJSON):
		if err := send(ctx, events, ApprovalAuto{
			ToolName: tool.Name(), Preview: preview, Source: "auto-mode",
		}); err != nil {
			return "", nil, false, "", err
		}
		approvalSource = "auto-mode"
	default:
		effectiveVerdict := verdict
		if effectiveVerdict == permissions.Allow && globAllowCannotCoverDestructiveMCP(tool, verdictRule) {
			// A wildcard allow rule (e.g. MCP(github/*)) must never
			// silently cover a tool the server marked destructive —
			// only an exact MCP(server/tool) rule can. Falling through
			// to the default case routes it through the tool's own
			// RequiresApproval, which always prompts for Destructive.
			effectiveVerdict = permissions.Default
		}
		switch effectiveVerdict {
		case permissions.Allow:
			if err := send(ctx, events, ApprovalAuto{
				ToolName: tool.Name(), Preview: preview, Source: "permissions", RuleSource: verdictRule.Source,
			}); err != nil {
				return "", nil, false, "", err
			}
			approvalSource = "permissions"
		default:
			// permissions.Ask can't reach here — handled unconditionally
			// above, before this switch, so an explicit Ask rule survives
			// yolo/auto/plan overlays instead of being shadowed by them.
			if tool.RequiresApproval(argsJSON) {
				// No boundary-tool carve-out needed here: case 0 of the
				// mode-priority switch catches enter/exit_plan_mode
				// before bypass is ever consulted.
				if cfg.BypassPermissions {
					if err := send(ctx, events, ApprovalAuto{
						ToolName: tool.Name(), Preview: preview, Source: "yolo-mode",
					}); err != nil {
						return "", nil, false, "", err
					}
					approvalSource = "yolo-mode"
				} else {
					if denied, savedForLater, err := promptForApproval(ctx, cfg, tool, normalizedTC, preview, events, decisions); err != nil || denied || savedForLater {
						content, images, d, rerr := deniedResultForMultimodal(tool.Name(), denied, savedForLater, err)
						src := "user"
						if rerr != nil {
							src = ""
						}
						return content, images, d, src, rerr
					}
					approvalSource = "user"
				}
			}
		}
	}

approved:
	callID := toolCallID(tc)
	if err := send(ctx, events, ToolStart{ToolCallID: callID, ToolName: tool.Name(), Preview: preview, ArgsJSON: argsJSON}); err != nil {
		return "", nil, false, "", err
	}
	var cwdRecovery CwdRecovery
	if cfg.Cwd != nil {
		var recoverErr error
		cwdRecovery, recoverErr = cfg.Cwd.Recover()
		if recoverErr != nil {
			msg := "error: cwd unavailable: " + recoverErr.Error()
			_ = send(ctx, events, ToolResult{ToolCallID: callID, ToolName: tool.Name(), Output: msg, Errored: true})
			return msg, nil, false, "cwd-recovery", nil
		}
		if cwdRecovery.Recovered && !IsReadOnlyTool(tc.Name) {
			msg := fmt.Sprintf("error: session cwd %q no longer exists; recovered to %q, but %s was not executed. Reconfirm the intended working directory before retrying", cwdRecovery.Requested, cwdRecovery.Actual, tc.Name)
			_ = send(ctx, events, ToolResult{ToolCallID: callID, ToolName: tool.Name(), Output: msg, Errored: true})
			_ = send(ctx, events, CwdChanged{NewCwd: cwdRecovery.Actual, Previous: cwdRecovery.Requested, Recovered: true, Reason: "directory_deleted"})
			return msg, nil, false, "cwd-recovery", nil
		}
	}
	// Attach the parent's events + decisions channels so tools that
	// need to participate in the parent's approval flow (today:
	// AgentTool, which forwards a foreground subagent's child
	// ApprovalNeeded events to the parent's modal and routes the
	// user's answer back) can do so without changing the Tool
	// interface signature. While this tool's Execute is running the
	// parent loop is blocked on its return, so neither channel has a
	// competing reader/writer.
	toolCtx := WithParentDecisions(WithParentEvents(ctx, events), decisions)
	// cwd stability: enter_worktree/exit_worktree mutate the session's
	// shared *CwdRef, which every mutating tool resolves its relative path
	// against — once below (mutPaths, via cfg.Cwd.Get()) and again
	// independently inside its own Execute. A swap landing between those
	// two reads could make them disagree about which file is actually
	// being touched. Acquire this BEFORE the first cfg.Cwd.Get() read so
	// the whole span through Execute sees a stable cwd. Ordinary mutations
	// take the shared read side (many run concurrently, unaffected by each
	// other); enter_worktree/exit_worktree take the exclusive write side,
	// which waits for in-flight mutations and blocks new ones until the
	// swap completes. See MutationLockRegistry's doc comment for why this
	// is a separate RWMutex rather than routed through Acquire's per-path
	// claims — a shared sentinel path there would serialize every
	// mutation against every other one, not just against a cwd swap.
	isWorktreeSwap := isWorktreeSwapTool(tool.Name())
	if isWorktreeSwap {
		release, err := cfg.MutationLocks.LockCwdStability(ctx)
		if err != nil {
			return "", nil, false, approvalSource, err
		}
		defer release()
	} else {
		release, err := cfg.MutationLocks.RLockCwdStability(ctx)
		if err != nil {
			return "", nil, false, approvalSource, err
		}
		defer release()
	}
	// Computing this parses argsJSON (each Mutator's own PathsToSnapshot),
	// so skip it entirely when neither consumer is configured — the common
	// case for oneshot runs and most tests.
	var mutPaths []string
	if cfg.Checkpoints != nil || cfg.MutationLocks != nil {
		mutPaths = ToolPathsToSnapshot(tool, cfg.Cwd.Get(), argsJSON)
	}
	// Claim every path this call will touch before checkpointing or executing,
	// so the checkpoint captures the state before this mutation and a sibling
	// cannot snapshot or mutate the same path concurrently.
	release, conflictPath, conflictOwner, acquired := cfg.MutationLocks.Acquire(tool.Name(), mutPaths)
	if !acquired {
		msg := fmt.Sprintf("error: %s is currently being edited by another tool call (%s) in this session — wait for it to finish, then re-read the file before retrying", conflictPath, conflictOwner)
		_ = send(ctx, events, ToolResult{ToolCallID: toolCallID(tc), ToolName: tool.Name(), Output: msg, Errored: true})
		return msg, nil, false, approvalSource, nil
	}
	defer release()
	// Stale-read guard: a subagent that read a file earlier must not overwrite
	// it after another agent (a sibling, or the parent) changed it since —
	// that silently discards the other agent's edit. Re-reading refreshes the
	// agent's view and clears the block.
	owner := accessOwnerOf(cfg)
	if owner != mainAccessOwner {
		if stalePath, writer, stale := cfg.MutationLocks.CheckStale(owner, mutPaths); stale {
			msg := fmt.Sprintf("error: %s was changed by %s after you last read it — re-read the file (read_file) to see the current contents, then redo your change against them", stalePath, writer)
			_ = send(ctx, events, ToolResult{ToolCallID: toolCallID(tc), ToolName: tool.Name(), Output: msg, Errored: true})
			return msg, nil, false, approvalSource, nil
		}
	}
	// Snapshot pre-images for Mutator tools before they run. Soft-fail:
	// a snapshot error must not block the user's tool call — surface it
	// as a scrollback event but let the tool proceed.
	if cfg.Checkpoints != nil {
		if sessionID, cpID := CheckpointFromContext(ctx); cpID != "" {
			for _, p := range mutPaths {
				if err := cfg.Checkpoints.SnapshotPath(sessionID, cpID, p); err != nil {
					_ = send(ctx, events, CheckpointInfo{Message: fmt.Sprintf("snapshot %s: %v", p, err)})
				}
			}
		}
	}
	// Snapshot the pre-tool cwd so we can emit CwdChanged after the
	// tool returns if it swapped (today: enter_worktree / exit_worktree
	// call cfg.Cwd.Set). The shared *CwdRef is the only authority on
	// in-session cwd state — tools that swap go through it, never
	// directly through os.Chdir without the ref.
	cwdBefore := ""
	if cfg.Cwd != nil {
		cwdBefore = cfg.Cwd.Get()
	}

	out, images, readKeys, readVersion, err := executeWithFileAccess(toolCtx, tool, argsJSON, cwdBefore, cfg.MutationLocks)
	// Inline path-trust elevation: if the write validator rejected
	// the target as outside the workspace, give the user a chance to
	// elevate (allow once / trust for session) before the model sees
	// the error. On non-Deny, the consumer has mutated the tool's
	// WriteOpts.AllowedPaths, so a retry of Execute succeeds via the
	// normal path. On Deny, fall through to the regular error path
	// — the model sees the descriptive *ErrPathOutsideWorkspace
	// message with its recovery hint. See
	// yottacode-roadmap/folder-trust.md "Prompt 2."
	if err != nil {
		if elev, ok := pathElevation(err); ok {
			d, derr := promptForPathElevation(ctx, tool.Name(), elev, argsJSON, events, decisions)
			if derr != nil {
				return "", nil, false, approvalSource, derr
			}
			if d != Deny {
				approvalSource = "user-path-elevation"
				out, images, readKeys, readVersion, err = executeWithFileAccess(toolCtx, tool, argsJSON, cwdBefore, cfg.MutationLocks)
			} else {
				approvalSource = "user-path-elevation-denied"
			}
		}
	}
	if err != nil {
		if isCancelErr(err) {
			return "", nil, false, approvalSource, err
		}

		if ctx.Err() != nil {
			return "", nil, false, approvalSource, ctx.Err()
		}
		msg := fmt.Sprintf("error: %v", err)
		kind := EditFailureKind("")
		if tool.Name() == "edit_file" || tool.Name() == "edit_anchored" || tool.Name() == "apply_hashline" || tool.Name() == "apply_diff" {
			kind = ClassifyEditFailure(tool.Name(), msg)
		}
		_ = send(ctx, events, ToolResult{ToolCallID: toolCallID(tc), ToolName: tool.Name(), Output: msg, Errored: true, FailureKind: string(kind), Retryable: kind == EditFailureStale || kind == EditFailureTargetNotFound || kind == EditFailureHashMismatch})
		return msg, nil, false, approvalSource, nil
	}
	if cfg.MutationLocks != nil {
		cfg.MutationLocks.NoteWrite(owner, mutPaths)
		cfg.MutationLocks.noteReadResult(owner, readKeys, readVersion)
	}
	resultEvent := ToolResult{ToolCallID: toolCallID(tc), ToolName: tool.Name(), Output: out, Errored: false}
	if err := send(ctx, events, resultEvent); err != nil {
		// Tool ran to completion but ctx fired before we could
		// announce its result — propagate cancel so the caller treats
		// this slot as orphaned (synthetic result). The real `out` is
		// dropped intentionally: a model that interrupted mid-tool
		// will see uniform "interrupted by user" markers across the
		// batch instead of one stale real result amid synthetic ones.
		return "", nil, false, approvalSource, err
	}
	if cfg.Cwd != nil {
		if after := cfg.Cwd.Get(); after != cwdBefore {
			_ = send(ctx, events, CwdChanged{NewCwd: after})
		}
	}
	if cwdRecovery.Recovered {
		_ = send(ctx, events, CwdChanged{NewCwd: cwdRecovery.Actual, Previous: cwdRecovery.Requested, Recovered: true, Reason: "directory_deleted"})
	}
	if pa, ok := tool.(planAware); ok {
		if store := pa.PlanStore(); store != nil {
			_ = send(ctx, events, TodoUpdate{Todos: store.Snapshot()})
		}
	}
	return out, images, false, approvalSource, nil
}

// executeWithFileAccess captures the read clock before I/O and returns only
// the canonical paths the tool actually showed to the caller.
func executeWithFileAccess(ctx context.Context, tool Tool, argsJSON, cwd string, locks *MutationLockRegistry) (out string, images []adapter.ImageBlock, readKeys []string, version uint64, err error) {
	if locks != nil {
		if batch, ok := tool.(*ReadManyFilesTool); ok {
			version = locks.readVersion()
			out, readKeys, err = batch.executeWithReadPaths(ctx, argsJSON, true)
			return
		}
		if tool.Name() == "read_file" {
			version = locks.readVersion()
			if reader, ok := tool.(*ReadFileTool); ok {
				cwd = reader.Cwd.Get()
			}
			readKeys = readToolPaths(tool.Name(), argsJSON, cwd)
			for i, path := range readKeys {
				readKeys[i] = canonicalMutationPath(path)
			}
		}
	}
	if mm, ok := tool.(MultimodalTool); ok {
		var res MultimodalResult
		res, err = mm.ExecuteMultimodal(ctx, argsJSON)
		out, images = res.Content, res.Images
	} else {
		out, err = tool.Execute(ctx, argsJSON)
	}
	// read_file formats text as numbered lines (or receipts). Raw skip
	// notices and image labels without an image are not file content.
	if err != nil || strings.HasPrefix(out, "[skipped:") ||
		(strings.HasPrefix(out, "[image:") && len(images) == 0) {
		readKeys = nil
	}
	return
}

// planAware is the optional capability marker for tools that maintain
// a PlanStore. After such a tool runs successfully the loop snapshots
// the store and emits a TodoUpdate event so consumers (TUI, oneshot)
// can render the new state. Keeping the integration behind an
// interface avoids string-matching on tool names.
type planAware interface {
	PlanStore() *PlanStore
}

// pathElevation extracts the inline path-trust elevation signal
// from a tool's error return. The write-path validator returns a
// *ErrPathOutsideWorkspace exactly in the case Prompt 2 wants to
// catch; this helper isolates the errors.AsType call so loop.go's
// runTool stays narrow.
func pathElevation(err error) (*ErrPathOutsideWorkspace, bool) {
	if sentinel, ok := errors.AsType[*ErrPathOutsideWorkspace](err); ok {
		return sentinel, true
	}

	return nil, false
}

// promptForPathElevation emits PathTrustElevationNeeded and blocks
// on the consumer's decision (the same decisions channel used by
// promptForApproval). Returns the Decision verbatim — the caller
// in runTool decides whether to retry Execute (non-Deny) or fall
// through to the structured error path (Deny).
//
// Cancellation propagates as an error. Any non-cancel send/recv
// failure also propagates so a half-completed elevation never
// leaves the loop in an inconsistent state.
func promptForPathElevation(
	ctx context.Context,
	toolName string,
	sentinel *ErrPathOutsideWorkspace,
	argsJSON string,
	events chan<- Event,
	decisions <-chan Decision,
) (Decision, error) {
	// Serialize against other concurrent workers in the same parallel
	// batch (no-op on the serial path); released when this elevation's
	// decision is in hand.
	unlock := lockApprovalGate(ctx)
	defer unlock()
	if err := send(ctx, events, PathTrustElevationNeeded{
		ToolName:     toolName,
		Path:         sentinel.Path,
		Cwd:          sentinel.Cwd,
		AllowedRoots: append([]string(nil), sentinel.AllowedRoots...),
		ArgsJSON:     argsJSON,
	}); err != nil {
		return Deny, err
	}
	select {
	case <-ctx.Done():
		return Deny, ctx.Err()
	case d, ok := <-decisions:
		if !ok {
			return Deny, errors.New("agent: decisions channel closed while waiting for path-trust response")
		}
		return d, nil
	}
}

// promptForApproval emits ApprovalNeeded and blocks on the user's
// decision. Returns (denied, savedForLater, err) — err is non-nil
// only on context cancellation; denied=true when the user picked
// No/Keep-planning; savedForLater=true when the user picked the
// plan-mode "[L] approve and implement later" option (only fires for
// exit_plan_mode; the standard modal never sends it).
func promptForApproval(
	ctx context.Context,
	cfg LoopConfig,
	tool Tool,
	tc adapter.ToolCall,
	preview string,
	events chan<- Event,
	decisions <-chan Decision,
) (bool, bool, error) {
	// Serialize this round-trip against other concurrent workers in the
	// same parallel batch (no-op on the serial path). Released as soon as
	// the user's decision is in hand — never held across tool.Execute.
	unlock := lockApprovalGate(ctx)
	defer unlock()
	if err := send(ctx, events, ApprovalNeeded{
		ToolName: tool.Name(), Preview: preview, ArgsJSON: tc.ArgsJSON,
	}); err != nil {
		return false, false, err
	}
	var d Decision
	select {
	case <-ctx.Done():
		return false, false, ctx.Err()
	case got, ok := <-decisions:
		if !ok {
			return false, false, errors.New("agent: decisions channel closed while waiting for approval response")
		}
		d = got
	}
	if d == Deny {
		return true, false, nil
	}
	if d == SaveForLater {
		return false, true, nil
	}
	if d == DenyAlways {
		// Mirror of AllowAlways, but for the deny[] list: derive a block
		// rule, persist it to permissions.local.json, and refuse this call
		// (like Deny). Offered even for dangerous/compound commands.
		if cfg.Permissions != nil {
			if rule, ok := permissions.DeriveDenyRule(tool.Name(), tc.ArgsJSON, cfg.Cwd.Get()); ok {
				if err := cfg.Permissions.AddDeny(rule); err != nil {
					_ = send(ctx, events, ApprovalAuto{
						ToolName: tool.Name(),
						Preview:  fmt.Sprintf("[warn] could not save deny rule %q: %v", rule, err),
						Source:   "permissions",
					})
				} else {
					_ = send(ctx, events, ApprovalAuto{
						ToolName: tool.Name(),
						Preview:  "saved deny rule: " + rule,
						Source:   "permissions",
					})
				}
			}
		}
		return true, false, nil
	}
	if d == AllowAlways && cfg.Permissions != nil {
		// Inject worktree-aware path normalization so [A]-always inside
		// a yottacode worktree doesn't bake the auto-generated worktree
		// name (e.g. `noble-hopping-salmon`) into the saved rule.
		// NormalizeForRule rewrites the name segment to `*` for paths
		// under ~/.yottacode/worktrees/<slug>/<name>/; pass-through
		// otherwise. The deriver applies it to both cwd and any
		// absolute descriptor, so relative-path AND absolute-path tool
		// args produce the same name-agnostic rule.
		// A chained run_bash command derives one rule per segment verb;
		// every other call derives exactly one.
		if rules, ok := permissions.DeriveAllowRules(tool.Name(), tc.ArgsJSON, cfg.Cwd.Get(), worktree.NormalizeForRule); ok {
			for _, rule := range rules {
				if err := cfg.Permissions.AddAllow(rule); err != nil {
					_ = send(ctx, events, ApprovalAuto{
						ToolName: tool.Name(),
						Preview:  fmt.Sprintf("[warn] could not save rule %q: %v", rule, err),
						Source:   "permissions",
					})
				} else {
					_ = send(ctx, events, ApprovalAuto{
						ToolName: tool.Name(),
						Preview:  "saved rule: " + rule,
						Source:   "permissions",
					})
				}
			}
		}
	}
	if d == AllowSession && cfg.Permissions != nil {
		// Same derivation as AllowAlways (including the worktree-name
		// normalization), but the grant lands in Permissions.sessionAllow
		// instead of permissions.local.json — memory-only, gone on
		// restart, immune to a `/permissions` file edit + reload.
		if rules, ok := permissions.DeriveAllowRules(tool.Name(), tc.ArgsJSON, cfg.Cwd.Get(), worktree.NormalizeForRule); ok {
			for _, rule := range rules {
				if err := cfg.Permissions.AddSessionAllow(rule); err != nil {
					_ = send(ctx, events, ApprovalAuto{
						ToolName: tool.Name(),
						Preview:  fmt.Sprintf("[warn] could not allow %q for this session: %v", rule, err),
						Source:   "permissions",
					})
				} else {
					_ = send(ctx, events, ApprovalAuto{
						ToolName: tool.Name(),
						Preview:  "allowed for this session (not saved to disk): " + rule,
						Source:   "permissions",
					})
				}
			}
		}
	}
	return false, false, nil
}

// deniedResultFor packages the "user denied this tool" outcome. The
// tool name parameter exists so exit_plan_mode can carry useful
// steering — for that tool, "denied" means the user wants the model to
// keep refining the plan, not that they've vetoed a code action.
// Returning the generic "denied by user" there would teach the model
// to give up. The savedForLater bool is plan-mode-specific: when the
// user picks "[L] approve and implement later" the model gets a firm
// "end this turn now" signal instead of refinement guidance.
func deniedResultFor(toolName string, denied, savedForLater bool, err error) (string, bool, error) {
	if err != nil {
		return "", false, err
	}
	if savedForLater {
		if toolName == "exit_plan_mode" {
			return ExitPlanModeSavedForLaterMessage, true, nil
		}
		return "user deferred this action", true, nil
	}
	if denied {
		switch toolName {
		case "exit_plan_mode":
			return ExitPlanModeRefusalMessage, true, nil
		case "enter_plan_mode":
			// "Denied" here means the user wants to stay in the
			// current mode — steer the model to continue, not retry.
			return EnterPlanModeRefusalMessage, true, nil
		}
		return "denied by user", true, nil
	}
	return "", false, nil
}

func deniedResultForMultimodal(toolName string, denied, savedForLater bool, err error) (string, []adapter.ImageBlock, bool, error) {
	s, d, e := deniedResultFor(toolName, denied, savedForLater, err)
	return s, nil, d, e
}

// send is a context-aware channel send; if ctx is canceled while we're
// blocked on a slow consumer, we abort the turn instead of hanging forever.
func send(ctx context.Context, ch chan<- Event, ev Event) error {
	select {
	case ch <- ev:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// isCancelErr reports whether err is a user-initiated context
// cancellation (or a deadline expiration, treated identically — both
// mean "the turn was cut, preserve history"). Distinguishing this from
// a real adapter / tool error lets the loop route to the interrupt
// path (synthetic tool_results + TurnInterrupted) instead of
// ErrorEvent.
func isCancelErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// countOrphanedToolResults counts how many of `calls` received a
// synthetic tool_result on the cancel path. Walks the tail of history
// matching by ToolCallID — the synthetic entries carry the same IDs as
// their parent tool_use blocks, with Content == interruptedToolResult.
// The UI uses the count to render "N tool calls cancelled" in the
// TurnInterrupted line.
func countOrphanedToolResults(history []adapter.Message, calls []adapter.ToolCall) int {
	if len(history) == 0 || len(calls) == 0 {
		return 0
	}
	// Build a set of IDs from the just-cancelled batch so we can scan
	// the history tail without an O(n*m) inner loop.
	wanted := make(map[string]struct{}, len(calls))
	for _, c := range calls {
		wanted[c.ID] = struct{}{}
	}
	orphans := 0
	// Walk back from the end — synthetic entries are the most recent
	// appends, real tool_result entries from earlier in the batch may
	// have a different content but the same ID space.
	for i := len(history) - 1; i >= 0 && len(wanted) > 0; i-- {
		m := history[i]
		if m.Role != adapter.RoleTool {
			continue
		}
		if _, ok := wanted[m.ToolCallID]; !ok {
			continue
		}
		delete(wanted, m.ToolCallID)
		if m.Content == interruptedToolResult {
			orphans++
		}
	}
	return orphans
}
