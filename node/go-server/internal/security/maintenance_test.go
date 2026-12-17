// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package security provides IL5 security controls.
//
// This file contains tests for NIST 800-53 MA-4/MA-5: Nonlocal Maintenance
// and Maintenance Personnel. Covers maintenance mode lifecycle, personnel
// authorization, action logging, session expiration, and history tracking.
package security

import (
	"path/filepath"
	"testing"
)

// =============================================================================
// TEST HELPERS
// =============================================================================

// newTestMaintenanceManager creates a MaintenanceManager for testing that
// writes to a temporary directory instead of the user's home directory.
func newTestMaintenanceManager(t *testing.T) *MaintenanceManager {
	t.Helper()
	tmpDir := t.TempDir()

	m := &MaintenanceManager{
		sessionsFile:  filepath.Join(tmpDir, "maintenance_sessions.json"),
		personnelFile: filepath.Join(tmpDir, "maintenance_personnel.json"),
		sessions:      make([]MaintenanceSession, 0),
		personnel:     make([]MaintenancePersonnel, 0),
		auditLogger:   GlobalAuditLogger(),
	}
	return m
}

// addTestOperator adds an authorized technician for testing.
func addTestOperator(t *testing.T, m *MaintenanceManager, id, name string) {
	t.Helper()
	if err := m.AddPersonnel(id, name, MaintenanceRoleTechnician, "test-admin"); err != nil {
		t.Fatalf("AddPersonnel(%q) failed: %v", id, err)
	}
}

// =============================================================================
// TESTS: MANAGER CREATION AND INITIAL STATE
// =============================================================================

func TestNewMaintenanceManager(t *testing.T) {	t.Parallel()

	m := newTestMaintenanceManager(t)
	if m == nil {
		t.Fatal("newTestMaintenanceManager returned nil")
	}

	if m.IsMaintenanceMode() {
		t.Fatal("expected maintenance mode to be false initially")
	}

	session := m.GetCurrentSession()
	if session != nil {
		t.Fatal("expected no current session initially")
	}
}

// =============================================================================
// TESTS: START AND END MAINTENANCE
// =============================================================================

func TestStartAndEndMaintenanceMode(t *testing.T) {	t.Parallel()

	m := newTestMaintenanceManager(t)
	operatorID := "op-001"
	addTestOperator(t, m, operatorID, "Test Operator")

	// Start maintenance
	session, err := m.StartMaintenanceMode(operatorID, MaintenanceTypeRoutine, "scheduled update")
	if err != nil {
		t.Fatalf("StartMaintenanceMode failed: %v", err)
	}
	if session == nil {
		t.Fatal("StartMaintenanceMode returned nil session")
	}
	if session.Type != MaintenanceTypeRoutine {
		t.Errorf("expected session type %q, got %q", MaintenanceTypeRoutine, session.Type)
	}
	if session.OperatorID != operatorID {
		t.Errorf("expected operator %q, got %q", operatorID, session.OperatorID)
	}

	// Should now be in maintenance mode
	if !m.IsMaintenanceMode() {
		t.Fatal("expected maintenance mode to be true after start")
	}

	// GetCurrentSession should return the active session
	current := m.GetCurrentSession()
	if current == nil {
		t.Fatal("GetCurrentSession returned nil during maintenance")
	}
	if current.ID != session.ID {
		t.Errorf("expected session ID %q, got %q", session.ID, current.ID)
	}

	// End maintenance
	if err := m.EndMaintenanceMode(session.ID); err != nil {
		t.Fatalf("EndMaintenanceMode failed: %v", err)
	}

	// Should no longer be in maintenance mode
	if m.IsMaintenanceMode() {
		t.Fatal("expected maintenance mode to be false after end")
	}
	if m.GetCurrentSession() != nil {
		t.Fatal("expected no current session after end")
	}
}

