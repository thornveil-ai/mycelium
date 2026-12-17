// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package config

// External service URL defaults. These are the canonical locations for
// external APIs used by RigRun. Override via environment variables or
// configuration file for custom deployments.
const (
	// DefaultOpenRouterURL is the base URL for the OpenRouter LLM gateway.
	DefaultOpenRouterURL = "https://openrouter.ai/api/v1"

	// DefaultBraveSearchURL is the base URL for the Brave Search API.
	DefaultBraveSearchURL = "https://api.search.brave.com/res/v1/web/search"

	// DefaultGitHubAPIURL is the base URL for the GitHub REST API.
	DefaultGitHubAPIURL = "https://api.github.com"

	// DefaultOllamaDownloadURL is the URL for downloading the Ollama installer.
	DefaultOllamaDownloadURL = "https://ollama.com/download"

	// DefaultOllamaSetupExe is the direct download for the Windows Ollama installer.
	DefaultOllamaSetupExe = "https://ollama.com/download/OllamaSetup.exe"

	// DefaultOllamaInstallScript is the Unix/macOS install script URL.
	DefaultOllamaInstallScript = "https://ollama.com/install.sh"

	// DefaultSearxNGURL is the default SearxNG instance for development.
	DefaultSearxNGURL = "http://localhost:8888"
)
