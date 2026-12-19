package model

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/alanchenchen/suna/internal/config"
	anthropic "github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
)

type AnthropicAdapter struct {
	client          *anthropic.Client
	model           string
	contextWindow   int
	maxOutputTokens int
	media           MediaResolver
}

func NewAnthropicAdapter(spec AdapterSpec, deps AdapterDependencies) *AnthropicAdapter {
	httpClient := compatibleHTTPClient(&http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}})
	// 关闭 SDK 隐式重试，避免一次 Suna Complete 在上游产生多次不可见请求；
	// 未来如需重试应由 Suna 自己实现并记录日志。
	opts := []option.RequestOption{option.WithHTTPClient(httpClient), option.WithMaxRetries(0)}
	// Anthropic 兼容端点的静态凭据头不统一；默认保持官方 X-Api-Key，
	// Bearer 与双头模式必须由用户显式选择，禁止按 endpoint 猜测或在 401 后隐式重试。
	switch spec.AuthMode {
	case config.AuthModeBearer:
		opts = append(opts, option.WithAuthToken(spec.APIKey))
	case config.AuthModeBoth:
		opts = append(opts, option.WithAPIKey(spec.APIKey), option.WithAuthToken(spec.APIKey))
	default:
		opts = append(opts, option.WithAPIKey(spec.APIKey))
	}
	if spec.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(spec.BaseURL))
	}
	client := anthropic.NewClient(opts...)
	return &AnthropicAdapter{
		client:          &client,
		model:           spec.ModelID,
		contextWindow:   spec.ContextWindow,
		maxOutputTokens: spec.MaxOutputTokens,
		media:           deps.MediaResolver,
	}
}

func (p *AnthropicAdapter) Complete(ctx context.Context, req CompletionRequest) (<-chan Chunk, error) {
	if p.maxOutputTokens <= 0 {
		return nil, fmt.Errorf("max_output_tokens is required for model %q", p.model)
	}
	maxTokens := p.resolveMaxTokens(req.MaxTokens)

	messages, buildErr := p.buildMessages(ctx, &req)
	if buildErr != nil {
		return nil, buildErr
	}
	tools := p.buildTools(req.Tools)

	modelName := p.model
	params := anthropic.MessageNewParams{
		Model:     modelName,
		MaxTokens: int64(maxTokens),
		Messages:  messages,
	}
	if req.System != "" {
		params.System = []anthropic.TextBlockParam{{Text: req.System}}
	}
	if len(tools) > 0 {
		params.Tools = tools
	}
	if req.Temperature != nil {
		params.Temperature = anthropic.Float(*req.Temperature)
	}
	opts, err := anthropicReasoningFieldOptions(req.Reasoning, anthropicGeneratedKeys())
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
		stream := p.client.Messages.NewStreaming(ctx, params, opts...)
		defer stream.Close()

		var usage *Usage
		var finish *FinishInfo
		toolCalls := map[int64]*anthropicToolCallAccum{}

		for stream.Next() {
			event := stream.Current()
			switch event.Type {
			case "message_start":
				start := event.AsMessageStart()
				usage = anthropicUsageFromMessage(start.Message.Usage)
			case "message_delta":
				delta := event.AsMessageDelta()
				usage = mergeAnthropicUsage(usage, anthropicUsageFromDelta(delta.Usage))
				if delta.Delta.StopReason != "" || delta.Delta.StopSequence != "" {
					finish = &FinishInfo{Reason: string(delta.Delta.StopReason), NativeReason: string(delta.Delta.StopReason), StopSequence: delta.Delta.StopSequence}
				}
			case "content_block_start":
				start := event.AsContentBlockStart()
				block := start.ContentBlock
				switch block.Type {
				case "text":
					if block.Text != "" {
						clock.ObserveContent()
						ch <- Chunk{Content: block.Text, Done: false}
					}
				case "thinking":
					clock.ObserveReasoning()
					if block.Thinking != "" {
						ch <- Chunk{ReasoningContent: block.Thinking, Done: false}
					}
				case "redacted_thinking":
					// 不透明 thinking 块是真实生成的一段思考；发生在流中时会计入首末 token 区间，但不产生可见文本。
					clock.ObserveReasoning()
				case "tool_use":
					clock.ObserveContent()
					call := &anthropicToolCallAccum{ID: block.ID, Name: block.Name}
					if block.Input != nil {
						if b, err := json.Marshal(block.Input); err == nil && string(b) != "{}" {
							call.InitialArguments = string(b)
						}
					}
					toolCalls[start.Index] = call
				}
			case "content_block_delta":
				delta := event.AsContentBlockDelta()
				switch delta.Delta.Type {
				case "text_delta":
					if delta.Delta.Text != "" {
						clock.ObserveContent()
						ch <- Chunk{Content: delta.Delta.Text, Done: false}
					}
				case "thinking_delta":
					if delta.Delta.Thinking != "" {
						clock.ObserveReasoning()
						ch <- Chunk{ReasoningContent: delta.Delta.Thinking, Done: false}
					}
				case "input_json_delta":
					if delta.Delta.PartialJSON != "" {
						clock.ObserveContent()
					}
					call := toolCalls[delta.Index]
					if call == nil {
						call = &anthropicToolCallAccum{}
						toolCalls[delta.Index] = call
					}
					call.Arguments.WriteString(delta.Delta.PartialJSON)
				}
			}
		}

		if err := stream.Err(); err != nil {
			ch <- Chunk{Done: true, Error: modelErrorFromProvider(err, "anthropic", modelName), Timing: clock.Timing(usage)}
			return
		}
		timing := clock.Timing(usage)

		calls := anthropicAccumulatedToolCalls(toolCalls)
		if len(calls) > 0 {
			ch <- Chunk{ToolCalls: calls, Done: false}
		}
		if usage != nil {
			ch <- Chunk{Done: true, Usage: usage, Finish: finish, Timing: timing}
			return
		}
		ch <- Chunk{Done: true, Finish: finish, Timing: timing}
	}()

	return ch, nil
}

