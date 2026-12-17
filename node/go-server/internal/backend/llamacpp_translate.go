// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package backend

import (
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/ollama"
)

// =============================================================================
// OpenAI-compatible request/response types used by llama.cpp server
// =============================================================================

// openAIChatRequest is the OpenAI-compatible chat completions request.
type openAIChatRequest struct {
	Model           string             `json:"model"`
	Messages        []openAIChatMsg    `json:"messages"`
	Stream          bool               `json:"stream"`
	Temperature     *float64           `json:"temperature,omitempty"`
	TopP            *float64           `json:"top_p,omitempty"`
	MaxTokens       *int               `json:"max_tokens,omitempty"`
	Stop            []string           `json:"stop,omitempty"`
	Tools           []openAITool       `json:"tools,omitempty"`
	Seed            *int               `json:"seed,omitempty"`
	NCtx            int                `json:"n_ctx,omitempty"`
	ReasoningFormat string             `json:"reasoning_format,omitempty"` // "none" to disable thinking
	Logprobs        bool               `json:"logprobs,omitempty"`
	TopLogprobs     int                `json:"top_logprobs,omitempty"`
}

// openAIChatMsg is an OpenAI-compatible chat message.
type openAIChatMsg struct {
	Role             string            `json:"role"`
	Content          string            `json:"content"`
	ReasoningContent string            `json:"reasoning_content,omitempty"`
	ToolCalls        []openAIToolCall  `json:"tool_calls,omitempty"`
}

// openAITool is an OpenAI-compatible tool definition.
type openAITool struct {
	Type     string          `json:"type"`
	Function openAIFunction  `json:"function"`
}

// openAIFunction is a function definition within a tool.
type openAIFunction struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Parameters  interface{} `json:"parameters"`
}

// openAIToolCall is a tool call from the model.
type openAIToolCall struct {
	ID       string             `json:"id"`
	Type     string             `json:"type"`
	Function openAIFunctionCall `json:"function"`
}

// openAIFunctionCall is the function invocation details.
type openAIFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// openAIChatResponse is the OpenAI-compatible chat completions response.
type openAIChatResponse struct {
	ID      string           `json:"id"`
	Object  string           `json:"object"`
	Created int64            `json:"created"`
	Model   string           `json:"model"`
	Choices []openAIChoice   `json:"choices"`
	Usage   openAIUsage      `json:"usage"`
}

// openAIChoice is a single completion choice.
type openAIChoice struct {
	Index        int              `json:"index"`
	Message      openAIChatMsg    `json:"message"`
	Delta        *openAIChatMsg   `json:"delta,omitempty"`
	FinishReason string           `json:"finish_reason"`
}

// openAIUsage contains token usage information.
type openAIUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// openAICompletionRequest is the OpenAI-compatible completions request.
type openAICompletionRequest struct {
	Model       string   `json:"model"`
	Prompt      string   `json:"prompt"`
	Stream      bool     `json:"stream"`
	Temperature *float64 `json:"temperature,omitempty"`
	MaxTokens   *int     `json:"max_tokens,omitempty"`
	Stop        []string `json:"stop,omitempty"`
}

// openAICompletionResponse is the OpenAI-compatible completions response.
type openAICompletionResponse struct {
	ID      string                  `json:"id"`
	Object  string                  `json:"object"`
	Created int64                   `json:"created"`
	Model   string                  `json:"model"`
	Choices []openAICompletionChoice `json:"choices"`
	Usage   openAIUsage             `json:"usage"`
}

// openAICompletionChoice is a single completion choice.
type openAICompletionChoice struct {
	Index        int    `json:"index"`
	Text         string `json:"text"`
	FinishReason string `json:"finish_reason"`
}

// openAIEmbeddingRequest is the OpenAI-compatible embeddings request.
type openAIEmbeddingRequest struct {
	Model string `json:"model"`
	Input string `json:"input"`
}

// openAIEmbeddingResponse is the OpenAI-compatible embeddings response.
type openAIEmbeddingResponse struct {
	Object string              `json:"object"`
	Data   []openAIEmbedding   `json:"data"`
	Usage  openAIUsage         `json:"usage"`
}

// openAIEmbedding is a single embedding vector.
type openAIEmbedding struct {
	Object    string    `json:"object"`
	Index     int       `json:"index"`
	Embedding []float64 `json:"embedding"`
}

// openAIModelList is the response from GET /v1/models.
type openAIModelList struct {
	Object string          `json:"object"`
	Data   []openAIModel   `json:"data"`
}

// openAIModel is a single model entry.
type openAIModel struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

