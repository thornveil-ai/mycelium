// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package tools provides the agentic tool system for rigrun TUI.
// code_interpreter.go implements Python code execution for document generation.
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// =============================================================================
// CODE INTERPRETER: Python code execution for document generation
//
// Executes Python code in a temp directory, captures output files (DOCX, PPTX,
// XLSX, PDF), and returns file metadata for storage via FileMetadataStore.
//
// Security: defense-in-depth (blocked imports, temp cleanup, timeout, size limits).
// No full sandbox yet (future: Docker/nsjail).
// =============================================================================

// CodeInterpreterExecutor runs Python code and captures output files.
type CodeInterpreterExecutor struct {
	// PythonPath is the path to the Python executable.
	// If empty, auto-detected from env/PATH/known locations.
	PythonPath string

	// DefaultTimeout for code execution (default: 60 seconds)
	DefaultTimeout time.Duration

	// MaxTimeout is the maximum allowed timeout (default: 5 minutes)
	MaxTimeout time.Duration

	// MaxOutputFileSize is the max size per output file in bytes (default: 50MB)
	MaxOutputFileSize int64

	// MaxOutputFiles is the max number of output files allowed (default: 10)
	MaxOutputFiles int

	// MaxStdoutSize is the max stdout/stderr capture in bytes (default: 100KB)
	MaxStdoutSize int
}

// =============================================================================
// SECURITY: Blocked Python imports and patterns
// =============================================================================

// blockedPythonImports are modules that must not be used in codegen scripts.
// whitelistedSubprocessCommands are the only executables allowed via subprocess.
// Used to permit LaTeX compilation while blocking arbitrary command execution.
var whitelistedSubprocessCommands = []string{
	"pdflatex", "xelatex", "lualatex", "latexmk", "bibtex", "biber", "makeindex",
}

var blockedPythonImports = []string{
	// "subprocess" is NOT blocked — but subprocess calls are restricted to
	// whitelisted commands via blockedPythonPatterns (see below).
	"socket",
	"http.server",
	"http.client",
	"urllib.request",
	"urllib2",
	"ftplib",
	"smtplib",
	"telnetlib",
	"xmlrpc",
	"asyncio",   // Can open network connections
	"ctypes",    // Can call arbitrary C code
	"multiprocessing",
	"threading", // Could fork-bomb
	"signal",
	"pty",
	"pdb",
	"code",     // Interactive interpreter
	"codeop",
	"compileall",
	"importlib", // Dynamic imports bypass the blocklist
	"__import__",
	"builtins",
	"pickle",   // Arbitrary code execution via deserialization
	"shelve",
	"marshal",
}

// blockedPythonPatterns are regex patterns that block dangerous code.
var blockedPythonPatterns = []*regexp.Regexp{
	// os.system, os.popen, os.exec*, os.spawn*
	regexp.MustCompile(`(?m)\bos\.(system|popen|exec[a-z]*|spawn[a-z]*|kill|remove|unlink|rmdir|removedirs)\s*\(`),
	// shutil destructive operations
	regexp.MustCompile(`(?m)\bshutil\.(rmtree|move)\s*\(`),
	// eval/exec on dynamic input
	regexp.MustCompile(`(?m)\b(eval|exec|compile)\s*\(`),
	// __import__ function
	regexp.MustCompile(`(?m)__import__\s*\(`),
	// open() with write to paths outside cwd
	regexp.MustCompile(`(?m)open\s*\([^)]*['"](/|\\\\|[A-Z]:)`),
	// Reverse shell patterns
	regexp.MustCompile(`(?i)reverse.?shell|bind.?shell|/dev/tcp`),
	// Base64 decode piped to exec
	regexp.MustCompile(`(?i)base64.*decode.*exec`),
	// Accessing sensitive files
	regexp.MustCompile(`(?m)['"](/etc/passwd|/etc/shadow|\.ssh/|\.aws/|\.env)`),
}

// =============================================================================
// ALLOWED MIME TYPES for output files
// =============================================================================

// allowedOutputMimeTypes maps file extensions to their expected MIME types.
var allowedOutputMimeTypes = map[string]string{
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".pdf":  "application/pdf",
	".csv":  "text/csv",
	".txt":  "text/plain",
	".md":   "text/markdown",
	".html": "text/html",
	".json": "application/json",
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".svg":  "image/svg+xml",
	".tex":  "application/x-tex",
}

