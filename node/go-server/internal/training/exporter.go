// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package training

import (
	"encoding/json"
	"fmt"
	"io"
)

// =============================================================================
// EXPORT FORMATS
// =============================================================================

// ExportFormat defines the output format for training data.
type ExportFormat string

const (
	// FormatAlpaca is the Stanford Alpaca instruction-tuning format.
	// {"instruction": "...", "output": "...", "system": "..."}
	FormatAlpaca ExportFormat = "alpaca"

	// FormatShareGPT is the ShareGPT multi-turn conversation format.
	// {"conversations": [{"from": "human", "value": "..."}, {"from": "gpt", "value": "..."}]}
	FormatShareGPT ExportFormat = "sharegpt"

	// FormatOpenAI is the OpenAI fine-tuning JSONL format.
	// {"messages": [{"role": "system", "content": "..."}, {"role": "user", "content": "..."}, {"role": "assistant", "content": "..."}]}
	FormatOpenAI ExportFormat = "openai"

	// FormatPreference is the preference pair format for SimPO/DPO.
	// {"prompt": "...", "chosen": "...", "rejected": "..."}
	FormatPreference ExportFormat = "preference"

	// FormatPromptOnly is the prompt-only format for GRPO/SAPO.
	// {"prompt": "..."}
	FormatPromptOnly ExportFormat = "prompt_only"
)

// =============================================================================
// ALPACA FORMAT
// =============================================================================

type alpacaEntry struct {
	Instruction string `json:"instruction"`
	Output      string `json:"output"`
	System      string `json:"system,omitempty"`
	Input       string `json:"input,omitempty"`
}

// =============================================================================
// SHAREGPT FORMAT
// =============================================================================

type shareGPTEntry struct {
	Conversations []shareGPTTurn `json:"conversations"`
}

type shareGPTTurn struct {
	From  string `json:"from"`
	Value string `json:"value"`
}

// =============================================================================
// OPENAI FORMAT
// =============================================================================

type openAIEntry struct {
	Messages []openAIMessage `json:"messages"`
}

type openAIMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// =============================================================================
// PREFERENCE FORMAT (SimPO / DPO)
// =============================================================================

type preferenceEntry struct {
	Prompt   string `json:"prompt"`
	Chosen   string `json:"chosen"`
	Rejected string `json:"rejected"`
}

// =============================================================================
// PROMPT-ONLY FORMAT (GRPO / SAPO)
// =============================================================================

type promptOnlyEntry struct {
	Prompt string `json:"prompt"`
}

// =============================================================================
// EXPORTER
// =============================================================================

// Export writes dataset entries to a writer in the specified format (JSONL).
func Export(entries []DatasetEntry, format ExportFormat, w io.Writer) error {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)

	for _, e := range entries {
		var obj interface{}
		switch format {
		case FormatAlpaca:
			obj = alpacaEntry{
				Instruction: e.Instruction,
				Output:      e.Output,
				System:      e.System,
			}
		case FormatShareGPT:
			turns := []shareGPTTurn{
				{From: "human", Value: e.Instruction},
				{From: "gpt", Value: e.Output},
			}
			if e.System != "" {
				turns = append([]shareGPTTurn{{From: "system", Value: e.System}}, turns...)
			}
			obj = shareGPTEntry{Conversations: turns}
		case FormatOpenAI:
			msgs := []openAIMessage{}
			if e.System != "" {
				msgs = append(msgs, openAIMessage{Role: "system", Content: e.System})
			}
			msgs = append(msgs,
				openAIMessage{Role: "user", Content: e.Instruction},
				openAIMessage{Role: "assistant", Content: e.Output},
			)
			obj = openAIEntry{Messages: msgs}
		case FormatPromptOnly:
			obj = promptOnlyEntry{Prompt: e.Instruction}
		default:
			return fmt.Errorf("unsupported format: %s", format)
		}

		if err := encoder.Encode(obj); err != nil {
			return fmt.Errorf("encode entry: %w", err)
		}
	}
	return nil
}

// ExportPreferencePairs writes preference pairs to a writer in JSONL format.
// Used for SimPO/DPO training where each example has chosen and rejected responses.
func ExportPreferencePairs(pairs []PreferencePair, w io.Writer) error {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)

	for _, p := range pairs {
		obj := preferenceEntry{
			Prompt:   p.Prompt,
			Chosen:   p.Chosen,
			Rejected: p.Rejected,
		}
		if err := encoder.Encode(obj); err != nil {
			return fmt.Errorf("encode preference pair: %w", err)
		}
	}
	return nil
}
