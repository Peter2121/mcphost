package ui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/mark3labs/mcphost/internal/app"
	"github.com/mark3labs/mcphost/internal/subagentstats"
)

const (
	minWidthStatusRail = 100
	statusRailWidth    = 26
	maxTodoPanelLines  = 12
)

// appState represents the current state of the parent TUI model.
type appState int

const (
	// stateInput is the default state: input is focused and the user is waiting
	// to type. The agent is not running.
	stateInput appState = iota

	// stateWorking means the agent is running. The stream component is active.
	// The input component remains visible and editable for queueing messages.
	stateWorking
)

// AppController is the interface the parent TUI model uses to interact with the
// app layer. It is satisfied by *app.App once that is created (TAS-4).
// Using an interface here keeps model.go compilable before app.App exists, and
// makes the parent model easily testable with a mock.
type AppController interface {
	// Run queues or immediately starts a new agent step with the given prompt.
	// Returns the current queue depth: 0 means the prompt started immediately
	// (or the app is closed), >0 means it was queued. The caller must update
	// UI state (e.g. queueCount) based on the return value — Run does NOT
	// send events to the program to avoid deadlocking when called from
	// within Update().
	Run(prompt string) int
	// CancelCurrentStep cancels any in-progress agent step.
	CancelCurrentStep()
	// QueueLength returns the number of prompts currently waiting in the queue.
	QueueLength() int
	// ClearQueue discards all queued prompts. The caller must update UI state
	// (e.g. queueCount) — ClearQueue does NOT send events to the program to
	// avoid deadlocking when called from within Update().
	ClearQueue()
	// ClearMessages clears the conversation history.
	ClearMessages()
}

// AppModelOptions holds configuration passed to NewAppModel.
type AppModelOptions struct {
	// CompactMode selects the compact renderer for message formatting.
	CompactMode bool

	// ModelName is the display name of the model (e.g. "claude-sonnet-4-5").
	ModelName string

	// ProviderName is the LLM provider (e.g. "anthropic", "openai").
	// Used for the startup "Model loaded" message.
	ProviderName string

	// LoadingMessage is an optional informational message from the agent
	// (e.g. GPU fallback info). Displayed at startup when non-empty.
	LoadingMessage string

	// Width is the initial terminal width in columns.
	Width int

	// Height is the initial terminal height in rows.
	Height int

	// ServerNames holds loaded MCP server names for the /servers command.
	ServerNames []string

	// ToolNames holds available tool names for the /tools command.
	ToolNames []string

	// UsageTracker provides token usage statistics for /usage and /reset-usage.
	// May be nil if usage tracking is unavailable for the current model.
	UsageTracker *UsageTracker

	// InitialPrompt, when non-empty, is submitted automatically once the TUI starts
	// (e.g. mcphost -p "..." without --quiet).
	InitialPrompt string
}

// AppModel is the root Bubble Tea model for the interactive TUI. It owns the
// state machine, routes events to child components, and manages the overall
// layout. It holds a reference to the app layer (AppController) for triggering
// agent work and queue operations.
//
// Layout (stacked, no alt screen):
//
//	┌─ stream region (variable height) ─────────────────┐
//	│                                                    │
//	├─ separator line (with optional queue count) ───────┤
//	│  queued  How do I fix the build?                   │
//	│  queued  Also check the tests                      │
//	└─ input region (fixed height from textarea) ────────┘
//
// Completed responses are emitted above the BT-managed region via tea.Println()
// before the model resets for the next interaction.
type AppModel struct {
	// state is the current state machine state.
	state appState

	// appCtrl is the app layer reference. Used to call Run(), CancelCurrentStep(), etc.
	// Accepts *app.App via the AppController interface.
	appCtrl AppController

	// input is the child input component (slash commands + autocomplete).
	// Placeholder until InputComponent is implemented in TAS-15.
	input inputComponentIface

	// stream is the child streaming display component (spinner + streaming text).
	// Placeholder until StreamComponent is implemented in TAS-16.
	stream streamComponentIface

	// renderer renders completed assistant messages for tea.Println output.
	renderer *MessageRenderer

	// compactRdr renders in compact mode.
	compactRdr *CompactRenderer

	// compactMode selects which renderer to use.
	compactMode bool

	// modelName is the LLM model name shown in rendered messages.
	modelName string

	// queuedMessages stores the text of prompts that were queued (not yet
	// submitted to the agent). They are rendered with a "queued" badge above
	// the input and move to scrollback when the agent picks them up.
	queuedMessages []string

	// canceling tracks whether the user has pressed ESC once during stateWorking.
	// A second ESC within 2 seconds will cancel the current step.
	canceling bool

	// providerName is the LLM provider for the startup message.
	providerName string

	// loadingMessage is an optional agent startup message (e.g. GPU fallback).
	loadingMessage string

	// serverNames, toolNames are used by /servers and /tools commands.
	serverNames []string
	toolNames   []string

	// usageTracker provides token usage stats for /usage and /reset-usage.
	// May be nil when usage tracking is unavailable.
	usageTracker *UsageTracker

	// width and height track the terminal dimensions.
	width  int
	height int

	// sessionStart is when the TUI session began (wall clock).
	sessionStart time.Time

	// stepInTokens / stepOutTokens accumulate per-LLM-round usage for the active user step.
	stepInTokens  int
	stepOutTokens int
	lastLLMIn     int
	lastLLMOut    int

	// todoItems is the latest todo list from todo MCP tools (sticky panel).
	todoItems []todoPanelItem

	lastSubagentUsage *subagentstats.Payload
	subagentWorking   bool

	// initialPrompt is copied from options for Init() auto-submit (empty after first use).
	initialPrompt string

	// printQueue holds scrollback lines waiting to be printed; printing is true
	// while a print command is in flight. See printLine.
	printQueue []string
	printing   bool
}