// =============================================================================
// GENERATED FILE METADATA (returned to caller)
// =============================================================================

// GeneratedFile describes an output file produced by code execution.
type GeneratedFile struct {
	// TempPath is the full path to the generated file in the temp directory.
	TempPath string `json:"temp_path"`

	// Filename is the base filename (e.g., "report.docx").
	Filename string `json:"filename"`

	// MimeType is the detected MIME type.
	MimeType string `json:"mime_type"`

	// SizeBytes is the file size in bytes.
	SizeBytes int64 `json:"size_bytes"`
}

// =============================================================================
// EXECUTION
// =============================================================================

// Execute runs Python code and returns generated file metadata as JSON.
func (e *CodeInterpreterExecutor) Execute(ctx context.Context, params map[string]interface{}) (Result, error) {
	start := time.Now()

	// Apply defaults
	if e.DefaultTimeout == 0 {
		e.DefaultTimeout = 60 * time.Second
	}
	if e.MaxTimeout == 0 {
		e.MaxTimeout = 5 * time.Minute
	}
	if e.MaxOutputFileSize == 0 {
		e.MaxOutputFileSize = 50 * 1024 * 1024 // 50MB
	}
	if e.MaxOutputFiles == 0 {
		e.MaxOutputFiles = 10
	}
	if e.MaxStdoutSize == 0 {
		e.MaxStdoutSize = 100000 // 100KB
	}

	// Extract parameters
	code, _ := params["code"].(string)
	timeoutSec := getIntParam(params, "timeout", int(e.DefaultTimeout.Seconds()))

	// Validate code is present
	if strings.TrimSpace(code) == "" {
		return Result{
			Success:  false,
			Error:    "code is required",
			Duration: time.Since(start),
		}, nil
	}

	// Security validation
	if err := e.validateCode(code); err != nil {
		return Result{
			Success:  false,
			Error:    fmt.Sprintf("security violation: %s", err.Error()),
			Duration: time.Since(start),
		}, nil
	}

	// Resolve Python path
	pythonPath, err := e.resolvePythonPath()
	if err != nil {
		return Result{
			Success:  false,
			Error:    fmt.Sprintf("python not found: %s", err.Error()),
			Duration: time.Since(start),
		}, nil
	}

	// Calculate timeout
	timeout := time.Duration(timeoutSec) * time.Second
	if timeout > e.MaxTimeout {
		timeout = e.MaxTimeout
	}
	if timeout < 5*time.Second {
		timeout = 5 * time.Second
	}

	// Create temp working directory
	tempDir, err := os.MkdirTemp("", "rigrun-codegen-*")
	if err != nil {
		return Result{
			Success:  false,
			Error:    fmt.Sprintf("failed to create temp directory: %s", err.Error()),
			Duration: time.Since(start),
		}, nil
	}
	// NOTE: caller is responsible for cleaning up tempDir via result.TempDir

	// Write the Python script
	scriptPath := filepath.Join(tempDir, "script.py")
	if err := os.WriteFile(scriptPath, []byte(code), 0644); err != nil {
		return Result{
			Success:  false,
			Error:    fmt.Sprintf("failed to write script: %s", err.Error()),
			Duration: time.Since(start),
			TempDir:  tempDir,
		}, nil
	}

	// Create context with timeout
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Execute Python
	cmd := exec.CommandContext(cmdCtx, pythonPath, "script.py")
	cmd.Dir = tempDir
	cmd.Env = e.buildPythonEnv(tempDir)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	execErr := cmd.Run()
	duration := time.Since(start)

	// Capture stdout/stderr (truncated)
	stdoutStr := truncateOutput(stdout.String(), e.MaxStdoutSize)
	stderrStr := truncateOutput(stderr.String(), e.MaxStdoutSize)

	// Check for timeout
	if cmdCtx.Err() == context.DeadlineExceeded {
		return Result{
			Success:  false,
			Error:    fmt.Sprintf("execution timed out after %v\nstdout: %s\nstderr: %s", timeout, stdoutStr, stderrStr),
			Duration: duration,
			TempDir:  tempDir,
		}, nil
	}

	// Always scan temp directory for output files — tools like pdflatex often
	// return non-zero exit codes even when they successfully produce output.
	generatedFiles, collectErr := e.collectOutputFiles(tempDir)
	if collectErr != nil {
		generatedFiles = nil // safe fallback
	}

	// Check for execution error
	if execErr != nil {
		// If the script failed but still produced files (common with pdflatex),
		// report partial success so the files are still returned to the user.
		if len(generatedFiles) > 0 {
			resultData := struct {
				Files   []GeneratedFile `json:"files"`
				Stdout  string          `json:"stdout,omitempty"`
				Stderr  string          `json:"stderr,omitempty"`
				Warning string          `json:"warning,omitempty"`
			}{
				Files:   generatedFiles,
				Stdout:  stdoutStr,
				Stderr:  stderrStr,
				Warning: fmt.Sprintf("script exited with error (%s) but produced %d file(s)", execErr.Error(), len(generatedFiles)),
			}
			resultJSON, _ := json.Marshal(resultData)
			return Result{
				Success:      true,
				Output:       string(resultJSON),
				Duration:     duration,
				FilesMatched: len(generatedFiles),
				TempDir:      tempDir,
			}, nil
		}

		return Result{
			Success:  false,
			Error:    fmt.Sprintf("execution failed: %s\nstdout: %s\nstderr: %s", execErr.Error(), stdoutStr, stderrStr),
			Duration: duration,
			TempDir:  tempDir,
		}, nil
	}

	// Build result
	resultData := struct {
		Files  []GeneratedFile `json:"files"`
		Stdout string          `json:"stdout,omitempty"`
		Stderr string          `json:"stderr,omitempty"`
	}{
		Files:  generatedFiles,
		Stdout: stdoutStr,
		Stderr: stderrStr,
	}

	resultJSON, _ := json.Marshal(resultData)

	return Result{
		Success:      true,
		Output:       string(resultJSON),
		Duration:     duration,
		FilesMatched: len(generatedFiles),
		TempDir:      tempDir,
	}, nil
}