// llamaCppHealth is the response from GET /health.
type llamaCppHealth struct {
	Status string `json:"status"` // "ok", "loading model", "error"
}

// llamaCppSlot represents a model slot from GET /slots.
type llamaCppSlot struct {
	ID        int    `json:"id"`
	Model     string `json:"model"`
	State     int    `json:"state"` // 0=idle, 1=processing
	NCtx      int    `json:"n_ctx"`
	NPredict  int    `json:"n_predict"`
}

// openAIStreamChunk is a single SSE chunk from streaming completions.
type openAIStreamChunk struct {
	ID      string              `json:"id"`
	Object  string              `json:"object"`
	Created int64               `json:"created"`
	Model   string              `json:"model"`
	Choices []openAIStreamChoice `json:"choices"`
	Usage   *openAIUsage        `json:"usage,omitempty"`
}

// openAILogprobs holds per-token log probability information.
type openAILogprobs struct {
	Content []openAILogprobEntry `json:"content,omitempty"`
}

// openAILogprobEntry holds logprob for a single token.
type openAILogprobEntry struct {
	Token   string  `json:"token"`
	Logprob float64 `json:"logprob"`
}

// openAIStreamChoice is a single choice in a streaming chunk.
type openAIStreamChoice struct {
	Index        int             `json:"index"`
	Delta        openAIChatMsg   `json:"delta"`
	FinishReason string          `json:"finish_reason"`
	Logprobs     *openAILogprobs `json:"logprobs,omitempty"`
}

// =============================================================================
// Translation functions: Ollama types <-> OpenAI types
// =============================================================================

// ollamaMessagesToOpenAI converts ollama.Message slice to OpenAI format.
// It consolidates all leading system messages into a single system message
// because Qwen3/3.5 chat templates only allow ONE system message at position 0.
// Multiple system messages cause a Jinja exception:
//   "System message must be at the beginning."
func ollamaMessagesToOpenAI(msgs []ollama.Message) []openAIChatMsg {
	// Count consecutive leading system messages.
	sysCount := 0
	for _, m := range msgs {
		if m.Role == "system" {
			sysCount++
		} else {
			break
		}
	}

	// Fast path: 0 or 1 system messages — no consolidation needed.
	if sysCount <= 1 {
		result := make([]openAIChatMsg, len(msgs))
		for i, m := range msgs {
			result[i] = openAIChatMsg{
				Role:    m.Role,
				Content: m.Content,
			}
			if len(m.ToolCalls) > 0 {
				result[i].ToolCalls = convertToolCalls(m.ToolCalls)
			}
		}
		return result
	}

	// Consolidate all leading system messages into one.
	var sb strings.Builder
	for i := 0; i < sysCount; i++ {
		if i > 0 {
			sb.WriteString("\n\n")
		}
		sb.WriteString(msgs[i].Content)
	}

	result := make([]openAIChatMsg, 0, 1+len(msgs)-sysCount)
	result = append(result, openAIChatMsg{
		Role:    "system",
		Content: sb.String(),
	})

	// Append remaining non-system messages.
	for _, m := range msgs[sysCount:] {
		msg := openAIChatMsg{
			Role:    m.Role,
			Content: m.Content,
		}
		if len(m.ToolCalls) > 0 {
			msg.ToolCalls = convertToolCalls(m.ToolCalls)
		}
		result = append(result, msg)
	}

	return result
}

// convertToolCalls converts ollama ToolCalls to OpenAI format.
func convertToolCalls(tcs []ollama.ToolCall) []openAIToolCall {
	result := make([]openAIToolCall, len(tcs))
	for i, tc := range tcs {
		result[i] = openAIToolCall{
			Type: "function",
			Function: openAIFunctionCall{
				Name: tc.Function.Name,
			},
		}
	}
	return result
}

// ollamaToolsToOpenAI converts ollama.Tool slice to OpenAI format.
func ollamaToolsToOpenAI(tools []ollama.Tool) []openAITool {
	result := make([]openAITool, len(tools))
	for i, t := range tools {
		result[i] = openAITool{
			Type: t.Type,
			Function: openAIFunction{
				Name:        t.Function.Name,
				Description: t.Function.Description,
				Parameters:  t.Function.Parameters,
			},
		}
	}
	return result
}

// ollamaOptsToOpenAI extracts OpenAI-compatible parameters from ollama.Options.
func ollamaOptsToOpenAI(opts *ollama.Options) (temp *float64, topP *float64, maxTok *int, stop []string, seed *int) {
	if opts == nil {
		return
	}
	if opts.Temperature != 0 {
		t := opts.Temperature
		temp = &t
	}
	if opts.TopP != 0 {
		p := opts.TopP
		topP = &p
	}
	if opts.NumPredict != 0 {
		n := opts.NumPredict
		maxTok = &n
	}
	if len(opts.Stop) > 0 {
		stop = opts.Stop
	}
	if opts.Seed != 0 {
		s := opts.Seed
		seed = &s
	}
	return
}

