// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package backend

import (
	"context"
	"fmt"
	"net"
	"testing"

	"github.com/jeranaias/mycelium/internal/ollama"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newTestOllamaAdapter creates an OllamaAdapter pointing at an unreachable address.
func newTestOllamaAdapter(t *testing.T, baseURL string) *OllamaAdapter {
	t.Helper()
	client := ollama.NewClientWithConfig(&ollama.ClientConfig{
		BaseURL:      baseURL,
		DefaultModel: "test-model",
	})
	return WrapOllamaClient(client)
}

func TestOllamaAdapter_Type(t *testing.T) {
	t.Parallel()

	adapter := newTestOllamaAdapter(t, "http://127.0.0.1:11434")
	assert.Equal(t, BackendOllama, adapter.Type())
}

func TestOllamaAdapter_WrapAndInner(t *testing.T) {
	t.Parallel()

	client := ollama.NewClientWithConfig(&ollama.ClientConfig{
		BaseURL:      "http://127.0.0.1:11434",
		DefaultModel: "test-model",
	})
	adapter := WrapOllamaClient(client)

	assert.Same(t, client, adapter.Inner())
}

func TestOllamaAdapter_GetSetDefaultModel(t *testing.T) {
	t.Parallel()

	adapter := newTestOllamaAdapter(t, "http://127.0.0.1:11434")

	// Initial model from config
	assert.Equal(t, "test-model", adapter.GetDefaultModel())

	// Set a new model
	adapter.SetModel("new-model")
	assert.Equal(t, "new-model", adapter.GetDefaultModel())
}

func TestOllamaAdapter_HealthCheck_Unreachable(t *testing.T) {
	t.Parallel()

	// Pick a random free port that nothing is listening on
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()

	adapter := newTestOllamaAdapter(t, "http://127.0.0.1:"+itoa(port))
	err = adapter.HealthCheck(context.Background())
	assert.Error(t, err)
}

func TestOllamaAdapter_ModelExists_Unreachable(t *testing.T) {
	t.Parallel()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()

	adapter := newTestOllamaAdapter(t, "http://127.0.0.1:"+itoa(port))
	exists := adapter.ModelExists(context.Background(), "nonexistent")
	assert.False(t, exists)
}

func TestOllamaAdapter_InterfaceSatisfaction(t *testing.T) {
	t.Parallel()

	adapter := newTestOllamaAdapter(t, "http://127.0.0.1:11434")

	// FullBackend is checked at compile time; verify optional interfaces via type assertion.
	var fb FullBackend = adapter
	assert.NotNil(t, fb)

	_, ok := fb.(ModelRegistrar)
	assert.True(t, ok, "OllamaAdapter should implement ModelRegistrar")

	_, ok = fb.(ModelPuller)
	assert.True(t, ok, "OllamaAdapter should implement ModelPuller")

	_, ok = fb.(ProcessManager)
	assert.True(t, ok, "OllamaAdapter should implement ProcessManager")
}

// itoa is a small helper to avoid importing strconv in the test file.
func itoa(n int) string {
	return fmt.Sprintf("%d", n)
}
