// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package security provides IL5 security controls.
//
// This file contains tests for NIST 800-53 AT-2/AT-3: Security Training.
package security

import (
	"path/filepath"
	"testing"
	"time"
)

// =============================================================================
// TRAINING MANAGER CREATION
// =============================================================================

func TestNewTrainingManager(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	dataPath := filepath.Join(tmpDir, "training.json")

	tm := NewTrainingManager(WithTrainingDataPath(dataPath))
	if tm == nil {
		t.Fatal("NewTrainingManager returned nil")
	}

	// Verify default courses are loaded
	courses := tm.ListCourses()
	if len(courses) != 5 {
		t.Fatalf("ListCourses returned %d courses, want 5", len(courses))
	}

	// Verify expected course IDs (ListCourses sorts by ID)
	expectedIDs := []string{
		"admin-security",
		"crypto-handling",
		"incident-response",
		"pii-handling",
		"security-awareness",
	}
	for i, c := range courses {
		if c.ID != expectedIDs[i] {
			t.Errorf("course[%d].ID = %q, want %q", i, c.ID, expectedIDs[i])
		}
	}
}

// =============================================================================
// COURSE RETRIEVAL
// =============================================================================

func TestGetCourse(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	dataPath := filepath.Join(tmpDir, "training.json")
	tm := NewTrainingManager(WithTrainingDataPath(dataPath))

	// Valid course
	course, err := tm.GetCourse("security-awareness")
	if err != nil {
		t.Fatalf("GetCourse(security-awareness) error: %v", err)
	}
	if course == nil {
		t.Fatal("GetCourse(security-awareness) returned nil")
	}
	if course.Name != "Annual Security Awareness Training" {
		t.Errorf("course.Name = %q, want %q", course.Name, "Annual Security Awareness Training")
	}
	if course.Type != CourseTypeAwareness {
		t.Errorf("course.Type = %q, want %q", course.Type, CourseTypeAwareness)
	}
	if course.PassingScore != DefaultPassingScore {
		t.Errorf("course.PassingScore = %.1f, want %.1f", course.PassingScore, DefaultPassingScore)
	}

	// Nonexistent course
	_, err = tm.GetCourse("nonexistent")
	if err == nil {
		t.Error("GetCourse(nonexistent) expected error, got nil")
	}
}

func TestCourseIsRequiredFor(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	dataPath := filepath.Join(tmpDir, "training.json")
	tm := NewTrainingManager(WithTrainingDataPath(dataPath))

	// security-awareness is required for all roles
	course, _ := tm.GetCourse("security-awareness")
	if !course.IsRequiredFor(RoleUser) {
		t.Error("security-awareness should be required for RoleUser")
	}
	if !course.IsRequiredFor(RoleAdmin) {
		t.Error("security-awareness should be required for RoleAdmin")
	}

	// admin-security is only required for RoleAdmin
	adminCourse, _ := tm.GetCourse("admin-security")
	if !adminCourse.IsRequiredFor(RoleAdmin) {
		t.Error("admin-security should be required for RoleAdmin")
	}
	if adminCourse.IsRequiredFor(RoleUser) {
		t.Error("admin-security should NOT be required for RoleUser")
	}

	// crypto-handling is only required for RoleCryptoUser
	cryptoCourse, _ := tm.GetCourse("crypto-handling")
	if !cryptoCourse.IsRequiredFor(RoleCryptoUser) {
		t.Error("crypto-handling should be required for RoleCryptoUser")
	}
	if cryptoCourse.IsRequiredFor(RoleUser) {
		t.Error("crypto-handling should NOT be required for RoleUser")
	}
}

// =============================================================================
// ROLE-BASED REQUIRED TRAINING
// =============================================================================

