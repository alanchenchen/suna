package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/alanchenchen/suna/internal/guard"
	"github.com/alanchenchen/suna/internal/logging"
	"github.com/alanchenchen/suna/internal/memory"
	"github.com/alanchenchen/suna/internal/model"
	"github.com/alanchenchen/suna/internal/prompt"
	"github.com/alanchenchen/suna/internal/runner"
	"github.com/alanchenchen/suna/internal/subtask"
	"github.com/alanchenchen/suna/internal/tools"
	"github.com/alanchenchen/suna/internal/tools/agenttools"
	"github.com/alanchenchen/suna/internal/tools/skilltools"
)

func (a *Agent) ExecuteTool(ctx context.Context, id string, name string, params map[string]any) tools.Result {
	return a.executeTool(ctx, runner.ToolExecution{ID: id, Name: name, Params: params}, nil)
}

type mainExecutor struct {
	agent  *Agent
	events chan<- Event
}

func (e mainExecutor) ExecuteTool(ctx context.Context, call runner.ToolExecution) tools.Result {
	return e.agent.executeTool(ctx, call, e.events)
}

func (a *Agent) executeTool(ctx context.Context, call runner.ToolExecution, events chan<- Event) tools.Result {
	if err := ctx.Err(); err != nil {
		return tools.ErrorResult(err.Error())
	}
	id, name, params := call.ID, call.Name, call.Params
	if _, ok := a.tools.Get(name); !ok {
		return tools.ErrorResult(fmt.Sprintf("tool %q not found", name))
	}
	if name == skilltools.ToolLoad && events != nil {
		skillName, _ := params["name"].(string)
		if strings.TrimSpace(skillName) != "" {
			events <- Event{Type: EventSkillLoad, SkillName: strings.TrimSpace(skillName), SkillLoadStatus: "loading"}
		}
	}
	if a.shouldGuardTool(name) {
		// 各调用独立审核；用户确认通过独立回复通道配对，展示排队由客户端负责。
		result := a.guard.Check(ctx, name, params, a.buildGuardReviewContext(call))
		a.emitToolGuard(events, id, name, result)
		allowed := true
		if result.Decision == guard.Reject {
			allowed = false
		} else if result.Decision == guard.Confirm {
			allowed = a.confirmGuard(ctx, id, call, result, events)
		}
		// 取消与审核结果可能同时到达；取消后的批准不能继续执行工具。
		if err := ctx.Err(); err != nil {
			return tools.ErrorResult(err.Error())
		}
		if !allowed {
			if result.Decision == guard.Reject {
				return tools.ErrorResult("blocked: " + result.Reason)
			}
			return tools.ErrorResult("blocked: user rejected guard confirmation")
		}
	}
	if err := sensitiveReadError(name, params); err != "" {
		return tools.ErrorResult(err)
	}
	execCtx := ctx
	if name == skilltools.ToolLoad || name == skilltools.ToolStart {
		execCtx = contextWithSkillRuntime(ctx, a, events)
		if name == skilltools.ToolLoad {
			execCtx = skilltools.WithProjectCatalog(execCtx, a.ProjectSkills())
		}
	}
	if name == agenttools.ToolAskUser || name == agenttools.ToolSpawn {
		execCtx = agenttools.WithEvents(ctx, events)
		execCtx = agenttools.WithRuntime(execCtx, a)
	}
	if err := ctx.Err(); err != nil {
		return tools.ErrorResult(err.Error())
	}
	execStarted := time.Now()
	result := a.tools.Execute(execCtx, tools.Call{ID: id, Name: name, Params: params, Intent: call.Intent, AssistantContext: call.AssistantContext})
	// 工具耗时只统计 Guard 通过后的执行段，不含审批等待。
	result.Duration = time.Since(execStarted)
	result.DurationSet = true
	if events != nil {
		if skillName, ok := skilltools.LoadNotificationFromResult(name, params, result); ok {
			events <- Event{Type: EventSkillLoad, SkillName: skillName, SkillLoadStatus: "loaded"}
		}
	}
	if name == agenttools.ToolAskUser || name == agenttools.ToolSpawn || name == skilltools.ToolLoad || name == skilltools.ToolStart {
		return result
	}
	if !result.IsError {
		result.Content = guard.MaskSensitiveContent(result.Content)
	}
	return result
}