func anthropicGeneratedKeys() map[string]bool {
	return map[string]bool{"model": true, "max_tokens": true, "messages": true, "system": true, "tools": true, "stream": true, "temperature": true}
}

type anthropicToolCallAccum struct {
	ID               string
	Name             string
	InitialArguments string
	Arguments        strings.Builder
}

func anthropicAccumulatedToolCalls(acc map[int64]*anthropicToolCallAccum) []ToolCall {
	if len(acc) == 0 {
		return nil
	}
	indexes := make([]int64, 0, len(acc))
	for index := range acc {
		indexes = append(indexes, index)
	}
	sort.Slice(indexes, func(i, j int) bool { return indexes[i] < indexes[j] })

	calls := make([]ToolCall, 0, len(indexes))
	for _, index := range indexes {
		call := acc[index]
		if call == nil || call.ID == "" || call.Name == "" {
			continue
		}
		args := call.Arguments.String()
		if args == "" {
			args = call.InitialArguments
		}
		if strings.TrimSpace(args) == "" {
			args = "{}"
		}
		calls = append(calls, ToolCall{ID: call.ID, Name: call.Name, Arguments: args})
	}
	return calls
}

func anthropicUsageFromMessage(u anthropic.Usage) *Usage {
	return anthropicUsage(int(u.InputTokens), int(u.CacheCreationInputTokens), int(u.CacheReadInputTokens), int(u.OutputTokens))
}

func anthropicUsageFromDelta(u anthropic.MessageDeltaUsage) *Usage {
	return anthropicUsage(int(u.InputTokens), int(u.CacheCreationInputTokens), int(u.CacheReadInputTokens), int(u.OutputTokens))
}

func mergeAnthropicUsage(prev, next *Usage) *Usage {
	if prev == nil {
		return next
	}
	if next == nil {
		return prev
	}
	merged := *next
	if merged.InputTokens == 0 {
		merged.InputTokens = prev.InputTokens
	}
	if merged.CacheReadTokens == 0 {
		merged.CacheReadTokens = prev.CacheReadTokens
	}
	if merged.CacheCreationTokens == 0 {
		merged.CacheCreationTokens = prev.CacheCreationTokens
	}
	if merged.TotalTokens == merged.OutputTokens && merged.InputTokens > 0 {
		merged.TotalTokens = merged.InputTokens + merged.OutputTokens
	}
	return &merged
}

