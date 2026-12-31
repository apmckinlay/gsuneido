// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package llm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/apmckinlay/gsuneido/core"
)

type Agent struct {
	client        *OpenAIClient
	toolClient    *ToolClient
	model         string
	responseModel string
	effort        string
	prompt        string
	history       []Message
	outfn         OutFn
	cancel        context.CancelFunc // for the current request, guarded by mu
	logFile       *os.File
	rawLogFile    *os.File
	mu            sync.Mutex
	inProgress    bool
	closed        bool   // set by Close, guarded by mu
	onClose       func() // set by Close during a request, guarded by mu
	thinkBuf      strings.Builder
	thinkDirty    bool
	loadedContent string  // content from LoadConversation to copy when log is created
	usage         *Usage  // token usage from last response
	totalCost     float64 // cumulative cost across all requests
}

// OutFn is the push callback for streaming output.
// what is one of "user", "effort", "responseModel", "think", "output", "tool", "complete"
// approval is non-nil when a tool call requires user approval.
type OutFn func(what, data string, approval *ToolApproval)

type ToolApproval struct {
	Before string
	After  string
	once   sync.Once
	ch     chan approvalDecision
}

type approvalDecision struct {
	allow bool
	text  string
}

func newToolApproval() *ToolApproval {
	return &ToolApproval{ch: make(chan approvalDecision, 1)}
}

func (a *ToolApproval) Allow(text string) {
	a.once.Do(func() {
		a.ch <- approvalDecision{allow: true, text: text}
	})
}

func (a *ToolApproval) Deny(text string) {
	a.once.Do(func() {
		a.ch <- approvalDecision{allow: false, text: text}
	})
}

func (a *ToolApproval) Wait(ctx context.Context) (approvalDecision, error) {
	select {
	case d := <-a.ch:
		return d, nil
	case <-ctx.Done():
		return approvalDecision{}, ctx.Err()
	}
}

// NewAgent creates an agent.
// The caller's execution context is captured before any asynchronous work.
// prompt is optional.
// sandbox is the root directory for tools, or "" for no sandbox.
func NewAgent(parent *core.Thread, baseURL, apiKey, model, prompt string, outfn OutFn, sandbox string) *Agent {
	toolClient, err := NewToolClient(parent, sandbox)
	if err != nil {
		panic("NewAgent: " + err.Error())
	}

	agent := &Agent{
		client:     NewOpenAIClient(baseURL, apiKey),
		toolClient: toolClient,
		model:      model,
		prompt:     prompt,
		outfn:      outfn,
	}
	agent.resetHistory()
	return agent
}

func (agent *Agent) resetHistory() {
	agent.history = nil
	agent.responseModel = ""
	if agent.prompt != "" {
		agent.history = append(agent.history, Message{Role: "system", Content: agent.prompt})
	}
}

// Input starts a request.
// Panics if a request is in progress or the agent is closed.
func (agent *Agent) Input(input string, attachments ...ContentPart) {
	msg := Message{Role: "user", Content: input}
	if len(attachments) > 0 {
		msg.Parts = make([]ContentPart, 0, len(attachments)+1)
		if input != "" {
			msg.Parts = append(msg.Parts, ContentPart{Type: "text", Text: input})
		}
		msg.Parts = append(msg.Parts, attachments...)
	}
	agent.mu.Lock()
	if agent.closed {
		agent.mu.Unlock()
		panic("Input: agent is closed")
	}
	if agent.inProgress {
		agent.mu.Unlock()
		panic("Input: request already in progress")
	}
	agent.inProgress = true
	agent.responseModel = ""
	// set cancel before starting the goroutine so Interrupt can't miss it
	ctx, cancel := context.WithCancel(context.Background())
	agent.cancel = cancel
	agent.mu.Unlock()
	go func() {
		defer agent.done()
		defer cancel()
		agent.request(ctx, msg)
	}()
}

// done ends a request (or LoadConversation) and finishes Close if necessary
func (agent *Agent) done() {
	agent.mu.Lock()
	agent.cancel = nil
	agent.inProgress = false
	onClose := agent.onClose
	agent.onClose = nil
	agent.mu.Unlock()
	if onClose != nil {
		onClose()
	}
}

