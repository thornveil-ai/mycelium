// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/backend"
	"github.com/jeranaias/mycelium/internal/ollama"
	"github.com/jeranaias/mycelium/internal/streaming"
)

// =============================================================================
// MIXTURE OF AGENTS (MoA)
// =============================================================================
//
// MoA generates responses from multiple "agents" (either different models or
// the same model with different system prompts/temperatures) and synthesizes
// them into a single superior response using a synthesis pass.
//
// Research shows 5-10% benchmark improvement over single-model inference.

// MoAConfig configures the Mixture of Agents pipeline.
type MoAConfig struct {
	// NumAgents is how many diverse responses to generate (2-4).
	NumAgents int
	// SynthesisModel is the model used for the final synthesis pass.
	// If empty, uses the same model as the agents.
	SynthesisModel string
	// AgentTimeout is the max time per agent generation.
	AgentTimeout time.Duration
	// SynthesisTimeout is the max time for the synthesis pass.
	SynthesisTimeout time.Duration
}

// DefaultMoAConfig returns reasonable defaults.
func DefaultMoAConfig() MoAConfig {
	return MoAConfig{
		NumAgents:        2,
		AgentTimeout:     60 * time.Second,
		SynthesisTimeout: 90 * time.Second,
	}
}

// moaAgentResponse holds one agent's response.
type moaAgentResponse struct {
	AgentID  int
	Content  string
	Model    string
	Tokens   int
	Duration time.Duration
	Err      error
}

// moaSynthesisPrompt creates the synthesis system prompt.
const moaSynthesisSystemPrompt = `You are a synthesis expert. You are given multiple AI-generated responses to the same question. Your job is to produce a single, superior response by:

1. Identifying the strongest points and most accurate information from each response.
2. Resolving any contradictions by preferring well-reasoned and more detailed answers.
3. Combining insights that are complementary rather than redundant.
4. Producing a response that is clearer, more complete, and more accurate than any individual response.

Do NOT mention that you are synthesizing multiple responses. Write as if this is your original answer. Do NOT reference "Response 1" or "Response 2".`