func anthropicUsage(inputTokens, cacheCreationTokens, cacheReadTokens, outputTokens int) *Usage {
	inputTotal := inputTokens + cacheCreationTokens + cacheReadTokens
	return &Usage{
		InputTokens:         inputTotal,
		OutputTokens:        outputTokens,
		CacheReadTokens:     cacheReadTokens,
		CacheCreationTokens: cacheCreationTokens,
		TotalTokens:         inputTotal + outputTokens,
	}
}

func (p *AnthropicAdapter) EstimateTokens(text string) int {
	return len(text) / 4
}

func (p *AnthropicAdapter) ContextWindow() int { return p.contextWindow }

func (p *AnthropicAdapter) MaxOutputTokens() int {
	return p.maxOutputTokens
}

func (p *AnthropicAdapter) resolveMaxTokens(m int) int {
	if m > 0 && m < p.maxOutputTokens {
		return m
	}
	return p.maxOutputTokens
}

func (p *AnthropicAdapter) buildMessages(ctx context.Context, req *CompletionRequest) ([]anthropic.MessageParam, error) {
	msgs := make([]anthropic.MessageParam, 0, len(req.Messages)+1)
	if state := FormatSessionStateForModel(req.SessionState); state != "" {
		msgs = append(msgs, anthropic.NewUserMessage(anthropic.NewTextBlock(state)))
	}
	for i := 0; i < len(req.Messages); i++ {
		m := req.Messages[i]
		switch m.Role {
		case RoleUser:
			blocks, err := p.buildUserBlocks(ctx, m)
			if err != nil {
				return nil, err
			}
			// 纯图片消息在省略失效来源后可能为空，不能生成空协议消息。
			if len(blocks) == 0 && hasImagePart(m.Content) {
				continue
			}
			// Anthropic 协议要求相邻 user 消息合并为一条（如 read_image 注入的图片消息紧跟 tool result）；
			// 后续 user 消息的块追加到上一条，避免出现连续 user 消息导致请求被拒。
			// SessionState 注入的消息是内部上下文，不与历史第一条 user 合并，保持状态块独立。
			stateOnly := req.SessionState != "" && len(msgs) == 1
			if len(msgs) > 0 && msgs[len(msgs)-1].Role == anthropic.MessageParamRoleUser && !stateOnly {
				last := msgs[len(msgs)-1]
				merged := append(last.Content, blocks...)
				msgs[len(msgs)-1] = anthropic.MessageParam{Role: last.Role, Content: merged}
			} else {
				msgs = append(msgs, anthropic.NewUserMessage(blocks...))
			}
		case RoleAssistant:
			blocks, err := p.buildAssistantBlocks(ctx, m)
			if err != nil {
				return nil, err
			}
			if len(blocks) > 0 || !hasImagePart(m.Content) {
				msgs = append(msgs, anthropic.NewAssistantMessage(blocks...))
			}
		case RoleTool:
			blocks := []anthropic.ContentBlockParamUnion{
				anthropic.NewToolResultBlock(m.ToolCallID, m.Text(), false),
			}
			for i+1 < len(req.Messages) && req.Messages[i+1].Role == RoleTool {
				i++
				tm := req.Messages[i]
				blocks = append(blocks, anthropic.NewToolResultBlock(tm.ToolCallID, tm.Text(), false))
			}
			msgs = append(msgs, anthropic.NewUserMessage(blocks...))
		}
	}
	return msgs, nil
}