// Close stops the current request, if there is one,
// and then calls fn once outfn will not be called any more.
// It does not wait. If there is a request in progress
// then fn is called on its goroutine when it ends.
// After Close, Input and LoadConversation panic.
// Closing again does nothing.
func (agent *Agent) Close(fn func()) {
	agent.mu.Lock()
	if agent.closed {
		agent.mu.Unlock()
		return
	}
	// closed and cancel must be under one lock
	// so that another request can't start in between
	agent.closed = true
	if agent.cancel != nil {
		agent.cancel()
	}
	if agent.inProgress {
		agent.onClose = fn
		agent.mu.Unlock()
		return
	}
	agent.mu.Unlock()
	fn()
}

// Interrupt stops the current request.
// It does not stop tool code that is already running.
func (agent *Agent) Interrupt() {
	agent.mu.Lock()
	cancel := agent.cancel
	agent.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// SetModel sets the model to use for requests
// Panics if a request is in progress.
func (agent *Agent) SetModel(model string) {
	agent.mu.Lock()
	defer agent.mu.Unlock()
	if agent.inProgress {
		panic("SetModel: request in progress")
	}
	if agent.logFile != nil && model != agent.model {
		agent.logWrite("## {{ Model }}\n\n" + model + "\n\n")
	}
	agent.model = model
}

// GetModel returns the model currently used for requests.
func (agent *Agent) GetModel() string {
	agent.mu.Lock()
	defer agent.mu.Unlock()
	return agent.model
}

// Reasoning effort levels supported by OpenRouter.
const (
	EffortDefault = "default"
	EffortNone    = "none"
	EffortMinimal = "minimal"
	EffortLow     = "low"
	EffortMedium  = "medium"
	EffortHigh    = "high"
	EffortXHigh   = "xhigh"
	EffortMax     = "max"
)

var efforts = map[string]bool{
	EffortNone:    true,
	EffortMinimal: true,
	EffortLow:     true,
	EffortMedium:  true,
	EffortHigh:    true,
	EffortXHigh:   true,
	EffortMax:     true,
}

// normalizeEffort maps "default" to the empty provider default.
func normalizeEffort(level string) string {
	if level == EffortDefault {
		return ""
	}
	return level
}

// effortLabel returns the level to show in the conversation,
// using "default" when no explicit level is set.
func effortLabel(level string) string {
	if level == "" {
		return EffortDefault
	}
	return level
}

// SetEffort sets the reasoning effort level for requests.
// "default" or an empty level uses the provider's default.
// Panics if a request is in progress or the level is not recognized.
func (agent *Agent) SetEffort(level string) {
	agent.mu.Lock()
	defer agent.mu.Unlock()
	if agent.inProgress {
		panic("SetEffort: request in progress")
	}
	level = normalizeEffort(level)
	if level != "" && !efforts[level] {
		panic("SetEffort: invalid effort level: " + level)
	}
	agent.effort = level
}

// GetEffort returns the reasoning effort level.
// An empty string means the provider's default.
func (agent *Agent) GetEffort() string {
	agent.mu.Lock()
	defer agent.mu.Unlock()
	return agent.effort
}

// GetResponseModel returns the model used by the provider.
func (agent *Agent) GetResponseModel() string {
	agent.mu.Lock()
	defer agent.mu.Unlock()
	return agent.responseModel
}

// LastUsage returns the token usage from the last response.
// Returns nil if no usage information is available.
func (agent *Agent) LastUsage() *Usage {
	agent.mu.Lock()
	defer agent.mu.Unlock()
	return agent.usage
}

// TotalCost returns the cumulative cost across all requests.
func (agent *Agent) TotalCost() float64 {
	agent.mu.Lock()
	defer agent.mu.Unlock()
	return agent.totalCost
}

// ClearHistory clears the conversation history and starts a new log file
// The prompt is retained/restored.
// Panics if a request is in progress.
func (agent *Agent) ClearHistory() {
	agent.mu.Lock()
	defer agent.mu.Unlock()
	if agent.inProgress {
		panic("ClearHistory: request in progress")
	}
	agent.flushThink()
	agent.closeLogFile()
	agent.loadedContent = ""
	agent.usage = nil
	agent.totalCost = 0
	agent.resetHistory()
}

// request sends the request and streams the response to outfn
func (agent *Agent) request(ctx context.Context, input Message) {
	agent.history = append(agent.history, input)
	agent.logMessage("user", input.Content)
	agent.logAttachments(input)
	agent.emitEffort()

	for {
		req := agent.buildRequest()

		msg, err := agent.doStream(ctx, req)
		if err != nil {
			agent.emit("output", "ERROR: "+err.Error())
			agent.emit("complete", "")
			return
		}
		msg.Reasoning = truncate(msg.Reasoning)

		// Clear reasoning from previous assistant messages (already sent once)
		agent.clearReasoning()

		// Handle tool calls
		if len(msg.ToolCalls) > 0 && agent.toolClient != nil {
			agent.processToolCalls(ctx, msg)
			continue // Continue the loop to get next response
		}

		// No tool calls, we're done
		agent.history = append(agent.history, msg)
		agent.logMessage("assistant", msg.Content)
		agent.logAnnotations(msg.Annotations)
		agent.emit("complete", "")
		return
	}
}

// clearReasoning removes reasoning from all assistant messages in history
// to avoid accumulating it in context after it's been sent once
func (agent *Agent) clearReasoning() {
	for i := range agent.history {
		if agent.history[i].Role == "assistant" {
			agent.history[i].Reasoning = ""
		}
	}
}

const (
	truncateLimit = truncateHead + truncateTail
	truncateHead  = 600
	truncateTail  = 1400
)

// truncate limits string size by keeping head and tail portions
func truncate(s string) string {
	if len(s) <= truncateLimit {
		return s
	}
	head := s[:truncateHead]
	tail := s[len(s)-truncateTail:]
	// Trim partial line from end of head
	if idx := strings.LastIndexByte(head, '\n'); idx >= 0 {
		head = head[:idx]
	}
	// Trim partial line from start of tail
	if idx := strings.IndexByte(tail, '\n'); idx >= 0 {
		tail = tail[idx+1:]
	}
	return head + "\n...[truncated]...\n" + tail
}

// buildRequest creates the chat request with current history and tools
func (agent *Agent) buildRequest() *ChatRequest {
	agent.pruneAttachments()
	req := &ChatRequest{
		Model:    agent.model,
		Messages: agent.history,
		// When an explicit reasoning effort is set, the reasoning parameter
		// determines inclusion, so avoid the legacy include_reasoning flag.
		IncludeReasoning: agent.effort == "",
		Plugins: []Plugin{
			{ID: "context-compression"},
			{ID: "response-healing"},
		},
	}
	if agent.effort != "" {
		req.Reasoning = &Reasoning{Effort: agent.effort}
	}
	if agent.toolClient != nil {
		req.Tools = agent.toolClient.GetTools()
		req.ToolChoice = "auto"
	}
	return req
}

// doStream performs the streaming request and returns accumulated content and reasoning
func (agent *Agent) doStream(ctx context.Context, req *ChatRequest) (msg Message, err error) {

	msg.Role = "assistant"
	var contentBuilder, reasoningBuilder strings.Builder
	toolCallsState := make([]*streamToolCall, 0, 2)
	inThink := false

	err = agent.client.Stream(ctx, req, func(chunk *ChatCompletionChunk) error {
		if len(chunk.Choices) > 0 {
			msg.Annotations = mergeAnnotations(msg.Annotations, chunk.Choices[0].Delta.Annotations)
		}
		return agent.handleStreamChunk(chunk, &contentBuilder, &reasoningBuilder, &toolCallsState, &inThink)
	})
	if err != nil {
		return Message{}, err
	}

	msg.Content, msg.Reasoning = contentBuilder.String(), reasoningBuilder.String()
	for _, st := range toolCallsState {
		if st == nil {
			continue
		}
		st.call.Function.Arguments = st.args.String()
		msg.ToolCalls = append(msg.ToolCalls, st.call)
	}
	return msg, err
}

type streamToolCall struct {
	call ToolCall
	args strings.Builder
}

// handleStreamChunk processes a single streaming chunk
func (agent *Agent) handleStreamChunk(chunk *ChatCompletionChunk, content *strings.Builder,
	reasoning *strings.Builder, toolCallsState *[]*streamToolCall, inThink *bool) error {
	responseModelNotification := ""
	agent.mu.Lock()
	if agent.responseModel == "" && chunk.Model != "" && chunk.Model != agent.model {
		agent.responseModel = agent.model + " (" + chunk.Model + ")"
		responseModelNotification = agent.responseModel
	}
	// Capture usage if present (typically in final chunk)
	if chunk.Usage != nil {
		agent.usage = chunk.Usage
		agent.totalCost += chunk.Usage.Cost
	}
	agent.mu.Unlock()
	if responseModelNotification != "" {
		agent.emit("responseModel", responseModelNotification)
		agent.logResponseModel(responseModelNotification)
	}

	if len(chunk.Choices) == 0 {
		return nil
	}
	delta := chunk.Choices[0].Delta

	// Handle reasoning_content field (used by DeepSeek R1)
	if delta.ReasoningContent != "" {
		reasoning.WriteString(delta.ReasoningContent)
		agent.emit("think", delta.ReasoningContent)
		return nil
	}
	// Handle reasoning field (alternative used by some providers)
	if delta.Reasoning != "" {
		reasoning.WriteString(delta.Reasoning)
		agent.emit("think", delta.Reasoning)
		return nil
	}

	// Handle tool calls - accumulate deltas by index
	agent.accumulateToolCalls(delta.ToolCalls, toolCallsState)

	text := delta.Content
	return agent.processContentText(text, content, reasoning, inThink)
}

// accumulateToolCalls accumulates streaming tool call data by index
func (agent *Agent) accumulateToolCalls(deltaToolCalls []ToolCall, toolCallsState *[]*streamToolCall) {
	for _, tc := range deltaToolCalls {
		idx := max(tc.Index, 0)
		if idx >= len(*toolCallsState) {
			*toolCallsState = append(*toolCallsState, make([]*streamToolCall, idx-len(*toolCallsState)+1)...)
		}
		st := (*toolCallsState)[idx]
		if st == nil {
			st = &streamToolCall{call: ToolCall{}}
			(*toolCallsState)[idx] = st
		}
		if tc.ID != "" {
			st.call.ID = tc.ID
		}
		if tc.Type != "" {
			st.call.Type = tc.Type
		}
		if tc.Function.Name != "" {
			st.call.Function.Name = tc.Function.Name
		}
		if tc.Function.Arguments != "" {
			st.args.WriteString(tc.Function.Arguments)
		}
	}
}

// processContentText handles the content text, tracking think blocks
func (agent *Agent) processContentText(text string, content *strings.Builder,
	reasoning *strings.Builder, inThink *bool) error {
	for text != "" {
		tag := "<think"
		if *inThink {
			tag = "</think"
		}
		idx := strings.Index(text, tag)
		segment := text
		if idx >= 0 {
			segment = text[:idx]
		}
		if segment != "" {
			if *inThink {
				reasoning.WriteString(segment)
				agent.emit("think", segment)
			} else {
				content.WriteString(segment)
				agent.emit("output", segment)
			}
		}
		if idx < 0 {
			break
		}
		*inThink = !*inThink
		if !*inThink {
			agent.flushThink()
		}
		end := strings.IndexByte(text[idx:], '>')
		if end < 0 {
			break
		}
		text = text[idx+end+1:]
	}
	return nil
}

// processToolCalls processes tool calls and adds results to history
func (agent *Agent) processToolCalls(ctx context.Context, assistantMsg Message) {
	// Add assistant message with tool calls to history
	agent.history = append(agent.history, assistantMsg)
	agent.logAssistantToolCalls(assistantMsg)

	// Process each tool call
	for _, tc := range assistantMsg.ToolCalls {
		agent.executeSingleToolCall(ctx, tc)
	}
}

// approvalFnKey is the context key for injecting an approval function into tool handlers.
type approvalFnKey struct{}

// requireApproval gets the approval function from context and calls it.
// before is the original code (empty for create), after is the new code.
// It panics if no approval function is found, or returns an error if denied.
func requireApproval(ctx context.Context, toolName, before, after string) error {
	approvalFn, ok := ctx.Value(approvalFnKey{}).(func(before, after string) (bool, error))
	if !ok {
		panic(toolName + ": missing approval function")
	}
	allowed, err := approvalFn(before, after)
	if err != nil {
		return err
	}
	if !allowed {
		return fmt.Errorf("DENIED")
	}
	return nil
}

// executeSingleToolCall executes a single tool call and logs the result
func (agent *Agent) executeSingleToolCall(ctx context.Context, tc ToolCall) {
	name := strings.TrimPrefix(tc.Function.Name, "suneido_")
	callDisplay, err := agent.toolClient.FormatToolCallForDisplay(tc)
	if err != nil {
		callDisplay = name + " " + tc.Function.Arguments + "\n"
	}
	callDisplay = ensureTrailingNewlines(callDisplay, 2)
	var approvalText string
	if agent.mayNeedApproval(tc.Function.Name) {
		agent.emit("tool", callDisplay)
		approval := newToolApproval()
		approvalFn := func(before, after string) (bool, error) {
			approval.Before = before
			approval.After = after
			agent.emitToolWithApproval("", approval)
			allowed, text, err := agent.waitForApproval(ctx, approval)
			approvalText = text
			if allowed {
				agent.emit("tool", "Allowed\n\n")
			} else {
				agent.emit("tool", "Denied\n\n")
			}
			return allowed, err
		}
		ctx = context.WithValue(ctx, approvalFnKey{}, approvalFn)
	} else {
		agent.emit("tool", callDisplay)
	}
	result, err := agent.toolClient.CallToolFromLLM(ctx, tc)
	if err != nil {
		agent.emit("tool", "ERROR: "+err.Error()+"\n\n")
		result = "ERROR: " + err.Error()
	} else {
		// only exec and test tool results are emitted to the UI
		switch tc.Function.Name {
		case "suneido_execute":
			agent.emitToolResults(formatExecToolOutput(result))
		case "suneido_run_test":
			agent.emitToolResults(formatRunTestOutput(result))
		}
	}
	if approvalText != "" {
		result += "\nUSER FEEDBACK: " + approvalText
	}
	// Add tool result to history
	toolMsg := Message{
		Role:       "tool",
		Content:    result,
		ToolCallID: tc.ID,
	}
	agent.history = append(agent.history, toolMsg)
	agent.logToolResult(toolMsg)
}

func (agent *Agent) waitForApproval(ctx context.Context, approval *ToolApproval) (bool, string, error) {
	decision, err := approval.Wait(ctx)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return false, "", errors.New("tool approval canceled")
		}
		return false, "", err
	}
	if !decision.allow {
		return false, decision.text, nil
	}
	return true, decision.text, nil
}