func TestGetRequiredTraining(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	dataPath := filepath.Join(tmpDir, "training.json")
	tm := NewTrainingManager(WithTrainingDataPath(dataPath))

	// RoleUser should only have security-awareness
	userCourses := tm.GetRequiredTraining(RoleUser)
	if len(userCourses) != 1 {
		t.Fatalf("GetRequiredTraining(RoleUser) returned %d courses, want 1", len(userCourses))
	}
	if userCourses[0].ID != "security-awareness" {
		t.Errorf("user required course = %q, want %q", userCourses[0].ID, "security-awareness")
	}

	// RoleAdmin should have security-awareness + admin-security
	adminCourses := tm.GetRequiredTraining(RoleAdmin)
	if len(adminCourses) != 2 {
		t.Fatalf("GetRequiredTraining(RoleAdmin) returned %d courses, want 2", len(adminCourses))
	}

	// Admin should have more courses than basic user
	if len(adminCourses) <= len(userCourses) {
		t.Errorf("admin courses (%d) should be more than user courses (%d)",
			len(adminCourses), len(userCourses))
	}

	// RoleDataHandler should have security-awareness + pii-handling
	dhCourses := tm.GetRequiredTraining(RoleDataHandler)
	if len(dhCourses) != 2 {
		t.Fatalf("GetRequiredTraining(RoleDataHandler) returned %d courses, want 2", len(dhCourses))
	}
}

// =============================================================================
// TRAINING COMPLETION AND STATUS
// =============================================================================

func TestRecordCompletionAndStatus(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	dataPath := filepath.Join(tmpDir, "training.json")
	tm := NewTrainingManager(WithTrainingDataPath(dataPath))

	userID := "test-user-001"

	// Before any completion, training should NOT be current
	if tm.IsTrainingCurrent(userID, RoleUser) {
		t.Error("IsTrainingCurrent should return false before any completions")
	}

	// Record completion with passing score (90% >= 80% passing)
	err := tm.RecordCompletion(userID, "security-awareness", 90.0)
	if err != nil {
		t.Fatalf("RecordCompletion with 90%% score returned error: %v", err)
	}

	// Now training should be current for RoleUser (only requires security-awareness)
	if !tm.IsTrainingCurrent(userID, RoleUser) {
		t.Error("IsTrainingCurrent should return true after passing required training")
	}

	// Check training status
	status := tm.GetTrainingStatus(userID, RoleUser)
	if status.CompletedCourses != 1 {
		t.Errorf("CompletedCourses = %d, want 1", status.CompletedCourses)
	}
	if status.PendingCourses != 0 {
		t.Errorf("PendingCourses = %d, want 0", status.PendingCourses)
	}
	if !status.IsCurrent {
		t.Error("IsCurrent should be true when all required courses are completed")
	}
	if status.LastCompleted == nil {
		t.Error("LastCompleted should not be nil after completion")
	}

	// Record completion with failing score (50% < 80% passing)
	err = tm.RecordCompletion(userID, "admin-security", 50.0)
	if err == nil {
		t.Error("RecordCompletion with failing score should return error")
	}

	// The failing record should still be stored in history
	history := tm.GetTrainingHistory(userID)
	if len(history) != 2 {
		t.Fatalf("GetTrainingHistory returned %d records, want 2", len(history))
	}

	// Admin training should not be current (score too low)
	if tm.IsTrainingCurrent(userID, RoleAdmin) {
		t.Error("IsTrainingCurrent(RoleAdmin) should be false with failing admin-security score")
	}
}

func TestRecordCompletionInvalidCourse(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	dataPath := filepath.Join(tmpDir, "training.json")
	tm := NewTrainingManager(WithTrainingDataPath(dataPath))

	err := tm.RecordCompletion("user1", "nonexistent-course", 90.0)
	if err == nil {
		t.Error("RecordCompletion for nonexistent course should return error")
	}

	err = tm.RecordCompletion("user1", "security-awareness", -5.0)
	if err == nil {
		t.Error("RecordCompletion with negative score should return error")
	}

	err = tm.RecordCompletion("user1", "security-awareness", 105.0)
	if err == nil {
		t.Error("RecordCompletion with score > 100 should return error")
	}
}

// =============================================================================
// TRAINING HISTORY AND EXPIRING
// =============================================================================

