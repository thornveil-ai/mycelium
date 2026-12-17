// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package modelpool

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"
)

// Mode represents the current operational mode.
type Mode string

const (
	// ModeChat is the default mode where serving models are loaded.
	ModeChat Mode = "chat"
	// ModeTrain unloads serving models to free VRAM for fine-tuning.
	ModeTrain Mode = "train"
)

// Orchestrator coordinates mode transitions between chat (serving) and train
// (fine-tuning). It ensures all models are unloaded before training starts,
// preventing VRAM contention on a single-GPU system.
type Orchestrator struct {
	pool    *Pool
	mu      sync.Mutex
	mode    Mode
	lastErr error
}

// NewOrchestrator creates an Orchestrator wrapping the given pool.
func NewOrchestrator(pool *Pool) *Orchestrator {
	return &Orchestrator{
		pool: pool,
		mode: ModeChat,
	}
}

// CurrentMode returns the active mode.
func (o *Orchestrator) CurrentMode() Mode {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.mode
}

// SwitchMode transitions to the requested mode. Switching to ModeTrain
// unloads all running models. Switching to ModeChat is a no-op (models
// will be loaded on demand by the pool).
func (o *Orchestrator) SwitchMode(ctx context.Context, target Mode) error {
	o.mu.Lock()
	defer o.mu.Unlock()

	if o.mode == target {
		return nil
	}

	switch target {
	case ModeTrain:
		log.Printf("ORCHESTRATOR | switching to train mode — unloading all models")
		if err := o.unloadAll(ctx); err != nil {
			o.lastErr = err
			return fmt.Errorf("switch to train mode: %w", err)
		}
		o.mode = ModeTrain
		o.lastErr = nil
		log.Printf("ORCHESTRATOR | train mode active")

	case ModeChat:
		log.Printf("ORCHESTRATOR | switching to chat mode")
		o.mode = ModeChat
		o.lastErr = nil
		log.Printf("ORCHESTRATOR | chat mode active — models will load on demand")

	default:
		return fmt.Errorf("unknown mode: %q", target)
	}

	return nil
}

// LastError returns the last error from a mode switch, if any.
func (o *Orchestrator) LastError() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.lastErr
}

// unloadAll evicts all running models via the pool's backend.
func (o *Orchestrator) unloadAll(ctx context.Context) error {
	if o.pool == nil || !o.pool.IsEnabled() {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	running, err := o.pool.backend.ListRunningModels(ctx)
	if err != nil {
		return fmt.Errorf("list running models: %w", err)
	}

	for _, m := range running {
		log.Printf("ORCHESTRATOR | unloading %s", m.Name)
		if err := o.pool.backend.UnloadModel(ctx, m.Name); err != nil {
			log.Printf("ORCHESTRATOR | WARNING: failed to unload %s: %v", m.Name, err)
			// Continue trying to unload others
		}
	}

	// Verify all unloaded
	remaining, err := o.pool.backend.ListRunningModels(ctx)
	if err != nil {
		return fmt.Errorf("verify unload: %w", err)
	}
	if len(remaining) > 0 {
		names := make([]string, len(remaining))
		for i, m := range remaining {
			names[i] = m.Name
		}
		return fmt.Errorf("models still loaded after unload: %v", names)
	}

	return nil
}
