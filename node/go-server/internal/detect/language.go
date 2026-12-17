// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package detect

import (
	"strings"
)

// LanguageResult represents the result of language detection from code content.
type LanguageResult struct {
	// Language is the detected programming language (lowercase).
	Language string `json:"language"`
	// Confidence is a score between 0.0 and 1.0 indicating detection confidence.
	Confidence float64 `json:"confidence"`
}

// DetectLanguage detects the programming language of a code snippet using
// pattern-based heuristics. It checks shebangs, import patterns, and syntax
// patterns to identify the language.
//
// Supported languages: Python, Go, Rust, JavaScript, TypeScript, Java, C, C++,
// Ruby, SQL, Shell, YAML, JSON, HTML, CSS, Dart, Swift, Kotlin.
func DetectLanguage(code string) LanguageResult {
	if code == "" {
		return LanguageResult{Language: "unknown", Confidence: 0.0}
	}

	// Phase 1: Shebang detection (highest confidence).
	if result := detectShebang(code); result.Language != "" {
		return result
	}

	// Phase 2: Score each language by pattern matching.
	type scored struct {
		lang  string
		score int
	}
	var best scored

	for lang, patterns := range languagePatterns {
		score := 0
		for _, p := range patterns {
			if p.match(code) {
				score += p.weight
			}
		}
		if score > best.score {
			best = scored{lang: lang, score: score}
		}
	}

	if best.score == 0 {
		return LanguageResult{Language: "unknown", Confidence: 0.0}
	}

	// Convert score to confidence. A score of 10+ maps to 0.95.
	confidence := float64(best.score) / 10.0
	if confidence > 0.95 {
		confidence = 0.95
	}
	if confidence < 0.1 {
		confidence = 0.1
	}

	return LanguageResult{Language: best.lang, Confidence: confidence}
}

// =============================================================================
// SHEBANG DETECTION
// =============================================================================

// detectShebang checks the first line for a shebang (#!) and maps it to a language.
func detectShebang(code string) LanguageResult {
	firstLine := firstLine(code)
	if !strings.HasPrefix(firstLine, "#!") {
		return LanguageResult{}
	}

	shebang := strings.ToLower(firstLine)

	shebangMap := map[string]string{
		"python":  "python",
		"python3": "python",
		"node":    "javascript",
		"ruby":    "ruby",
		"bash":    "shell",
		"sh":      "shell",
		"zsh":     "shell",
		"perl":    "perl",
		"php":     "php",
		"dart":    "dart",
		"swift":   "swift",
	}

	for key, lang := range shebangMap {
		if strings.Contains(shebang, key) {
			return LanguageResult{Language: lang, Confidence: 0.95}
		}
	}

	return LanguageResult{}
}

// =============================================================================
// PATTERN DEFINITIONS
// =============================================================================

// pattern represents a single syntax pattern with a weight for scoring.
type pattern struct {
	// substr is a simple substring check. If non-empty, match checks Contains.
	substr string
	// prefix checks if any line starts with this prefix (after trimming).
	prefix string
	// weight is the score added when this pattern matches.
	weight int
}

// match returns true if the pattern is found in code.
func (p pattern) match(code string) bool {
	if p.substr != "" {
		return strings.Contains(code, p.substr)
	}
	if p.prefix != "" {
		for _, line := range strings.Split(code, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), p.prefix) {
				return true
			}
		}
	}
	return false
}

