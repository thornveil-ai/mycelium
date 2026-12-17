// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

package skills

import (
	"bufio"
	"embed"
	"fmt"
	"io/fs"
	"log"
	"strings"
	"sync"
)

//go:embed *.md
var embeddedSkills embed.FS

// Skill represents a parsed skill definition loaded from a markdown file.
type Skill struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Category    string `json:"category"`
	Body        string `json:"body"`
}

// Registry holds all loaded skills in memory with thread-safe access.
type Registry struct {
	mu     sync.RWMutex
	skills map[string]*Skill
}

// NewRegistry creates an empty skills registry.
func NewRegistry() *Registry {
	return &Registry{
		skills: make(map[string]*Skill),
	}
}

// LoadEmbedded loads all *.md files from the embedded skills directory,
// parses YAML frontmatter, and stores them in the registry.
func (r *Registry) LoadEmbedded() error {
	return r.LoadFromFS(embeddedSkills)
}

// LoadFromFS loads all *.md files from the given filesystem.
func (r *Registry) LoadFromFS(fsys fs.FS) error {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return fmt.Errorf("skills: read dir: %w", err)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}

		data, err := fs.ReadFile(fsys, entry.Name())
		if err != nil {
			log.Printf("skills: skip %s: %v", entry.Name(), err)
			continue
		}

		skill, err := parse(data)
		if err != nil {
			log.Printf("skills: skip %s: %v", entry.Name(), err)
			continue
		}

		r.skills[skill.ID] = skill
	}

	log.Printf("skills: loaded %d skill(s) from embedded FS", len(r.skills))
	return nil
}

// Get returns a skill by ID, or nil if not found.
func (r *Registry) Get(id string) *Skill {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.skills[id]
}

// List returns all loaded skills.
func (r *Registry) List() []*Skill {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]*Skill, 0, len(r.skills))
	for _, s := range r.skills {
		out = append(out, s)
	}
	return out
}

// parse extracts YAML-like frontmatter and body from a markdown file.
// Frontmatter is delimited by --- lines at the top of the file.
func parse(data []byte) (*Skill, error) {
	scanner := bufio.NewScanner(strings.NewReader(string(data)))

	// Expect opening ---
	if !scanner.Scan() || strings.TrimSpace(scanner.Text()) != "---" {
		return nil, fmt.Errorf("missing frontmatter opening delimiter")
	}

	// Parse key: value pairs until closing ---
	fields := make(map[string]string)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "---" {
			break
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) == 2 {
			key := strings.TrimSpace(parts[0])
			val := strings.TrimSpace(parts[1])
			fields[key] = val
		}
	}

	id := fields["id"]
	if id == "" {
		return nil, fmt.Errorf("frontmatter missing required 'id' field")
	}

	// Remaining content is the body
	var body strings.Builder
	for scanner.Scan() {
		if body.Len() > 0 {
			body.WriteByte('\n')
		}
		body.WriteString(scanner.Text())
	}

	return &Skill{
		ID:          id,
		Name:        fields["name"],
		Description: fields["description"],
		Category:    fields["category"],
		Body:        body.String(),
	}, nil
}
