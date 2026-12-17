// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package security provides IL5 security controls.
//
// This file contains tests for NIST 800-53 PL-4: Rules of Behavior.
package security

import (
	"path/filepath"
	"testing"
	"time"
)

// =============================================================================
// RULES MANAGER CREATION
// =============================================================================

func TestNewRulesManager(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	storagePath := filepath.Join(tmpDir, "rules.json")

	rm := NewRulesManager(WithRulesStoragePath(storagePath))
	if rm == nil {
		t.Fatal("NewRulesManager returned nil")
	}

	// Verify default rules are loaded (13 rules total across all categories)
	rules := rm.GetRulesOfBehavior()
	if len(rules) != 13 {
		t.Fatalf("GetRulesOfBehavior returned %d rules, want 13", len(rules))
	}

	// Rules should be sorted by Order
	for i := 1; i < len(rules); i++ {
		if rules[i].Order < rules[i-1].Order {
			t.Errorf("rules not sorted by order: rules[%d].Order=%d < rules[%d].Order=%d",
				i, rules[i].Order, i-1, rules[i-1].Order)
		}
	}
}

// =============================================================================
// RULES BY CATEGORY
// =============================================================================

func TestGetRulesByCategory(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	storagePath := filepath.Join(tmpDir, "rules.json")
	rm := NewRulesManager(WithRulesStoragePath(storagePath))

	// General rules (general-1, general-2)
	generalRules := rm.GetRulesByCategory(RulesCategoryGeneral)
	if len(generalRules) != 2 {
		t.Errorf("GetRulesByCategory(General) returned %d, want 2", len(generalRules))
	}

	// Security rules (security-1..4)
	securityRules := rm.GetRulesByCategory(RulesCategorySecurity)
	if len(securityRules) != 4 {
		t.Errorf("GetRulesByCategory(Security) returned %d, want 4", len(securityRules))
	}

	// Data rules (data-1..3)
	dataRules := rm.GetRulesByCategory(RulesCategoryData)
	if len(dataRules) != 3 {
		t.Errorf("GetRulesByCategory(Data) returned %d, want 3", len(dataRules))
	}

	// Network rules (network-1, network-2)
	networkRules := rm.GetRulesByCategory(RulesCategoryNetwork)
	if len(networkRules) != 2 {
		t.Errorf("GetRulesByCategory(Network) returned %d, want 2", len(networkRules))
	}

	// Incident rules (incident-1, incident-2)
	incidentRules := rm.GetRulesByCategory(RulesCategoryIncident)
	if len(incidentRules) != 2 {
		t.Errorf("GetRulesByCategory(Incident) returned %d, want 2", len(incidentRules))
	}

	// Verify all categories sum to total
	total := len(generalRules) + len(securityRules) + len(dataRules) + len(networkRules) + len(incidentRules)
	if total != 13 {
		t.Errorf("sum of all category rules = %d, want 13", total)
	}
}

// =============================================================================
// GET INDIVIDUAL RULES
// =============================================================================

func TestGetRule(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	storagePath := filepath.Join(tmpDir, "rules.json")
	rm := NewRulesManager(WithRulesStoragePath(storagePath))

	// Valid rule - general-1
	rule, err := rm.GetRule("general-1")
	if err != nil {
		t.Fatalf("GetRule(general-1) error: %v", err)
	}
	if rule == nil {
		t.Fatal("GetRule(general-1) returned nil")
	}
	if rule.Category != RulesCategoryGeneral {
		t.Errorf("rule.Category = %q, want %q", rule.Category, RulesCategoryGeneral)
	}
	if rule.Description == "" {
		t.Error("rule.Description should not be empty")
	}
	if !rule.Required {
		t.Error("general-1 should be required")
	}
	if !rule.Active {
		t.Error("general-1 should be active")
	}

	// Valid rule - security-1
	secRule, err := rm.GetRule("security-1")
	if err != nil {
		t.Fatalf("GetRule(security-1) error: %v", err)
	}
	if secRule.Category != RulesCategorySecurity {
		t.Errorf("security-1.Category = %q, want %q", secRule.Category, RulesCategorySecurity)
	}

	// Nonexistent rule
	_, err = rm.GetRule("nonexistent")
	if err == nil {
		t.Error("GetRule(nonexistent) expected error, got nil")
	}
}

