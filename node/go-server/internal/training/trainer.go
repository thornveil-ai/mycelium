// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package training

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/backend"
)

// =============================================================================
// TRAINER
// =============================================================================

// Trainer manages fine-tuning jobs as subprocess invocations.
// It generates a Python training script from a template, runs Unsloth,
// converts the output to GGUF, and registers with Ollama.
type Trainer struct {
	backend    backend.InferenceBackend
	builder    *DatasetBuilder
	workDir    string // base directory for training artifacts
	mu         sync.Mutex
	activeJob  *TrainingJob
	jobHistory []*TrainingJob
}

// NewTrainer creates a new trainer.
// workDir defaults to ~/.rigrun/training/ if empty.
func NewTrainer(b backend.InferenceBackend, builder *DatasetBuilder, workDir string) (*Trainer, error) {
	if workDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("cannot find home dir: %w", err)
		}
		workDir = filepath.Join(home, ".rigrun", "training")
	}
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return nil, fmt.Errorf("create training dir: %w", err)
	}

	return &Trainer{
		backend: b,
		builder: builder,
		workDir: workDir,
	}, nil
}

// StartJob begins a new fine-tuning job. Only one job can run at a time.
func (t *Trainer) StartJob(ctx context.Context, config TrainingConfig) (*TrainingJob, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.activeJob != nil && (t.activeJob.Status == "preparing" || t.activeJob.Status == "training" || t.activeJob.Status == "converting" || t.activeJob.Status == "registering") {
		return nil, fmt.Errorf("a training job is already running: %s", t.activeJob.ID)
	}

	jobID := fmt.Sprintf("job-%d", time.Now().Unix())
	job := &TrainingJob{
		ID:        jobID,
		Status:    "preparing",
		Config:    config,
		StartedAt: time.Now(),
	}
	t.activeJob = job

	// Run the training pipeline in a goroutine
	go t.runPipeline(ctx, job)

	return job, nil
}

// CancelJob attempts to cancel the active job.
func (t *Trainer) CancelJob() error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.activeJob == nil {
		return fmt.Errorf("no active job to cancel")
	}
	t.activeJob.Status = "failed"
	t.activeJob.Error = "cancelled by user"
	t.activeJob.CompletedAt = time.Now()
	t.jobHistory = append(t.jobHistory, t.activeJob)
	t.activeJob = nil
	return nil
}

// ActiveJob returns the currently running job, or nil.
func (t *Trainer) ActiveJob() *TrainingJob {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.activeJob
}

// JobHistory returns completed/failed jobs.
func (t *Trainer) JobHistory() []*TrainingJob {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.jobHistory
}

