package model

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	openai "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

type OpenAIChatAdapter struct {
	client          openai.Client
	model           string
	contextWindow   int
	maxOutputTokens int
	media           MediaResolver
	cacheNamespace  string
}

func NewOpenAIChatAdapter(spec AdapterSpec, deps AdapterDependencies) *OpenAIChatAdapter {
	httpClient := compatibleHTTPClient(&http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}})
	// 关闭 SDK 隐式重试，避免一次 Suna Complete 在上游产生多次不可见请求；
	// 未来如需重试应由 Suna 自己实现并记录日志。
	opts := []option.RequestOption{option.WithAPIKey(spec.APIKey), option.WithHTTPClient(httpClient), option.WithMaxRetries(0)}
	if spec.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(spec.BaseURL))
	}
	return &OpenAIChatAdapter{client: openai.NewClient(opts...), model: spec.ModelID, contextWindow: spec.ContextWindow, maxOutputTokens: spec.MaxOutputTokens, media: deps.MediaResolver, cacheNamespace: promptCacheNamespace("openai-chat", spec.BaseURL, spec.ModelID)}
}

func (p *OpenAIChatAdapter) Complete(ctx context.Context, req CompletionRequest) (<-chan Chunk, error) {
	if p.maxOutputTokens <= 0 {
		return nil, fmt.Errorf("max_output_tokens is required for model %q", p.model)
	}
	maxTokens := p.resolveMaxTokens(req.MaxTokens)

	messages, err := p.buildMessages(ctx, &req)
	if err != nil {
		return nil, err
	}
	params := openai.ChatCompletionNewParams{
		Model:     openai.ChatModel(p.model),
		Messages:  messages,
		MaxTokens: openai.Int(int64(maxTokens)),
		StreamOptions: openai.ChatCompletionStreamOptionsParam{
			IncludeUsage: openai.Bool(true),
		},
	}
	if cacheKey := promptCacheKey(p.cacheNamespace, req.Invocation.SessionScope, req.Purpose); cacheKey != "" {
		params.PromptCacheKey = openai.String(cacheKey)
	}
	if req.Temperature != nil {
		params.Temperature = openai.Float(*req.Temperature)
	}
	if tools := p.buildTools(req.Tools); len(tools) > 0 {
		params.Tools = tools
		params.ParallelToolCalls = openai.Bool(true)
	}
	opts, err := openAIReasoningFieldOptions(req.Reasoning, chatGeneratedKeys())
	if err != nil {
		return nil, err
	}

	if scope := req.Invocation.SessionScope; scope != "" {
		opts = append(opts, option.WithHeader(sessionIDHeader, scope))
	}

	ch := make(chan Chunk, adapterChunkBuffer)
	go func() {
		defer close(ch)
		clock := NewRequestClock()
		clock.Start()
		stream := p.client.Chat.Completions.NewStreaming(ctx, params, opts...)
		defer stream.Close()

		var usage *Usage
		var finish *FinishInfo
		var toolCallsAcc map[int]*chatToolCallAccum
		for stream.Next() {
			chunk := stream.Current()
			if chunk.JSON.Usage.Valid() {
				u := chunk.Usage
				usage = &Usage{InputTokens: int(u.PromptTokens), OutputTokens: int(u.CompletionTokens), TotalTokens: int(u.TotalTokens), CacheReadTokens: int(u.PromptTokensDetails.CachedTokens), ReasoningTokens: int(u.CompletionTokensDetails.ReasoningTokens)}
			}
			if len(chunk.Choices) == 0 {
				continue
			}
			choice := chunk.Choices[0]
			if choice.FinishReason != "" {
				finish = &FinishInfo{Reason: choice.FinishReason, NativeReason: choice.FinishReason}
			}
			if choice.Delta.Content != "" {
				clock.ObserveContent()
				ch <- Chunk{Content: choice.Delta.Content, Done: false}
			}
			if reasoning := chatReasoningContent(choice.Delta); reasoning != "" {
				clock.ObserveReasoning()
				ch <- Chunk{ReasoningContent: reasoning, Done: false}
			}
			if len(choice.Delta.ToolCalls) > 0 {
				// 工具调用 delta 是真实模型输出；可在合并前计时，避免把聚合 chunk 的发出时间当成首 token。
				clock.ObserveContent()
			}
			mergeChatToolDeltas(choice.Delta.ToolCalls, &toolCallsAcc)
		}
		if err := stream.Err(); err != nil {
			ch <- Chunk{Done: true, Error: modelErrorFromProvider(err, "openai-compatible", p.model), Timing: clock.Timing(usage)}
			return
		}
		timing := clock.Timing(usage)
		toolCalls := accumulateChatToolCalls(toolCallsAcc)
		if len(toolCalls) > 0 {
			ch <- Chunk{ToolCalls: toolCalls, Done: false}
		}
		if usage != nil {
			ch <- Chunk{Done: true, Usage: usage, Finish: finish, Timing: timing}
			return
		}
		ch <- Chunk{Done: true, Finish: finish, Timing: timing}
	}()
	return ch, nil
}

