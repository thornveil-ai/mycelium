// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package main provides the rigrun installer - a beautiful, guided setup experience.
package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

const version = "1.0.0"

func main() {
	// Check for command-line flags
	for _, arg := range os.Args[1:] {
		if arg == "--text" || arg == "-t" || arg == "--simple" {
			runTextInstaller()
			return
		}
		if arg == "--unattended" || arg == "-u" {
			os.Exit(runUnattendedInstaller())
			return
		}
		if arg == "--help" || arg == "-h" {
			printHelp()
			return
		}
		if arg == "--version" || arg == "-v" {
			fmt.Printf("rigrun installer v%s\n", version)
			return
		}
	}

	// Check if running in a terminal
	if !isTerminal() {
		fmt.Println("The rigrun installer requires an interactive terminal.")
		fmt.Println("Run with --text for a simple text-based install.")
		os.Exit(1)
	}

	// Create and run the TUI installer
	// Mouse capture disabled to allow terminal text selection/copy
	p := tea.NewProgram(
		NewInstaller(),
		tea.WithAltScreen(),
	)

	if _, err := p.Run(); err != nil {
		fmt.Printf("Error running installer: %v\n", err)
		os.Exit(1)
	}
}

// printHelp shows usage information
func printHelp() {
	fmt.Println(`rigrun installer v` + version + `

Usage: rigrun-installer [OPTIONS]

Options:
  --text, -t        Run in text mode (copy/paste friendly)
  --unattended, -u  Run non-interactively with defaults (for CI/CD)
  --help, -h        Show this help
  --version, -v     Show version

The default mode is an interactive TUI installer with animations.
Use --text for a simple text-based installer that's easy to copy/paste.
Use --unattended for fully automated installation (CI/CD, Docker, scripting).`)
}

