// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

package index

import "testing"

func TestSymbolType_String(t *testing.T) {
	tests := []struct {
		st   SymbolType
		want string
	}{
		{SymbolFunction, "Function"},
		{SymbolClass, "Class"},
		{SymbolStruct, "Struct"},
		{SymbolMethod, "Method"},
		{SymbolInterface, "Interface"},
		{SymbolConst, "Const"},
		{SymbolVariable, "Variable"},
	}
	for _, tt := range tests {
		if got := tt.st.String(); got != tt.want {
			t.Errorf("SymbolType.String() = %q, want %q", got, tt.want)
		}
	}
}

func TestSymbolType_IsValid(t *testing.T) {
	valid := []SymbolType{SymbolFunction, SymbolClass, SymbolType_, SymbolVariable,
		SymbolConst, SymbolInterface, SymbolStruct, SymbolMethod,
		SymbolEnum, SymbolField, SymbolImport, SymbolPackage}
	for _, st := range valid {
		if !st.IsValid() {
			t.Errorf("SymbolType(%q).IsValid() = false, want true", st)
		}
	}
	if SymbolType("Invalid").IsValid() {
		t.Error("invalid type should not be valid")
	}
}

func TestVisibility_String(t *testing.T) {
	if VisibilityPublic.String() != "public" {
		t.Error("wrong string")
	}
	if VisibilityPrivate.String() != "private" {
		t.Error("wrong string")
	}
	if VisibilityExported.String() != "exported" {
		t.Error("wrong string")
	}
}

func TestDefaultSearchOptions(t *testing.T) {
	opts := DefaultSearchOptions()
	if opts == nil {
		t.Fatal("nil options")
	}
	if opts.MaxResults != 50 {
		t.Errorf("MaxResults = %d, want 50", opts.MaxResults)
	}
	if opts.ExportedOnly {
		t.Error("ExportedOnly should be false by default")
	}
	if !opts.IncludeDoc {
		t.Error("IncludeDoc should be true by default")
	}
}

func TestSanitizeFTSQuery(t *testing.T) {
	tests := []struct {
		input string
		safe  bool
	}{
		{"simple", true},
		{"with space", true},
		{"", true},
	}
	for _, tt := range tests {
		result := sanitizeFTSQuery(tt.input)
		if tt.safe && result == "" && tt.input != "" {
			t.Errorf("sanitizeFTSQuery(%q) returned empty", tt.input)
		}
	}
}

func TestSchemaVersion(t *testing.T) {
	if SchemaVersion < 1 {
		t.Error("SchemaVersion should be >= 1")
	}
}

func TestSchemaNotEmpty(t *testing.T) {
	if Schema == "" {
		t.Error("Schema should not be empty")
	}
}

func TestInitMetadataNotEmpty(t *testing.T) {
	if InitMetadata == "" {
		t.Error("InitMetadata should not be empty")
	}
}