// printDoneMsg is delivered after a queued scrollback print has been handed to
// the program, so the next queued lines can be printed.
type printDoneMsg struct{}

// --------------------------------------------------------------------------
// Child component interfaces (stubs until TAS-15/16/17 implement them)
// --------------------------------------------------------------------------

// inputComponentIface is the interface the parent requires from InputComponent.
// It will be satisfied by the real InputComponent created in TAS-15.
type inputComponentIface interface {
	tea.Model
}

// streamComponentIface is the interface the parent requires from StreamComponent.
// It will be satisfied by the real StreamComponent created in TAS-16.
type streamComponentIface interface {
	tea.Model
	// Reset clears accumulated state between agent steps.
	Reset()
	// SetHeight constrains the render output to at most h lines (0 = unconstrained).
	SetHeight(h int)
	// GetRenderedContent returns the rendered assistant message from accumulated
	// streaming text, or empty string if nothing has been accumulated.
	GetRenderedContent() string
}

// --------------------------------------------------------------------------
// Constructor
// --------------------------------------------------------------------------

// NewAppModel creates a new AppModel. The appCtrl parameter must not be nil.
// opts provides display configuration; zero values are valid (uses defaults).
//
// To use with the concrete *app.App type, pass it directly — *app.App
// satisfies AppController once the app layer is implemented (TAS-4).
//
// NewAppModel constructs all child components (InputComponent, StreamComponent)
// using the provided options.
func NewAppModel(appCtrl AppController, opts AppModelOptions) *AppModel {
	width := opts.Width
	if width == 0 {
		width = 80 // sensible fallback
	}
	height := opts.Height
	if height == 0 {
		height = 24 // sensible fallback
	}

	m := &AppModel{
		state:          stateInput,
		appCtrl:        appCtrl,
		renderer:       NewMessageRenderer(width, false),
		compactRdr:     NewCompactRenderer(width, false),
		compactMode:    opts.CompactMode,
		modelName:      opts.ModelName,
		providerName:   opts.ProviderName,
		loadingMessage: opts.LoadingMessage,
		serverNames:    opts.ServerNames,
		toolNames:      opts.ToolNames,
		usageTracker:   opts.UsageTracker,
		width:          width,
		height:         height,
		sessionStart:   time.Now(),
		initialPrompt:  strings.TrimSpace(opts.InitialPrompt),
	}

	// Wire up child components now that we have the concrete implementations.
	m.input = NewInputComponent(m.mainColumnWidth(), "Enter your prompt (Type /help for commands, Ctrl+C to quit)", appCtrl)
	m.stream = NewStreamComponent(opts.CompactMode, m.mainColumnWidth(), opts.ModelName)

	m.applyLayoutWidths()

	// Propagate initial height distribution to children.
	m.distributeHeight()

	return m
}

// --------------------------------------------------------------------------
// tea.Model interface
// --------------------------------------------------------------------------

