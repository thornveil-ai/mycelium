// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package security

import (
	"path/filepath"
	"testing"
)

// Item 28c: rbac_test.go - AC-6 RBAC Tests

func createTestRBACMgr(t *testing.T) *RBACManager {
	t.Helper()
	tmpDir := t.TempDir()
	storagePath := filepath.Join(tmpDir, "rbac_test.json")
	rm, err := NewRBACManager(WithRBACStoragePath(storagePath))
	if err != nil {
		t.Fatalf("NewRBACManager failed: %v", err)
	}
	return rm
}

func bootstrapAdminUser(t *testing.T, rm *RBACManager, userID string) {
	t.Helper()
	rm.mu.Lock()
	rm.userRoles[userID] = RBACUserRole{
		UserID:     userID,
		Role:       RBACRoleAdmin,
		AssignedBy: "system-bootstrap",
	}
	rm.mu.Unlock()
}

func TestNewRBACManager_Success(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	if rm == nil {
		t.Fatal("NewRBACManager returned nil")
	}
}

func TestNewRBACManager_WithStoragePath(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	storagePath := filepath.Join(tmpDir, "rbac.json")
	rm, err := NewRBACManager(WithRBACStoragePath(storagePath))
	if err != nil {
		t.Fatalf("NewRBACManager failed: %v", err)
	}
	defer rm.Close()
}

func TestAssignRole_Success(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	bootstrapAdminUser(t, rm, "admin-user")
	err := rm.AssignRole("test-user", RBACRoleOperator, "admin-user")
	if err != nil {
		t.Fatalf("AssignRole failed: %v", err)
	}
}

func TestAssignRole_EmptyAssignedBy(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	err := rm.AssignRole("test-user", RBACRoleOperator, "")
	if err == nil {
		t.Error("expected error when assignedBy is empty")
	}
}

func TestAssignRole_NonAdminDenied(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	bootstrapAdminUser(t, rm, "admin-user")
	_ = rm.AssignRole("operator-user", RBACRoleOperator, "admin-user")
	err := rm.AssignRole("new-user", RBACRoleUser, "operator-user")
	if err == nil {
		t.Error("expected error when non-admin tries to assign role")
	}
}

func TestRevokeRole_Success(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	bootstrapAdminUser(t, rm, "admin-user")
	_ = rm.AssignRole("test-user", RBACRoleOperator, "admin-user")
	err := rm.RevokeRole("test-user", "admin-user")
	if err != nil {
		t.Fatalf("RevokeRole failed: %v", err)
	}
}

func TestRevokeRole_EmptyRevokedBy(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	bootstrapAdminUser(t, rm, "admin-user")
	_ = rm.AssignRole("test-user", RBACRoleOperator, "admin-user")
	err := rm.RevokeRole("test-user", "")
	if err == nil {
		t.Error("expected error when revokedBy is empty")
	}
}

func TestCheckPermission_WithRole(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	bootstrapAdminUser(t, rm, "admin-user")
	_ = rm.AssignRole("test-user", RBACRoleOperator, "admin-user")
	perms := rm.GetRolePermissions(RBACRoleOperator)
	if len(perms) == 0 {
		t.Skip("RBACRoleOperator has no defined permissions")
	}
	allowed := rm.CheckPermission("test-user", perms[0])
	if !allowed {
		t.Error("expected operator to have permission")
	}
}

func TestCheckPermission_NoRole(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	allowed := rm.CheckPermission("unknown-user", "some-permission")
	if allowed {
		t.Error("expected permission denied for user with no role")
	}
}

func TestGetUserRole_Assigned(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	bootstrapAdminUser(t, rm, "admin-user")
	_ = rm.AssignRole("test-user", RBACRoleAuditor, "admin-user")
	role := rm.GetUserRole("test-user")
	if role != RBACRoleAuditor {
		t.Errorf("expected RBACRoleAuditor, got %v", role)
	}
}

func TestGetUserRole_NotAssigned(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	role := rm.GetUserRole("unknown-user")
	_ = role
}

func TestGetUserRoleDetails_Assigned(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	bootstrapAdminUser(t, rm, "admin-user")
	_ = rm.AssignRole("test-user", RBACRoleOperator, "admin-user")
	details, found := rm.GetUserRoleDetails("test-user")
	if !found {
		t.Fatal("expected to find user role details")
	}
	if details.UserID != "test-user" {
		t.Errorf("expected UserID test-user, got %s", details.UserID)
	}
	if details.Role != RBACRoleOperator {
		t.Errorf("expected RBACRoleOperator, got %v", details.Role)
	}
	if details.AssignedBy != "admin-user" {
		t.Errorf("expected AssignedBy admin-user, got %s", details.AssignedBy)
	}
}

func TestGetUserRoleDetails_NotFound(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	_, found := rm.GetUserRoleDetails("unknown-user")
	if found {
		t.Error("expected not found for unknown user")
	}
}

func TestGetRolePermissions_Admin(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	perms := rm.GetRolePermissions(RBACRoleAdmin)
	if len(perms) == 0 {
		t.Error("admin role should have permissions")
	}
}

func TestGetUserPermissions_WithRole(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	bootstrapAdminUser(t, rm, "admin-user")
	_ = rm.AssignRole("test-user", RBACRoleOperator, "admin-user")
	perms := rm.GetUserPermissions("test-user")
	_ = perms
}

func TestListRoles(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	roles := rm.ListRoles()
	if len(roles) == 0 {
		t.Error("ListRoles should return at least one role")
	}
}

func TestListUsers_Empty(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	users := rm.ListUsers()
	_ = users
}

func TestListUsers_AfterAssign(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	bootstrapAdminUser(t, rm, "admin-user")
	_ = rm.AssignRole("test-user", RBACRoleOperator, "admin-user")
	users := rm.ListUsers()
	found := false
	for _, u := range users {
		if u.UserID == "test-user" {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected test-user in ListUsers after assignment")
	}
}

func TestGetRoleDescription(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	desc := rm.GetRoleDescription(RBACRoleAdmin)
	if desc.Name == "" {
		t.Error("admin role description name should not be empty")
	}
}

func TestCheckPermissions_Multiple(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	bootstrapAdminUser(t, rm, "admin-user")
	perms := rm.GetRolePermissions(RBACRoleAdmin)
	if len(perms) < 2 {
		t.Skip("need at least 2 admin permissions for this test")
	}
	allowed := rm.CheckPermissions("admin-user", perms[:2]...)
	if !allowed {
		t.Error("admin should have all permissions")
	}
}

func TestCheckAnyPermission(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	defer rm.Close()
	bootstrapAdminUser(t, rm, "admin-user")
	perms := rm.GetRolePermissions(RBACRoleAdmin)
	if len(perms) == 0 {
		t.Skip("need at least 1 admin permission")
	}
	allowed := rm.CheckAnyPermission("admin-user", perms[0], "nonexistent-permission")
	if !allowed {
		t.Error("admin should have at least one of the checked permissions")
	}
}

func TestRBACManager_Close_NoPanic(t *testing.T) {	t.Parallel()

	rm := createTestRBACMgr(t)
	rm.Close()
}