// mayNeedApproval returns whether a tool could call requireApproval.
// The tool decides whether to actually ask e.g. execute only does for update.
func (*Agent) mayNeedApproval(toolName string) bool {
	return toolName == "suneido_execute" ||
		strings.HasPrefix(toolName, "suneido_create_") ||
		strings.HasPrefix(toolName, "suneido_delete_") ||
		strings.HasPrefix(toolName, "suneido_edit_")
}

// emitEffort shows the reasoning level used for the request
// alongside the model in the conversation.
func (agent *Agent) emitEffort() {
	agent.mu.Lock()
	level := agent.effort
	agent.mu.Unlock()
	agent.emit("effort", effortLabel(level))
	agent.logEffort(level)
}

func (agent *Agent) emitToolResults(output string) {
	if output == "" {
		return
	}
	agent.emit("tool", output)
	agent.logMessage("tool", output)
}

func (agent *Agent) emit(what, data string) {
	if what == "think" {
		agent.thinkBuf.WriteString(data)
		agent.thinkDirty = true
		agent.outfn(what, data, nil)
		return
	}
	agent.flushThink()
	if what != "output" {
		data = truncate(data)
	}
	if what == "tool" {
		data = capTrailingNewlines(data, 2)
	}
	agent.outfn(what, data, nil)
}