// Init implements tea.Model. Initialises child components. Startup info is
// printed to stdout before the program starts via PrintStartupInfo().
func (m *AppModel) Init() tea.Cmd {
	var cmds []tea.Cmd

	if m.input != nil {
		cmds = append(cmds, m.input.Init())
	}
	if m.stream != nil {
		cmds = append(cmds, m.stream.Init())
	}

	if m.initialPrompt != "" {
		p := m.initialPrompt
		m.initialPrompt = ""
		cmds = append(cmds, func() tea.Msg {
			return submitMsg{Text: p}
		})
	}

	return tea.Batch(cmds...)
}

// PrintStartupInfo writes startup messages (model loaded, tool count) to
// stdout. Call this before program.Run() so the messages are visible above
// the Bubble Tea managed region.
func (m *AppModel) PrintStartupInfo() {
	render := func(text string) string {
		if m.compactMode {
			return m.compactRdr.RenderSystemMessage(text, time.Now()).Content
		}
		return m.renderer.RenderSystemMessage(text, time.Now()).Content
	}

	fmt.Println()

	if m.providerName != "" && m.modelName != "" {
		fmt.Println(render(fmt.Sprintf("Model loaded: %s (%s)", m.providerName, m.modelName)))
	}

	if m.loadingMessage != "" {
		fmt.Println(render(m.loadingMessage))
	}

	fmt.Println(render(fmt.Sprintf("Loaded %d tools from MCP servers", len(m.toolNames))))
}