// handleMoAStreaming runs the MoA pipeline and streams the synthesized response.
// Phase 1: Generate diverse responses in parallel
// Phase 2: Synthesize into a single superior response (streamed to client)
func (s *Server) handleMoAStreaming(
	ctx context.Context,
	sw *streaming.SSEWriter,
	eventBuffer *streaming.EventBuffer,
	streamMu *sync.Mutex,
	b backend.FullBackend,
	model string,
	messages []ollama.Message,
	req ChatCompletionRequest,
	responseID string,
	created int64,
	totalContent *strings.Builder,
	totalTokens *int,
	streamErr *error,
	sendChunk func(StreamChunk),
	streamCancel context.CancelFunc,
	config MoAConfig,
) {
	if config.NumAgents < 2 {
		config.NumAgents = 2
	}
	if config.NumAgents > 4 {
		config.NumAgents = 4
	}

	// Phase 1: Generate diverse agent responses in parallel.
	// Send a status event to the frontend.
	streamMu.Lock()
	if writeErr := sw.WriteEventBuffered("moa_status", map[string]interface{}{
		"phase":      "generating",
		"num_agents": config.NumAgents,
	}, eventBuffer); writeErr != nil {
		log.Printf("MOA_WRITE_ERR | err=%v", writeErr)
	}
	streamMu.Unlock()

	// Agent system prompt variations for diversity
	agentVariations := []string{
		"Be precise and concise. Focus on accuracy and clarity.",
		"Be thorough and detailed. Explore nuances and edge cases.",
		"Think step by step. Break down complex ideas systematically.",
		"Be practical and example-oriented. Use concrete examples to illustrate points.",
	}

	responses := make([]moaAgentResponse, config.NumAgents)
	var wg sync.WaitGroup

	for i := 0; i < config.NumAgents; i++ {
		wg.Add(1)
		go func(agentIdx int) {
			defer wg.Done()
			start := time.Now()

			agentCtx, cancel := context.WithTimeout(ctx, config.AgentTimeout)
			defer cancel()

			// Clone messages and inject agent-specific instruction
			agentMsgs := make([]ollama.Message, len(messages))
			copy(agentMsgs, messages)

			// Inject agent variation into system prompt
			variation := agentVariations[agentIdx%len(agentVariations)]
			if len(agentMsgs) > 0 && agentMsgs[0].Role == "system" {
				agentMsgs[0] = ollama.Message{
					Role:    "system",
					Content: agentMsgs[0].Content + "\n\n" + variation,
				}
			} else {
				agentMsgs = append([]ollama.Message{
					ollama.NewSystemMessage(variation),
				}, agentMsgs...)
			}

			// Vary temperature slightly for diversity
			temp := 0.7 + float64(agentIdx)*0.15
			if temp > 1.2 {
				temp = 1.2
			}

			opts := &ollama.Options{
				Temperature: temp,
				NumCtx:      DefaultChatNumCtx,
			}

			resp, err := b.ChatWithOptions(agentCtx, model, agentMsgs, opts)
			elapsed := time.Since(start)

			if err != nil {
				responses[agentIdx] = moaAgentResponse{
					AgentID:  agentIdx,
					Err:      err,
					Duration: elapsed,
				}
				log.Printf("MOA_AGENT_ERR | agent=%d elapsed=%dms err=%v", agentIdx, elapsed.Milliseconds(), err)
				return
			}

			responses[agentIdx] = moaAgentResponse{
				AgentID:  agentIdx,
				Content:  resp.Message.Content,
				Model:    model,
				Tokens:   resp.EvalCount,
				Duration: elapsed,
			}
			log.Printf("MOA_AGENT_OK | agent=%d elapsed=%dms tokens=%d content_len=%d",
				agentIdx, elapsed.Milliseconds(), resp.EvalCount, len(resp.Message.Content))
		}(i)
	}

	wg.Wait()

	// Collect successful responses
	var successfulResponses []moaAgentResponse
	for _, r := range responses {
		if r.Err == nil && r.Content != "" {
			successfulResponses = append(successfulResponses, r)
		}
	}

	if len(successfulResponses) == 0 {
		// All agents failed — fall back to normal streaming
		log.Printf("MOA_ALL_FAILED | falling back to normal streaming")
		*streamErr = fmt.Errorf("all MoA agents failed")
		return
	}

	if len(successfulResponses) == 1 {
		// Only one succeeded — just stream that directly
		log.Printf("MOA_SINGLE_SUCCESS | streaming agent %d directly", successfulResponses[0].AgentID)
		content := successfulResponses[0].Content
		totalContent.WriteString(content)
		*totalTokens = successfulResponses[0].Tokens
		sendChunk(StreamChunk{
			ID:      responseID,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   model,
			Choices: []struct {
				Index int `json:"index"`
				Delta struct {
					Role    string `json:"role,omitempty"`
					Content string `json:"content,omitempty"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			}{
				{
					Index: 0,
					Delta: struct {
						Role    string `json:"role,omitempty"`
						Content string `json:"content,omitempty"`
					}{
						Content: content,
					},
				},
			},
		})
		return
	}

	// Phase 2: Synthesis — combine all agent responses.
	streamMu.Lock()
	if writeErr := sw.WriteEventBuffered("moa_status", map[string]interface{}{
		"phase":       "synthesizing",
		"num_success": len(successfulResponses),
	}, eventBuffer); writeErr != nil {
		log.Printf("MOA_WRITE_ERR | err=%v", writeErr)
	}
	streamMu.Unlock()

	// Build synthesis prompt
	var synthBuilder strings.Builder
	synthBuilder.WriteString("Here are the responses to synthesize:\n\n")
	for i, r := range successfulResponses {
		synthBuilder.WriteString(fmt.Sprintf("--- Response %d ---\n%s\n\n", i+1, r.Content))
	}

	// Extract original user query for context
	var userQuery string
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			userQuery = messages[i].Content
			break
		}
	}

	synthMessages := []ollama.Message{
		ollama.NewSystemMessage(moaSynthesisSystemPrompt),
		ollama.NewUserMessage(fmt.Sprintf("Original question: %s\n\n%s\nProduce a single, superior response:", userQuery, synthBuilder.String())),
	}

	synthModel := config.SynthesisModel
	if synthModel == "" {
		synthModel = model
	}

	synthCtx, synthCancel := context.WithTimeout(ctx, config.SynthesisTimeout)
	defer synthCancel()

	log.Printf("MOA_SYNTHESIS_START | model=%s agents=%d", synthModel, len(successfulResponses))

	// Stream the synthesis response to the client
	err := b.ChatStreamWithOptions(synthCtx, synthModel, synthMessages, &ollama.Options{
		NumCtx:      DefaultChatNumCtx,
		Temperature: 0.3, // Low temp for coherent synthesis
	}, func(chunk ollama.StreamChunk) {
		if chunk.Error != nil {
			return
		}

		if chunk.Content != "" {
			totalContent.WriteString(chunk.Content)
			sendChunk(StreamChunk{
				ID:      responseID,
				Object:  "chat.completion.chunk",
				Created: created,
				Model:   synthModel,
				Choices: []struct {
					Index int `json:"index"`
					Delta struct {
						Role    string `json:"role,omitempty"`
						Content string `json:"content,omitempty"`
					} `json:"delta"`
					FinishReason *string `json:"finish_reason"`
				}{
					{
						Index: 0,
						Delta: struct {
							Role    string `json:"role,omitempty"`
							Content string `json:"content,omitempty"`
						}{
							Content: chunk.Content,
						},
					},
				},
			})
		}

		if chunk.Done {
			*totalTokens = chunk.CompletionTokens
			if s.streamMetrics != nil {
				s.streamMetrics.TokensDelivered(int64(chunk.CompletionTokens + chunk.PromptTokens))
			}
		}
	})

	if err != nil {
		log.Printf("MOA_SYNTHESIS_ERR | err=%v", err)
		*streamErr = err
	} else {
		log.Printf("MOA_SYNTHESIS_OK | content_len=%d", totalContent.Len())
	}

	// Send final MoA status
	streamMu.Lock()
	if writeErr := sw.WriteEventBuffered("moa_status", map[string]interface{}{
		"phase":    "complete",
		"agents":   len(successfulResponses),
		"synthLen": totalContent.Len(),
	}, eventBuffer); writeErr != nil {
		log.Printf("MOA_WRITE_ERR | err=%v", writeErr)
	}
	streamMu.Unlock()
}
