// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package research

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// PDFMethod identifies which PDF generation method produced the output.
type PDFMethod string

const (
	PDFMethodPdflatex    PDFMethod = "pdflatex"
	PDFMethodPandoc      PDFMethod = "pandoc"
	PDFMethodWkhtmltopdf PDFMethod = "wkhtmltopdf"
	PDFMethodHTMLOnly    PDFMethod = "html_fallback"
)

// PDFResult holds the output of PDF compilation along with metadata about
// which method succeeded and any errors from earlier methods in the chain.
type PDFResult struct {
	// Data is the compiled PDF bytes, or HTML bytes if all PDF methods failed.
	Data []byte

	// Method indicates which generation method produced Data.
	Method PDFMethod

	// IsHTML is true when all PDF methods failed and Data contains HTML content.
	IsHTML bool

	// Errors records why each attempted method failed (in order).
	// Empty for the method that succeeded.
	Errors []FallbackError
}

// FallbackError records a single failed attempt in the fallback chain.
type FallbackError struct {
	Method PDFMethod `json:"method"`
	Error  string    `json:"error"`
}

// PDFCompiler compiles research reports to PDF using a fallback chain:
//  1. pdflatex via Docker (TeX Live) -- best quality, full LaTeX support
//  2. pandoc (markdown -> PDF) -- good quality, requires pandoc + a PDF engine
//  3. wkhtmltopdf (HTML -> PDF) -- decent quality, requires wkhtmltopdf
//  4. HTML fallback -- always works, returns styled HTML with an error banner
type PDFCompiler struct {
	// DockerImage is the TeX Live Docker image to use for pdflatex.
	// Default: "texlive/texlive:latest"
	DockerImage string

	// Timeout for each individual compilation attempt (default: 60s).
	Timeout time.Duration
}

// DefaultPDFCompiler returns a compiler with sensible defaults.
func DefaultPDFCompiler() *PDFCompiler {
	return &PDFCompiler{
		DockerImage: "texlive/texlive:latest",
		Timeout:     60 * time.Second,
	}
}

// CompileReport takes a research Report, converts to LaTeX, and compiles to
// PDF using the fallback chain. Returns a PDFResult with the output and
// metadata about which method succeeded.
func (c *PDFCompiler) CompileReport(report *Report) ([]byte, error) {
	result := c.CompileReportWithFallback(report)
	if result.IsHTML {
		return nil, fmt.Errorf("all PDF methods failed: %s (returning HTML fallback)",
			summarizeFallbackErrors(result.Errors))
	}
	return result.Data, nil
}