// Update implements tea.Model. It is the heart of the state machine: it routes
// incoming messages to children and handles state transitions.
func (m *AppModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {

	// ── Window resize ────────────────────────────────────────────────────────
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.applyLayoutWidths()
		mw := m.mainColumnWidth()
		adj := tea.WindowSizeMsg{Width: mw, Height: msg.Height}
		m.distributeHeight()
		if m.input != nil {
			_, cmd := m.input.Update(adj)
			cmds = append(cmds, cmd)
		}
		if m.stream != nil {
			_, cmd := m.stream.Update(adj)
			cmds = append(cmds, cmd)
		}

	// ── Keyboard input ───────────────────────────────────────────────────────
	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c":
			// Graceful quit: app.Close() is deferred in cmd/root.go.
			return m, tea.Quit

		case "esc":
			if m.state == stateWorking {
				if m.canceling {
					// Second ESC within the timer window — cancel the step.
					m.canceling = false
					if m.appCtrl != nil {
						m.appCtrl.CancelCurrentStep()
					}
				} else {
					// First ESC — set canceling, start 2s timer.
					m.canceling = true
					cmds = append(cmds, cancelTimerCmd())
				}
				return m, tea.Batch(cmds...)
			}
			// In other states pass ESC through to children below.
		}

		// Route key events to the focused child.
		if m.input != nil {
			updated, cmd := m.input.Update(msg)
			m.input, _ = updated.(inputComponentIface)
			cmds = append(cmds, cmd)
		}

	// ── Cancel timer expired ─────────────────────────────────────────────────
	case cancelTimerExpiredMsg:
		m.canceling = false

	// ── Ordered scrollback printing ──────────────────────────────────────────
	case printDoneMsg:
		m.printing = false
		cmds = append(cmds, m.flushPrintQueue())

	// ── Input submitted ──────────────────────────────────────────────────────
	case submitMsg:
		// Handle slash commands locally — they should never reach app.Run().
		if sc := GetCommandByName(msg.Text); sc != nil {
			if cmd := m.handleSlashCommand(sc); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return m, tea.Batch(cmds...)
		}

		// Regular prompt — forward to the app layer.
		if m.appCtrl != nil {
			// Run returns the queue depth: >0 means the prompt was queued
			// (agent is busy). We update queuedMessages directly here
			// instead of relying on an event from prog.Send(), which would
			// deadlock when called synchronously from within Update().
			if qLen := m.appCtrl.Run(msg.Text); qLen > 0 {
				// Queued: anchor the message text above the input with a
				// "queued" badge. It will be printed to scrollback when
				// the agent picks it up (on QueueUpdatedEvent).
				m.queuedMessages = append(m.queuedMessages, msg.Text)
				m.distributeHeight()
			} else {
				// Started immediately: print to scrollback now.
				cmds = append(cmds, m.printUserMessage(msg.Text))
			}
		} else {
			cmds = append(cmds, m.printUserMessage(msg.Text))
		}
		if m.state != stateWorking {
			m.state = stateWorking
		}

	// ── App layer events ─────────────────────────────────────────────────────

	case app.SpinnerEvent:
		// SpinnerEvent{Show: true} means a new agent step has started (either
		// freshly or from the queue after a previous step completed). Transition
		// to stateWorking so the TUI reflects the active state. This is
		// especially important for queued prompts: after StepCompleteEvent
		// resets state to stateInput, the next queued step fires SpinnerEvent
		// and we must go back to stateWorking.
		if msg.Show {
			m.state = stateWorking
			m.stepInTokens = 0
			m.stepOutTokens = 0
			m.lastLLMIn = 0
			m.lastLLMOut = 0
			m.lastSubagentUsage = nil
			m.subagentWorking = false
		}
		if m.stream != nil {
			_, cmd := m.stream.Update(msg)
			cmds = append(cmds, cmd)
		}

	case app.LLMStepCompleteEvent:
		in := int(msg.Usage.InputTokens)
		out := int(msg.Usage.OutputTokens)
		m.lastLLMIn, m.lastLLMOut = in, out
		m.stepInTokens += in
		m.stepOutTokens += out
		theme := GetTheme()
		line := lipgloss.NewStyle().
			Foreground(theme.Muted).
			Render(fmt.Sprintf("  LLM round · in: %d · out: %d · %s", in, out, msg.FinishReason))
		cmds = append(cmds, m.printLine(line))

	case app.EmptyResponseRetryEvent:
		theme := GetTheme()
		line := lipgloss.NewStyle().
			Foreground(theme.Warning).
			Render(fmt.Sprintf("  ! Empty answer (%d output tokens, no text, no tool call) · asking the model to continue (retry %d/%d)",
				msg.OutputTokens, msg.Attempt, msg.MaxAttempts))
		cmds = append(cmds, m.printLine(line))

	case app.StreamChunkEvent:
		if m.stream != nil {
			_, cmd := m.stream.Update(msg)
			cmds = append(cmds, cmd)
		}

	case app.ToolCallStartedEvent:
		// Flush any accumulated streaming text to scrollback first (streaming
		// always completes before tool calls fire), then print the tool call.
		cmds = append(cmds, m.flushStreamContent())
		cmds = append(cmds, m.printToolCall(msg))

	case app.ToolExecutionEvent:
		if isSubagentRunTool(msg.ToolName) {
			m.subagentWorking = msg.IsStarting
		}
		if m.stream != nil {
			_, cmd := m.stream.Update(msg)
			cmds = append(cmds, cmd)
		}

	case app.ToolResultEvent:
		if isSubagentRunTool(msg.ToolName) {
			m.subagentWorking = false
			if u := subagentUsageFromToolMeta(msg.ResultMeta); u != nil {
				m.lastSubagentUsage = u
			}
		}
		if isTodoPrefixedTool(msg.ToolName) {
			if items := parseTodoPanelItems(msg.ToolName, msg.ToolArgs, msg.Result); len(items) > 0 {
				m.todoItems = items
				m.distributeHeight()
			}
		}
		cmds = append(cmds, m.printToolResult(msg))
		// Start spinner again while waiting for the next LLM response.
		if m.stream != nil {
			_, cmd := m.stream.Update(app.SpinnerEvent{Show: true})
			cmds = append(cmds, cmd)
		}

	case app.ToolCallContentEvent:
		// In streaming mode this text was already delivered via StreamChunkEvents
		// and will be flushed before the next tool call. Ignore to avoid
		// double-printing.

	case app.ResponseCompleteEvent:
		// Non-streaming mode: this carries the full response text (StreamChunkEvents
		// never fire). Print it immediately.
		if msg.Content != "" {
			cmds = append(cmds, m.printAssistantMessage(msg.Content))
		}
		if m.stream != nil {
			m.stream.Reset() // stop spinner
		}

	case app.MessageCreatedEvent:
		// Informational — no action needed by parent.

	case app.QueueUpdatedEvent:
		// drainQueue popped item(s) from the queue. Move consumed messages
		// from the anchored display to scrollback (they are now being processed
		// or about to be).
		for len(m.queuedMessages) > msg.Length {
			text := m.queuedMessages[0]
			m.queuedMessages = m.queuedMessages[1:]
			cmds = append(cmds, m.printUserMessage(text))
		}
		m.distributeHeight()

	case app.StepCompleteEvent:
		cmds = append(cmds, m.flushStreamContent())
		cmds = append(cmds, m.printStepFinalize(msg))
		if m.stream != nil {
			m.stream.Reset()
		}
		m.state = stateInput
		m.canceling = false
		m.stepInTokens = 0
		m.stepOutTokens = 0
		m.lastLLMIn = 0
		m.lastLLMOut = 0

	case app.StepCancelledEvent:
		cmds = append(cmds, m.flushStreamContent())
		if m.stream != nil {
			m.stream.Reset()
		}
		m.state = stateInput
		m.canceling = false
		m.stepInTokens = 0
		m.stepOutTokens = 0
		m.lastLLMIn = 0
		m.lastLLMOut = 0
		m.subagentWorking = false

	case app.StepErrorEvent:
		cmds = append(cmds, m.flushStreamContent())
		if msg.Err != nil {
			cmds = append(cmds, m.printErrorResponse(msg))
		}
		if m.stream != nil {
			m.stream.Reset()
		}
		m.state = stateInput
		m.canceling = false
		m.stepInTokens = 0
		m.stepOutTokens = 0
		m.lastLLMIn = 0
		m.lastLLMOut = 0
		m.subagentWorking = false

	default:
		// Pass unrecognised messages to all children.
		if m.input != nil {
			_, cmd := m.input.Update(msg)
			cmds = append(cmds, cmd)
		}
		if m.stream != nil {
			_, cmd := m.stream.Update(msg)
			cmds = append(cmds, cmd)
		}
	}

	return m, tea.Batch(cmds...)
}