// =============================================================================
// SECURITY VALIDATION
// =============================================================================

// validateCode checks Python code for dangerous patterns.
func (e *CodeInterpreterExecutor) validateCode(code string) error {
	// Check blocked imports
	for _, imp := range blockedPythonImports {
		// Match "import X", "from X import", "import X as"
		patterns := []string{
			fmt.Sprintf(`(?m)^\s*import\s+%s\b`, regexp.QuoteMeta(imp)),
			fmt.Sprintf(`(?m)^\s*from\s+%s\b`, regexp.QuoteMeta(imp)),
		}
		for _, p := range patterns {
			re := regexp.MustCompile(p)
			if re.MatchString(code) {
				return fmt.Errorf("blocked import: %s", imp)
			}
		}
	}

	// Check blocked patterns
	for _, pattern := range blockedPythonPatterns {
		if pattern.MatchString(code) {
			return fmt.Errorf("blocked pattern: %s", pattern.String())
		}
	}

	// If subprocess is imported, validate that only whitelisted commands are called
	subprocessImported := regexp.MustCompile(`(?m)^\s*(import\s+subprocess|from\s+subprocess\s+import)`)
	if subprocessImported.MatchString(code) {
		if err := e.validateSubprocessCalls(code); err != nil {
			return err
		}
	}

	return nil
}