func TestGetTrainingHistoryAndExpiring(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	dataPath := filepath.Join(tmpDir, "training.json")
	tm := NewTrainingManager(WithTrainingDataPath(dataPath))

	userID := "test-user-002"

	// Empty history before any completions
	history := tm.GetTrainingHistory(userID)
	if len(history) != 0 {
		t.Errorf("GetTrainingHistory returned %d records for new user, want 0", len(history))
	}

	// Record a passing completion
	_ = tm.RecordCompletion(userID, "security-awareness", 95.0)

	// History should have one record
	history = tm.GetTrainingHistory(userID)
	if len(history) != 1 {
		t.Fatalf("GetTrainingHistory returned %d records, want 1", len(history))
	}
	if history[0].Score != 95.0 {
		t.Errorf("history[0].Score = %.1f, want 95.0", history[0].Score)
	}
	if !history[0].Passed {
		t.Error("history[0].Passed should be true for score 95.0")
	}
	if history[0].CertificateID == "" {
		t.Error("CertificateID should not be empty after completion")
	}

	// Fresh completions should not be expiring
	expiring := tm.GetExpiringTraining(30)
	if len(expiring) != 0 {
		t.Errorf("GetExpiringTraining(30) returned %d users, want 0 for fresh completions",
			len(expiring))
	}
}

// =============================================================================
// TRAINING RECORD METHODS
// =============================================================================

func TestTrainingRecordExpiration(t *testing.T) {	t.Parallel()

	// Fresh record (expires in 1 year)
	freshRecord := &TrainingRecord{
		UserID:      "user1",
		CourseID:    "security-awareness",
		CompletedAt: time.Now(),
		ExpiresAt:   time.Now().Add(TrainingExpirationPeriod),
		Score:       90.0,
		Passed:      true,
	}

	if freshRecord.IsExpired() {
		t.Error("fresh record should not be expired")
	}
	if freshRecord.IsExpiringSoon(TrainingWarningPeriod) {
		t.Error("fresh record should not be expiring soon")
	}
	if freshRecord.TimeUntilExpiration() <= 0 {
		t.Error("fresh record should have positive time until expiration")
	}

	// Expired record
	expiredRecord := &TrainingRecord{
		UserID:      "user1",
		CourseID:    "security-awareness",
		CompletedAt: time.Now().Add(-2 * TrainingExpirationPeriod),
		ExpiresAt:   time.Now().Add(-TrainingExpirationPeriod),
		Score:       90.0,
		Passed:      true,
	}

	if !expiredRecord.IsExpired() {
		t.Error("expired record should be expired")
	}
	if expiredRecord.TimeUntilExpiration() != 0 {
		t.Errorf("expired record TimeUntilExpiration = %v, want 0", expiredRecord.TimeUntilExpiration())
	}
}

// =============================================================================
// COMPLIANCE REPORT
// =============================================================================

func TestGenerateTrainingReport(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	dataPath := filepath.Join(tmpDir, "training.json")
	tm := NewTrainingManager(WithTrainingDataPath(dataPath))

	// Record some completions
	_ = tm.RecordCompletion("user-a", "security-awareness", 90.0)
	_ = tm.RecordCompletion("user-b", "security-awareness", 50.0) // failing

	report := tm.GenerateTrainingReport(RoleUser)

	if report.GeneratedAt.IsZero() {
		t.Error("report.GeneratedAt should not be zero")
	}
	if report.TotalUsers != 2 {
		t.Errorf("report.TotalUsers = %d, want 2", report.TotalUsers)
	}
	if report.UserStatuses == nil {
		t.Error("report.UserStatuses should not be nil")
	}
	// user-a passed, user-b failed => 1 compliant, 1 non-compliant
	if report.CompliantUsers != 1 {
		t.Errorf("report.CompliantUsers = %d, want 1", report.CompliantUsers)
	}
	if report.NonCompliant != 1 {
		t.Errorf("report.NonCompliant = %d, want 1", report.NonCompliant)
	}
}