// View implements tea.Model. It renders the stacked layout:
// stream + usage + separator + queue + todo panel + input, with an optional
// status column on the right when the terminal is wide enough.
func (m *AppModel) View() tea.View {
	mw := m.mainColumnWidth()
	streamView := lipgloss.NewStyle().Width(mw).Render(m.renderStream())
	separator := m.renderSeparator()
	inputView := m.renderInput()

	parts := []string{streamView}

	if usageView := m.renderUsageInfo(); usageView != "" {
		parts = append(parts, lipgloss.NewStyle().Width(mw).Render(usageView))
	}

	parts = append(parts, separator)

	if queuedView := m.renderQueuedMessages(); queuedView != "" {
		parts = append(parts, queuedView)
	}

	if todoView := m.renderTodoPanel(mw); todoView != "" {
		parts = append(parts, todoView)
	}

	parts = append(parts, inputView)

	left := lipgloss.JoinVertical(lipgloss.Left, parts...)
	if !m.showStatusRail() {
		return tea.NewView(left)
	}
	right := lipgloss.NewStyle().
		Width(statusRailWidth).
		MaxWidth(statusRailWidth).
		Render(m.renderStatusRail())
	row := lipgloss.JoinHorizontal(lipgloss.Top, left, " ", right)
	return tea.NewView(row)
}

// --------------------------------------------------------------------------
// Rendering helpers
// --------------------------------------------------------------------------

// renderStream returns the stream region content.
func (m *AppModel) renderStream() string {
	if m.stream == nil {
		return ""
	}

	// Show canceling warning if set.
	if m.canceling {
		warning := lipgloss.NewStyle().
			Foreground(lipgloss.Color("214")).
			Bold(true).
			Render("  ⚠ Press ESC again to cancel")
		return lipgloss.JoinVertical(lipgloss.Left,
			m.stream.View().Content,
			warning,
		)
	}

	return m.stream.View().Content
}

// renderUsageInfo returns the sticky token usage line (tokens + context% + cost).
// Returns an empty string when no usage data is available (no requests yet or
// tracker is nil), so the element is invisible until the first response arrives.
func (m *AppModel) renderUsageInfo() string {
	if m.usageTracker == nil {
		return ""
	}
	return m.usageTracker.RenderUsageInfo()
}

// renderSeparator renders the separator line with an optional queue count badge.
func (m *AppModel) renderSeparator() string {
	theme := GetTheme()
	lineStyle := lipgloss.NewStyle().Foreground(theme.Muted)
	queueLen := len(m.queuedMessages)
	mw := m.mainColumnWidth()

	if queueLen > 0 {
		badge := lipgloss.NewStyle().
			Foreground(theme.Secondary).
			Render(fmt.Sprintf("%d queued", queueLen))

		dashWidth := max(mw-lipgloss.Width(badge)-1, 0)
		dashes := lineStyle.Render(repeatRune('─', dashWidth))
		return dashes + " " + badge
	}

	return lineStyle.Render(repeatRune('─', mw))
}

