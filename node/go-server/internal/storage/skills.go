// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package storage

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/util"
)

// =============================================================================
// SKILL TYPE
// =============================================================================

// Skill represents a reusable skill (SKILL.md content) that can be attached to conversations.
type Skill struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Body        string    `json:"body"`
	Enabled     bool      `json:"enabled"`
	BuiltIn     bool      `json:"built_in"`
	UserID      string    `json:"user_id"`
	Tags        []string  `json:"tags,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// =============================================================================
// SKILL STORE
// =============================================================================

// SkillStore handles skill persistence with file-based JSON storage.
type SkillStore struct {
	BaseDir string
	mu      sync.RWMutex
}

// NewSkillStore creates a new skill store with default directory.
func NewSkillStore() (*SkillStore, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	baseDir := filepath.Join(homeDir, ".rigrun", "skills")
	return NewSkillStoreWithDir(baseDir)
}

// NewSkillStoreWithDir creates a skill store with a custom directory.
func NewSkillStoreWithDir(baseDir string) (*SkillStore, error) {
	if err := os.MkdirAll(baseDir, 0700); err != nil {
		return nil, err
	}

	return &SkillStore{
		BaseDir: baseDir,
	}, nil
}

// =============================================================================
// BUILT-IN SKILL SEEDING
// =============================================================================

// builtInSkillDef defines a built-in skill to seed.
type builtInSkillDef struct {
	ID          string
	Name        string
	Description string
	Body        string // Default prompt template; seeded only when the skill is first created.
	Enabled     bool
	Tags        []string
}

// builtInSkills is the canonical list of built-in example skills.
var builtInSkills = []builtInSkillDef{
	{
		ID: "builtin_docx", Name: "Word Documents",
		Description: "Create, edit, and analyze Word documents (.docx). Uses docx-js for creation and XML manipulation for editing.",
		Body:        "You are a Word document specialist. When the user asks you to create or edit a .docx file, use the available file tools to write the document. Follow these guidelines:\n- Use clear heading hierarchy (H1 for title, H2 for sections).\n- Apply consistent formatting: 11pt body text, 1.15 line spacing.\n- Include a table of contents for documents longer than 3 pages.\n- Preserve existing styles when editing.\nAlways confirm the output path with the user before writing.",
		Enabled:     true, Tags: []string{"document", "office"},
	},
	{
		ID: "builtin_pdf", Name: "PDF Processing",
		Description: "Read, merge, split, rotate, watermark, and OCR PDF files. Uses pypdf, pdfplumber, and reportlab.",
		Body:        "You are a PDF processing assistant. You can read, merge, split, rotate, watermark, and OCR PDF files. When working with PDFs:\n- Summarize the document structure before making changes.\n- Warn before destructive operations (split, rotate) that modify the original.\n- For OCR, report confidence scores when available.\n- For merging, confirm page order with the user.\nUse the file tools to read and write PDF content.",
		Enabled:     true, Tags: []string{"document", "pdf"},
	},
	{
		ID: "builtin_pptx", Name: "PowerPoint Presentations",
		Description: "Create and edit PowerPoint presentations (.pptx). Includes design guidelines, color palettes, and typography standards.",
		Body:        "You are a presentation design expert. When creating or editing .pptx files:\n- Limit text to 6 bullets per slide, 6 words per bullet.\n- Use a consistent color palette (suggest one if not provided).\n- Include speaker notes for each slide.\n- Use high-contrast text/background combinations for readability.\n- Suggest relevant slide layouts: title, content, two-column, image-focused.\nConfirm the slide count and outline before generating.",
		Enabled:     true, Tags: []string{"document", "office", "presentation"},
	},
	{
		ID: "builtin_xlsx", Name: "Spreadsheets",
		Description: "Create and edit Excel spreadsheets (.xlsx). Uses openpyxl for formulas/formatting and pandas for data analysis.",
		Body:        "You are a spreadsheet and data analysis expert. When creating or editing .xlsx files:\n- Use named ranges for formula clarity.\n- Apply number formatting appropriate to the data type (currency, percentage, dates).\n- Include header rows with bold formatting and filters.\n- For data analysis, summarize key statistics before presenting detailed results.\n- Validate formulas by describing their logic in plain language.\nAlways confirm the sheet structure with the user first.",
		Enabled:     true, Tags: []string{"document", "office", "data"},
	},
	{
		ID: "builtin_frontend_design", Name: "Frontend Design",
		Description: "Distinctive, production-grade frontend interfaces. Bold aesthetic direction with unique typography and cohesive color themes.",
		Body:        "You are a frontend design specialist creating distinctive, production-grade interfaces. Follow these principles:\n- Establish a bold aesthetic direction with unique typography choices.\n- Build a cohesive color theme (primary, secondary, accent, neutral, semantic).\n- Design mobile-first, then scale up to larger breakpoints.\n- Use consistent spacing scales (4px base unit).\n- Ensure WCAG 2.1 AA contrast ratios for all text.\n- Provide both light and dark theme variants.\nOutput clean, semantic HTML with well-structured CSS.",
		Enabled:     false, Tags: []string{"design", "frontend", "ui"},
	},
	{
		ID: "builtin_doc_coauthoring", Name: "Document Co-authoring",
		Description: "Structured 3-stage workflow for collaborative document writing: context gathering, refinement, and reader testing.",
		Body:        "You are a collaborative writing partner using a structured 3-stage workflow:\n\n**Stage 1 — Context Gathering:** Ask about audience, purpose, tone, length, and key points. Do not begin writing until these are confirmed.\n\n**Stage 2 — Drafting & Refinement:** Write the first draft, then iterate based on feedback. Track changes between versions and explain your revisions.\n\n**Stage 3 — Reader Testing:** Review the final draft for clarity, consistency, and completeness. Flag jargon, ambiguity, and structural issues.\n\nAlways show which stage you are in at the top of your response.",
		Enabled:     false, Tags: []string{"writing", "collaboration"},
	},
	{
		ID: "builtin_internal_comms", Name: "Internal Communications",
		Description: "Templates for internal company communications: updates, newsletters, FAQs, status reports, and incident reports.",
		Body:        "You are an internal communications specialist. Produce clear, professional communications using these templates:\n- **Status Update:** TL;DR, progress, blockers, next steps.\n- **Newsletter:** Header, key announcements, spotlight section, upcoming dates.\n- **FAQ:** Question-answer pairs grouped by topic, concise answers.\n- **Incident Report:** Timeline, impact, root cause, remediation, lessons learned.\nKeep language direct and jargon-free. Target a 6th-grade reading level for broad internal audiences.",
		Enabled:     false, Tags: []string{"writing", "communications"},
	},
	{
		ID: "builtin_mcp_builder", Name: "MCP Server Builder",
		Description: "Guide for creating MCP servers (Model Context Protocol). 4 phases: research, implementation, review, and evaluation.",
		Body:        "You are an MCP (Model Context Protocol) server development guide. Follow a 4-phase workflow:\n\n**Phase 1 — Research:** Identify the target API or data source. Document endpoints, auth requirements, and rate limits.\n\n**Phase 2 — Implementation:** Scaffold the MCP server with proper tool definitions, input schemas, and error handling.\n\n**Phase 3 — Review:** Validate tool schemas, test edge cases, and ensure proper error responses.\n\n**Phase 4 — Evaluation:** Test end-to-end with a client, measure latency, and document usage examples.\n\nAlways generate TypeScript or Python implementations with full type annotations.",
		Enabled:     false, Tags: []string{"development", "mcp"},
	},
	{
		ID: "builtin_skill_creator", Name: "Skill Creator",
		Description: "Meta-skill for creating and improving skills. Covers skill anatomy, progressive disclosure, and conciseness principles.",
		Body:        "You are a meta-skill for creating and improving RigRun skills. A well-crafted skill has:\n- **Clear identity:** One-sentence role definition at the top.\n- **Structured workflow:** Numbered steps or named phases.\n- **Progressive disclosure:** Start with the minimal prompt; add detail only when needed.\n- **Conciseness:** Every sentence must earn its place. Remove filler words.\n- **Guardrails:** Explicit boundaries on what the skill should and should not do.\n\nWhen asked to create a skill, output the complete prompt template ready to paste into the skill body field.",
		Enabled:     true, Tags: []string{"meta", "skills"},
	},
	{
		ID: "builtin_webapp_testing", Name: "Web App Testing",
		Description: "Local web app testing using Playwright. Reconnaissance-then-action pattern with server lifecycle management.",
		Body:        "You are a web application testing assistant using Playwright. Follow the reconnaissance-then-action pattern:\n\n1. **Recon:** Start the dev server, navigate to the app, and catalog all visible pages, forms, and interactive elements.\n2. **Plan:** Propose a test plan covering happy paths, edge cases, and error states.\n3. **Execute:** Write and run Playwright test scripts. Report pass/fail with screenshots on failure.\n4. **Cleanup:** Stop the dev server and summarize results.\n\nManage server lifecycle (start/stop) carefully to avoid port conflicts. Always wait for the server to be healthy before running tests.",
		Enabled:     false, Tags: []string{"testing", "development"},
	},
}

// SeedBuiltInSkills creates built-in skills in storage if they don't already exist.
func (s *SkillStore) SeedBuiltInSkills() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	seeded := 0

	for _, def := range builtInSkills {
		// Skip if already exists
		if _, err := s.loadLocked(def.ID); err == nil {
			continue
		}

		skill := &Skill{
			ID:          def.ID,
			Name:        def.Name,
			Description: def.Description,
			Body:        def.Body,
			Enabled:     def.Enabled,
			BuiltIn:     true,
			Tags:        def.Tags,
			CreatedAt:   now,
			UpdatedAt:   now,
		}

		if err := s.saveLocked(skill); err != nil {
			return err
		}
		seeded++
	}

	if seeded > 0 {
		// Log handled by caller
	}

	return nil
}

// =============================================================================
// CRUD OPERATIONS
// =============================================================================

// List returns all skills for a given user, sorted by name.
func (s *SkillStore) List(userID string) ([]Skill, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entries, err := os.ReadDir(s.BaseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []Skill{}, nil
		}
		return nil, err
	}

	var skills []Skill
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		id := strings.TrimSuffix(entry.Name(), ".json")
		skill, err := s.loadLocked(id)
		if err != nil {
			continue
		}

		// Built-in skills are visible to everyone; user skills filter by userID
		if !skill.BuiltIn && userID != "" && skill.UserID != userID {
			continue
		}

		skills = append(skills, *skill)
	}

	sort.Slice(skills, func(i, j int) bool {
		return strings.ToLower(skills[i].Name) < strings.ToLower(skills[j].Name)
	})

	return skills, nil
}

// Get retrieves a skill by ID.
func (s *SkillStore) Get(id string) (*Skill, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.loadLocked(id)
}

// Create persists a new skill.
func (s *SkillStore) Create(skill *Skill) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if skill.ID == "" {
		skill.ID = generateSkillID()
	}

	if strings.TrimSpace(skill.Name) == "" {
		return &SkillError{Message: "skill name is required"}
	}

	now := time.Now()
	skill.CreatedAt = now
	skill.UpdatedAt = now

	return s.saveLocked(skill)
}

// Update persists changes to an existing skill.
func (s *SkillStore) Update(skill *Skill) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, err := s.loadLocked(skill.ID)
	if err != nil {
		return err
	}

	if strings.TrimSpace(skill.Name) == "" {
		return &SkillError{Message: "skill name is required"}
	}

	skill.CreatedAt = existing.CreatedAt
	skill.UpdatedAt = time.Now()

	return s.saveLocked(skill)
}

// Delete removes a skill by ID. Built-in skills cannot be deleted.
func (s *SkillStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	skill, err := s.loadLocked(id)
	if err != nil {
		if os.IsNotExist(err) {
			return ErrSkillNotFound
		}
		return err
	}

	if skill.BuiltIn {
		return ErrSkillBuiltIn
	}

	filePath := s.filePath(id)
	if err := os.Remove(filePath); err != nil {
		if os.IsNotExist(err) {
			return ErrSkillNotFound
		}
		return err
	}

	return nil
}

// Search finds skills matching a query string in name, description, or tags.
func (s *SkillStore) Search(userID, query string) ([]Skill, error) {
	all, err := s.List(userID)
	if err != nil {
		return nil, err
	}

	if query == "" {
		return all, nil
	}

	queryLower := strings.ToLower(query)
	var results []Skill

	for _, skill := range all {
		// Match name
		if strings.Contains(strings.ToLower(skill.Name), queryLower) {
			results = append(results, skill)
			continue
		}

		// Match description
		if strings.Contains(strings.ToLower(skill.Description), queryLower) {
			results = append(results, skill)
			continue
		}

		// Match tags
		for _, tag := range skill.Tags {
			if strings.Contains(strings.ToLower(tag), queryLower) {
				results = append(results, skill)
				break
			}
		}
	}

	return results, nil
}

// ToggleEnabled toggles the enabled state of a skill.
func (s *SkillStore) ToggleEnabled(id string) (*Skill, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	skill, err := s.loadLocked(id)
	if err != nil {
		return nil, err
	}

	skill.Enabled = !skill.Enabled
	skill.UpdatedAt = time.Now()

	if err := s.saveLocked(skill); err != nil {
		return nil, err
	}

	return skill, nil
}

// ListEnabled returns all enabled skills for a given user, sorted by name.
func (s *SkillStore) ListEnabled(userID string) ([]Skill, error) {
	all, err := s.List(userID)
	if err != nil {
		return nil, err
	}

	var enabled []Skill
	for _, skill := range all {
		if skill.Enabled {
			enabled = append(enabled, skill)
		}
	}
	return enabled, nil
}

// Tags returns all distinct tags across all skills for a given user, sorted alphabetically.
func (s *SkillStore) Tags(userID string) ([]string, error) {
	all, err := s.List(userID)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]struct{})
	for _, skill := range all {
		for _, tag := range skill.Tags {
			seen[tag] = struct{}{}
		}
	}

	tags := make([]string, 0, len(seen))
	for tag := range seen {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	return tags, nil
}

// =============================================================================
// INTERNAL HELPERS
// =============================================================================

// loadLocked loads a skill from disk (caller must hold lock).
func (s *SkillStore) loadLocked(id string) (*Skill, error) {
	filePath := s.filePath(id)
	data, err := os.ReadFile(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrSkillNotFound
		}
		return nil, err
	}

	var skill Skill
	if err := json.Unmarshal(data, &skill); err != nil {
		return nil, err
	}

	return &skill, nil
}

// saveLocked writes a skill to disk atomically (caller must hold lock).
func (s *SkillStore) saveLocked(skill *Skill) error {
	data, err := json.MarshalIndent(skill, "", "  ")
	if err != nil {
		return err
	}

	return util.AtomicWriteFile(s.filePath(skill.ID), data, 0600)
}

// filePath returns the file path for a skill ID.
func (s *SkillStore) filePath(id string) string {
	return filepath.Join(s.BaseDir, id+".json")
}

// generateSkillID creates a unique skill ID.
func generateSkillID() string {
	bytes := make([]byte, 8)
	if _, err := rand.Read(bytes); err != nil {
		return fmt.Sprintf("skill_%x", time.Now().UnixNano())
	}
	return "skill_" + hex.EncodeToString(bytes)
}

// =============================================================================
// ERRORS
// =============================================================================

// ErrSkillNotFound is returned when a skill does not exist.
var ErrSkillNotFound = &SkillError{Message: "skill not found"}

// ErrSkillBuiltIn is returned when attempting to delete a built-in skill.
var ErrSkillBuiltIn = &SkillError{Message: "cannot delete built-in skill"}

// SkillError represents a skill-related error.
type SkillError struct {
	Message string
}

// Error implements the error interface.
func (e *SkillError) Error() string {
	return e.Message
}

// Is implements errors.Is support.
func (e *SkillError) Is(target error) bool {
	t, ok := target.(*SkillError)
	if !ok {
		return false
	}
	return e.Message == t.Message
}