func (agent *Agent) emitToolWithApproval(data string, approval *ToolApproval) {
	agent.flushThink()
	agent.outfn("tool", capTrailingNewlines(truncate(data), 2), approval)
}

// capTrailingNewlines limits trailing newlines to at most n,
// normalizing CRLF to LF. Returns the original string when no change is needed.
func capTrailingNewlines(s string, n int) string {
	if n < 0 {
		n = 0
	}
	i := len(s) - 1
	count := 0
	allLF := true
	for i >= 0 {
		switch s[i] {
		case '\n':
			count++
			i--
			if i >= 0 && s[i] == '\r' {
				allLF = false
				i--
			}
		case '\r':
			allLF = false
			count++
			i--
		default:
			goto done
		}
	}
done:
	if count <= n && allLF {
		return s
	}
	base := s[:i+1]
	if count > n {
		count = n
	}
	if count == 0 {
		return base
	}
	return base + strings.Repeat("\n", count)
}

// ensureTrailingNewlines returns s ending with exactly n newlines.
// Returns the original string when no change is needed.
func ensureTrailingNewlines(s string, n int) string {
	capped := capTrailingNewlines(s, n)
	// Count trailing newlines in capped result
	count := 0
	for i := len(capped) - 1; i >= 0 && capped[i] == '\n'; i-- {
		count++
	}
	if count == n {
		return capped
	}
	return capped + strings.Repeat("\n", n-count)
}