// languagePatterns maps language names to their detection patterns.
var languagePatterns = map[string][]pattern{
	"python": {
		{prefix: "import ", weight: 2},
		{prefix: "from ", weight: 2},
		{substr: "def ", weight: 3},
		{substr: "class ", weight: 2},
		{substr: "print(", weight: 2},
		{substr: "self.", weight: 3},
		{substr: "elif ", weight: 4},
		{substr: "__init__", weight: 5},
		{substr: "if __name__", weight: 5},
		{substr: "lambda ", weight: 2},
		{substr: "pip install", weight: 4},
	},
	"go": {
		{prefix: "package ", weight: 4},
		{substr: "func ", weight: 3},
		{substr: "fmt.", weight: 4},
		{substr: "import (", weight: 5},
		{substr: ":= ", weight: 2},
		{substr: "go func", weight: 5},
		{substr: "defer ", weight: 4},
		{substr: "chan ", weight: 4},
		{substr: "goroutine", weight: 3},
		{substr: "interface{}", weight: 4},
	},
	"rust": {
		{substr: "fn ", weight: 2},
		{substr: "let mut ", weight: 5},
		{substr: "let ", weight: 2},
		{substr: "impl ", weight: 4},
		{prefix: "use ", weight: 2},
		{substr: "pub fn ", weight: 5},
		{substr: "println!", weight: 5},
		{substr: "match ", weight: 2},
		{substr: "Option<", weight: 4},
		{substr: "Result<", weight: 4},
		{substr: "&str", weight: 4},
		{substr: "unwrap()", weight: 4},
	},
	"javascript": {
		{substr: "const ", weight: 1},
		{substr: "let ", weight: 1},
		{substr: "var ", weight: 1},
		{substr: "function ", weight: 2},
		{substr: "console.log(", weight: 4},
		{substr: "=> {", weight: 2},
		{substr: "require(", weight: 4},
		{substr: "module.exports", weight: 5},
		{substr: "document.", weight: 3},
		{substr: "window.", weight: 3},
		{substr: "addEventListener", weight: 3},
		{substr: "Promise.", weight: 2},
	},
	"typescript": {
		{substr: "interface ", weight: 2},
		{substr: ": string", weight: 3},
		{substr: ": number", weight: 3},
		{substr: ": boolean", weight: 3},
		{substr: "<T>", weight: 2},
		{substr: "as ", weight: 1},
		{substr: "type ", weight: 2},
		{substr: "enum ", weight: 2},
		{substr: "export interface", weight: 5},
		{substr: "export type", weight: 5},
		{substr: "readonly ", weight: 3},
	},
	"java": {
		{substr: "public class ", weight: 5},
		{substr: "public static void main", weight: 6},
		{substr: "System.out.println", weight: 5},
		{substr: "private ", weight: 2},
		{substr: "protected ", weight: 2},
		{substr: "@Override", weight: 5},
		{substr: "extends ", weight: 2},
		{substr: "implements ", weight: 3},
		{substr: "new ArrayList", weight: 4},
		{substr: "import java.", weight: 5},
	},
	"c": {
		{substr: "#include <stdio.h>", weight: 6},
		{substr: "#include <stdlib.h>", weight: 5},
		{substr: "#include <string.h>", weight: 5},
		{substr: "printf(", weight: 3},
		{substr: "malloc(", weight: 4},
		{substr: "free(", weight: 2},
		{substr: "int main(", weight: 4},
		{substr: "void *", weight: 3},
		{substr: "sizeof(", weight: 3},
		{substr: "typedef struct", weight: 5},
	},
	"cpp": {
		{substr: "#include <iostream>", weight: 6},
		{substr: "#include <vector>", weight: 5},
		{substr: "#include <string>", weight: 4},
		{substr: "std::", weight: 5},
		{substr: "cout <<", weight: 5},
		{substr: "cin >>", weight: 5},
		{substr: "namespace ", weight: 3},
		{substr: "template<", weight: 4},
		{substr: "class ", weight: 1},
		{substr: "nullptr", weight: 4},
		{substr: "auto ", weight: 1},
	},
	"ruby": {
		{substr: "require '", weight: 3},
		{substr: "require \"", weight: 3},
		{substr: "puts ", weight: 3},
		{substr: "def ", weight: 2},
		{substr: "class ", weight: 1},
		{prefix: "end", weight: 1},
		{substr: "attr_accessor", weight: 5},
		{substr: "do |", weight: 4},
		{substr: ".each ", weight: 2},
		{substr: "gem ", weight: 3},
		{substr: "Rails.", weight: 5},
	},
	"sql": {
		{substr: "SELECT ", weight: 4},
		{substr: "FROM ", weight: 2},
		{substr: "WHERE ", weight: 3},
		{substr: "INSERT INTO ", weight: 5},
		{substr: "UPDATE ", weight: 3},
		{substr: "DELETE FROM ", weight: 5},
		{substr: "CREATE TABLE ", weight: 5},
		{substr: "ALTER TABLE ", weight: 5},
		{substr: "JOIN ", weight: 3},
		{substr: "GROUP BY ", weight: 4},
		{substr: "ORDER BY ", weight: 3},
	},
	"shell": {
		{substr: "echo ", weight: 2},
		{substr: "#!/bin/bash", weight: 5},
		{substr: "#!/bin/sh", weight: 5},
		{substr: "if [", weight: 3},
		{substr: "then", weight: 1},
		{substr: "fi", weight: 2},
		{substr: "export ", weight: 2},
		{substr: "$HOME", weight: 3},
		{substr: "apt-get", weight: 4},
		{substr: "sudo ", weight: 2},
		{substr: "grep ", weight: 2},
		{substr: "| ", weight: 1},
	},
	"yaml": {
		{substr: "---", weight: 2},
		{substr: ": ", weight: 1},
		{substr: "- name:", weight: 5},
		{substr: "apiVersion:", weight: 5},
		{substr: "kind:", weight: 3},
		{substr: "metadata:", weight: 3},
		{substr: "spec:", weight: 2},
		{substr: "  - ", weight: 1},
	},
	"json": {
		{prefix: "{", weight: 1},
		{prefix: "[", weight: 1},
		{substr: "\":", weight: 2},
		{substr: "\": \"", weight: 3},
		{substr: "\": [", weight: 3},
		{substr: "\": {", weight: 3},
		{substr: "null", weight: 1},
		{substr: "true", weight: 1},
	},
	"html": {
		{substr: "<!DOCTYPE", weight: 6},
		{substr: "<html", weight: 5},
		{substr: "<head>", weight: 4},
		{substr: "<body>", weight: 4},
		{substr: "<div", weight: 3},
		{substr: "<p>", weight: 2},
		{substr: "<script", weight: 3},
		{substr: "</", weight: 1},
		{substr: "class=\"", weight: 2},
	},
	"css": {
		{substr: "color:", weight: 2},
		{substr: "font-size:", weight: 3},
		{substr: "margin:", weight: 2},
		{substr: "padding:", weight: 2},
		{substr: "display:", weight: 2},
		{substr: "background-color:", weight: 3},
		{substr: "@media", weight: 4},
		{substr: ".class", weight: 2},
		{substr: "border-radius:", weight: 3},
		{substr: "flex", weight: 1},
	},
	"dart": {
		{substr: "void main()", weight: 3},
		{substr: "Widget build(", weight: 6},
		{substr: "StatelessWidget", weight: 6},
		{substr: "StatefulWidget", weight: 6},
		{substr: "import 'package:", weight: 5},
		{substr: "final ", weight: 1},
		{substr: "var ", weight: 1},
		{substr: "@override", weight: 3},
		{substr: "Flutter", weight: 4},
	},
	"swift": {
		{substr: "import UIKit", weight: 6},
		{substr: "import SwiftUI", weight: 6},
		{substr: "import Foundation", weight: 5},
		{substr: "func ", weight: 2},
		{substr: "let ", weight: 1},
		{substr: "var ", weight: 1},
		{substr: "guard let", weight: 5},
		{substr: "struct ", weight: 2},
		{substr: "protocol ", weight: 3},
		{substr: "extension ", weight: 3},
		{substr: "-> ", weight: 2},
	},
	"kotlin": {
		{substr: "fun ", weight: 3},
		{substr: "val ", weight: 2},
		{substr: "var ", weight: 1},
		{substr: "class ", weight: 1},
		{substr: "object ", weight: 3},
		{substr: "companion object", weight: 5},
		{substr: "data class", weight: 5},
		{substr: "when (", weight: 4},
		{substr: "import kotlin.", weight: 5},
		{substr: "suspend fun", weight: 6},
		{substr: "?.let", weight: 5},
	},
}

// =============================================================================
// HELPERS
// =============================================================================

// firstLine returns the first line of the given text.
func firstLine(text string) string {
	idx := strings.IndexByte(text, '\n')
	if idx < 0 {
		return text
	}
	return text[:idx]
}