func (a *Agent) emitToolGuard(events chan<- Event, id string, name string, result *guard.GuardResult) {
	if events == nil || result == nil {
		return
	}
	// Guard 决策是工具执行前的安全来源，单独发事件，避免混入工具执行结果 metadata。
	events <- Event{Type: EventToolGuard, GuardToolCallID: id, GuardTool: name, GuardReadOnly: result.ReadOnly, GuardDecision: string(result.Decision), GuardSource: result.Source, GuardReason: result.Reason, GuardReviewCode: result.ReviewCode, GuardReviewMsg: result.ReviewMessage}
}

func (a *Agent) confirmGuard(ctx context.Context, id string, call runner.ToolExecution, result *guard.GuardResult, events chan<- Event) bool {
	name, params := call.Name, call.Params
	if events == nil {
		return false
	}
	replyCh := make(chan string, 1)
	runID := runIDFromContext(ctx)
	finish := a.beginSteeringInteraction(runID)
	defer finish()
	events <- Event{Type: EventGuardConfirm, GuardToolCallID: id, GuardTool: name, GuardParams: params, GuardReadOnly: result.ReadOnly, GuardReason: result.Reason, GuardReviewCode: result.ReviewCode, GuardReviewMsg: result.ReviewMessage, Reply: replyCh}
	select {
	case <-ctx.Done():
		return false
	case decision := <-replyCh:
		approved := strings.EqualFold(strings.TrimSpace(decision), "approve")
		finalDecision := guard.Reject
		finalReason := "user rejected guard confirmation"
		if approved {
			finalDecision = guard.Approve
			finalReason = result.Reason
		}
		// 用户确认会覆盖前置 LLM/兜底 Guard 行，让历史工具块记录最终批准来源。
		events <- Event{Type: EventToolGuard, GuardToolCallID: id, GuardTool: name, GuardReadOnly: result.ReadOnly, GuardDecision: string(finalDecision), GuardSource: "user", GuardReason: finalReason}
		return approved
	}
}

func runIDFromContext(ctx context.Context) string {
	execCtx, _ := tools.ExecutionContextFrom(ctx)
	return execCtx.RunID
}

func (a *Agent) ExecuteAskUserTool(ctx context.Context, params map[string]any) tools.Result {
	events, _ := agenttools.Events(ctx).(chan<- Event)
	if events == nil {
		return tools.ErrorResult("askuser requires main agent event stream")
	}
	question, _ := params["question"].(string)
	if question == "" {
		return tools.ErrorResult("question is required")
	}
	var options []string
	if o, ok := params["options"].([]any); ok {
		for _, v := range o {
			if s, ok := v.(string); ok {
				options = append(options, s)
			}
		}
	}
	allowCustom := true
	if v, ok := params["allow_custom"].(bool); ok {
		allowCustom = v
	}
	replyCh := make(chan string, 1)
	runID := runIDFromContext(ctx)
	finish := a.beginSteeringInteraction(runID)
	defer finish()
	events <- Event{Type: EventAskUser, Question: question, Options: options, AllowCustom: allowCustom, Reply: replyCh}
	select {
	case <-ctx.Done():
		return tools.ErrorResult("cancelled")
	case answer := <-replyCh:
		b, _ := json.Marshal(map[string]string{"answer": answer})
		return tools.TextResult(string(b))
	}
}