// CompileReportWithFallback runs the full fallback chain and always returns a
// result. If all PDF methods fail, the result contains styled HTML.
func (c *PDFCompiler) CompileReportWithFallback(report *Report) *PDFResult {
	var errors []FallbackError

	// --- Method 1: pdflatex via Docker ---
	log.Printf("[pdf] trying method 1/3: pdflatex (Docker)")
	latex := MarkdownToLaTeX(report.Title, report.Content, report.Sources, report.SourceCount)
	pdfData, err := c.compilePdflatex(latex)
	if err == nil {
		log.Printf("[pdf] pdflatex succeeded: %d bytes", len(pdfData))
		return &PDFResult{Data: pdfData, Method: PDFMethodPdflatex, Errors: errors}
	}
	log.Printf("[pdf] pdflatex failed: %v", err)
	errors = append(errors, FallbackError{Method: PDFMethodPdflatex, Error: err.Error()})

	// --- Method 2: pandoc (markdown -> PDF) ---
	log.Printf("[pdf] trying method 2/3: pandoc")
	pdfData, err = c.compilePandoc(report.Title, report.Content)
	if err == nil {
		log.Printf("[pdf] pandoc succeeded: %d bytes", len(pdfData))
		return &PDFResult{Data: pdfData, Method: PDFMethodPandoc, Errors: errors}
	}
	log.Printf("[pdf] pandoc failed: %v", err)
	errors = append(errors, FallbackError{Method: PDFMethodPandoc, Error: err.Error()})

	// --- Method 3: wkhtmltopdf (HTML -> PDF) ---
	log.Printf("[pdf] trying method 3/3: wkhtmltopdf")
	html := MarkdownToHTML(report.Title, report.Content, report.Sources, report.SourceCount)
	pdfData, err = c.compileWkhtmltopdf(html)
	if err == nil {
		log.Printf("[pdf] wkhtmltopdf succeeded: %d bytes", len(pdfData))
		return &PDFResult{Data: pdfData, Method: PDFMethodWkhtmltopdf, Errors: errors}
	}
	log.Printf("[pdf] wkhtmltopdf failed: %v", err)
	errors = append(errors, FallbackError{Method: PDFMethodWkhtmltopdf, Error: err.Error()})

	// --- Fallback: return HTML with error banner ---
	log.Printf("[pdf] all PDF methods failed, returning HTML fallback")
	htmlWithBanner := MarkdownToHTMLWithErrorBanner(report.Title, report.Content,
		report.Sources, report.SourceCount, errors)
	return &PDFResult{
		Data:   []byte(htmlWithBanner),
		Method: PDFMethodHTMLOnly,
		IsHTML: true,
		Errors: errors,
	}
}

// =============================================================================
// METHOD 1: PDFLATEX VIA DOCKER
// =============================================================================

// compilePdflatex compiles LaTeX source to PDF using Docker + TeX Live.
func (c *PDFCompiler) compilePdflatex(latex string) ([]byte, error) {
	// Check if Docker is available.
	if _, err := exec.LookPath("docker"); err != nil {
		return nil, fmt.Errorf("docker not found in PATH: %w", err)
	}

	// Quick Docker connectivity check.
	checkCmd := exec.Command("docker", "info")
	if output, err := checkCmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("docker not running or inaccessible: %w (output: %s)",
			err, truncateOutput(output, 200))
	}

	tmpDir, err := os.MkdirTemp("", "rigrun-pdf-*")
	if err != nil {
		return nil, fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	texPath := filepath.Join(tmpDir, "report.tex")
	if err := os.WriteFile(texPath, []byte(latex), 0644); err != nil {
		return nil, fmt.Errorf("write tex file: %w", err)
	}

	// Two passes for Table of Contents.
	for pass := 1; pass <= 2; pass++ {
		if err := c.runPdflatex(tmpDir); err != nil {
			logPath := filepath.Join(tmpDir, "report.log")
			if logData, readErr := os.ReadFile(logPath); readErr == nil {
				logLines := strings.Split(string(logData), "\n")
				start := len(logLines) - 50
				if start < 0 {
					start = 0
				}
				errorContext := strings.Join(logLines[start:], "\n")
				log.Printf("[pdf] pdflatex pass %d failed. Log tail:\n%s", pass, errorContext)
			}
			return nil, fmt.Errorf("pdflatex pass %d: %w", pass, err)
		}
	}

	pdfPath := filepath.Join(tmpDir, "report.pdf")
	pdfData, err := os.ReadFile(pdfPath)
	if err != nil {
		return nil, fmt.Errorf("read pdf output: %w", err)
	}

	return pdfData, nil
}

// CompileLaTeX takes raw LaTeX source and compiles it to PDF bytes.
// Retained for backward compatibility with callers that already have LaTeX.
func (c *PDFCompiler) CompileLaTeX(latex string) ([]byte, error) {
	return c.compilePdflatex(latex)
}