// openAIResponseToOllamaChat converts an OpenAI chat response to ollama.ChatResponse.
func openAIResponseToOllamaChat(resp openAIChatResponse) *ollama.ChatResponse {
	result := &ollama.ChatResponse{
		Model:     resp.Model,
		CreatedAt: time.Unix(resp.Created, 0),
		Done:      true,
	}

	if len(resp.Choices) > 0 {
		choice := resp.Choices[0]
		content := choice.Message.Content
		// llama.cpp with reasoning models (Qwen3.5, etc.) separates thinking
		// into reasoning_content and leaves content empty. Merge them so
		// downstream code can strip <think> tags uniformly.
		if content == "" && choice.Message.ReasoningContent != "" {
			content = "<think>" + choice.Message.ReasoningContent + "</think>"
		} else if content != "" && choice.Message.ReasoningContent != "" {
			content = "<think>" + choice.Message.ReasoningContent + "</think>" + content
		}
		result.Message = ollama.Message{
			Role:    choice.Message.Role,
			Content: content,
		}
		if choice.FinishReason != "" {
			result.DoneReason = choice.FinishReason
		}
		// Convert tool calls
		if len(choice.Message.ToolCalls) > 0 {
			result.Message.ToolCalls = make([]ollama.ToolCall, len(choice.Message.ToolCalls))
			for i, tc := range choice.Message.ToolCalls {
				result.Message.ToolCalls[i] = ollama.ToolCall{
					Function: ollama.ToolFunction{
						Name: tc.Function.Name,
					},
				}
			}
		}
	}

	result.PromptEvalCount = resp.Usage.PromptTokens
	result.EvalCount = resp.Usage.CompletionTokens

	return result
}

// openAIResponseToOllamaGenerate converts an OpenAI completion response to ollama.GenerateResponse.
func openAIResponseToOllamaGenerate(resp openAICompletionResponse) *ollama.GenerateResponse {
	result := &ollama.GenerateResponse{
		Model:     resp.Model,
		CreatedAt: time.Unix(resp.Created, 0),
		Done:      true,
	}

	if len(resp.Choices) > 0 {
		result.Response = resp.Choices[0].Text
		if resp.Choices[0].FinishReason != "" {
			result.DoneReason = resp.Choices[0].FinishReason
		}
	}

	result.PromptEvalCount = resp.Usage.PromptTokens
	result.EvalCount = resp.Usage.CompletionTokens

	return result
}

// openAIStreamChunkToOllamaChunk converts an OpenAI streaming chunk to ollama.StreamChunk.
func openAIStreamChunkToOllamaChunk(chunk openAIStreamChunk) ollama.StreamChunk {
	sc := ollama.StreamChunk{
		Model: chunk.Model,
	}

	if len(chunk.Choices) > 0 {
		choice := chunk.Choices[0]
		sc.Content = choice.Delta.Content

		if choice.FinishReason == "stop" || choice.FinishReason == "length" {
			sc.Done = true
			sc.DoneReason = choice.FinishReason
		}

		// Convert tool calls from delta
		if len(choice.Delta.ToolCalls) > 0 {
			sc.ToolCalls = make([]ollama.ToolCall, len(choice.Delta.ToolCalls))
			for i, tc := range choice.Delta.ToolCalls {
				sc.ToolCalls[i] = ollama.ToolCall{
					Function: ollama.ToolFunction{
						Name: tc.Function.Name,
					},
				}
			}
		}

		// Extract logprob from streaming chunk for entropy monitoring
		if choice.Logprobs != nil && len(choice.Logprobs.Content) > 0 {
			lp := choice.Logprobs.Content[0].Logprob
			sc.Logprob = &lp
		}
	}

	// Fill token counts from usage if present (final chunk)
	if chunk.Usage != nil {
		sc.PromptTokens = chunk.Usage.PromptTokens
		sc.CompletionTokens = chunk.Usage.CompletionTokens
	}

	return sc
}

// openAIModelsToOllamaModels converts OpenAI model list to ollama.ModelInfo slice.
func openAIModelsToOllamaModels(models openAIModelList) []ollama.ModelInfo {
	result := make([]ollama.ModelInfo, len(models.Data))
	for i, m := range models.Data {
		result[i] = ollama.ModelInfo{
			Name:       m.ID,
			ModifiedAt: time.Unix(m.Created, 0),
		}
	}
	return result
}