func (a *Agent) ExecuteSpawnTool(ctx context.Context, id string, params map[string]any) tools.Result {
	events, _ := agenttools.Events(ctx).(chan<- Event)
	if events == nil {
		return tools.ErrorResult("spawn requires main agent event stream")
	}
	task, _ := params["task"].(string)
	task = strings.TrimSpace(task)
	if task == "" {
		return tools.ErrorResult("task is required")
	}
	modelRef, _ := params["model"].(string)
	modelRef = strings.TrimSpace(modelRef)
	if modelRef == "" {
		return tools.ErrorResult("spawn requires explicit model. Choose one of: " + strings.Join(a.availableModelRefs(), ", "))
	}
	if a.router == nil {
		return tools.ErrorResult("spawn requires configured models, but no model router is available")
	}
	if _, err := a.router.Bind(modelRef); err != nil {
		return tools.ErrorResult(fmt.Sprintf("invalid spawn model %q. Choose one of: %s", modelRef, strings.Join(a.availableModelRefs(), ", ")))
	}
	if !a.router.IsSpawnableModel(a.modelRef, modelRef) {
		return tools.ErrorResult(fmt.Sprintf("spawn model %q is not available for session model %q. Choose one of: %s", modelRef, a.modelRef, strings.Join(a.availableModelRefs(), ", ")))
	}
	allowedTools, toolNames, errResult := a.buildSubtaskAllowedTools(params["tools"])
	if errResult.IsError {
		return errResult
	}
	toolDefs := a.buildSubtaskToolDefs(allowedTools)

	extraCtx, _ := params["context"].(string)
	env := getEnvInfoForWorkDir(a.cwd)
	toolsSummary := strings.Join(toolNames, ", ")
	if toolsSummary == "" {
		toolsSummary = "none"
	}
	subtaskPrompt, err := a.prompts.RenderSubtaskSystem(prompt.SubtaskPromptData{Task: task, Tools: toolsSummary, Context: extraCtx, OS: env["OS"], Arch: env["Arch"], WorkDir: env["WorkDir"], TimeZone: env["TimeZone"], Workspace: a.cfg.Guard.Workspace})
	if err != nil || subtaskPrompt == "" {
		subtaskPrompt = fmt.Sprintf("You are a Suna subtask. Complete the assigned task and return a concise result.\n\nTask:\n%s\n\nAvailable tools: %s", task, toolsSummary)
	}

	spawnID := id
	if spawnID == "" {
		spawnID = uuid.New().String()
	}
	binding, err := a.router.Bind(modelRef)
	if err != nil {
		return tools.ErrorResult(fmt.Sprintf("invalid spawn model %q: %v", modelRef, err))
	}
	ctx = model.WithBinding(ctx, binding)
	ctx = tools.MergeExecutionContext(ctx, tools.ExecutionContext{BoundaryID: "spawn:" + spawnID})
	r := a.newSubtaskRunner(events, spawnID, allowedTools, task)
	st := subtask.New(subtask.Request{ID: spawnID, Task: task, Binding: binding, Invocation: model.Invocation{SessionScope: model.SessionScope(a.sessionID)}, System: subtaskPrompt, ToolDefs: toolDefs})
	res, err := st.Run(ctx, r)
	if execCtx, ok := tools.ExecutionContextFrom(ctx); ok && a.tools != nil {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		if cleanupErr := a.tools.CleanupRun(cleanupCtx, execCtx); cleanupErr != nil {
			// subtask 结果保持原语义，清理 partial 通过安全结构化日志暴露。
			logging.Error("agent", "exec_subtask_cleanup_partial", nil, logging.Event{"session_id": execCtx.SessionID, "run_id": execCtx.RunID, "boundary_id": execCtx.BoundaryID})
		}
		cleanupCancel()
	}
	if err != nil && res.Status == "" {
		res = subtask.Result{
			Status: subtask.StatusFailed,
			Error:  err.Error(),
			SideEffects: subtask.SideEffects{
				Status:  subtask.SideEffectsUnknown,
				Summary: "Subtask failed before reporting side effects.",
			},
		}
	}
	out, _ := json.Marshal(spawnResultPayload(res))
	return spawnToolResult(string(out), res)
}

func spawnResultPayload(res subtask.Result) map[string]any {
	payload := map[string]any{
		"status":       res.Status,
		"result":       res.Text,
		"side_effects": res.SideEffects,
	}
	if strings.TrimSpace(res.Error) != "" {
		payload["error"] = res.Error
	}
	return payload
}

func spawnToolResult(content string, res subtask.Result) tools.Result {
	if res.Status != subtask.StatusFailed {
		return tools.TextResult(content)
	}
	errText := strings.TrimSpace(res.Error)
	if errText == "" {
		errText = strings.TrimSpace(res.Text)
	}
	if errText == "" {
		errText = "subtask failed"
	}
	return tools.Result{Content: content, Error: errText, IsError: true}
}

