// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package mesh: dead-man switch.
//
// tactical SOF operators in deep-cover or contested-area assignments may be
// unable to interact with the device for extended periods. If they're
// captured or knocked unconscious, the device should not remain a live
// team-mesh member indefinitely. The dead-man switch enforces this:
// after N hours without operator activity, the node either stops
// itself or auto-fires zeroize.
//
// This is OPT-IN. Default OFF (because dev/lab sessions would trip it
// constantly). Operators enable it in the tactical install bundle for
// missions where capture is a credible risk.
//
// "Operator activity" is broadly defined: any inbound chat completion,
// any inbound mesh peer add, any outbound forward, any dashboard hit
// counts as a sign of life. The Touch() method is called from each of
// those code paths.
//
// Threat model addressed:
//   - Operator captured / unconscious -> mesh stays compromised
//     forever. Dead-man fires after timeout, removes the device from
//     the team's effective trust boundary.
//   - Device powered on but unattended in a non-secure area ->
//     ambient adversary collection over time. Same fix.
//
// NOT addressed:
//   - Live RAM dump on a powered-on device (TPM-backed keys, v1.1).
//   - Adversary actively touching the device to keep dead-man alive.
//     Mitigation in v1.1: cryptographic per-touch attestation so an
//     attacker without the operator's authentication factor cannot
//     spoof activity.
package mesh

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"
)

// DeadManAction describes what happens on dead-man expiry.
type DeadManAction string

const (
	// DeadManZeroize fires the full zeroize sequence (in-memory wipe
	// + on-disk wipe via the supplied callback). Default for tactical.
	DeadManZeroize DeadManAction = "zeroize"

	// DeadManStop just stops the mesh services without wiping disk.
	// Operator can restart later; data preserved. Less paranoid mode.
	DeadManStop DeadManAction = "stop"
)

// DeadManConfig configures the watcher.
type DeadManConfig struct {
	// Timeout is the inactivity window before the action fires.
	// 0 disables the dead-man switch entirely.
	Timeout time.Duration

	// Action selects what happens on expiry. Default DeadManZeroize.
	Action DeadManAction

	// CheckInterval is how often the background watcher polls. Default
	// 1 minute. Smaller = faster fire but more wake-ups.
	CheckInterval time.Duration

	// OnFire is called when the timeout expires. Used to invoke the
	// host's zeroize / stop. Required when Timeout > 0.
	OnFire func(action DeadManAction)
}

// DeadMan tracks operator activity + fires the configured action when
// the inactivity window elapses.
type DeadMan struct {
	cfg          DeadManConfig
	lastActivity atomic.Int64 // unix nanoseconds; 0 = never
	logger       *slog.Logger
	cancel       context.CancelFunc
	fired        atomic.Bool
}

// NewDeadMan constructs the watcher. Returns nil when cfg.Timeout <= 0
// (disabled). The caller wires Touch() into all activity sources +
// calls Stop on shutdown.
func NewDeadMan(cfg DeadManConfig, logger *slog.Logger) *DeadMan {
	if cfg.Timeout <= 0 {
		return nil
	}
	if cfg.Action == "" {
		cfg.Action = DeadManZeroize
	}
	if cfg.CheckInterval <= 0 {
		cfg.CheckInterval = time.Minute
	}
	if logger == nil {
		logger = slog.Default()
	}
	d := &DeadMan{
		cfg:    cfg,
		logger: logger.With("subsystem", "deadman"),
	}
	d.lastActivity.Store(time.Now().UnixNano())
	return d
}

// Start begins the background watcher. Safe to call multiple times;
// only the first call starts a goroutine.
func (d *DeadMan) Start(ctx context.Context) {
	if d == nil || d.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	d.cancel = cancel
	d.logger.Info("dead-man switch armed",
		"timeout", d.cfg.Timeout,
		"action", string(d.cfg.Action),
		"check_interval", d.cfg.CheckInterval)
	go d.loop(ctx)
}

// Stop shuts down the watcher. Safe to call multiple times.
func (d *DeadMan) Stop() {
	if d == nil || d.cancel == nil {
		return
	}
	d.cancel()
	d.cancel = nil
}

// Touch records operator activity. Called from chat completion,
// peer add, forward, dashboard hit. Cheap (single atomic store);
// safe in the inference hot path.
func (d *DeadMan) Touch() {
	if d == nil {
		return
	}
	d.lastActivity.Store(time.Now().UnixNano())
}

// LastActivity returns the most recent activity timestamp. Used by
// metrics and the dashboard popup.
func (d *DeadMan) LastActivity() time.Time {
	if d == nil {
		return time.Time{}
	}
	ns := d.lastActivity.Load()
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

// Fired reports whether the dead-man action has already been invoked.
// Once fired, the watcher does not re-fire (zeroize is one-shot).
func (d *DeadMan) Fired() bool {
	if d == nil {
		return false
	}
	return d.fired.Load()
}

// loop is the background watcher. Runs at d.cfg.CheckInterval.
func (d *DeadMan) loop(ctx context.Context) {
	tick := time.NewTicker(d.cfg.CheckInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			d.logger.Info("dead-man watcher stopped")
			return
		case <-tick.C:
			if d.fired.Load() {
				return
			}
			last := d.LastActivity()
			if last.IsZero() {
				continue
			}
			elapsed := time.Since(last)
			if elapsed >= d.cfg.Timeout {
				d.logger.Warn("dead-man timeout reached -- firing action",
					"elapsed", elapsed,
					"action", string(d.cfg.Action))
				d.fired.Store(true)
				if d.cfg.OnFire != nil {
					// Call OnFire in this goroutine so the action
					// completes before the watcher returns. Critical
					// for zeroize: if the process is about to be
					// killed, we want the wipe to land first.
					d.cfg.OnFire(d.cfg.Action)
				}
				return
			}
		}
	}
}