func chatGeneratedKeys() map[string]bool {
	return map[string]bool{"model": true, "messages": true, "max_tokens": true, "temperature": true, "stream": true, "stream_options": true, "tools": true, "prompt_cache_key": true}
}

func chatReasoningContent(delta openai.ChatCompletionChunkChoiceDelta) string {
	if reasoning := chatReasoningTextField(delta.JSON.ExtraFields["reasoning_content"]); reasoning != "" {
		return reasoning
	}
	return chatReasoningDetails(delta.JSON.ExtraFields["reasoning_details"])
}

func chatReasoningTextField(field interface{ Raw() string }) string {
	if field == nil || field.Raw() == "" || field.Raw() == "null" {
		return ""
	}
	var value string
	if err := json.Unmarshal([]byte(field.Raw()), &value); err != nil {
		return ""
	}
	return value
}

func chatReasoningDetails(field interface{ Raw() string }) string {
	if field == nil || field.Raw() == "" || field.Raw() == "null" {
		return ""
	}
	var details []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(field.Raw()), &details); err != nil {
		return ""
	}
	var parts []string
	for _, detail := range details {
		if detail.Text == "" {
			continue
		}
		if detail.Type != "" && detail.Type != "reasoning.text" {
			continue
		}
		parts = append(parts, detail.Text)
	}
	return strings.Join(parts, "")
}

func (p *OpenAIChatAdapter) EstimateTokens(text string) int { return len(text) / 4 }

func (p *OpenAIChatAdapter) ContextWindow() int { return p.contextWindow }

func (p *OpenAIChatAdapter) MaxOutputTokens() int {
	return p.maxOutputTokens
}

func (p *OpenAIChatAdapter) resolveMaxTokens(m int) int {
	if m > 0 && m < p.maxOutputTokens {
		return m
	}
	return p.maxOutputTokens
}

func (p *OpenAIChatAdapter) buildMessages(ctx context.Context, req *CompletionRequest) ([]openai.ChatCompletionMessageParamUnion, error) {
	msgs := make([]openai.ChatCompletionMessageParamUnion, 0, len(req.Messages)+1)
	if req.System != "" {
		msgs = append(msgs, openai.SystemMessage(req.System))
	}
	if state := FormatSessionStateForModel(req.SessionState); state != "" {
		msgs = append(msgs, openai.UserMessage(state))
	}
	for _, m := range req.Messages {
		switch m.Role {
		case RoleUser:
			msg, ok, err := p.buildChatUserMessage(ctx, m)
			if err != nil {
				return nil, err
			}
			if ok {
				msgs = append(msgs, msg)
			}
		case RoleAssistant:
			msgs = append(msgs, buildChatAssistantMessage(m))
		case RoleTool:
			msgs = append(msgs, openai.ToolMessage(m.Text(), m.ToolCallID))
		}
	}
	return msgs, nil
}

func (p *OpenAIChatAdapter) buildChatUserMessage(ctx context.Context, m Message) (openai.ChatCompletionMessageParamUnion, bool, error) {
	if !hasImagePart(m.Content) {
		return openai.UserMessage(m.Text()), true, nil
	}
	parts := make([]openai.ChatCompletionContentPartUnionParam, 0, len(m.Content))
	for _, c := range m.Content {
		switch c.Type {
		case ContentText:
			if c.Text != "" {
				parts = append(parts, openai.TextContentPart(c.Text))
			}
		case ContentImage:
			imageURL, err := p.openAIImageURL(ctx, c)
			if err != nil {
				return openai.ChatCompletionMessageParamUnion{}, false, err
			}
			if imageURL != "" {
				parts = append(parts, openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{URL: imageURL}))
			}
		}
	}
	if len(parts) == 0 && m.TextContent != "" {
		parts = append(parts, openai.TextContentPart(m.TextContent))
	}
	// 纯图片消息可能在过滤缺失来源后为空，不能向服务端发送空内容。
	if len(parts) == 0 {
		return openai.ChatCompletionMessageParamUnion{}, false, nil
	}
	return openai.UserMessage(parts), true, nil
}

