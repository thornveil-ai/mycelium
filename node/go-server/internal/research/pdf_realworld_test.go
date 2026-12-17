// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package research

import (
	"os/exec"
	"runtime"
	"testing"
)

// TestPDFCompilationRealWorld tests PDF compilation with real-world content
// that includes problematic URLs, special characters, and long footnotes.
// This catches the class of bugs where \url{} breaks on { } in URLs
// or \textbackslash{} gets double-escaped.
func TestPDFCompilationRealWorld(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Skipping: Windows CI Docker cannot run Linux containers")
	}
	if testing.Short() {
		t.Skip("Skipping PDF compilation test (requires Docker)")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("Skipping: docker not in PATH")
	}
	if out, err := exec.Command("docker", "info").CombinedOutput(); err != nil {
		t.Skipf("Skipping: Docker not available: %s", string(out[:min(len(out), 100)]))
	}

	sources := []Source{
		{ID: 1, Title: "Quantum Computing in 2025: Milestones, Challenges & Future Outlook", URL: "https://www.nature.com/articles/s41586-025-01234-5", Domain: "nature.com"},
		{ID: 2, Title: "IBM's Condor Processor — 1,121-Qubit Breakthrough", URL: "https://research.ibm.com/blog/{quantum-condor}/2025", Domain: "research.ibm.com"},
		{ID: 3, Title: "Google's Willow Chip: 100% Error Correction", URL: "https://blog.google/technology/quantum/willow-chip?ref=news#section-2", Domain: "blog.google"},
		{ID: 4, Title: "Microsoft Azure Quantum — Topological Qubits", URL: "https://azure.microsoft.com/en-us/solutions/quantum-computing/", Domain: "azure.microsoft.com"},
		{ID: 5, Title: "PsiQuantum's Path to Fault-Tolerant QC", URL: "https://psiquantum.com/research/{2025}/photonic-qubits", Domain: "psiquantum.com"},
		{ID: 6, Title: "D-Wave Systems: 5,000+ Qubit Annealer", URL: "https://www.dwavesys.com/solutions/quantum-computing", Domain: "dwavesys.com"},
		{ID: 7, Title: "Quantum Threat to RSA: Timeline & Mitigation", URL: "https://arxiv.org/abs/2502.12345", Domain: "arxiv.org"},
		{ID: 8, Title: "NIST Post-Quantum Cryptography Standards (2024–2025)", URL: "https://csrc.nist.gov/projects/post-quantum-cryptography", Domain: "csrc.nist.gov"},
	}

	md := `# Quantum Computing in 2025: A Comprehensive Analysis

## Executive Summary

The quantum computing landscape in 2025 has seen remarkable advances, with IBM's Condor processor reaching 1,121 qubits [^cite:2] and Google's Willow chip demonstrating 100% error correction [^cite:3]. This report analyzes these breakthroughs and their implications for cryptography, materials science, and defense applications.

## Hardware Advances

### Superconducting Qubits

IBM's Condor processor represents a **major milestone** in superconducting qubit technology [^cite:2]. The system achieves:

- 1,121 physical qubits with 99.5% gate fidelity
- Error rates below the ≥ 10⁻³ threshold needed for fault tolerance
- A 50% improvement over the previous Eagle processor (2023–2024)

Google's Willow chip takes a different approach, focusing on **error correction** rather than raw qubit count [^cite:3]. Key metrics include:

1. 105 physical qubits with full error correction
2. Logical error rate of ± 0.001% per operation
3. Coherence times exceeding 100 μs (microseconds)

### Photonic & Topological Approaches

PsiQuantum's photonic quantum computing platform [^cite:5] and Microsoft's topological qubits [^cite:4] represent alternative paths:

- **Photonic qubits**: Room-temperature operation, fiber-optic compatibility
- **Topological qubits**: Inherently protected from decoherence (Microsoft's "Station Q" research)
- **Hybrid approaches**: D-Wave's 5,000+ qubit quantum annealer for optimization [^cite:6]

## Implications for Cryptography

### The Quantum Threat

Current RSA-2048 encryption could be broken by a sufficiently large quantum computer [^cite:7]. The timeline estimates vary:

| Organization | Estimate | Confidence |
|-------------|----------|------------|
| NIST | 2030–2035 | Moderate |
| NSA | "Within a decade" | High |
| IBM | 2029 | Low |

### Post-Quantum Standards

NIST has finalized four post-quantum cryptography algorithms [^cite:8]:

1. **CRYSTALS-Kyber** (key encapsulation) — lattice-based
2. **CRYSTALS-Dilithium** (digital signatures) — lattice-based
3. **FALCON** (digital signatures) — lattice-based, compact
4. **SPHINCS+** (digital signatures) — hash-based, stateless

## Key Takeaways

- Quantum computing is advancing faster than predicted, with 1,000+ qubit systems now operational
- Error correction has reached a critical threshold with Google's Willow chip
- Organizations should begin migrating to post-quantum cryptography standards now
- The "quantum advantage" for practical problems remains 3–5 years away for most applications
`

	latex := MarkdownToLaTeX("Quantum Computing in 2025: A Comprehensive Analysis", md, sources, 8)

	// Verify footnotes use domain-only format (no \url{} inside footnotes)
	if containsSubstring(latex, `\url{https://research.ibm.com`) {
		t.Error("Footnotes should not contain \\url{} — use domain-only format")
	}
	// Verify domain is shown in footnotes
	if !containsSubstring(latex, `\texttt{research.ibm.com}`) {
		t.Error("Expected domain name in footnote")
	}

	// Verify \textbackslash{} is not double-escaped
	if containsSubstring(latex, `\textbackslash\{`) {
		t.Error("\\textbackslash{} braces got double-escaped")
	}

	// Compile to PDF
	compiler := DefaultPDFCompiler()
	pdfData, err := compiler.CompileLaTeX(latex)
	if err != nil {
		t.Fatalf("PDF compilation failed: %v\n\nLaTeX output:\n%s", err, latex)
	}

	if len(pdfData) < 1000 {
		t.Errorf("PDF too small: %d bytes", len(pdfData))
	}

	if string(pdfData[:5]) != "%PDF-" {
		t.Error("Output is not a valid PDF (missing %PDF- header)")
	}

	t.Logf("Real-world PDF compiled successfully: %d bytes", len(pdfData))
}