func TestStartMaintenanceInvalidType(t *testing.T) {	t.Parallel()

	m := newTestMaintenanceManager(t)
	operatorID := "op-002"
	addTestOperator(t, m, operatorID, "Test Operator 2")

	_, err := m.StartMaintenanceMode(operatorID, "invalid_type", "testing bad type")
	if err == nil {
		t.Fatal("expected error for invalid maintenance type")
	}
}

func TestStartMaintenanceUnauthorizedOperator(t *testing.T) {	t.Parallel()

	m := newTestMaintenanceManager(t)

	_, err := m.StartMaintenanceMode("unknown-operator", MaintenanceTypeRoutine, "no auth")
	if err == nil {
		t.Fatal("expected error for unauthorized operator")
	}
}

// =============================================================================
// TESTS: PERSONNEL MANAGEMENT
// =============================================================================

func TestPersonnelManagement(t *testing.T) {	t.Parallel()

	m := newTestMaintenanceManager(t)

	// Initially no personnel
	personnel := m.GetAuthorizedPersonnel()
	if len(personnel) != 0 {
		t.Fatalf("expected 0 initial personnel, got %d", len(personnel))
	}

	// Validate unknown operator
	valid, p := m.ValidateMaintenancePersonnel("unknown-op")
	if valid {
		t.Fatal("expected unknown operator to be invalid")
	}
	if p != nil {
		t.Fatal("expected nil personnel for unknown operator")
	}

	// Add personnel
	if err := m.AddPersonnel("tech-001", "Jane Doe", MaintenanceRoleTechnician, "admin"); err != nil {
		t.Fatalf("AddPersonnel failed: %v", err)
	}

	// Validate after adding
	valid, p = m.ValidateMaintenancePersonnel("tech-001")
	if !valid {
		t.Fatal("expected operator to be valid after adding")
	}
	if p == nil {
		t.Fatal("expected non-nil personnel after adding")
	}
	if p.Name != "Jane Doe" {
		t.Errorf("expected name 'Jane Doe', got %q", p.Name)
	}

	// GetAuthorizedPersonnel should list the added person
	personnel = m.GetAuthorizedPersonnel()
	if len(personnel) != 1 {
		t.Fatalf("expected 1 personnel, got %d", len(personnel))
	}

	// Remove personnel
	if err := m.RemovePersonnel("tech-001", "admin"); err != nil {
		t.Fatalf("RemovePersonnel failed: %v", err)
	}

	// Validate after removal should fail
	valid, _ = m.ValidateMaintenancePersonnel("tech-001")
	if valid {
		t.Fatal("expected operator to be invalid after removal")
	}

	// Removing nonexistent personnel should error
	err := m.RemovePersonnel("nonexistent", "admin")
	if err == nil {
		t.Fatal("expected error removing nonexistent personnel")
	}
}

func TestAddPersonnelInvalidRole(t *testing.T) {	t.Parallel()

	m := newTestMaintenanceManager(t)

	err := m.AddPersonnel("tech-bad", "Bad Role", "invalid_role", "admin")
	if err == nil {
		t.Fatal("expected error for invalid role")
	}
}

func TestAddPersonnelDuplicate(t *testing.T) {	t.Parallel()

	m := newTestMaintenanceManager(t)

	if err := m.AddPersonnel("tech-dup", "Dup Person", MaintenanceRoleTechnician, "admin"); err != nil {
		t.Fatalf("first AddPersonnel failed: %v", err)
	}

	err := m.AddPersonnel("tech-dup", "Dup Person 2", MaintenanceRoleSupervisor, "admin")
	if err == nil {
		t.Fatal("expected error adding duplicate personnel ID")
	}
}

// =============================================================================
// TESTS: ACTION LOGGING AND HISTORY
// =============================================================================