// renderInput returns the input region content.
func (m *AppModel) renderInput() string {
	if m.input == nil {
		return ""
	}
	return m.input.View().Content
}

// renderQueuedMessages renders queued prompts as styled content blocks with a
// "QUEUED" badge, anchored between the separator and input. Each message is
// displayed in a bordered block matching the overall message styling.
func (m *AppModel) renderQueuedMessages() string {
	if len(m.queuedMessages) == 0 {
		return ""
	}
	theme := GetTheme()
	badge := CreateBadge("QUEUED", theme.Accent)

	var blocks []string
	for _, msg := range m.queuedMessages {
		content := msg + "\n" + badge
		rendered := renderContentBlock(
			content,
			m.mainColumnWidth(),
			WithAlign(lipgloss.Left),
			WithBorderColor(theme.Muted),
		)
		blocks = append(blocks, rendered)
	}
	return strings.Join(blocks, "\n")
}

// --------------------------------------------------------------------------
// Print helpers — emit content to scrollback via tea.Println
// --------------------------------------------------------------------------

// printLine queues text for printing above the BT region and returns the
// command that prints it, or nil when a print is already in flight (the queue
// is then drained on printDoneMsg).
//
// Bubble Tea runs every returned command in its own goroutine (tea.Batch even
// runs its commands concurrently), so independent tea.Println commands can
// reach the terminal in any order: a tool call box could appear before the
// text the model wrote ahead of it, or results could swap. Funnelling all
// scrollback output through this queue keeps it in event order.
func (m *AppModel) printLine(text string) tea.Cmd {
	m.printQueue = append(m.printQueue, text)
	return m.flushPrintQueue()
}

// flushPrintQueue prints all queued lines with a single tea.Println, followed
// by printDoneMsg. tea.Sequence delivers the print message before the done
// message, so the next flush cannot overtake this one.
func (m *AppModel) flushPrintQueue() tea.Cmd {
	if m.printing || len(m.printQueue) == 0 {
		return nil
	}
	text := strings.Join(m.printQueue, "\n")
	m.printQueue = nil
	m.printing = true
	return tea.Sequence(
		tea.Println(text),
		func() tea.Msg { return printDoneMsg{} },
	)
}

// printUserMessage renders a user message and emits it above the BT region.
func (m *AppModel) printUserMessage(text string) tea.Cmd {
	var rendered string
	if m.compactMode {
		msg := m.compactRdr.RenderUserMessage(text, time.Now())
		rendered = msg.Content
	} else {
		msg := m.renderer.RenderUserMessage(text, time.Now())
		rendered = msg.Content
	}
	return m.printLine(rendered)
}

// printAssistantMessage renders an assistant message and emits it above the BT region.
func (m *AppModel) printAssistantMessage(text string) tea.Cmd {
	if text == "" {
		return nil
	}
	var rendered string
	if m.compactMode {
		msg := m.compactRdr.RenderAssistantMessage(text, time.Now(), m.modelName)
		rendered = msg.Content
	} else {
		msg := m.renderer.RenderAssistantMessage(text, time.Now(), m.modelName)
		rendered = msg.Content
	}
	return m.printLine(rendered)
}

// printToolCall renders a tool call message and emits it above the BT region.
func (m *AppModel) printToolCall(evt app.ToolCallStartedEvent) tea.Cmd {
	var rendered string
	if m.compactMode {
		msg := m.compactRdr.RenderToolCallMessage(evt.ToolName, evt.ToolArgs, time.Now())
		rendered = msg.Content
	} else {
		msg := m.renderer.RenderToolCallMessage(evt.ToolName, evt.ToolArgs, time.Now())
		rendered = msg.Content
	}
	if isSubagentRunTool(evt.ToolName) {
		theme := GetTheme()
		box := renderContentBlock(
			"Subagent\n\n"+rendered,
			m.mainColumnWidth(),
			WithAlign(lipgloss.Left),
			WithBorderColor(theme.Primary),
		)
		return m.printLine(box)
	}
	return m.printLine(rendered)
}