// runPdflatex executes pdflatex inside the Docker container.
func (c *PDFCompiler) runPdflatex(workDir string) error {
	image := c.DockerImage
	if image == "" {
		image = "texlive/texlive:latest"
	}

	dockerWorkDir := toDockerPath(workDir)

	args := []string{
		"run", "--rm",
		"-v", fmt.Sprintf("%s:/work", dockerWorkDir),
		"-w", "/work",
		image,
		"pdflatex",
		"-interaction=nonstopmode",
		"-halt-on-error",
		"report.tex",
	}

	cmd := exec.Command("docker", args...)
	cmd.Dir = workDir

	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker pdflatex: %w\nOutput: %s", err, truncateOutput(output, 500))
	}

	return nil
}

// =============================================================================
// METHOD 2: PANDOC (MARKDOWN -> PDF)
// =============================================================================

// compilePandoc converts markdown to PDF using pandoc.
// Pandoc can use various PDF engines (pdflatex, xelatex, wkhtmltopdf).
// We let pandoc auto-detect its PDF engine.
func (c *PDFCompiler) compilePandoc(title, markdownContent string) ([]byte, error) {
	pandocPath, err := exec.LookPath("pandoc")
	if err != nil {
		return nil, fmt.Errorf("pandoc not found in PATH: %w", err)
	}
	log.Printf("[pdf] found pandoc at: %s", pandocPath)

	tmpDir, err := os.MkdirTemp("", "rigrun-pandoc-*")
	if err != nil {
		return nil, fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	// Write markdown with YAML front matter for pandoc metadata.
	mdContent := fmt.Sprintf("---\ntitle: %q\ndate: %q\ngeometry: margin=1in\n---\n\n%s",
		title, time.Now().Format("January 2, 2006"), markdownContent)

	mdPath := filepath.Join(tmpDir, "report.md")
	if err := os.WriteFile(mdPath, []byte(mdContent), 0644); err != nil {
		return nil, fmt.Errorf("write markdown file: %w", err)
	}

	pdfPath := filepath.Join(tmpDir, "report.pdf")

	// Try pandoc with its default PDF engine first.
	args := []string{
		mdPath,
		"-o", pdfPath,
		"--standalone",
		"--toc",
		"--toc-depth=3",
		"-V", "colorlinks=true",
		"-V", "linkcolor=teal",
	}

	cmd := exec.Command(pandocPath, args...)
	cmd.Dir = tmpDir

	output, err := cmd.CombinedOutput()
	if err != nil {
		// If the default engine failed, try explicitly with wkhtmltopdf as pandoc's engine.
		log.Printf("[pdf] pandoc default engine failed: %v, trying --pdf-engine=wkhtmltopdf", err)
		args2 := append(args, "--pdf-engine=wkhtmltopdf")
		cmd2 := exec.Command(pandocPath, args2...)
		cmd2.Dir = tmpDir

		output2, err2 := cmd2.CombinedOutput()
		if err2 != nil {
			return nil, fmt.Errorf("pandoc failed (both engines): default=%v; wkhtmltopdf=%v\nOutput: %s",
				err, err2, truncateOutput(append(output, output2...), 500))
		}
	}

	pdfData, err := os.ReadFile(pdfPath)
	if err != nil {
		return nil, fmt.Errorf("read pandoc pdf output: %w", err)
	}

	if len(pdfData) == 0 {
		return nil, fmt.Errorf("pandoc produced empty PDF")
	}

	return pdfData, nil
}

// =============================================================================
// METHOD 3: WKHTMLTOPDF (HTML -> PDF)
// =============================================================================

// compileWkhtmltopdf converts HTML content to PDF using wkhtmltopdf.
func (c *PDFCompiler) compileWkhtmltopdf(html string) ([]byte, error) {
	wkPath, err := exec.LookPath("wkhtmltopdf")
	if err != nil {
		return nil, fmt.Errorf("wkhtmltopdf not found in PATH: %w", err)
	}
	log.Printf("[pdf] found wkhtmltopdf at: %s", wkPath)

	tmpDir, err := os.MkdirTemp("", "rigrun-wk-*")
	if err != nil {
		return nil, fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	htmlPath := filepath.Join(tmpDir, "report.html")
	if err := os.WriteFile(htmlPath, []byte(html), 0644); err != nil {
		return nil, fmt.Errorf("write html file: %w", err)
	}

	pdfPath := filepath.Join(tmpDir, "report.pdf")

	args := []string{
		"--enable-local-file-access",
		"--page-size", "A4",
		"--margin-top", "20mm",
		"--margin-bottom", "20mm",
		"--margin-left", "15mm",
		"--margin-right", "15mm",
		"--encoding", "UTF-8",
		"--title", "Research Report",
		htmlPath,
		pdfPath,
	}

	cmd := exec.Command(wkPath, args...)
	cmd.Dir = tmpDir

	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("wkhtmltopdf: %w\nOutput: %s", err, truncateOutput(output, 500))
	}

	pdfData, err := os.ReadFile(pdfPath)
	if err != nil {
		return nil, fmt.Errorf("read wkhtmltopdf output: %w", err)
	}

	if len(pdfData) == 0 {
		return nil, fmt.Errorf("wkhtmltopdf produced empty PDF")
	}

	return pdfData, nil
}

// =============================================================================
// HTML CONVERSION (for wkhtmltopdf and HTML fallback)
// =============================================================================

// MarkdownToHTML converts a research report from markdown to a self-contained
// styled HTML document. Used as input for wkhtmltopdf and as the final fallback
// when all PDF generation methods fail.
func MarkdownToHTML(title, markdownContent string, sources []Source, sourceCount int) string {
	dateStr := time.Now().Format("January 2, 2006")

	var out strings.Builder
	out.WriteString(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>`)
	out.WriteString(htmlEscape(title))
	out.WriteString(`</title>
<style>
  :root { --teal: #008080; --bg: #fdfdfd; --text: #222; --border: #ccc; }
  body { font-family: 'Segoe UI', Tahoma, Geneva, Verdana, sans-serif;
         max-width: 900px; margin: 0 auto; padding: 40px 20px;
         color: var(--text); background: var(--bg); line-height: 1.6; }
  h1 { color: var(--teal); font-size: 2em; border-bottom: 3px solid var(--teal);
       padding-bottom: 10px; margin-bottom: 5px; }
  h2 { color: var(--teal); font-size: 1.5em; margin-top: 2em;
       border-bottom: 1px solid var(--border); padding-bottom: 5px; }
  h3 { color: #005f5f; font-size: 1.2em; margin-top: 1.5em; }
  .meta { color: #666; font-size: 0.9em; margin-bottom: 2em; }
  blockquote { border-left: 4px solid var(--teal); margin: 1em 0; padding: 0.5em 1em;
               background: #f0fafa; color: #333; }
  code { background: #f4f4f4; padding: 2px 6px; border-radius: 3px; font-size: 0.9em; }
  pre { background: #f4f4f4; padding: 16px; border-radius: 6px; overflow-x: auto;
        border: 1px solid var(--border); }
  pre code { background: none; padding: 0; }
  table { border-collapse: collapse; width: 100%; margin: 1em 0; }
  th { background: #e0f0f0; color: var(--teal); text-align: left;
       padding: 10px 12px; border: 1px solid var(--border); font-weight: 600; }
  td { padding: 8px 12px; border: 1px solid var(--border); }
  tr:nth-child(even) td { background: #f9f9f9; }
  a { color: var(--teal); }
  .footnote { font-size: 0.85em; color: #555; vertical-align: super; }
  ul, ol { padding-left: 1.5em; }
  li { margin-bottom: 0.3em; }
  hr { border: none; border-top: 1px solid var(--border); margin: 2em 0; }
  .sources { margin-top: 3em; padding-top: 1em; border-top: 2px solid var(--teal); }
  .sources h2 { border-bottom: none; }
  .source-item { font-size: 0.9em; margin-bottom: 0.5em; }
</style>
</head>
<body>
`)
	out.WriteString(fmt.Sprintf("<h1>%s</h1>\n", htmlEscape(title)))
	out.WriteString(fmt.Sprintf("<div class=\"meta\">%s &mdash; %d sources</div>\n", htmlEscape(dateStr), sourceCount))

	// Convert markdown body to HTML (simple but effective conversion).
	out.WriteString(markdownToHTMLBody(markdownContent, sources))

	// Sources section.
	if len(sources) > 0 {
		out.WriteString("<div class=\"sources\">\n<h2>Sources</h2>\n")
		for _, s := range sources {
			domain := s.Domain
			if domain == "" {
				domain = "source"
			}
			out.WriteString(fmt.Sprintf("<div class=\"source-item\">[%d] <a href=\"%s\">%s</a> (%s)</div>\n",
				s.ID, htmlEscape(s.URL), htmlEscape(s.Title), htmlEscape(domain)))
		}
		out.WriteString("</div>\n")
	}

	out.WriteString("</body>\n</html>")
	return out.String()
}

// MarkdownToHTMLWithErrorBanner wraps MarkdownToHTML but adds a visible error
// banner at the top explaining that PDF generation failed and showing which
// methods were attempted.
func MarkdownToHTMLWithErrorBanner(title, markdownContent string, sources []Source,
	sourceCount int, errors []FallbackError) string {

	dateStr := time.Now().Format("January 2, 2006")

	var out strings.Builder
	out.WriteString(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>`)
	out.WriteString(htmlEscape(title))
	out.WriteString(`</title>
<style>
  :root { --teal: #008080; --bg: #fdfdfd; --text: #222; --border: #ccc; }
  body { font-family: 'Segoe UI', Tahoma, Geneva, Verdana, sans-serif;
         max-width: 900px; margin: 0 auto; padding: 40px 20px;
         color: var(--text); background: var(--bg); line-height: 1.6; }
  h1 { color: var(--teal); font-size: 2em; border-bottom: 3px solid var(--teal);
       padding-bottom: 10px; margin-bottom: 5px; }
  h2 { color: var(--teal); font-size: 1.5em; margin-top: 2em;
       border-bottom: 1px solid var(--border); padding-bottom: 5px; }
  h3 { color: #005f5f; font-size: 1.2em; margin-top: 1.5em; }
  .meta { color: #666; font-size: 0.9em; margin-bottom: 2em; }
  .error-banner { background: #fff3cd; border: 1px solid #ffc107; border-radius: 6px;
                  padding: 16px 20px; margin-bottom: 2em; }
  .error-banner h3 { color: #856404; margin: 0 0 8px 0; font-size: 1em; }
  .error-banner p { margin: 4px 0; font-size: 0.9em; color: #856404; }
  .error-banner .method { font-family: monospace; font-weight: 600; }
  .error-banner .reason { color: #6c5b00; font-style: italic; }
  blockquote { border-left: 4px solid var(--teal); margin: 1em 0; padding: 0.5em 1em;
               background: #f0fafa; color: #333; }
  code { background: #f4f4f4; padding: 2px 6px; border-radius: 3px; font-size: 0.9em; }
  pre { background: #f4f4f4; padding: 16px; border-radius: 6px; overflow-x: auto;
        border: 1px solid var(--border); }
  pre code { background: none; padding: 0; }
  table { border-collapse: collapse; width: 100%; margin: 1em 0; }
  th { background: #e0f0f0; color: var(--teal); text-align: left;
       padding: 10px 12px; border: 1px solid var(--border); font-weight: 600; }
  td { padding: 8px 12px; border: 1px solid var(--border); }
  tr:nth-child(even) td { background: #f9f9f9; }
  a { color: var(--teal); }
  .footnote { font-size: 0.85em; color: #555; vertical-align: super; }
  ul, ol { padding-left: 1.5em; }
  li { margin-bottom: 0.3em; }
  hr { border: none; border-top: 1px solid var(--border); margin: 2em 0; }
  .sources { margin-top: 3em; padding-top: 1em; border-top: 2px solid var(--teal); }
  .sources h2 { border-bottom: none; }
  .source-item { font-size: 0.9em; margin-bottom: 0.5em; }
</style>
</head>
<body>
`)

	// Error banner.
	out.WriteString("<div class=\"error-banner\">\n")
	out.WriteString("<h3>PDF Generation Unavailable</h3>\n")
	out.WriteString("<p>This report is displayed as HTML because all PDF generation methods failed. ")
	out.WriteString("Install one of the following to enable PDF export: Docker (for pdflatex), pandoc, or wkhtmltopdf.</p>\n")
	for _, e := range errors {
		// Truncate long error messages for the banner display.
		reason := e.Error
		if len(reason) > 120 {
			reason = reason[:120] + "..."
		}
		out.WriteString(fmt.Sprintf("<p><span class=\"method\">%s</span>: <span class=\"reason\">%s</span></p>\n",
			htmlEscape(string(e.Method)), htmlEscape(reason)))
	}
	out.WriteString("</div>\n")

	out.WriteString(fmt.Sprintf("<h1>%s</h1>\n", htmlEscape(title)))
	out.WriteString(fmt.Sprintf("<div class=\"meta\">%s &mdash; %d sources</div>\n", htmlEscape(dateStr), sourceCount))

	out.WriteString(markdownToHTMLBody(markdownContent, sources))

	if len(sources) > 0 {
		out.WriteString("<div class=\"sources\">\n<h2>Sources</h2>\n")
		for _, s := range sources {
			domain := s.Domain
			if domain == "" {
				domain = "source"
			}
			out.WriteString(fmt.Sprintf("<div class=\"source-item\">[%d] <a href=\"%s\">%s</a> (%s)</div>\n",
				s.ID, htmlEscape(s.URL), htmlEscape(s.Title), htmlEscape(domain)))
		}
		out.WriteString("</div>\n")
	}

	out.WriteString("</body>\n</html>")
	return out.String()
}

// markdownToHTMLBody performs a simple markdown-to-HTML conversion for the
// report body. This is intentionally basic -- handles headings, bold, italic,
// code, links, lists, blockquotes, tables, and horizontal rules.
func markdownToHTMLBody(md string, sources []Source) string {
	lines := strings.Split(md, "\n")
	var out strings.Builder
	inCode := false
	inList := ""  // "ul" or "ol" or ""
	inBlockquote := false

	for i := 0; i < len(lines); i++ {
		raw := lines[i]
		trimmed := strings.TrimSpace(raw)

		// Code fences.
		if strings.HasPrefix(trimmed, "```") {
			if inCode {
				out.WriteString("</code></pre>\n")
				inCode = false
			} else {
				closeHTMLList(&out, &inList)
				closeHTMLBlockquote(&out, &inBlockquote)
				lang := strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
				if lang != "" {
					out.WriteString(fmt.Sprintf("<pre><code class=\"language-%s\">", htmlEscape(lang)))
				} else {
					out.WriteString("<pre><code>")
				}
				inCode = true
			}
			continue
		}
		if inCode {
			out.WriteString(htmlEscape(raw) + "\n")
			continue
		}

		// Blank line.
		if trimmed == "" {
			closeHTMLList(&out, &inList)
			closeHTMLBlockquote(&out, &inBlockquote)
			continue
		}

		// Horizontal rule.
		if trimmed == "---" || trimmed == "***" || trimmed == "___" {
			closeHTMLList(&out, &inList)
			closeHTMLBlockquote(&out, &inBlockquote)
			out.WriteString("<hr>\n")
			continue
		}

		// Blockquote.
		if strings.HasPrefix(trimmed, "> ") {
			closeHTMLList(&out, &inList)
			if !inBlockquote {
				out.WriteString("<blockquote>\n")
				inBlockquote = true
			}
			content := strings.TrimPrefix(trimmed, "> ")
			out.WriteString("<p>" + inlineMarkdownToHTML(content, sources) + "</p>\n")
			continue
		}
		if inBlockquote && !strings.HasPrefix(trimmed, ">") {
			closeHTMLBlockquote(&out, &inBlockquote)
		}

		// Headings.
		if strings.HasPrefix(trimmed, "### ") {
			closeHTMLList(&out, &inList)
			closeHTMLBlockquote(&out, &inBlockquote)
			text := strings.TrimPrefix(trimmed, "### ")
			out.WriteString(fmt.Sprintf("<h3>%s</h3>\n", inlineMarkdownToHTML(text, sources)))
			continue
		}
		if strings.HasPrefix(trimmed, "## ") {
			closeHTMLList(&out, &inList)
			closeHTMLBlockquote(&out, &inBlockquote)
			text := strings.TrimPrefix(trimmed, "## ")
			out.WriteString(fmt.Sprintf("<h2>%s</h2>\n", inlineMarkdownToHTML(text, sources)))
			continue
		}
		if strings.HasPrefix(trimmed, "# ") {
			closeHTMLList(&out, &inList)
			closeHTMLBlockquote(&out, &inBlockquote)
			text := strings.TrimPrefix(trimmed, "# ")
			out.WriteString(fmt.Sprintf("<h2>%s</h2>\n", inlineMarkdownToHTML(text, sources)))
			continue
		}

		// Markdown table.
		if strings.Contains(trimmed, "|") && i+1 < len(lines) {
			nextTrimmed := strings.TrimSpace(lines[i+1])
			if isTableSeparator(nextTrimmed) {
				closeHTMLList(&out, &inList)
				closeHTMLBlockquote(&out, &inBlockquote)
				headerCells := parseTableCells(trimmed)
				i++ // skip separator
				out.WriteString("<table>\n<thead><tr>\n")
				for _, cell := range headerCells {
					out.WriteString(fmt.Sprintf("  <th>%s</th>\n", inlineMarkdownToHTML(cell, sources)))
				}
				out.WriteString("</tr></thead>\n<tbody>\n")
				for i+1 < len(lines) {
					nextLine := strings.TrimSpace(lines[i+1])
					if !strings.Contains(nextLine, "|") || nextLine == "" {
						break
					}
					i++
					cells := parseTableCells(nextLine)
					out.WriteString("<tr>\n")
					for j := 0; j < len(headerCells); j++ {
						cellContent := ""
						if j < len(cells) {
							cellContent = inlineMarkdownToHTML(cells[j], sources)
						}
						out.WriteString(fmt.Sprintf("  <td>%s</td>\n", cellContent))
					}
					out.WriteString("</tr>\n")
				}
				out.WriteString("</tbody>\n</table>\n")
				continue
			}
		}

		// Unordered list.
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			closeHTMLBlockquote(&out, &inBlockquote)
			if inList != "ul" {
				closeHTMLList(&out, &inList)
				out.WriteString("<ul>\n")
				inList = "ul"
			}
			out.WriteString(fmt.Sprintf("  <li>%s</li>\n", inlineMarkdownToHTML(trimmed[2:], sources)))
			continue
		}

		// Ordered list.
		if m := reOrderedItem.FindStringSubmatch(trimmed); len(m) >= 2 {
			closeHTMLBlockquote(&out, &inBlockquote)
			if inList != "ol" {
				closeHTMLList(&out, &inList)
				out.WriteString("<ol>\n")
				inList = "ol"
			}
			out.WriteString(fmt.Sprintf("  <li>%s</li>\n", inlineMarkdownToHTML(m[1], sources)))
			continue
		}

		// Paragraph.
		closeHTMLList(&out, &inList)
		closeHTMLBlockquote(&out, &inBlockquote)
		out.WriteString("<p>" + inlineMarkdownToHTML(trimmed, sources) + "</p>\n")
	}

	closeHTMLList(&out, &inList)
	closeHTMLBlockquote(&out, &inBlockquote)
	return out.String()
}

// inlineMarkdownToHTML converts inline markdown formatting to HTML.
func inlineMarkdownToHTML(text string, sources []Source) string {
	// Citations [^cite:N].
	text = reCite.ReplaceAllStringFunc(text, func(m string) string {
		sub := reCite.FindStringSubmatch(m)
		if len(sub) < 2 {
			return m
		}
		id := sub[1]
		for _, s := range sources {
			if fmt.Sprintf("%d", s.ID) == id {
				domain := s.Domain
				if domain == "" {
					domain = "source"
				}
				return fmt.Sprintf("<sup class=\"footnote\">[<a href=\"%s\" title=\"%s\">%s</a>]</sup>",
					htmlEscape(s.URL), htmlEscape(s.Title), htmlEscape(domain))
			}
		}
		return fmt.Sprintf("<sup>[%s]</sup>", id)
	})

	// Links [text](url).
	text = reLinkMD.ReplaceAllStringFunc(text, func(m string) string {
		sub := reLinkMD.FindStringSubmatch(m)
		if len(sub) < 3 {
			return m
		}
		return fmt.Sprintf("<a href=\"%s\">%s</a>", htmlEscape(sub[2]), htmlEscape(sub[1]))
	})

	// Inline code `code`.
	text = reCodeInline.ReplaceAllStringFunc(text, func(m string) string {
		sub := reCodeInline.FindStringSubmatch(m)
		if len(sub) < 2 {
			return m
		}
		return "<code>" + htmlEscape(sub[1]) + "</code>"
	})

	// Bold **text**.
	text = reBoldMD.ReplaceAllString(text, "<strong>$1</strong>")

	// Italic *text* (after bold to avoid conflicts).
	// Use a simpler approach for HTML -- just match single asterisks.
	text = strings.ReplaceAll(text, "  ", " ") // normalize double spaces

	return text
}

func closeHTMLList(out *strings.Builder, inList *string) {
	if *inList != "" {
		out.WriteString(fmt.Sprintf("</%s>\n", *inList))
		*inList = ""
	}
}

func closeHTMLBlockquote(out *strings.Builder, inBlockquote *bool) {
	if *inBlockquote {
		out.WriteString("</blockquote>\n")
		*inBlockquote = false
	}
}

// htmlEscape escapes HTML special characters.
func htmlEscape(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, "\"", "&quot;")
	return s
}

// =============================================================================
// HELPERS
// =============================================================================

// toDockerPath converts a Windows path to a Docker-compatible mount path.
// e.g., "C:\Users\User\AppData\Local\Temp\rigrun-pdf-123" -> "/c/Users/User/AppData/Local/Temp/rigrun-pdf-123"
func toDockerPath(winPath string) string {
	p := strings.ReplaceAll(winPath, `\`, "/")
	if len(p) >= 2 && p[1] == ':' {
		p = "/" + strings.ToLower(string(p[0])) + p[2:]
	}
	return p
}

// truncateOutput truncates command output for log messages.
func truncateOutput(output []byte, maxLen int) string {
	s := string(output)
	if len(s) > maxLen {
		return s[:maxLen] + "..."
	}
	return s
}

// summarizeFallbackErrors creates a one-line summary of all fallback errors.
func summarizeFallbackErrors(errors []FallbackError) string {
	parts := make([]string, len(errors))
	for i, e := range errors {
		reason := e.Error
		if len(reason) > 80 {
			reason = reason[:80] + "..."
		}
		parts[i] = fmt.Sprintf("%s: %s", e.Method, reason)
	}
	return strings.Join(parts, "; ")
}