func buildChatAssistantMessage(m Message) openai.ChatCompletionMessageParamUnion {
	msg := openai.AssistantMessage(m.Text())
	if len(m.ToolCalls) == 0 || msg.OfAssistant == nil {
		return msg
	}
	msg.OfAssistant.ToolCalls = make([]openai.ChatCompletionMessageToolCallUnionParam, 0, len(m.ToolCalls))
	for _, tc := range m.ToolCalls {
		msg.OfAssistant.ToolCalls = append(msg.OfAssistant.ToolCalls, openai.ChatCompletionMessageToolCallUnionParam{OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
			ID: tc.ID,
			Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{
				Name:      tc.Name,
				Arguments: tc.Arguments,
			},
		}})
	}
	return msg
}

func hasImagePart(blocks []ContentBlock) bool {
	for _, b := range blocks {
		if b.Type == ContentImage && b.Media != nil {
			return true
		}
	}
	return false
}

func (p *OpenAIChatAdapter) openAIImageURL(ctx context.Context, block ContentBlock) (string, error) {
	if block.Media == nil || p.media == nil {
		return "", fmt.Errorf("image media resolver is unavailable")
	}
	resolved, err := p.media.Resolve(ctx, *block.Media, ResolveAsBase64)
	if err != nil {
		return "", err
	}
	if resolved.Missing {
		return "", nil
	}
	if resolved.URL != "" {
		return resolved.URL, nil
	}
	if resolved.Base64 == "" {
		return "", fmt.Errorf("resolved image is empty")
	}
	mimeType := resolved.MimeType
	if mimeType == "" {
		mimeType = "image/png"
	}
	return "data:" + mimeType + ";base64," + resolved.Base64, nil
}

func (p *OpenAIChatAdapter) buildTools(tools []ToolDef) []openai.ChatCompletionToolUnionParam {
	if len(tools) == 0 {
		return nil
	}
	result := make([]openai.ChatCompletionToolUnionParam, 0, len(tools))
	for _, t := range tools {
		result = append(result, openai.ChatCompletionFunctionTool(openai.FunctionDefinitionParam{Name: t.Name, Description: openai.String(t.Description), Parameters: openai.FunctionParameters(t.Parameters)}))
	}
	return result
}

type chatToolCallAccum struct {
	ID, Name  string
	Arguments strings.Builder
}

func mergeChatToolDeltas(toolCalls []openai.ChatCompletionChunkChoiceDeltaToolCall, acc *map[int]*chatToolCallAccum) {
	for _, tc := range toolCalls {
		if *acc == nil {
			*acc = make(map[int]*chatToolCallAccum)
		}
		idx := int(tc.Index)
		existing, ok := (*acc)[idx]
		if !ok {
			existing = &chatToolCallAccum{}
			(*acc)[idx] = existing
		}
		if tc.ID != "" {
			existing.ID = tc.ID
		}
		if tc.Function.Name != "" {
			existing.Name = tc.Function.Name
		}
		if tc.Function.Arguments != "" {
			existing.Arguments.WriteString(tc.Function.Arguments)
		}
	}
}

func accumulateChatToolCalls(acc map[int]*chatToolCallAccum) []ToolCall {
	indexes := make([]int, 0, len(acc))
	for idx := range acc {
		indexes = append(indexes, idx)
	}
	sort.Ints(indexes)
	result := make([]ToolCall, 0, len(acc))
	for _, idx := range indexes {
		tc := acc[idx]
		if tc.Name == "" {
			continue
		}
		id := tc.ID
		if id == "" {
			id = fmt.Sprintf("call_%d", idx)
		}
		result = append(result, ToolCall{ID: id, Name: tc.Name, Arguments: tc.Arguments.String()})
	}
	return result
}