// printToolResult renders a tool result message and emits it above the BT region.
func (m *AppModel) printToolResult(evt app.ToolResultEvent) tea.Cmd {
	var rendered string
	if m.compactMode {
		msg := m.compactRdr.RenderToolMessage(evt.ToolName, evt.ToolArgs, evt.Result, evt.IsError)
		rendered = msg.Content
	} else {
		msg := m.renderer.RenderToolMessage(evt.ToolName, evt.ToolArgs, evt.Result, evt.IsError)
		rendered = msg.Content
	}
	if isSubagentRunTool(evt.ToolName) {
		theme := GetTheme()
		box := renderContentBlock(
			"Subagent result\n\n"+rendered,
			m.mainColumnWidth(),
			WithAlign(lipgloss.Left),
			WithBorderColor(theme.Primary),
		)
		return m.printLine(box)
	}
	return m.printLine(rendered)
}

// printStepFinalize emits a single scrollback line summarizing the finished step.
func (m *AppModel) printStepFinalize(evt app.StepCompleteEvent) tea.Cmd {
	fr := ""
	if evt.Response != nil {
		fr = string(evt.Response.FinishReason)
	}
	u := evt.Usage
	line := fmt.Sprintf(
		"Step complete — finish: %s · wall: %s · LLM rounds: %d · tokens in: %d · out: %d",
		fr,
		evt.Duration.Round(time.Millisecond),
		evt.LLMRounds,
		u.InputTokens,
		u.OutputTokens,
	)
	theme := GetTheme()
	styled := lipgloss.NewStyle().Foreground(theme.Muted).Render(line)
	return m.printLine(styled)
}

// printErrorResponse renders an error message and emits it above the BT region.
func (m *AppModel) printErrorResponse(evt app.StepErrorEvent) tea.Cmd {
	if evt.Err == nil {
		return nil
	}
	var rendered string
	if m.compactMode {
		msg := m.compactRdr.RenderErrorMessage(evt.Err.Error(), time.Now())
		rendered = msg.Content
	} else {
		msg := m.renderer.RenderErrorMessage(evt.Err.Error(), time.Now())
		rendered = msg.Content
	}
	return m.printLine(rendered)
}

// --------------------------------------------------------------------------
// Slash command handlers
// --------------------------------------------------------------------------

// handleSlashCommand executes a recognized slash command and returns a tea.Cmd
// that emits the appropriate output to scrollback. Returns tea.Quit for /quit,
// nil for commands with no visible output, or a tea.Println cmd for display.
func (m *AppModel) handleSlashCommand(sc *SlashCommand) tea.Cmd {
	switch sc.Name {
	case "/quit":
		return tea.Quit
	case "/help":
		return m.printHelpMessage()
	case "/tools":
		return m.printToolsMessage()
	case "/servers":
		return m.printServersMessage()
	case "/usage":
		return m.printUsageMessage()
	case "/reset-usage":
		return m.printResetUsage()
	case "/clear":
		if m.appCtrl != nil {
			m.appCtrl.ClearMessages()
		}
		return m.printSystemMessage("Conversation cleared. Starting fresh.")
	case "/clear-queue":
		if m.appCtrl != nil {
			m.appCtrl.ClearQueue()
		}
		m.queuedMessages = m.queuedMessages[:0]
		m.distributeHeight()
		return nil
	default:
		return m.printSystemMessage(fmt.Sprintf("Unknown command: %s", sc.Name))
	}
}

// printSystemMessage renders a system-level message and emits it above the BT region.
func (m *AppModel) printSystemMessage(text string) tea.Cmd {
	var rendered string
	if m.compactMode {
		msg := m.compactRdr.RenderSystemMessage(text, time.Now())
		rendered = msg.Content
	} else {
		msg := m.renderer.RenderSystemMessage(text, time.Now())
		rendered = msg.Content
	}
	return m.printLine(rendered)
}

// printHelpMessage renders the help text listing all available slash commands.
func (m *AppModel) printHelpMessage() tea.Cmd {
	help := "## Available Commands\n\n" +
		"- `/help`: Show this help message\n" +
		"- `/tools`: List all available tools\n" +
		"- `/servers`: List configured MCP servers\n" +
		"- `/usage`: Show token usage and cost statistics\n" +
		"- `/reset-usage`: Reset usage statistics\n" +
		"- `/clear`: Clear message history\n" +
		"- `/quit`: Exit the application\n" +
		"- `Ctrl+C`: Exit at any time\n" +
		"- `ESC` (x2): Cancel ongoing LLM generation\n\n" +
		"You can also just type your message to chat with the AI assistant."
	return m.printSystemMessage(help)
}