func (p *AnthropicAdapter) buildUserBlocks(ctx context.Context, m Message) ([]anthropic.ContentBlockParamUnion, error) {
	var blocks []anthropic.ContentBlockParamUnion
	for _, c := range m.Content {
		switch c.Type {
		case ContentText:
			if c.Text != "" {
				blocks = append(blocks, anthropic.NewTextBlock(c.Text))
			}
		case ContentImage:
			imageBlock, ok, err := p.anthropicImageBlock(ctx, c)
			if err != nil {
				return nil, err
			}
			if ok {
				blocks = append(blocks, imageBlock)
			}
		}
	}
	if len(blocks) == 0 && m.TextContent != "" {
		blocks = append(blocks, anthropic.NewTextBlock(m.TextContent))
	}
	return blocks, nil
}

func (p *AnthropicAdapter) buildAssistantBlocks(ctx context.Context, m Message) ([]anthropic.ContentBlockParamUnion, error) {
	var blocks []anthropic.ContentBlockParamUnion
	for _, c := range m.Content {
		switch c.Type {
		case ContentText:
			if c.Text == "" {
				continue
			}
			blocks = append(blocks, anthropic.NewTextBlock(c.Text))
		case ContentImage:
			imageBlock, ok, err := p.anthropicImageBlock(ctx, c)
			if err != nil {
				return nil, err
			}
			if ok {
				blocks = append(blocks, imageBlock)
			}
		}
	}
	if m.TextContent != "" && len(blocks) == 0 {
		blocks = append(blocks, anthropic.NewTextBlock(m.TextContent))
	}
	for _, tc := range m.ToolCalls {
		blocks = append(blocks, anthropic.NewToolUseBlock(tc.ID, ParseToolCallArguments(tc.Arguments), tc.Name))
	}
	return blocks, nil
}

func (p *AnthropicAdapter) anthropicImageBlock(ctx context.Context, block ContentBlock) (anthropic.ContentBlockParamUnion, bool, error) {
	if block.Media == nil || p.media == nil {
		return anthropic.ContentBlockParamUnion{}, false, fmt.Errorf("image media resolver is unavailable")
	}
	resolved, err := p.media.Resolve(ctx, *block.Media, ResolveAsBase64)
	if err != nil {
		return anthropic.ContentBlockParamUnion{}, false, err
	}
	if resolved.Missing {
		return anthropic.ContentBlockParamUnion{}, false, nil
	}
	if resolved.URL != "" {
		return anthropic.NewImageBlock(anthropic.URLImageSourceParam{URL: resolved.URL}), true, nil
	}
	if resolved.Base64 != "" {
		mimeType := resolved.MimeType
		if mimeType == "" {
			mimeType = "image/png"
		}
		// Anthropic base64 图片必须拆成 source.type/media_type/data，不能使用 OpenAI 的 data URL 结构。
		return anthropic.NewImageBlockBase64(mimeType, resolved.Base64), true, nil
	}
	return anthropic.ContentBlockParamUnion{}, false, fmt.Errorf("resolved image is empty")
}

func (p *AnthropicAdapter) buildTools(tools []ToolDef) []anthropic.ToolUnionParam {
	if len(tools) == 0 {
		return nil
	}
	result := make([]anthropic.ToolUnionParam, len(tools))
	for i, t := range tools {
		inputSchema := anthropicToolInputSchema(t.Parameters)
		result[i] = anthropic.ToolUnionParam{
			OfTool: &anthropic.ToolParam{
				Name:        t.Name,
				Description: anthropic.String(t.Description),
				InputSchema: inputSchema,
			},
		}
	}
	return result
}

func anthropicToolInputSchema(params map[string]any) anthropic.ToolInputSchemaParam {
	schema := anthropic.ToolInputSchemaParam{}
	if len(params) == 0 {
		return schema
	}
	if properties, ok := params["properties"]; ok {
		schema.Properties = properties
	} else {
		schema.Properties = map[string]any{}
	}
	schema.Required = stringList(params["required"])
	extra := make(map[string]any)
	for key, value := range params {
		switch key {
		case "type", "properties", "required":
			continue
		default:
			extra[key] = value
		}
	}
	if len(extra) > 0 {
		schema.ExtraFields = extra
	}
	return schema
}

func stringList(value any) []string {
	switch v := value.(type) {
	case []string:
		return append([]string(nil), v...)
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}
