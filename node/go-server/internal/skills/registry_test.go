// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

package skills

import (
	"testing"
	"testing/fstest"
)

func TestParse(t *testing.T) {
	input := []byte(`---
id: test_skill
name: Test Skill
description: A test skill for unit testing.
category: testing
---
# Test Skill

This is the body.`)

	skill, err := parse(input)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	if skill.ID != "test_skill" {
		t.Errorf("ID = %q, want test_skill", skill.ID)
	}
	if skill.Name != "Test Skill" {
		t.Errorf("Name = %q, want Test Skill", skill.Name)
	}
	if skill.Description != "A test skill for unit testing." {
		t.Errorf("Description = %q", skill.Description)
	}
	if skill.Category != "testing" {
		t.Errorf("Category = %q, want testing", skill.Category)
	}
	if skill.Body != "# Test Skill\n\nThis is the body." {
		t.Errorf("Body = %q", skill.Body)
	}
}

func TestParseMissingID(t *testing.T) {
	input := []byte(`---
name: No ID
---
Body text.`)

	_, err := parse(input)
	if err == nil {
		t.Fatal("expected error for missing id")
	}
}

func TestParseMissingFrontmatter(t *testing.T) {
	input := []byte(`# Just a heading

No frontmatter here.`)

	_, err := parse(input)
	if err == nil {
		t.Fatal("expected error for missing frontmatter")
	}
}

func TestRegistryLoadFromFS(t *testing.T) {
	fs := fstest.MapFS{
		"alpha.md": &fstest.MapFile{
			Data: []byte("---\nid: alpha\nname: Alpha\ndescription: First\ncategory: test\n---\n# Alpha\nBody A"),
		},
		"beta.md": &fstest.MapFile{
			Data: []byte("---\nid: beta\nname: Beta\ndescription: Second\ncategory: test\n---\n# Beta\nBody B"),
		},
		"readme.txt": &fstest.MapFile{
			Data: []byte("not a skill"),
		},
	}

	reg := NewRegistry()
	if err := reg.LoadFromFS(fs); err != nil {
		t.Fatalf("LoadFromFS: %v", err)
	}

	if got := len(reg.List()); got != 2 {
		t.Fatalf("List() len = %d, want 2", got)
	}

	alpha := reg.Get("alpha")
	if alpha == nil {
		t.Fatal("Get(alpha) returned nil")
	}
	if alpha.Name != "Alpha" {
		t.Errorf("alpha.Name = %q", alpha.Name)
	}

	if reg.Get("nonexistent") != nil {
		t.Error("Get(nonexistent) should return nil")
	}
}

func TestRegistryLoadEmbedded(t *testing.T) {
	reg := NewRegistry()
	if err := reg.LoadEmbedded(); err != nil {
		t.Fatalf("LoadEmbedded: %v", err)
	}

	// We have 5 embedded .md files with frontmatter
	skills := reg.List()
	if len(skills) < 3 {
		t.Errorf("expected at least 3 embedded skills, got %d", len(skills))
	}

	// Verify a known skill
	pdf := reg.Get("builtin_pdf")
	if pdf == nil {
		t.Fatal("builtin_pdf not found")
	}
	if pdf.Name != "PDF Processing" {
		t.Errorf("pdf.Name = %q", pdf.Name)
	}
}