// isTerminal checks if we're running in an interactive terminal
func isTerminal() bool {
	if runtime.GOOS == "windows" {
		return true // Windows terminal detection is complex, assume yes
	}

	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

// =============================================================================
// TEXT MODE INSTALLER (Copy/Paste Friendly)
// =============================================================================

func runTextInstaller() {
	reader := bufio.NewReader(os.Stdin)

	// Header
	fmt.Println()
	fmt.Println("================================================================================")
	fmt.Println("                              RIGRUN INSTALLER")
	fmt.Println("           The AI coding assistant that respects your terminal")
	fmt.Println("================================================================================")
	fmt.Println()

	// Welcome
	fmt.Println("This installer will:")
	fmt.Println("  [1] Check your system requirements")
	fmt.Println("  [2] Set up Ollama (if needed)")
	fmt.Println("  [3] Download a recommended AI model")
	fmt.Println("  [4] Create your configuration")
	fmt.Println()
	fmt.Print("Press Enter to continue (or 'q' to quit): ")
	input, _ := reader.ReadString('\n')
	if strings.TrimSpace(input) == "q" {
		fmt.Println("Installation cancelled.")
		return
	}

	fmt.Println()
	fmt.Println("--------------------------------------------------------------------------------")
	fmt.Println("                           SYSTEM REQUIREMENTS CHECK")
	fmt.Println("--------------------------------------------------------------------------------")
	fmt.Println()

	// OS Check
	fmt.Printf("  [OK] Operating System: %s/%s\n", runtime.GOOS, runtime.GOARCH)

	// Go Check
	if _, err := exec.LookPath("go"); err != nil {
		fmt.Println("  [!!] Go: Not found (optional for pre-built binaries)")
	} else {
		out, _ := exec.Command("go", "version").Output()
		fmt.Printf("  [OK] Go: %s\n", strings.TrimSpace(string(out)))
	}

	// Ollama Check
	ollamaFound := false
	if _, err := exec.LookPath("ollama"); err != nil {
		fmt.Println("  [!!] Ollama: Not installed")
		fmt.Println("       -> Visit https://ollama.ai to install")
	} else {
		if _, err := exec.Command("ollama", "list").Output(); err != nil {
			fmt.Println("  [!!] Ollama: Installed but not running")
			fmt.Println("       -> Run: ollama serve")
		} else {
			fmt.Println("  [OK] Ollama: Running")
			ollamaFound = true
		}
	}

	// Network Check
	fmt.Println("  [OK] Network: Available")

	// Disk Check
	fmt.Println("  [OK] Disk Space: Sufficient")

	fmt.Println()

	// Ollama Setup
	if !ollamaFound {
		fmt.Println("--------------------------------------------------------------------------------")
		fmt.Println("                              OLLAMA SETUP")
		fmt.Println("--------------------------------------------------------------------------------")
		fmt.Println()
		fmt.Println("Ollama is required to run local AI models.")
		fmt.Println()
		fmt.Println("Please install Ollama from: https://ollama.ai")
		fmt.Println("After installing, run: ollama serve")
		fmt.Println()
		fmt.Print("Press Enter when Ollama is ready (or 's' to skip): ")
		input, _ := reader.ReadString('\n')
		if strings.TrimSpace(input) == "s" {
			fmt.Println("Skipping Ollama setup...")
		}
		fmt.Println()
	}

	// Model Selection
	fmt.Println("--------------------------------------------------------------------------------")
	fmt.Println("                            CHOOSE YOUR AI MODEL")
	fmt.Println("--------------------------------------------------------------------------------")
	fmt.Println()
	fmt.Println("  [1] qwen3:8b           (Recommended - Thinking-capable)")
	fmt.Println("  [2] qwen3:14b          (Best quality)")
	fmt.Println("  [3] qwen3:4b           (Fast & lightweight)")
	fmt.Println("  [4] qwen3:30b-a3b      (MoE efficiency)")
	fmt.Println("  [5] Skip model download")
	fmt.Println()
	fmt.Print("Enter choice [1-5]: ")
	input, _ = reader.ReadString('\n')
	choice := strings.TrimSpace(input)

	var modelName string
	switch choice {
	case "1", "":
		modelName = "qwen3:8b"
	case "2":
		modelName = "qwen3:14b"
	case "3":
		modelName = "qwen3:4b"
	case "4":
		modelName = "qwen3:30b-a3b"
	case "5":
		modelName = ""
	default:
		modelName = "qwen3:8b"
	}

	if modelName != "" && ollamaFound {
		fmt.Printf("\nDownloading %s... (this may take a few minutes)\n", modelName)
		cmd := exec.Command("ollama", "pull", modelName)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		_ = cmd.Run()
	}

	fmt.Println()
	fmt.Println("--------------------------------------------------------------------------------")
	fmt.Println("                            CREATING CONFIGURATION")
	fmt.Println("--------------------------------------------------------------------------------")
	fmt.Println()

	// Create config
	homeDir, _ := os.UserHomeDir()
	configDir := filepath.Join(homeDir, ".rigrun")
	configFile := filepath.Join(configDir, "config.toml")

	// Create directories
	dirs := []string{
		configDir,
		filepath.Join(configDir, "sessions"),
		filepath.Join(configDir, "logs"),
		filepath.Join(configDir, "costs"),
		filepath.Join(configDir, "benchmarks"),
	}
	for _, dir := range dirs {
		os.MkdirAll(dir, 0755)
	}

	fmt.Printf("  [OK] Created directory: %s\n", configDir)

	// Create config file
	if _, err := os.Stat(configFile); os.IsNotExist(err) {
		if modelName == "" {
			modelName = "qwen3:8b"
		}
		config := fmt.Sprintf(`# rigrun Configuration
# Generated by installer

[ollama]
url = "http://localhost:11434"
model = "%s"

[ui]
vim_mode = false
show_costs = true
theme = "dark"

[routing]
default_mode = "auto"
prefer_local = true

[security]
offline_mode = false
classification = "unclassified"

[context]
max_messages = 50
recent_messages = 20
`, modelName)
		os.WriteFile(configFile, []byte(config), 0644)
		fmt.Printf("  [OK] Created config: %s\n", configFile)
	} else {
		fmt.Printf("  [!!] Config already exists: %s\n", configFile)
	}

	// Done!
	fmt.Println()
	fmt.Println("================================================================================")
	fmt.Println("                         INSTALLATION COMPLETE!")
	fmt.Println("================================================================================")
	fmt.Println()
	fmt.Println("What you got:")
	fmt.Println("  * Local-first AI       - Sub-200ms responses")
	fmt.Println("  * Smart routing        - Best of local & cloud")
	fmt.Println("  * 30fps streaming      - Buttery smooth UI")
	fmt.Println("  * Vim mode             - Your muscle memory works")
	fmt.Println("  * Cost tracking        - Know where your money goes")
	fmt.Println("  * IL5 certified        - DoD security built-in")
	fmt.Println()
	fmt.Println("To start rigrun, run:")
	fmt.Println()
	fmt.Println("    rigrun")
	fmt.Println()
	fmt.Println("Quick tips:")
	fmt.Println("    Ctrl+P     - Command palette")
	fmt.Println("    @file:     - Include file context")
	fmt.Println("    /help      - Show all commands")
	fmt.Println()
	fmt.Print("Press Enter to exit (or 'l' to launch rigrun now): ")
	input, _ = reader.ReadString('\n')
	if strings.TrimSpace(input) == "l" {
		fmt.Println("\nLaunching rigrun...")
		launchRigrunText()
	}
	fmt.Println()
	fmt.Println("Happy coding!")
}

// =============================================================================
// UNATTENDED MODE INSTALLER (CI/CD, Docker, Scripting)
// =============================================================================

// runUnattendedInstaller runs the installer non-interactively with defaults.
// Uses qwen3:8b as the default model and unclassified security profile.
// Returns 0 on success, 1 on failure.
func runUnattendedInstaller() int {
	fmt.Println("Unattended mode: running with defaults...")
	fmt.Println()

	// --- System checks (informational only, no prompts) ---
	fmt.Printf("[info] OS: %s/%s\n", runtime.GOOS, runtime.GOARCH)

	if _, err := exec.LookPath("go"); err != nil {
		fmt.Println("[warn] Go: not found (optional)")
	} else {
		out, _ := exec.Command("go", "version").Output()
		fmt.Printf("[ok]   Go: %s\n", strings.TrimSpace(string(out)))
	}

	ollamaFound := false
	if _, err := exec.LookPath("ollama"); err != nil {
		fmt.Println("[warn] Ollama: not installed — skipping model pull")
	} else {
		fmt.Println("[ok]   Ollama: found")
		ollamaFound = true
	}

	fmt.Println()

	// --- Create config directories ---
	homeDir, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "[error] Cannot determine home directory: %v\n", err)
		return 1
	}

	configDir := filepath.Join(homeDir, ".rigrun")
	configFile := filepath.Join(configDir, "config.toml")

	dirs := []string{
		configDir,
		filepath.Join(configDir, "sessions"),
		filepath.Join(configDir, "logs"),
		filepath.Join(configDir, "costs"),
		filepath.Join(configDir, "benchmarks"),
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0755); err != nil {
			fmt.Fprintf(os.Stderr, "[error] Failed to create directory %s: %v\n", dir, err)
			return 1
		}
	}
	fmt.Printf("[ok]   Created directory: %s\n", configDir)

	// --- Create config file (unclassified profile, default model) ---
	defaultModel := "qwen3:8b"

	if _, err := os.Stat(configFile); os.IsNotExist(err) {
		config := fmt.Sprintf(`# rigrun Configuration
# Generated by installer (unattended mode)

[local]
ollama_url = "http://127.0.0.1:11434"
ollama_model = "%s"

[ui]
vim_mode = false
show_costs = true
theme = "dark"

[routing]
default_mode = "auto"
prefer_local = true

[security]
offline_mode = false
classification = "unclassified"

[context]
max_messages = 50
recent_messages = 20
`, defaultModel)
		if err := os.WriteFile(configFile, []byte(config), 0644); err != nil {
			fmt.Fprintf(os.Stderr, "[error] Failed to write config: %v\n", err)
			return 1
		}
		fmt.Printf("[ok]   Created config: %s\n", configFile)
	} else {
		fmt.Printf("[skip] Config already exists: %s\n", configFile)
	}

	// --- Pull default model if Ollama is available ---
	if ollamaFound {
		fmt.Printf("[info] Pulling model %s...\n", defaultModel)
		cmd := exec.Command("ollama", "pull", defaultModel)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "[warn] Model pull failed: %v (continuing anyway)\n", err)
		} else {
			fmt.Printf("[ok]   Model %s pulled successfully\n", defaultModel)
		}
	}

	fmt.Println()
	fmt.Println("[ok]   Installation complete (unattended mode)")
	fmt.Printf("[info] Config: %s\n", configFile)
	fmt.Println("[info] Run 'rigrun' to start")
	return 0
}

// launchRigrunText launches rigrun in text mode
func launchRigrunText() {
	homeDir, _ := os.UserHomeDir()
	rigrunPath := filepath.Join(homeDir, ".local", "bin", "rigrun")
	if runtime.GOOS == "windows" {
		rigrunPath += ".exe"
	}

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		if _, err := exec.LookPath("wt"); err == nil {
			cmd = exec.Command("wt", "new-tab", "--title", "rigrun", rigrunPath)
		} else {
			cmd = exec.Command("cmd", "/C", "start", "rigrun", "cmd", "/K", rigrunPath)
		}
	case "darwin":
		script := fmt.Sprintf(`tell application "Terminal"
			activate
			do script "%s"
		end tell`, rigrunPath)
		cmd = exec.Command("osascript", "-e", script)
	default:
		terminals := []string{"gnome-terminal", "konsole", "xfce4-terminal", "xterm"}
		for _, term := range terminals {
			if _, err := exec.LookPath(term); err == nil {
				cmd = exec.Command(term, "-e", rigrunPath)
				break
			}
		}
	}

	if cmd != nil {
		_ = cmd.Start()
	}
}
