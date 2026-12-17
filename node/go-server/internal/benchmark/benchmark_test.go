// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package benchmark

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSanitizeFilename(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"qwen3:14b", "qwen3_14b"},
		{"openrouter/auto", "openrouter_auto"},
		{"simple", "simple"},
		{"path with spaces", "path_with_spaces"},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			if got := sanitizeFilename(tt.input); got != tt.want {
				t.Errorf("sanitizeFilename(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestResult_Summary(t *testing.T) {
	result := &Result{
		ModelName:       "test-model",
		Duration:        5 * time.Second,
		PassedTests:     3,
		FailedTests:     1,
		AvgTTFT:         100 * time.Millisecond,
		AvgTokensPerSec: 50.5,
		AvgQualityScore: 85.0,
	}
	summary := result.Summary()
	if summary == "" {
		t.Error("Summary should not be empty")
	}
}

func TestFormatFunctions(t *testing.T) {
	if FormatTTFT(100*time.Millisecond) == "" {
		t.Error("FormatTTFT empty")
	}
	if FormatTokensPerSec(50.5) == "" {
		t.Error("FormatTokensPerSec empty")
	}
	if FormatQualityScore(85.0) == "" {
		t.Error("FormatQualityScore empty")
	}
	if FormatDuration(5*time.Second) == "" {
		t.Error("FormatDuration empty")
	}
}

func TestStorageSaveAndLoad(t *testing.T) {
	tmpDir := t.TempDir()
	storage, err := NewStorageWithDir(tmpDir)
	if err != nil {
		t.Fatalf("NewStorageWithDir: %v", err)
	}
	result := &Result{
		ModelName: "test-model",
		StartTime: time.Now(),
		EndTime:   time.Now().Add(5 * time.Second),
		Duration:  5 * time.Second,
		Tests:     []TestResult{{Name: "test1", Status: TestStatusPassed}},
	}
	if err := storage.Save(result); err != nil {
		t.Fatalf("Save: %v", err)
	}
	files, err := storage.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no files saved")
	}
	loaded, err := storage.Load(files[0])
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.ModelName != "test-model" {
		t.Errorf("ModelName = %q, want test-model", loaded.ModelName)
	}
}

func TestStorageLoadNonExistent(t *testing.T) {
	tmpDir := t.TempDir()
	storage, _ := NewStorageWithDir(tmpDir)
	_, err := storage.Load("nonexistent.json")
	if err == nil {
		t.Error("should error")
	}
}

func TestStorageSaveComparison(t *testing.T) {
	tmpDir := t.TempDir()
	storage, _ := NewStorageWithDir(tmpDir)
	comp := &Comparison{Models: []string{"a"}, Results: map[string]*Result{}, Duration: time.Second}
	if err := storage.SaveComparison(comp); err != nil {
		t.Fatal(err)
	}
	files, _ := os.ReadDir(tmpDir)
	found := false
	for _, f := range files {
		if filepath.Ext(f.Name()) == ".json" {
			found = true
		}
	}
	if !found {
		t.Error("file should exist")
	}
}

func TestComparison_Methods(t *testing.T) {
	comp := &Comparison{
		Results: map[string]*Result{
			"fast":    {AvgTokensPerSec: 100, AvgQualityScore: 80, AvgTTFT: 50 * time.Millisecond},
			"quality": {AvgTokensPerSec: 50, AvgQualityScore: 95, AvgTTFT: 100 * time.Millisecond},
		},
		Models:   []string{"fast", "quality"},
		Duration: time.Second,
	}
	if name, _ := comp.GetBestModel(); name == "" {
		t.Error("GetBestModel empty")
	}
	if name, _ := comp.GetFastestModel(); name != "fast" {
		t.Errorf("GetFastestModel = %q", name)
	}
	if name, _ := comp.GetLowestLatencyModel(); name != "fast" {
		t.Errorf("GetLowestLatencyModel = %q", name)
	}
	if name, _ := comp.GetHighestQualityModel(); name != "quality" {
		t.Errorf("GetHighestQualityModel = %q", name)
	}
	if comp.ComparisonSummary() == "" {
		t.Error("ComparisonSummary empty")
	}
}

func TestGetStandardTests(t *testing.T) {
	tests := GetStandardTests()
	if len(tests) == 0 {
		t.Error("no standard tests")
	}
	for _, test := range tests {
		if test.Name == "" || test.Prompt == "" || test.Evaluator == nil {
			t.Errorf("test %q missing fields", test.Name)
		}
	}
}

func TestGetQuickTestSuite(t *testing.T) {
	quick := GetQuickTestSuite()
	if len(quick) == 0 {
		t.Error("no quick tests")
	}
}

func TestFilterTestsByType(t *testing.T) {
	tests := GetStandardTests()
	speed := FilterTestsByType(tests, TestTypeSpeed)
	for _, test := range speed {
		if test.Type != TestTypeSpeed {
			t.Errorf("wrong type %s", test.Type)
		}
	}
}

func TestNewSpeedTest(t *testing.T) {
	test := NewSpeedTest("custom", "prompt")
	if test.Type != TestTypeSpeed {
		t.Error("wrong type")
	}
}

func TestNewLatencyTest(t *testing.T) {
	test := NewLatencyTest("custom", "prompt")
	if test.Evaluator("x") != 100.0 || test.Evaluator("") != 0.0 {
		t.Error("evaluator wrong")
	}
}

func TestNewCodeTest(t *testing.T) {
	test := NewCodeTest("custom", "prompt", []string{"return", "func"})
	if test.Evaluator("func main() { return 0 }") != 100.0 {
		t.Error("should score 100")
	}
}

func TestNewRunner(t *testing.T) {
	if NewRunner(nil) == nil {
		t.Error("nil runner")
	}
}