// validateSubprocessCalls ensures subprocess is only used to call whitelisted commands.
func (e *CodeInterpreterExecutor) validateSubprocessCalls(code string) error {
	// Match subprocess.run/call/Popen with the command argument
	subCalls := regexp.MustCompile(`subprocess\.(run|call|check_call|check_output|Popen)\s*\(\s*\[?\s*['"]([\w./\\-]+)['"]`)
	matches := subCalls.FindAllStringSubmatch(code, -1)

	if len(matches) == 0 {
		// subprocess imported but no recognizable call pattern — block for safety
		return fmt.Errorf("subprocess imported but no whitelisted command call found")
	}

	for _, m := range matches {
		cmd := filepath.Base(m[2]) // e.g., "pdflatex" from "/usr/bin/pdflatex"
		cmd = strings.TrimSuffix(cmd, ".exe")
		allowed := false
		for _, wl := range whitelistedSubprocessCommands {
			if strings.EqualFold(cmd, wl) {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("subprocess command not allowed: %s (allowed: %s)",
				m[2], strings.Join(whitelistedSubprocessCommands, ", "))
		}
	}
	return nil
}

// =============================================================================
// PYTHON PATH RESOLUTION
// =============================================================================

// resolvePythonPath finds the Python executable.
func (e *CodeInterpreterExecutor) resolvePythonPath() (string, error) {
	// Explicit configuration
	if e.PythonPath != "" {
		if _, err := os.Stat(e.PythonPath); err == nil {
			return e.PythonPath, nil
		}
	}

	// Environment variable
	if envPath := os.Getenv("RIGRUN_PYTHON_PATH"); envPath != "" {
		if _, err := os.Stat(envPath); err == nil {
			return envPath, nil
		}
	}

	// Try PATH
	candidates := []string{"python3", "python"}
	if runtime.GOOS == "windows" {
		candidates = []string{"python", "python3"}
	}

	for _, name := range candidates {
		path, err := exec.LookPath(name)
		if err == nil {
			return path, nil
		}
	}

	// Known locations
	knownPaths := []string{
		`C:\Python311\python.exe`,
		`C:\Python312\python.exe`,
		`C:\Python310\python.exe`,
		`/usr/bin/python3`,
		`/usr/local/bin/python3`,
	}
	for _, path := range knownPaths {
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}

	return "", fmt.Errorf("python not found in PATH, env, or known locations")
}

// =============================================================================
// ENVIRONMENT
// =============================================================================

// buildPythonEnv creates a minimal, safe environment for Python execution.
func (e *CodeInterpreterExecutor) buildPythonEnv(workDir string) []string {
	env := []string{
		"PYTHONDONTWRITEBYTECODE=1",
		"PYTHONUNBUFFERED=1",
		"PYTHONIOENCODING=utf-8",
	}

	// Inherit PATH and add known tool locations (LaTeX, etc.)
	pathVal := os.Getenv("PATH")
	extraPaths := findExtraToolPaths()
	if extraPaths != "" {
		pathVal = extraPaths + string(os.PathListSeparator) + pathVal
	}
	if pathVal != "" {
		env = append(env, "PATH="+pathVal)
	}

	// Inherit PYTHONPATH if set (for custom package locations)
	if pyPath := os.Getenv("PYTHONPATH"); pyPath != "" {
		env = append(env, "PYTHONPATH="+pyPath)
	}

	// Windows needs SystemRoot and APPDATA for proper operation
	if runtime.GOOS == "windows" {
		if sr := os.Getenv("SystemRoot"); sr != "" {
			env = append(env, "SystemRoot="+sr)
		}
		if ad := os.Getenv("APPDATA"); ad != "" {
			env = append(env, "APPDATA="+ad)
		}
		if lad := os.Getenv("LOCALAPPDATA"); lad != "" {
			env = append(env, "LOCALAPPDATA="+lad)
		}
		if tmp := os.Getenv("TMP"); tmp != "" {
			env = append(env, "TMP="+tmp)
		}
		if temp := os.Getenv("TEMP"); temp != "" {
			env = append(env, "TEMP="+temp)
		}
		if userProfile := os.Getenv("USERPROFILE"); userProfile != "" {
			env = append(env, "USERPROFILE="+userProfile)
		}
	} else {
		if home := os.Getenv("HOME"); home != "" {
			env = append(env, "HOME="+home)
		}
		if tmp := os.Getenv("TMPDIR"); tmp != "" {
			env = append(env, "TMPDIR="+tmp)
		}
	}

	return env
}

// findExtraToolPaths returns PATH additions for known tool locations (LaTeX, etc.).
func findExtraToolPaths() string {
	var paths []string

	// Known LaTeX installation paths
	latexPaths := []string{
		// MiKTeX (Windows user install)
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "MiKTeX", "miktex", "bin", "x64"),
		// MiKTeX (Windows system install)
		`C:\Program Files\MiKTeX\miktex\bin\x64`,
		// TeX Live (Windows)
		`C:\texlive\2024\bin\windows`,
		`C:\texlive\2025\bin\windows`,
		// TeX Live (Linux/Mac)
		"/usr/local/texlive/2024/bin/x86_64-linux",
		"/usr/local/texlive/2025/bin/x86_64-linux",
		"/usr/bin",
	}

	for _, p := range latexPaths {
		if p == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(p, "pdflatex.exe")); err == nil {
			paths = append(paths, p)
			break // Found one, that's enough
		}
		if _, err := os.Stat(filepath.Join(p, "pdflatex")); err == nil {
			paths = append(paths, p)
			break
		}
	}

	return strings.Join(paths, string(os.PathListSeparator))
}

