// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary
// Package architect provides the top-level Mission Architect coordinator for Mycelium.
// It orchestrates the analysis, planning, and packaging phases of a mission deployment.
package architect

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// HardwareTier represents the classification of device capabilities.
type HardwareTier string

const (
	// TierMicro represents ultra-low resource devices (e.g., sensors, microcontrollers).
	TierMicro HardwareTier = "micro"
	// TierEdge represents edge compute nodes with moderate resources.
	TierEdge HardwareTier = "edge"
	// TierStandard represents standard compute nodes (e.g., Raspberry Pi, small VMs).
	TierStandard HardwareTier = "standard"
	// TierPower represents high-performance compute nodes.
	TierPower HardwareTier = "power"
	// TierFortress represents secure, isolated, high-security nodes.
	TierFortress HardwareTier = "fortress"
)

// MissionDocument represents the raw input text describing the mission.
type MissionDocument struct {
	Content string
}

// MissionRequirements represents the structured output from the analyzer.
type MissionRequirements struct {
	TargetTiers   []HardwareTier
	NetworkPolicy string
	ComputeNeeds  string
	SecurityLevel string
}

// NodeConfig defines the configuration for a specific node in the deployment.
type NodeConfig struct {
	NodeID       string
	Tier         HardwareTier
	IP           string
	Role         string
	Dependencies []string
}

// DeploymentPlan represents the strategic map of requirements to hardware.
type DeploymentPlan struct {
	Nodes       []NodeConfig
	MeshTopology string
	ModelAssignments map[string]string // NodeID -> ModelName
}

// DevicePackage represents the generated artifacts for a single device.
type DevicePackage struct {
	NodeID      string
	DirPath     string
	ConfigFile  string
	ScriptFile  string
	ManifestFile string
}

// DeploymentResult is the final output of the ProcessMission workflow.
type DeploymentResult struct {
	MissionID     string
	Requirements  MissionRequirements
	Plan          DeploymentPlan
	Packages      []DevicePackage
	TotalDevices  int
	GeneratedAt   string
}

// Architect is the top-level coordinator for the Mycelium system.
type Architect struct {
	llmEndpoint  string
	outputDir    string
	logger       *slog.Logger
	// In a real implementation, these would be interfaces to the analyzer, planner, and packager.
	// For this self-contained file, we assume they are internal logic or external calls.
}

// NewArchitect creates a new Architect instance.
func NewArchitect(llmEndpoint, outputDir string, logger *slog.Logger) *Architect {
	if logger == nil {
		logger = slog.Default()
	}
	return &Architect{
		llmEndpoint: llmEndpoint,
		outputDir:   outputDir,
		logger:      logger,
	}
}

// ProcessMission executes the full lifecycle: Analyze -> Plan -> Package.
func (a *Architect) ProcessMission(ctx context.Context, missionDoc string) (*DeploymentResult, error) {
	a.logger.InfoContext(ctx, "Starting mission processing", "doc_length", len(missionDoc))

	// 1. Analyze: Extract MissionRequirements from free-text
	reqs, err := a.analyzeMission(ctx, missionDoc)
	if err != nil {
		return nil, fmt.Errorf("failed to analyze mission: %w", err)
	}
	a.logger.InfoContext(ctx, "Mission analyzed", "tiers", reqs.TargetTiers)

	// 2. Plan: Map requirements to DeploymentPlan
	plan, err := a.planDeployment(ctx, reqs)
	if err != nil {
		return nil, fmt.Errorf("failed to plan deployment: %w", err)
	}
	a.logger.InfoContext(ctx, "Deployment planned", "node_count", len(plan.Nodes))

	// 3. Package: Generate per-device packages
	packages, err := a.packageDeployment(ctx, plan)
	if err != nil {
		return nil, fmt.Errorf("failed to package deployment: %w", err)
	}
	a.logger.InfoContext(ctx, "Deployment packaged", "package_count", len(packages))

	return &DeploymentResult{
		MissionID:     generateMissionID(),
		Requirements:  *reqs,
		Plan:          *plan,
		Packages:      packages,
		TotalDevices:  len(packages),
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
	}, nil
}