func (a *Agent) newSubtaskRunner(events chan<- Event, spawnID string, allowedTools map[string]bool, task string) *runner.Runner {
	return &runner.Runner{Compressor: a.compressor, Calibrator: a.calibrator, Executor: subtaskExecutor{agent: a, events: events, allowedTools: allowedTools, spawnID: spawnID, task: task}, Sink: subtaskSink{events: events, spawnID: spawnID}, UsageSink: a, Hooks: runner.Hooks{CleanToolParams: a.cleanToolParams}}
}

type subtaskExecutor struct {
	agent        *Agent
	events       chan<- Event
	allowedTools map[string]bool
	spawnID      string
	task         string // subtask 任务描述，注入 Guard Evidence 作为用户意图（长任务时不被扫描窗口挤出）
}

func (e subtaskExecutor) ExecuteTool(ctx context.Context, call runner.ToolExecution) tools.Result {
	if err := ctx.Err(); err != nil {
		return tools.ErrorResult(err.Error())
	}
	name, params := call.Name, call.Params
	spec, ok := e.agent.tools.Get(name)
	if !ok {
		return tools.ErrorResult(fmt.Sprintf("tool %q not found", name))
	}
	if !tools.CanGrantToSubtask(spec) {
		return tools.ErrorResult(fmt.Sprintf("tool %q is not available to subtasks", name))
	}
	if !e.allowedTools[name] {
		return tools.ErrorResult(fmt.Sprintf("tool %q not allowed for subtask", name))
	}
	if e.agent.shouldGuardTool(name) {
		eventID := e.namespaced(call.ID)
		result := e.agent.guard.Check(ctx, name, params, e.agent.buildSubtaskGuardReviewContext(call, e.task))
		e.agent.emitToolGuard(e.events, eventID, name, result)
		allowed := true
		if result.Decision == guard.Reject {
			allowed = false
		} else if result.Decision == guard.Confirm {
			allowed = e.agent.confirmGuard(ctx, eventID, call, result, e.events)
		}
		// 取消与审核结果可能同时到达；取消后的批准不能继续执行工具。
		if err := ctx.Err(); err != nil {
			return tools.ErrorResult(err.Error())
		}
		if !allowed {
			if result.Decision == guard.Reject {
				return tools.ErrorResult("blocked: " + result.Reason)
			}
			return tools.ErrorResult("blocked: user rejected guard confirmation")
		}
	}
	if err := sensitiveReadError(name, params); err != "" {
		return tools.ErrorResult(err)
	}
	if err := ctx.Err(); err != nil {
		return tools.ErrorResult(err.Error())
	}
	execStarted := time.Now()
	res := e.agent.tools.Execute(ctx, tools.Call{ID: call.ID, Name: name, Params: params, Intent: call.Intent, AssistantContext: call.AssistantContext})
	res.Duration = time.Since(execStarted)
	res.DurationSet = true
	if !res.IsError {
		res.Content = guard.MaskSensitiveContent(res.Content)
	}
	return res
}

func (e subtaskExecutor) namespaced(id string) string {
	if e.spawnID == "" {
		return id
	}
	return "spawn:" + e.spawnID + ":" + id
}

func (a *Agent) buildGuardReviewContext(call runner.ToolExecution) guard.ReviewContext {
	messages := call.WorkingMessages
	if len(messages) == 0 && a.working != nil {
		messages = memory.ModelMessages(a.working.Messages())
	}
	return guard.ReviewContext{Evidence: buildGuardEvidence(messages, guardExecutionRationale(call))}
}

func (a *Agent) buildSubtaskGuardReviewContext(call runner.ToolExecution, task string) guard.ReviewContext {
	// subtask 任务描述作为注入的用户意图：长任务（>64 条消息）时任务描述会被
	// Evidence 扫描窗口挤出，导致 Guard review 看不到用户意图而保守误判。
	return guard.ReviewContext{Evidence: buildGuardEvidence(call.WorkingMessages, guardExecutionRationale(call), task)}
}

func guardExecutionRationale(call runner.ToolExecution) string {
	intent := strings.TrimSpace(call.Intent)
	context := strings.TrimSpace(call.AssistantContext)
	if intent == "" {
		return trimForGuard(context, 520)
	}
	if context == "" || context == intent {
		return trimForGuard(intent, 520)
	}
	return trimForGuard("Current step: "+intent+"\nAgent plan: "+context, 520)
}