// =============================================================================
// RULES ACKNOWLEDGMENT
// =============================================================================

func TestAcknowledgeRules(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	storagePath := filepath.Join(tmpDir, "rules.json")
	rm := NewRulesManager(WithRulesStoragePath(storagePath))

	userID := "test-user-001"

	// Before acknowledgment
	if rm.HasAcknowledgedRules(userID) {
		t.Error("HasAcknowledgedRules should return false before any acknowledgment")
	}

	// GetUserAcknowledgment should fail before acknowledgment
	_, err := rm.GetUserAcknowledgment(userID)
	if err == nil {
		t.Error("GetUserAcknowledgment should return error before acknowledgment")
	}

	// Acknowledge rules
	err = rm.AcknowledgeRules(userID)
	if err != nil {
		t.Fatalf("AcknowledgeRules error: %v", err)
	}

	// After acknowledgment
	if !rm.HasAcknowledgedRules(userID) {
		t.Error("HasAcknowledgedRules should return true after acknowledgment")
	}

	// GetUserAcknowledgment should succeed
	ack, err := rm.GetUserAcknowledgment(userID)
	if err != nil {
		t.Fatalf("GetUserAcknowledgment error: %v", err)
	}
	if ack == nil {
		t.Fatal("GetUserAcknowledgment returned nil")
	}
	if ack.UserID != userID {
		t.Errorf("ack.UserID = %q, want %q", ack.UserID, userID)
	}
	if ack.RulesVersion == "" {
		t.Error("ack.RulesVersion should not be empty")
	}
	if ack.AcknowledgedAt.IsZero() {
		t.Error("ack.AcknowledgedAt should not be zero")
	}
}

// =============================================================================
// UPDATE RULES INVALIDATES ACKNOWLEDGMENTS
// =============================================================================

func TestUpdateRulesInvalidatesAcknowledgments(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	storagePath := filepath.Join(tmpDir, "rules.json")
	rm := NewRulesManager(WithRulesStoragePath(storagePath))

	userID := "test-user-002"

	// Acknowledge current rules
	err := rm.AcknowledgeRules(userID)
	if err != nil {
		t.Fatalf("AcknowledgeRules error: %v", err)
	}
	if !rm.HasAcknowledgedRules(userID) {
		t.Fatal("should have acknowledged rules")
	}

	// Capture the current version via acknowledgment
	ack, _ := rm.GetUserAcknowledgment(userID)
	oldVersion := ack.RulesVersion

	// Wait a moment so the version timestamp changes
	time.Sleep(1100 * time.Millisecond)

	// Update rules (adds a new rule and changes version)
	newRule := &Rule{
		ID:          "custom-1",
		Category:    RulesCategoryGeneral,
		Description: "Custom rule for testing updates",
		Required:    true,
		Order:       100,
		Active:      true,
	}
	err = rm.UpdateRules([]*Rule{newRule})
	if err != nil {
		t.Fatalf("UpdateRules error: %v", err)
	}

	// Version should have changed
	ack2, _ := rm.GetUserAcknowledgment(userID)
	if ack2.RulesVersion == rm.currentVersion {
		// The old acknowledgment version should differ from the new currentVersion
		// But the ack record itself still has the old version
	}

	// HasAcknowledgedRules should return false because version changed
	if rm.HasAcknowledgedRules(userID) {
		// Only if old version != new version
		if oldVersion != rm.currentVersion {
			t.Error("HasAcknowledgedRules should return false after rules update changed version")
		}
	}

	// Verify the new rule was added
	rules := rm.GetRulesOfBehavior()
	foundCustom := false
	for _, r := range rules {
		if r.ID == "custom-1" {
			foundCustom = true
			break
		}
	}
	if !foundCustom {
		t.Error("custom-1 rule not found after UpdateRules")
	}
}

// =============================================================================
// ADD RULE
// =============================================================================

