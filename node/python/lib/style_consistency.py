#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Style Consistency Layer — makes outputs from different model tiers feel identical.

Solves Problem #2: Cross-device UX consistency.

When a 0.6B model on a phone and a 122B model on a server both answer
questions in the same mesh, the user should not be able to tell which
model answered. This module normalizes response style across model tiers.

Three mechanisms:
1. Style-preserving system prompt injection (forces consistent format)
2. Post-generation normalization (adjusts verbosity, formatting, tone)
3. Confidence-gated seamless escalation (routes without visible quality seam)
"""
import re
from typing import Optional, Dict, Tuple
from dataclasses import dataclass


@dataclass
class StyleProfile:
    """Defines the target response style for the mesh."""
    max_paragraphs: int = 3
    target_words_per_response: Tuple[int, int] = (50, 200)  # min, max
    use_markdown: bool = True
    use_code_blocks: bool = True
    hedging_level: str = "low"  # "none", "low", "medium", "high"
    formality: str = "professional"  # "casual", "professional", "formal"
    bullet_preference: bool = True
    include_examples: bool = True

    def to_system_prompt_suffix(self) -> str:
        """Generate system prompt text that enforces this style."""
        rules = []
        if self.target_words_per_response[1] < 100:
            rules.append("Keep responses concise — under 100 words.")
        elif self.target_words_per_response[1] < 200:
            rules.append("Keep responses focused — aim for 50-200 words.")
        else:
            rules.append("Provide thorough responses with appropriate detail.")

        if self.bullet_preference:
            rules.append("Use bullet points for lists and multiple items.")
        if self.use_code_blocks:
            rules.append("Always use fenced code blocks with language tags for code.")
        if self.hedging_level == "none":
            rules.append("Be direct and assertive. Don't hedge.")
        elif self.hedging_level == "low":
            rules.append("Be direct. Hedge only when genuinely uncertain.")

        if self.formality == "professional":
            rules.append("Maintain a professional but approachable tone.")
        elif self.formality == "casual":
            rules.append("Keep a conversational, friendly tone.")

        return "\n".join(f"- {r}" for r in rules)


class StyleNormalizer:
    """Post-generation normalization to match a target style profile.

    Applied to every response regardless of which model generated it.
    This is the key insight: rather than making models generate consistently
    (hard), normalize their outputs after generation (easy).
    """

    def __init__(self, profile: StyleProfile):
        self.profile = profile

    def normalize(self, text: str, source_model_tier: str) -> str:
        """Normalize a response to match the mesh's style profile.

        Args:
            text: The raw response from any model tier
            source_model_tier: "micro", "edge", "standard", "power", "fortress"
        """
        text = self._normalize_markdown(text)
        text = self._normalize_verbosity(text, source_model_tier)
        text = self._normalize_hedging(text)
        text = self._normalize_code_blocks(text)
        text = self._strip_model_artifacts(text, source_model_tier)
        return text.strip()

    def _normalize_markdown(self, text: str) -> str:
        """Ensure consistent markdown usage."""
        if not self.profile.use_markdown:
            # Strip all markdown
            text = re.sub(r'#{1,6}\s+', '', text)
            text = re.sub(r'\*\*(.+?)\*\*', r'\1', text)
            text = re.sub(r'\*(.+?)\*', r'\1', text)
        return text

    def _normalize_verbosity(self, text: str, tier: str) -> str:
        """Adjust verbosity to match profile.

        Small models tend to be terse. Large models tend to be verbose.
        Normalize both toward the target range.
        """
        words = text.split()
        min_words, max_words = self.profile.target_words_per_response

        if len(words) > max_words * 1.5 and tier in ("power", "fortress"):
            # Large model was too verbose — truncate at natural boundary
            # Find the last sentence ending before max_words
            truncated = ' '.join(words[:max_words])
            last_period = truncated.rfind('.')
            last_newline = truncated.rfind('\n')
            cut_point = max(last_period, last_newline)
            if cut_point > len(truncated) * 0.5:
                text = truncated[:cut_point + 1]

        # Don't try to expand terse responses — quality > length
        return text

    def _normalize_hedging(self, text: str) -> str:
        """Adjust hedging language to match profile."""
        if self.profile.hedging_level == "none":
            # Remove common hedging phrases
            hedges = [
                (r"I think\s+", ""),
                (r"I believe\s+", ""),
                (r"It seems like\s+", ""),
                (r"Perhaps\s+", ""),
                (r"It's possible that\s+", ""),
                (r"I'm not entirely sure,?\s+but\s+", ""),
            ]
            for pattern, replacement in hedges:
                text = re.sub(pattern, replacement, text, flags=re.IGNORECASE)
        return text

    def _normalize_code_blocks(self, text: str) -> str:
        """Ensure code blocks are properly formatted."""
        if self.profile.use_code_blocks:
            # Fix code blocks without language tags
            text = re.sub(r'```\n', '```text\n', text)
            # But don't change ones that already have a language
            text = re.sub(r'```text\n((?:def |class |import |from |#!))',
                         r'```python\n\1', text)
        return text

    def _strip_model_artifacts(self, text: str, tier: str) -> str:
        """Remove tier-specific artifacts that would reveal which model answered.

        Small models sometimes produce artifacts (repeated tokens, incomplete
        sentences). Large models sometimes add unnecessary preamble.
        """
        # Strip common large-model preamble
        preambles = [
            r"^(?:Sure!|Of course!|Absolutely!|Great question!)\s*\n*",
            r"^(?:I'd be happy to help[.!]\s*\n*)",
            r"^(?:Here's? (?:the|a|my) (?:answer|response|solution)[.:]\s*\n*)",
        ]
        for p in preambles:
            text = re.sub(p, "", text, flags=re.IGNORECASE)

        # Strip small-model trailing artifacts
        if tier in ("micro", "edge"):
            # Remove trailing incomplete sentences (only when multi-line;
            # a single-line response like "Paris" or "42" is valid as-is)
            lines = text.rstrip().split('\n')
            if len(lines) > 1 and not lines[-1].rstrip().endswith(('.', '!', '?', '`', ')', ']')):
                # Last line is incomplete — check if it's a fragment
                last = lines[-1].strip()
                if len(last) < 20 and not last.endswith(':'):
                    lines = lines[:-1]
            text = '\n'.join(lines)

        return text


class SeamlessEscalation:
    """Confidence-gated model escalation without user-visible quality seam.

    When the local small model starts generating but detects low confidence,
    it seamlessly hands off to a larger remote model. The user sees one
    continuous response — no loading indicator, no quality jump.

    Mechanism:
    1. Small model generates first N tokens
    2. Confidence scorer evaluates the partial response
    3. If confidence < threshold: discard partial, route to large model
    4. If confidence >= threshold: continue locally
    5. Transition is invisible — the user sees the start of generation
       pause briefly (~200ms) then continue with higher quality
    """

    def __init__(self, confidence_threshold: float = 0.6,
                 eval_after_tokens: int = 20):
        self.threshold = confidence_threshold
        self.eval_tokens = eval_after_tokens
        self.escalation_count = 0
        self.local_count = 0

    def should_escalate(self, partial_tokens: list, token_logprobs: list) -> bool:
        """Evaluate whether to escalate to a larger model.

        Uses token-level entropy as a confidence proxy.
        Low entropy = model is confident = keep local.
        High entropy = model is uncertain = escalate.
        """
        if len(token_logprobs) < self.eval_tokens:
            return False

        # Compute mean entropy over evaluation window
        import math
        entropies = []
        for logprobs in token_logprobs[-self.eval_tokens:]:
            if isinstance(logprobs, (int, float)):
                entropy = -logprobs  # Already log probability
            else:
                entropy = -sum(p * math.log2(max(p, 1e-10))
                              for p in logprobs if p > 0)
            entropies.append(entropy)

        mean_entropy = sum(entropies) / len(entropies)

        # Also check monotonicity (entropy shape from RigRun)
        increases = sum(1 for i in range(1, len(entropies))
                       if entropies[i] > entropies[i-1])
        mono_score = increases / max(1, len(entropies) - 1)

        # Escalate if entropy is high (or at threshold) OR monotonically increasing
        should = mean_entropy >= self.threshold or mono_score > 0.8

        if should:
            self.escalation_count += 1
        else:
            self.local_count += 1

        return should

    def get_stats(self) -> dict:
        total = self.escalation_count + self.local_count
        return {
            "escalations": self.escalation_count,
            "local_completions": self.local_count,
            "escalation_rate": round(self.escalation_count / max(1, total), 3),
        }


# Default mesh style
MESH_DEFAULT_STYLE = StyleProfile(
    max_paragraphs=3,
    target_words_per_response=(50, 200),
    use_markdown=True,
    use_code_blocks=True,
    hedging_level="low",
    formality="professional",
    bullet_preference=True,
    include_examples=True,
)