func trimForGuard(s string, max int) string {
	return trimForGuardMiddle(s, max)
}

func (a *Agent) shouldGuardTool(name string) bool {
	if a == nil || a.tools == nil {
		// 工具目录不可用时保持保守：未知工具默认需要 Guard。
		return true
	}
	spec, ok := a.tools.Get(name)
	if !ok {
		return true
	}
	return tools.ShouldGuard(spec)
}

func sensitiveReadError(name string, params map[string]any) string {
	if params == nil {
		return ""
	}
	switch name {
	case "readfile":
		path, _ := params["path"].(string)
		if sensitive, reason := guard.IsSensitivePath(path); sensitive {
			return fmt.Sprintf("blocked: sensitive file (%s). Reading credential/secret files is not allowed.", reason)
		}
	case "read_image":
		// read_image 的本地路径分支同样受敏感路径规则约束；URL 与 attachment 引用不受影响。
		source, _ := params["source"].(string)
		if strings.HasPrefix(source, "attachment:") || strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") {
			return ""
		}
		if sensitive, reason := guard.IsSensitivePath(source); sensitive {
			return fmt.Sprintf("blocked: sensitive file (%s). Reading credential/secret files is not allowed.", reason)
		}
	}
	return ""
}

type subtaskSink struct {
	events  chan<- Event
	spawnID string
}

// subtaskSink 只把子任务工具事件转发到主会话；状态、文本流和 reasoning 已由 spawn 结果摘要承载。
func (s subtaskSink) Status(status runner.StatusEvent) {}
func (s subtaskSink) Stream(content string)            {}
func (s subtaskSink) Reasoning(content string)         {}

// 子任务 usage 只落库，不进入主 TUI token 展示。
func (s subtaskSink) Usage(usage runner.UsageEvent) {}
func (s subtaskSink) ToolCall(call runner.ToolCallEvent) {
	s.events <- Event{Type: EventToolCall, ToolCallID: s.namespaced(call.ID), ToolName: call.Name, ToolParams: call.Params, ToolIntent: call.Intent}
}
func (s subtaskSink) ToolResult(result runner.ToolResultEvent) {
	s.events <- Event{Type: EventToolResult, ToolCallID: s.namespaced(result.ID), ToolName: result.Name, ToolResult: result.Result, ToolError: result.Error, ToolMetadata: result.Metadata, ToolDuration: result.Duration, ToolDurationSet: result.HasDuration}
}
func (s subtaskSink) namespaced(id string) string {
	return "spawn:" + s.spawnID + ":" + id
}

func (a *Agent) buildSubtaskAllowedTools(value any) (map[string]bool, []string, tools.Result) {
	toolNames := parseStringList(value)
	allowed := make(map[string]bool, len(toolNames))
	ordered := make([]string, 0, len(toolNames))
	for _, name := range toolNames {
		name = strings.TrimSpace(name)
		if name == "" || allowed[name] {
			continue
		}
		spec, ok := a.tools.Get(name)
		if !ok || !tools.CanGrantToSubtask(spec) {
			return nil, nil, tools.ErrorResult(fmt.Sprintf("invalid spawn tool %q. Choose from: %s", name, strings.Join(a.availableSpawnTools(), ", ")))
		}
		allowed[name] = true
		ordered = append(ordered, name)
	}
	sort.Strings(ordered)
	return allowed, ordered, tools.Result{}
}

func (a *Agent) buildSubtaskToolDefs(allowed map[string]bool) []model.ToolDef {
	if len(allowed) == 0 || a == nil || a.tools == nil {
		return nil
	}
	all := a.tools.ToolDefs(withIntentParameter)
	defs := make([]model.ToolDef, 0, len(allowed))
	for _, def := range all {
		if allowed[def.Name] {
			defs = append(defs, def)
		}
	}
	return defs
}

func (a *Agent) cleanToolParams(name string, params map[string]any) (map[string]any, string) {
	intent := consumeToolIntent(params)
	allowed := a.toolParamKeys(name)
	if len(allowed) == 0 {
		return params, intent
	}
	return filterParams(params, allowed), intent
}

func filterParams(params map[string]any, allowed map[string]bool) map[string]any {
	clean := make(map[string]any, len(params))
	for k, v := range params {
		if allowed[k] {
			clean[k] = v
		}
	}
	return clean
}