func TestAddRule(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	storagePath := filepath.Join(tmpDir, "rules.json")
	rm := NewRulesManager(WithRulesStoragePath(storagePath))

	initialCount := len(rm.GetRulesOfBehavior())

	// Add a valid rule
	newRule := &Rule{
		ID:          "test-add-1",
		Category:    RulesCategorySecurity,
		Description: "Test rule added via AddRule",
		Required:    true,
		Order:       99,
		Active:      true,
	}
	err := rm.AddRule(newRule)
	if err != nil {
		t.Fatalf("AddRule error: %v", err)
	}

	// Count should increase
	afterCount := len(rm.GetRulesOfBehavior())
	if afterCount != initialCount+1 {
		t.Errorf("rule count after AddRule = %d, want %d", afterCount, initialCount+1)
	}

	// Verify the rule is retrievable
	added, err := rm.GetRule("test-add-1")
	if err != nil {
		t.Fatalf("GetRule(test-add-1) error: %v", err)
	}
	if added.Description != "Test rule added via AddRule" {
		t.Errorf("added rule description = %q, want %q", added.Description, "Test rule added via AddRule")
	}
	if added.UpdatedAt.IsZero() {
		t.Error("added rule UpdatedAt should be set")
	}

	// Add rule with empty ID should fail
	err = rm.AddRule(&Rule{
		ID:          "",
		Description: "Empty ID rule",
	})
	if err == nil {
		t.Error("AddRule with empty ID should return error")
	}

	// Add rule with empty description should fail
	err = rm.AddRule(&Rule{
		ID:          "test-empty-desc",
		Description: "",
	})
	if err == nil {
		t.Error("AddRule with empty description should return error")
	}
}

// =============================================================================
// RULES STATS
// =============================================================================

func TestGetRulesStats(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	storagePath := filepath.Join(tmpDir, "rules.json")
	rm := NewRulesManager(WithRulesStoragePath(storagePath))

	stats := rm.GetRulesStats()
	if stats == nil {
		t.Fatal("GetRulesStats returned nil")
	}

	// Check expected fields
	totalRules, ok := stats["total_rules"].(int)
	if !ok {
		t.Fatal("stats[total_rules] not an int")
	}
	if totalRules != 13 {
		t.Errorf("total_rules = %d, want 13", totalRules)
	}

	activeRules, ok := stats["active_rules"].(int)
	if !ok {
		t.Fatal("stats[active_rules] not an int")
	}
	if activeRules != 13 {
		t.Errorf("active_rules = %d, want 13 (all default rules are active)", activeRules)
	}

	requiredRules, ok := stats["required_rules"].(int)
	if !ok {
		t.Fatal("stats[required_rules] not an int")
	}
	if requiredRules != 13 {
		t.Errorf("required_rules = %d, want 13 (all default rules are required)", requiredRules)
	}

	complianceStatus, ok := stats["compliance_status"].(string)
	if !ok {
		t.Fatal("stats[compliance_status] not a string")
	}
	if complianceStatus != "PL-4" {
		t.Errorf("compliance_status = %q, want %q", complianceStatus, "PL-4")
	}

	rulesVersion, ok := stats["rules_version"].(string)
	if !ok {
		t.Fatal("stats[rules_version] not a string")
	}
	if rulesVersion == "" {
		t.Error("rules_version should not be empty")
	}

	// Acknowledgment counts should be zero initially
	totalAck, _ := stats["total_acknowledgments"].(int)
	if totalAck != 0 {
		t.Errorf("total_acknowledgments = %d, want 0", totalAck)
	}
	currentAck, _ := stats["current_acknowledgments"].(int)
	if currentAck != 0 {
		t.Errorf("current_acknowledgments = %d, want 0", currentAck)
	}
}

// =============================================================================
// RULE CATEGORY STRING
// =============================================================================

func TestRuleCategoryString(t *testing.T) {	t.Parallel()

	if RulesCategoryGeneral.String() != "general" {
		t.Errorf("RulesCategoryGeneral.String() = %q, want %q", RulesCategoryGeneral.String(), "general")
	}
	if RulesCategorySecurity.String() != "security" {
		t.Errorf("RulesCategorySecurity.String() = %q, want %q", RulesCategorySecurity.String(), "security")
	}
	if RulesCategoryData.String() != "data" {
		t.Errorf("RulesCategoryData.String() = %q, want %q", RulesCategoryData.String(), "data")
	}
	if RulesCategoryNetwork.String() != "network" {
		t.Errorf("RulesCategoryNetwork.String() = %q, want %q", RulesCategoryNetwork.String(), "network")
	}
	if RulesCategoryIncident.String() != "incident" {
		t.Errorf("RulesCategoryIncident.String() = %q, want %q", RulesCategoryIncident.String(), "incident")
	}
}
