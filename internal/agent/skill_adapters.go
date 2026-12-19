package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/alanchenchen/suna/internal/model"
	"github.com/alanchenchen/suna/internal/prompt"
	"github.com/alanchenchen/suna/internal/skill"
)

type agentSkillReviewer struct{}

type agentSkillPrompter struct{}

func emitSkillReviewEvent(ctx context.Context, name, status, review, errText string) {
	events := skillEventsFromContext(ctx)
	if events == nil {
		return
	}
	events <- Event{Type: EventSkillReview, SkillName: name, SkillReviewStatus: status, SkillReview: review, Content: errText}
}

func (agentSkillReviewer) ReviewSkill(ctx context.Context, req skill.LLMReviewRequest) (string, error) {
	emitSkillReviewEvent(ctx, req.Name, "running", "", "")
	ag := skillAgentFromContext(ctx)
	if ag == nil || ag.router == nil {
		emitSkillReviewEvent(ctx, req.Name, "error", "", "skill review requires configured agent model")
		return "", fmt.Errorf("skill review requires configured agent model")
	}
	files := make([]prompt.SkillReviewFile, 0, len(req.Files))
	for _, file := range req.Files {
		files = append(files, prompt.SkillReviewFile{Path: file.Path, Content: file.Content, Truncated: file.Truncated})
	}
	reviewPrompt, err := ag.prompts.RenderSkillReview(prompt.SkillReviewData{Name: req.Name, Description: req.Description, Reasons: req.Reasons, Files: files, UserRequest: ag.working.LastUserText()})
	if err != nil {
		emitSkillReviewEvent(ctx, req.Name, "error", "", err.Error())
		return "", err
	}
	binding := model.BindingFromContext(ctx)
	if binding == nil {
		err := fmt.Errorf("skill review requires model binding")
		emitSkillReviewEvent(ctx, req.Name, "error", "", err.Error())
		return "", err
	}
	request := &model.CompletionRequest{Model: binding.ModelID(), Invocation: model.Invocation{SessionScope: model.SessionScope(ag.sessionID)}, Purpose: "skill_review", RequestID: uuid.New().String(), System: "You are reviewing an Agent Skill. Be concise, practical, and safety-focused.", Messages: []model.Message{model.NewTextMessage(model.RoleUser, reviewPrompt)}}
	ch, err := binding.Complete(ctx, *request)
	if err != nil {
		emitSkillReviewEvent(ctx, req.Name, "error", "", err.Error())
		return "", err
	}
	out, usage, timing, err := model.ReadStreamTextWithIdle(ctx, ch, model.LLMSkillReviewTimeout, "skill review LLM stream timeout")
	if usage != nil {
		// chunk 上的 Timing 与日志 goroutine 共享，落库前复制，避免并发写产生竞态。
		var recorded model.RequestTiming
		if timing != nil {
			recorded = *timing
		}
		recorded.Purpose = request.Purpose
		ag.RecordUsage(context.WithoutCancel(ctx), binding.ModelID(), usage, recorded)
	}
	if err != nil {
		emitSkillReviewEvent(ctx, req.Name, "error", "", err.Error())
		return "", err
	}
	out = strings.TrimSpace(out)
	emitSkillReviewEvent(ctx, req.Name, "done", out, "")
	return out, nil
}

func (agentSkillPrompter) AskChoice(ctx context.Context, question string, options []string) (string, error) {
	ag := skillAgentFromContext(ctx)
	if ag == nil {
		return "", fmt.Errorf("skill workflow requires main agent context")
	}
	events := skillEventsFromContext(ctx)
	if events == nil {
		return "", fmt.Errorf("skill workflow requires main agent event stream")
	}
	replyCh := make(chan string, 1)
	runID := runIDFromContext(ctx)
	finish := ag.beginSteeringInteraction(runID)
	defer finish()
	events <- Event{Type: EventAskUser, Question: question, Options: append([]string(nil), options...), AllowCustom: false, Reply: replyCh}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case answer := <-replyCh:
		return answer, nil
	}
}

type skillRuntimeContextKey struct{}
type skillRuntimeEventsContextKey struct{}

func contextWithSkillRuntime(ctx context.Context, a *Agent, events chan<- Event) context.Context {
	ctx = context.WithValue(ctx, skillRuntimeContextKey{}, a)
	return context.WithValue(ctx, skillRuntimeEventsContextKey{}, events)
}

func skillAgentFromContext(ctx context.Context) *Agent {
	if a, ok := ctx.Value(skillRuntimeContextKey{}).(*Agent); ok {
		return a
	}
	return nil
}

func skillEventsFromContext(ctx context.Context) chan<- Event {
	if ch, ok := ctx.Value(skillRuntimeEventsContextKey{}).(chan<- Event); ok {
		return ch
	}
	return nil
}