// analyzeMission calls the LLM to extract structured requirements from free-text.
func (a *Architect) analyzeMission(ctx context.Context, doc string) (*MissionRequirements, error) {
	prompt := fmt.Sprintf(`Analyze this mission description and extract deployment requirements as JSON.

Mission:
%s

Return JSON with fields:
- target_tiers: array of hardware tiers needed ("micro", "edge", "standard", "power", "fortress")
- network_policy: one of "mesh-open", "mesh-secure", "airgapped"
- compute_needs: one of "minimal", "low", "medium", "high", "extreme"
- security_level: one of "low", "medium", "high", "maximum"

JSON only, no explanation.`, doc)

	result, err := a.callLLM(ctx, prompt)
	if err != nil {
		a.logger.Warn("LLM analysis failed, using heuristic fallback", "err", err)
		return a.analyzeMissionHeuristic(doc), nil
	}

	var parsed struct {
		TargetTiers    []string `json:"target_tiers"`
		NetworkPolicy  string   `json:"network_policy"`
		ComputeNeeds   string   `json:"compute_needs"`
		SecurityLevel  string   `json:"security_level"`
	}
	if err := json.Unmarshal([]byte(result), &parsed); err != nil {
		a.logger.Warn("LLM returned invalid JSON, using heuristic", "err", err)
		return a.analyzeMissionHeuristic(doc), nil
	}

	tiers := make([]HardwareTier, 0, len(parsed.TargetTiers))
	for _, t := range parsed.TargetTiers {
		tiers = append(tiers, HardwareTier(t))
	}
	if len(tiers) == 0 {
		tiers = []HardwareTier{TierStandard}
	}

	return &MissionRequirements{
		TargetTiers:   tiers,
		NetworkPolicy: parsed.NetworkPolicy,
		ComputeNeeds:  parsed.ComputeNeeds,
		SecurityLevel: parsed.SecurityLevel,
	}, nil
}

// analyzeMissionHeuristic provides keyword-based fallback when LLM is unavailable.
func (a *Architect) analyzeMissionHeuristic(doc string) *MissionRequirements {
	lower := strings.ToLower(doc)
	tiers := []HardwareTier{TierStandard}
	if strings.Contains(lower, "sensor") || strings.Contains(lower, "iot") {
		tiers = append(tiers, TierMicro)
	}
	if strings.Contains(lower, "edge") || strings.Contains(lower, "raspberry") {
		tiers = append(tiers, TierEdge)
	}
	if strings.Contains(lower, "gpu") || strings.Contains(lower, "training") {
		tiers = append(tiers, TierPower)
	}
	if strings.Contains(lower, "classified") || strings.Contains(lower, "scif") {
		tiers = append(tiers, TierFortress)
	}
	sec := "medium"
	if strings.Contains(lower, "secret") || strings.Contains(lower, "cui") {
		sec = "high"
	}
	return &MissionRequirements{
		TargetTiers:   tiers,
		NetworkPolicy: "mesh-secure",
		ComputeNeeds:  "medium",
		SecurityLevel: sec,
	}
}

// planDeployment uses the LLM to generate a deployment plan from requirements.
func (a *Architect) planDeployment(ctx context.Context, reqs *MissionRequirements) (*DeploymentPlan, error) {
	prompt := fmt.Sprintf(`Given these deployment requirements, generate a deployment plan as JSON.

Requirements:
- Target tiers: %v
- Network policy: %s
- Compute needs: %s
- Security level: %s

Return JSON with:
- nodes: array of {node_id, tier, ip, role, dependencies}
- mesh_topology: "full-mesh", "star", or "ring"
- model_assignments: object mapping node_id to model name

Assign appropriate models: "qwen3-0.6b" for micro/edge, "qwen3-14b" for standard, "qwen3-32b" for power, "qwen3-122b" for fortress.
JSON only.`, reqs.TargetTiers, reqs.NetworkPolicy, reqs.ComputeNeeds, reqs.SecurityLevel)

	result, err := a.callLLM(ctx, prompt)
	if err != nil {
		a.logger.Warn("LLM planning failed, using heuristic fallback", "err", err)
		return a.planDeploymentHeuristic(reqs), nil
	}

	var parsed struct {
		Nodes            []NodeConfig      `json:"nodes"`
		MeshTopology     string            `json:"mesh_topology"`
		ModelAssignments map[string]string  `json:"model_assignments"`
	}
	if err := json.Unmarshal([]byte(result), &parsed); err != nil {
		a.logger.Warn("LLM returned invalid plan JSON, using heuristic", "err", err)
		return a.planDeploymentHeuristic(reqs), nil
	}

	return &DeploymentPlan{
		Nodes:            parsed.Nodes,
		MeshTopology:     parsed.MeshTopology,
		ModelAssignments: parsed.ModelAssignments,
	}, nil
}