// printToolsMessage renders the list of available tools.
func (m *AppModel) printToolsMessage() tea.Cmd {
	var content string
	content = "## Available Tools\n\n"
	if len(m.toolNames) == 0 {
		content += "No tools are currently available."
	} else {
		for i, tool := range m.toolNames {
			content += fmt.Sprintf("%d. `%s`\n", i+1, tool)
		}
	}
	return m.printSystemMessage(content)
}

// printServersMessage renders the list of configured MCP servers.
func (m *AppModel) printServersMessage() tea.Cmd {
	var content string
	content = "## Configured MCP Servers\n\n"
	if len(m.serverNames) == 0 {
		content += "No MCP servers are currently configured."
	} else {
		for i, server := range m.serverNames {
			content += fmt.Sprintf("%d. `%s`\n", i+1, server)
		}
	}
	return m.printSystemMessage(content)
}

// printUsageMessage renders token usage statistics.
func (m *AppModel) printUsageMessage() tea.Cmd {
	if m.usageTracker == nil {
		return m.printSystemMessage("Usage tracking is not available for this model.")
	}

	sessionStats := m.usageTracker.GetSessionStats()
	lastStats := m.usageTracker.GetLastRequestStats()

	content := "## Usage Statistics\n\n"
	if lastStats != nil {
		content += fmt.Sprintf("**Last Request:** %d input + %d output tokens = $%.6f\n",
			lastStats.InputTokens, lastStats.OutputTokens, lastStats.TotalCost)
	}
	content += fmt.Sprintf("**Session Total:** %d input + %d output tokens = $%.6f (%d requests)\n",
		sessionStats.TotalInputTokens, sessionStats.TotalOutputTokens, sessionStats.TotalCost, sessionStats.RequestCount)

	return m.printSystemMessage(content)
}

// printResetUsage resets usage statistics and prints a confirmation.
func (m *AppModel) printResetUsage() tea.Cmd {
	if m.usageTracker == nil {
		return m.printSystemMessage("Usage tracking is not available for this model.")
	}
	m.usageTracker.Reset()
	return m.printSystemMessage("Usage statistics have been reset.")
}

// flushStreamContent gets the rendered content from the stream component,
// emits it above the BT region via tea.Println, and resets the stream. This
// is called before printing tool calls (streaming completes before tools fire)
// and on step completion.
func (m *AppModel) flushStreamContent() tea.Cmd {
	if m.stream == nil {
		return nil
	}
	content := m.stream.GetRenderedContent()
	if content == "" {
		return nil
	}
	m.stream.Reset()
	return m.printLine(content)
}

// distributeHeight recalculates child component heights after a window resize
// or queue change, and propagates the computed stream height to the
// StreamComponent.
//
// Layout (line counts):
//
//	stream region  = total - usage(0-1) - separator(1) - queued(N*5) - input(5)
//	usage info     = 0 or 1 line (visible only after first response)
//	separator      = 1 line
//	queued msgs    = ~5 lines per message (padding + text + badge + padding)
//	input region   = 5 lines: title(1) + textarea(3) + help(1)
func (m *AppModel) distributeHeight() {
	const separatorLines = 1
	const inputLines = 5 // title (1) + textarea (3) + help (1)
	const linesPerQueuedMsg = 5
	queuedLines := len(m.queuedMessages) * linesPerQueuedMsg

	usageLines := 0
	if m.usageTracker != nil && m.usageTracker.GetSessionStats().RequestCount > 0 {
		usageLines = 1
	}

	todoLines := 0
	if len(m.todoItems) > 0 {
		todoLines = 4 + min(len(m.todoItems), maxTodoPanelLines)
	}

	streamHeight := max(m.height-usageLines-separatorLines-queuedLines-inputLines-todoLines, 0)

	if m.stream != nil {
		m.stream.SetHeight(streamHeight)
	}
}

// repeatRune returns a string consisting of n repetitions of r.
func repeatRune(r rune, n int) string {
	if n <= 0 {
		return ""
	}
	runes := make([]rune, n)
	for i := range runes {
		runes[i] = r
	}
	return string(runes)
}

// --------------------------------------------------------------------------
// Cancel timer command
// --------------------------------------------------------------------------

// cancelTimerCmd returns a tea.Cmd that fires cancelTimerExpiredMsg after 2s.
// This is used for the double-tap ESC cancel flow.
func cancelTimerCmd() tea.Cmd {
	return tea.Tick(2*time.Second, func(_ time.Time) tea.Msg {
		return cancelTimerExpiredMsg{}
	})
}