func (a *Agent) toolParamKeys(name string) map[string]bool {
	if spec, ok := a.tools.Get(name); ok {
		return schemaPropertyKeys(spec.Parameters)
	}
	return nil
}

func consumeToolIntent(params map[string]any) string {
	if params == nil {
		return ""
	}
	intent, _ := params["intent"].(string)
	delete(params, "intent")
	return strings.TrimSpace(intent)
}

func parseStringList(value any) []string {
	switch v := value.(type) {
	case []any:
		items := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				items = append(items, strings.TrimSpace(s))
			}
		}
		return items
	case []string:
		items := make([]string, 0, len(v))
		for _, s := range v {
			if strings.TrimSpace(s) != "" {
				items = append(items, strings.TrimSpace(s))
			}
		}
		return items
	default:
		return nil
	}
}

func (a *Agent) availableModelRefs() []string {
	if a.router == nil {
		return nil
	}
	refs := a.router.ListSpawnableModels(a.modelRef)
	sort.Strings(refs)
	return refs
}

func (a *Agent) availableSpawnTools() []string {
	if a.tools == nil {
		return nil
	}
	specs := a.tools.Specs()
	filtered := make([]string, 0, len(specs))
	for _, spec := range specs {
		if tools.CanGrantToSubtask(spec) {
			filtered = append(filtered, spec.Name)
		}
	}
	sort.Strings(filtered)
	return filtered
}

func (a *Agent) guardLLMReview(ctx context.Context, req guard.ReviewRequest) (string, error) {
	params := req.ParamsJSON
	paramsTruncated := req.ParamsTruncated
	reviewPrompt, err := a.prompts.RenderGuardReview(prompt.GuardReviewData{
		ToolName:        req.ToolName,
		ToolParams:      params,
		ParamsTruncated: paramsTruncated,
		Target:          req.Target,
		Evidence:        req.Context.Evidence,
	})
	if err != nil {
		return "", err
	}
	binding := model.BindingFromContext(ctx)
	if binding == nil {
		return "", fmt.Errorf("guard review requires model binding")
	}
	request := &model.CompletionRequest{Model: binding.ModelID(), Invocation: model.Invocation{SessionScope: model.SessionScope(a.sessionID)}, Purpose: "guard_review", RequestID: uuid.New().String(), System: "Reply with JSON only.", Messages: []model.Message{model.NewTextMessage(model.RoleUser, reviewPrompt)}}
	ch, err := binding.Complete(ctx, *request)
	if err != nil {
		return "", err
	}
	out, usage, timing, err := readGuardReviewStream(ctx, ch, model.LLMGuardReviewTimeout)
	if usage != nil {
		// chunk 上的 Timing 与日志 goroutine 共享，落库前复制，避免并发写产生竞态。
		var recorded model.RequestTiming
		if timing != nil {
			recorded = *timing
		}
		recorded.Purpose = request.Purpose
		a.RecordUsage(context.WithoutCancel(ctx), binding.ModelID(), usage, recorded)
	}
	return out, err
}

func readGuardReviewStream(ctx context.Context, ch <-chan model.Chunk, timeout time.Duration) (string, *model.Usage, *model.RequestTiming, error) {
	// Guard review 只需要短 JSON；长时间无响应时 fail-closed 拒绝，不能阻塞工具执行链路。
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	resetTimer := func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(timeout)
	}

	var result strings.Builder
	var usage *model.Usage
	var timing *model.RequestTiming
	for {
		select {
		case chunk, ok := <-ch:
			if !ok {
				return result.String(), usage, timing, nil
			}
			resetTimer()
			if chunk.Timing != nil {
				timing = chunk.Timing
			}
			if chunk.Usage != nil {
				usage = chunk.Usage
			}
			if chunk.Error != nil {
				return "", usage, timing, chunk.Error
			}
			if chunk.Content != "" {
				result.WriteString(chunk.Content)
			}
			if chunk.Done {
				return result.String(), usage, timing, nil
			}
		case <-timer.C:
			return "", usage, timing, fmt.Errorf("guard review LLM stream timeout")
		case <-ctx.Done():
			return "", usage, timing, ctx.Err()
		}
	}
}