// runPipeline executes the full training pipeline:
// 1. Build dataset → export JSONL
// 2. Generate Python training script
// 3. Run Unsloth training
// 4. Convert to GGUF
// 5. Register with Ollama via Modelfile
// 6. Mark job as ready
func (t *Trainer) runPipeline(ctx context.Context, job *TrainingJob) {
	defer func() {
		t.mu.Lock()
		if job.Status != "failed" {
			job.Status = "ready"
		}
		job.CompletedAt = time.Now()
		t.jobHistory = append(t.jobHistory, job)
		t.activeJob = nil
		t.mu.Unlock()
	}()

	jobDir := filepath.Join(t.workDir, job.ID)
	if err := os.MkdirAll(jobDir, 0o700); err != nil {
		t.failJob(job, "create job dir: %v", err)
		return
	}

	// Step 1: Build and export dataset
	log.Printf("TRAINER | %s | step 1: building dataset (mode: %s)...", job.ID, job.Config.LossType)
	t.updateStatus(job, "preparing", 0.1)

	_, err := t.builder.Build(ctx)
	if err != nil {
		t.failJob(job, "build dataset: %v", err)
		return
	}

	entries := t.builder.Entries()
	if len(entries) == 0 {
		t.failJob(job, "no training entries available")
		return
	}
	job.DatasetSize = len(entries)

	datasetPath := filepath.Join(jobDir, "dataset.jsonl")
	f, err := os.Create(datasetPath)
	if err != nil {
		t.failJob(job, "create dataset file: %v", err)
		return
	}

	// Select export format based on loss type
	var exportFormat ExportFormat
	switch job.Config.LossType {
	case LossSimPO:
		exportFormat = FormatPreference
	case LossGRPO, LossSAPO:
		exportFormat = FormatPromptOnly
	default:
		exportFormat = FormatOpenAI
	}

	if err := Export(entries, exportFormat, f); err != nil {
		f.Close()
		t.failJob(job, "export dataset: %v", err)
		return
	}
	f.Close()
	log.Printf("TRAINER | %s | exported %d entries (%s format) to %s", job.ID, len(entries), exportFormat, datasetPath)

	// Step 2: Generate training script
	log.Printf("TRAINER | %s | step 2: generating training script...", job.ID)
	t.updateStatus(job, "preparing", 0.2)

	scriptPath := filepath.Join(jobDir, "train.py")
	outputDir := filepath.Join(jobDir, "output")
	if err := os.MkdirAll(outputDir, 0o700); err != nil {
		t.failJob(job, "create output dir: %v", err)
		return
	}

	script := GenerateTrainScript(job.Config, datasetPath, outputDir)
	if err := os.WriteFile(scriptPath, []byte(script), 0o644); err != nil {
		t.failJob(job, "write training script: %v", err)
		return
	}

	// Step 3: Run training
	log.Printf("TRAINER | %s | step 3: running Unsloth training...", job.ID)
	t.updateStatus(job, "training", 0.3)

	cmd := exec.CommandContext(ctx, "python", scriptPath)
	cmd.Dir = jobDir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		t.failJob(job, "training failed: %v", err)
		return
	}
	t.updateStatus(job, "converting", 0.7)

	// Step 4: GGUF conversion is handled by Unsloth in the script
	log.Printf("TRAINER | %s | step 4: GGUF output should be in %s", job.ID, outputDir)

	// Step 5: Register with Ollama
	log.Printf("TRAINER | %s | step 5: registering with Ollama...", job.ID)
	t.updateStatus(job, "registering", 0.85)

	ggufPath := filepath.Join(outputDir, job.Config.OutputModel+"-"+job.Config.Quantize+".gguf")
	// If the expected GGUF doesn't exist, try to find any .gguf file
	if _, err := os.Stat(ggufPath); os.IsNotExist(err) {
		matches, _ := filepath.Glob(filepath.Join(outputDir, "*.gguf"))
		if len(matches) > 0 {
			ggufPath = matches[0]
		} else {
			t.failJob(job, "no GGUF file found in %s", outputDir)
			return
		}
	}

	modelfile := GenerateModelfile(ggufPath, job.Config)
	modelfilePath := filepath.Join(jobDir, "Modelfile")
	if err := os.WriteFile(modelfilePath, []byte(modelfile), 0o644); err != nil {
		t.failJob(job, "write Modelfile: %v", err)
		return
	}

	if t.backend != nil {
		if registrar, ok := t.backend.(backend.ModelRegistrar); ok {
			if err := registrar.RegisterModel(ctx, job.Config.OutputModel, modelfile); err != nil {
				t.failJob(job, "register model: %v", err)
				return
			}
		} else {
			log.Printf("TRAINER | %s | WARNING: backend does not support model registration, skipping Ollama registration", job.ID)
		}
	}

	t.updateStatus(job, "ready", 1.0)
	log.Printf("TRAINER | %s | complete! Model registered as %s", job.ID, job.Config.OutputModel)
}

func (t *Trainer) updateStatus(job *TrainingJob, status string, progress float64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	job.Status = status
	job.Progress = progress
}

func (t *Trainer) failJob(job *TrainingJob, format string, args ...interface{}) {
	t.mu.Lock()
	defer t.mu.Unlock()
	job.Status = "failed"
	job.Error = fmt.Sprintf(format, args...)
	log.Printf("TRAINER | %s | FAILED: %s", job.ID, job.Error)
}