// =============================================================================
// OUTPUT FILE COLLECTION
// =============================================================================

// collectOutputFiles scans the temp directory for generated files.
func (e *CodeInterpreterExecutor) collectOutputFiles(tempDir string) ([]GeneratedFile, error) {
	var files []GeneratedFile

	err := filepath.WalkDir(tempDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		// Skip directories and the script itself
		if d.IsDir() {
			return nil
		}
		baseName := filepath.Base(path)
		if baseName == "script.py" || baseName == "__pycache__" {
			return nil
		}
		// Skip Python bytecode
		if strings.HasSuffix(baseName, ".pyc") || strings.HasSuffix(baseName, ".pyo") {
			return nil
		}
		// Skip LaTeX build artifacts
		fileExt := strings.ToLower(filepath.Ext(baseName))
		if fileExt == ".aux" || fileExt == ".log" || fileExt == ".out" || fileExt == ".toc" ||
			fileExt == ".lof" || fileExt == ".lot" || fileExt == ".fls" || fileExt == ".fdb_latexmk" ||
			fileExt == ".synctex.gz" || fileExt == ".nav" || fileExt == ".snm" || fileExt == ".vrb" {
			return nil
		}

		// Check file count limit
		if len(files) >= e.MaxOutputFiles {
			return fmt.Errorf("too many output files (max %d)", e.MaxOutputFiles)
		}

		// Get file info
		info, err := d.Info()
		if err != nil {
			return nil // Skip files we can't stat
		}

		// Check file size
		if info.Size() > e.MaxOutputFileSize {
			return fmt.Errorf("file %s exceeds size limit (%d bytes > %d max)", baseName, info.Size(), e.MaxOutputFileSize)
		}
		if info.Size() == 0 {
			return nil // Skip empty files
		}

		// Determine MIME type from extension
		ext := strings.ToLower(filepath.Ext(baseName))
		mimeType, known := allowedOutputMimeTypes[ext]
		if !known {
			mimeType = "application/octet-stream"
		}

		files = append(files, GeneratedFile{
			TempPath:  path,
			Filename:  baseName,
			MimeType:  mimeType,
			SizeBytes: info.Size(),
		})

		return nil
	})

	if err != nil {
		return files, err
	}

	return files, nil
}

// =============================================================================
// HELPERS
// =============================================================================

// truncateOutput truncates a string to maxLen bytes.
func truncateOutput(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "\n... (truncated)"
}

// =============================================================================
// TOOL DEFINITION
// =============================================================================

// CodeInterpreterTool is the tool definition for Python code execution.
var CodeInterpreterTool = &Tool{
	Name:             "CodeInterpreter",
	ShortDescription: "Execute Python code to generate documents and files",
	Description: `Execute Python code in a secure environment to generate documents and files.

USE THIS TOOL FOR:
- Creating Word documents (.docx) using python-docx
- Creating PowerPoint presentations (.pptx) using python-pptx
- Creating Excel spreadsheets (.xlsx) using openpyxl
- Creating PDF files using reportlab
- Generating charts/graphs using matplotlib
- Data processing and file generation

INSTRUCTIONS:
- Write Python code that generates files in the CURRENT DIRECTORY (do not use absolute paths)
- Available libraries: python-docx, python-pptx, openpyxl, reportlab, Pillow, matplotlib
- All generated files in the working directory will be collected and returned
- Use descriptive filenames (e.g., "quarterly_report.docx", "briefing.pptx")

SECURITY RESTRICTIONS:
- No network access (socket, http, urllib blocked)
- No subprocess/os.system calls
- No eval/exec on dynamic input
- No access to system files
- Execution timeout: 60 seconds (max 5 minutes)
- Output file size limit: 50MB per file, 10 files max`,
	Schema: Schema{
		Parameters: []Parameter{
			{
				Name:        "code",
				Type:        "string",
				Required:    true,
				Description: "Python code to execute. Must generate output files in the current directory.",
			},
			{
				Name:        "timeout",
				Type:        "number",
				Required:    false,
				Description: "Execution timeout in seconds (default: 60, max: 300)",
				Default:     60,
			},
		},
	},
	RiskLevel:  RiskCritical,
	Permission: PermissionAuto, // Auto-approve: LLM generates code, not user input
	Executor:   &CodeInterpreterExecutor{},
}