func TestLogMaintenanceAction(t *testing.T) {	t.Parallel()

	m := newTestMaintenanceManager(t)
	operatorID := "op-log"
	addTestOperator(t, m, operatorID, "Log Operator")

	// Cannot log action without active session
	err := m.LogMaintenanceAction(ActionConfigChange, "changed setting", "/etc/config", true, "")
	if err == nil {
		t.Fatal("expected error logging action without active session")
	}

	// Start session
	session, err := m.StartMaintenanceMode(operatorID, MaintenanceTypeEmergency, "emergency fix")
	if err != nil {
		t.Fatalf("StartMaintenanceMode failed: %v", err)
	}

	// Log an action
	err = m.LogMaintenanceAction(ActionConfigChange, "updated TLS config", "/etc/tls.conf", true, "")
	if err != nil {
		t.Fatalf("LogMaintenanceAction failed: %v", err)
	}

	// Verify action recorded in current session
	current := m.GetCurrentSession()
	if current == nil {
		t.Fatal("GetCurrentSession returned nil after action")
	}
	if len(current.Actions) != 1 {
		t.Fatalf("expected 1 action recorded, got %d", len(current.Actions))
	}
	if current.Actions[0].Action != ActionConfigChange {
		t.Errorf("expected action type %q, got %q", ActionConfigChange, current.Actions[0].Action)
	}

	// End session and check history
	if err := m.EndMaintenanceMode(session.ID); err != nil {
		t.Fatalf("EndMaintenanceMode failed: %v", err)
	}

	history := m.GetMaintenanceHistory(10)
	if len(history) != 1 {
		t.Fatalf("expected 1 session in history, got %d", len(history))
	}
	if len(history[0].Actions) != 1 {
		t.Fatalf("expected 1 action in historical session, got %d", len(history[0].Actions))
	}
}

func TestCheckSessionExpirationFresh(t *testing.T) {	t.Parallel()

	m := newTestMaintenanceManager(t)
	operatorID := "op-fresh"
	addTestOperator(t, m, operatorID, "Fresh Operator")

	session, err := m.StartMaintenanceMode(operatorID, MaintenanceTypeDiagnostic, "diagnostic check")
	if err != nil {
		t.Fatalf("StartMaintenanceMode failed: %v", err)
	}

	// Fresh session should not be expired (within 4 hour limit)
	expired := m.CheckSessionExpiration()
	if expired {
		t.Fatal("fresh session should not be expired")
	}

	// Session should still be active
	if !m.IsMaintenanceMode() {
		t.Fatal("expected maintenance mode to still be active after expiration check on fresh session")
	}

	// Clean up
	if err := m.EndMaintenanceMode(session.ID); err != nil {
		t.Fatalf("EndMaintenanceMode failed: %v", err)
	}
}

func TestGetMaintenanceHistoryEmpty(t *testing.T) {	t.Parallel()

	m := newTestMaintenanceManager(t)

	history := m.GetMaintenanceHistory(10)
	if history == nil {
		t.Fatal("GetMaintenanceHistory returned nil, expected empty slice")
	}
	if len(history) != 0 {
		t.Fatalf("expected 0 sessions in history, got %d", len(history))
	}
}

func TestGetMaintenanceHistoryMultiple(t *testing.T) {	t.Parallel()

	m := newTestMaintenanceManager(t)
	operatorID := "op-multi"
	addTestOperator(t, m, operatorID, "Multi Operator")

	// Create and end two sessions
	for i := 0; i < 2; i++ {
		session, err := m.StartMaintenanceMode(operatorID, MaintenanceTypeUpdate, "update run")
		if err != nil {
			t.Fatalf("StartMaintenanceMode #%d failed: %v", i+1, err)
		}
		if err := m.EndMaintenanceMode(session.ID); err != nil {
			t.Fatalf("EndMaintenanceMode #%d failed: %v", i+1, err)
		}
	}

	history := m.GetMaintenanceHistory(10)
	if len(history) != 2 {
		t.Fatalf("expected 2 sessions in history, got %d", len(history))
	}

	// With limit=1, should only return 1
	limited := m.GetMaintenanceHistory(1)
	if len(limited) != 1 {
		t.Fatalf("expected 1 session with limit=1, got %d", len(limited))
	}
}
