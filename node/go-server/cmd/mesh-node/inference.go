// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jeranaias/mycelium/internal/mesh"
	"github.com/jeranaias/mycelium/internal/nodeconfig"
)

// chatCompletionsHandler returns the POST /v1/chat/completions handler.
// Thin shim over mesh.NewChatHandler that pulls fields from nodeconfig.
// The load-bearing logic lives in internal/mesh/chathandler.go so it can
// be exercised directly by mesh-package integration tests.
func chatCompletionsHandler(cfg nodeconfig.NodeConfig, m *mesh.Mesh, logger *slog.Logger) http.HandlerFunc {
	return mesh.NewChatHandler(mesh.ChatHandlerOptions{
		BackendURL:     cfg.Backend.URL,
		BackendAPIKey:  cfg.Backend.APIKey,
		Classification: cfg.Safety.Classification,
		Mesh:           m,
		Logger:         logger,
	})
}

// loadBootstrapPeers POSTs each cfg.Mesh.Bootstrap entry to the local
// /mesh/peers endpoint. Idempotent: re-adding an existing peer is a
// no-op. Runs in a goroutine after the HTTP server is listening.
func loadBootstrapPeers(cfg nodeconfig.NodeConfig, logger *slog.Logger) {
	if len(cfg.Mesh.Bootstrap) == 0 {
		return
	}
	// Wait briefly for the local listener to be ready.
	time.Sleep(2 * time.Second)
	localBase := fmt.Sprintf("http://127.0.0.1:%d", cfg.Mesh.ListenPort)
	client := &http.Client{Timeout: 5 * time.Second}
	for _, addr := range cfg.Mesh.Bootstrap {
		body, _ := json.Marshal(map[string]string{"address": addr})
		resp, err := client.Post(localBase+"/mesh/peers", "application/json", bytes.NewReader(body))
		if err != nil {
			logger.Warn("bootstrap peer add failed", "addr", addr, "err", err)
			continue
		}
		_ = resp.Body.Close()
		logger.Info("bootstrap peer added", "addr", addr)
	}
}