// planDeploymentHeuristic generates a deployment plan without LLM assistance.
func (a *Architect) planDeploymentHeuristic(reqs *MissionRequirements) *DeploymentPlan {
	tierModels := map[HardwareTier]string{
		TierMicro:    "qwen3-0.6b",
		TierEdge:     "qwen3-0.6b",
		TierStandard: "qwen3-14b",
		TierPower:    "qwen3-32b",
		TierFortress: "qwen3-122b",
	}
	nodes := make([]NodeConfig, 0, len(reqs.TargetTiers))
	models := make(map[string]string)
	for i, tier := range reqs.TargetTiers {
		nodeID := fmt.Sprintf("node-%s-%d", tier, i)
		nodes = append(nodes, NodeConfig{
			NodeID: nodeID,
			Tier:   tier,
			Role:   "worker",
		})
		models[nodeID] = tierModels[tier]
	}
	return &DeploymentPlan{
		Nodes:            nodes,
		MeshTopology:     "full-mesh",
		ModelAssignments: models,
	}
}

// callLLM sends a prompt to the configured LLM endpoint and returns the response text.
func (a *Architect) callLLM(ctx context.Context, prompt string) (string, error) {
	if a.llmEndpoint == "" {
		return "", fmt.Errorf("no LLM endpoint configured")
	}
	body, err := json.Marshal(map[string]any{
		"model":       "default",
		"messages":    []map[string]string{{"role": "user", "content": prompt}},
		"temperature": 0.1,
		"max_tokens":  2048,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", a.llmEndpoint+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("LLM returned status %d", resp.StatusCode)
	}
	var result struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}
	if len(result.Choices) == 0 {
		return "", fmt.Errorf("LLM returned no choices")
	}
	return strings.TrimSpace(result.Choices[0].Message.Content), nil
}

// packageDeployment simulates generating the file artifacts.
func (a *Architect) packageDeployment(ctx context.Context, plan *DeploymentPlan) ([]DevicePackage, error) {
	packages := make([]DevicePackage, 0, len(plan.Nodes))

	for _, node := range plan.Nodes {
		// Ensure output directory exists
		nodeDir := filepath.Join(a.outputDir, node.NodeID)
		if err := os.MkdirAll(nodeDir, 0755); err != nil {
			return nil, fmt.Errorf("failed to create directory for %s: %w", node.NodeID, err)
		}

		// Create mock files
		configPath := filepath.Join(nodeDir, "config.yaml")
		scriptPath := filepath.Join(nodeDir, "init.sh")
		manifestPath := filepath.Join(nodeDir, "manifest.json")

		if err := os.WriteFile(configPath, []byte(fmt.Sprintf("node_id: %s\ntier: %s", node.NodeID, node.Tier)), 0644); err != nil {
			return nil, fmt.Errorf("failed to write config for %s: %w", node.NodeID, err)
		}
		if err := os.WriteFile(scriptPath, []byte("#!/bin/bash\necho 'Starting Mycelium'"), 0755); err != nil {
			return nil, fmt.Errorf("failed to write script for %s: %w", node.NodeID, err)
		}
		if err := os.WriteFile(manifestPath, []byte(fmt.Sprintf(`{"id": "%s", "status": "ready"}`, node.NodeID)), 0644); err != nil {
			return nil, fmt.Errorf("failed to write manifest for %s: %w", node.NodeID, err)
		}

		packages = append(packages, DevicePackage{
			NodeID:       node.NodeID,
			DirPath:      nodeDir,
			ConfigFile:   configPath,
			ScriptFile:   scriptPath,
			ManifestFile: manifestPath,
		})
	}

	return packages, nil
}

// generateMissionID creates a unique ID for the mission using timestamp + random suffix.
func generateMissionID() string {
	return fmt.Sprintf("mission-%d-%d", time.Now().UnixMilli(), os.Getpid()%10000)
}
