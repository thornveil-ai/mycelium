// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package backend

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScanGGUFModels(t *testing.T) {
	t.Parallel()

	t.Run("empty dir", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		c := NewLlamaCppClient(LlamaCppConfig{ModelsDir: dir})

		models, err := c.ScanGGUFModels()
		require.NoError(t, err)
		assert.Empty(t, models)
	})

	t.Run("with gguf files", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		// Create fake GGUF files
		for _, name := range []string{"llama3-8b-q4.gguf", "codellama-7b.gguf"} {
			require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("fake"), 0644))
		}

		c := NewLlamaCppClient(LlamaCppConfig{ModelsDir: dir})
		models, err := c.ScanGGUFModels()
		require.NoError(t, err)
		require.Len(t, models, 2)

		names := map[string]bool{}
		for _, m := range models {
			names[m.Name] = true
		}
		assert.True(t, names["llama3-8b-q4"])
		assert.True(t, names["codellama-7b"])
	})

	t.Run("ignores non-gguf", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "model.bin"), []byte("x"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "readme.txt"), []byte("x"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "model.gguf"), []byte("x"), 0644))

		c := NewLlamaCppClient(LlamaCppConfig{ModelsDir: dir})
		models, err := c.ScanGGUFModels()
		require.NoError(t, err)
		require.Len(t, models, 1)
		assert.Equal(t, "model", models[0].Name)
	})

	t.Run("ignores directories", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(dir, "subdir.gguf"), 0755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "real.gguf"), []byte("x"), 0644))

		c := NewLlamaCppClient(LlamaCppConfig{ModelsDir: dir})
		models, err := c.ScanGGUFModels()
		require.NoError(t, err)
		require.Len(t, models, 1)
		assert.Equal(t, "real", models[0].Name)
	})
}

func TestScanGGUFModels_NoDir(t *testing.T) {
	t.Parallel()

	c := NewLlamaCppClient(LlamaCppConfig{ModelsDir: ""})
	models, err := c.ScanGGUFModels()
	assert.NoError(t, err)
	assert.Nil(t, models)
}

func TestScanGGUFModels_NonexistentDir(t *testing.T) {
	t.Parallel()

	c := NewLlamaCppClient(LlamaCppConfig{ModelsDir: filepath.Join(t.TempDir(), "nonexistent")})
	models, err := c.ScanGGUFModels()
	assert.NoError(t, err)
	assert.Nil(t, models)
}

func TestListModelsWithScan(t *testing.T) {
	t.Parallel()

	// Create a temp dir with GGUF files
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "local-model.gguf"), []byte("x"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "server-model.gguf"), []byte("x"), 0644))

	// Create a server that returns one model
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := openAIModelList{
			Data: []openAIModel{
				{ID: "server-model", Created: 1700000000},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	c := NewLlamaCppClient(LlamaCppConfig{
		BaseURL:   srv.URL,
		ModelsDir: dir,
	})

	models, err := c.ListModelsWithScan(context.Background())
	require.NoError(t, err)

	// Should have server-model (from server) + local-model (from scan, deduped)
	names := map[string]bool{}
	for _, m := range models {
		names[m.Name] = true
	}
	assert.True(t, names["server-model"], "expected server-model")
	assert.True(t, names["local-model"], "expected local-model")
	// server-model should not be duplicated
	assert.Len(t, models, 2)
}

func TestListModelsWithScan_ServerFails(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "offline-model.gguf"), []byte("x"), 0644))

	// Server that always 500s
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := NewLlamaCppClient(LlamaCppConfig{
		BaseURL:    srv.URL,
		ModelsDir:  dir,
		MaxRetries: 1,
	})

	models, err := c.ListModelsWithScan(context.Background())
	require.NoError(t, err)
	require.Len(t, models, 1)
	assert.Equal(t, "offline-model", models[0].Name)
}

func TestGetModelFromGGUF(t *testing.T) {
	t.Parallel()

	t.Run("found", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "mymodel.gguf"), []byte("data"), 0644))

		c := NewLlamaCppClient(LlamaCppConfig{ModelsDir: dir})
		resp, err := c.GetModelFromGGUF("mymodel")
		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, "gguf", resp.Details.Format)
	})

	t.Run("not found", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		c := NewLlamaCppClient(LlamaCppConfig{ModelsDir: dir})
		_, err := c.GetModelFromGGUF("nonexistent")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})

	t.Run("no models dir configured", func(t *testing.T) {
		t.Parallel()
		c := NewLlamaCppClient(LlamaCppConfig{ModelsDir: ""})
		_, err := c.GetModelFromGGUF("anything")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not configured")
	})
}

func TestModelExistsOnDisk(t *testing.T) {
	t.Parallel()

	t.Run("found", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "present.gguf"), []byte("x"), 0644))

		c := NewLlamaCppClient(LlamaCppConfig{ModelsDir: dir})
		assert.True(t, c.ModelExistsOnDisk("present"))
	})

	t.Run("not found", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		c := NewLlamaCppClient(LlamaCppConfig{ModelsDir: dir})
		assert.False(t, c.ModelExistsOnDisk("missing"))
	})

	t.Run("no models dir", func(t *testing.T) {
		t.Parallel()
		c := NewLlamaCppClient(LlamaCppConfig{ModelsDir: ""})
		assert.False(t, c.ModelExistsOnDisk("anything"))
	})
}
