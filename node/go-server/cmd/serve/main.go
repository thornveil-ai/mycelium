// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// cmd/serve starts the Mycelium / RigRun shared HTTP API server.
// This backend powers both: Mycelium mesh nodes and the RigRun desktop/mobile clients.
// Configuration var prefix RIGRUN_* is the historical/canonical name.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"path/filepath"

	"github.com/jeranaias/mycelium/internal/auth"
	"github.com/jeranaias/mycelium/internal/backend"
	"github.com/jeranaias/mycelium/internal/detect"
	"github.com/jeranaias/mycelium/internal/mesh"
	"github.com/jeranaias/mycelium/internal/nodeconfig"
	"github.com/jeranaias/mycelium/internal/security"
	"github.com/jeranaias/mycelium/internal/chat"
	"github.com/jeranaias/mycelium/internal/cloud"
	"github.com/jeranaias/mycelium/internal/files"
	"github.com/jeranaias/mycelium/internal/imagegen"
	"github.com/jeranaias/mycelium/internal/modelpool"
	"github.com/jeranaias/mycelium/internal/ollama"
	"github.com/jeranaias/mycelium/internal/router"
	"github.com/jeranaias/mycelium/internal/sandbox"
	"github.com/jeranaias/mycelium/internal/server"
	"github.com/jeranaias/mycelium/internal/feedback"
	"github.com/jeranaias/mycelium/internal/server/authapi"
	"github.com/jeranaias/mycelium/internal/server/connectors"
	"github.com/jeranaias/mycelium/internal/server/elite"
	"github.com/jeranaias/mycelium/internal/server/fileapi"
	"github.com/jeranaias/mycelium/internal/server/folders"
	"github.com/jeranaias/mycelium/internal/server/imagegenapi"
	"github.com/jeranaias/mycelium/internal/server/memoryprofile"
	"github.com/jeranaias/mycelium/internal/server/projects"
	"github.com/jeranaias/mycelium/internal/server/routingapi"
	"github.com/jeranaias/mycelium/internal/server/sandboxapi"
	"github.com/jeranaias/mycelium/internal/server/skillsapi"
	"github.com/jeranaias/mycelium/internal/storage"
	"github.com/jeranaias/mycelium/internal/training"
	"github.com/jeranaias/mycelium/internal/streaming"
)

func main() {
	port := flag.Int("port", 8787, "HTTP server port")
	noAuth := flag.Bool("no-auth", false, "Disable authentication (development only)")
	enableMesh := flag.Bool("enable-mesh", false,
		"Enable Mycelium mesh integration (loads node-config.yaml; safe no-op if absent)")
	meshConfigPath := flag.String("mesh-config", "",
		"Path to node-config.yaml for mesh integration (default: platform location)")
	flag.Parse()

	// SC-13: FIPS runtime verification
	// Check if FIPS mode is required via environment variable
	if os.Getenv("RIGRUN_FIPS_MODE") == "true" {
		if err := security.VerifyFIPSRuntime(true); err != nil {
			log.Fatalf("FIPS CRITICAL: %v", err)
		}
		log.Println("FIPS mode verified: AES-256-GCM self-test passed (SC-13)")
	}

	// Propagate build version to security package (used by backup metadata).
	security.Version = server.Version

	log.Printf("Starting RigRun API server on port %d...", *port)

	// Initialize conversation store (legacy /v1/ endpoints)
	convStore, err := storage.NewConversationStore()
	if err != nil {
		log.Printf("Warning: conversation store unavailable: %v", err)
	}

	// Initialize chat engine store + service (/api/v1/ endpoints)
	chatStore, err := chat.NewChatStore()
	if err != nil {
		log.Fatalf("Failed to initialize chat store: %v", err)
	}
	chatService := chat.NewService(chatStore)

	// Initialize template store
	templateStore, err := chat.NewFileTemplateStore()
	if err != nil {
		log.Printf("Warning: template store unavailable: %v", err)
	}

	// Initialize inference backend (Ollama by default, configurable via RIGRUN_MODEL_BACKEND)
	backendCfg := backend.ConfigFromEnv()
	b, err := backend.New(backendCfg)
	if err != nil {
		log.Fatalf("Failed to create backend: %v", err)
	}
	log.Printf("Backend initialized: %s (%s)", backendCfg.Type, backendCfg.BaseURL)

	// Auto-detect available models
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	models, err := b.ListModels(ctx)
	cancel()
	if err != nil {
		log.Printf("Warning: could not list models: %v", err)
	} else if len(models) > 0 {
		defaultModel := b.GetDefaultModel()
		found := false
		for _, m := range models {
			if m.Name == defaultModel {
				found = true
				break
			}
		}
		if !found {
			b.SetModel(models[0].Name)
			log.Printf("Default model %q not installed, using %q", defaultModel, models[0].Name)
		} else {
			log.Printf("Using default model: %s", defaultModel)
		}
		log.Printf("Available models: %d", len(models))
		for _, m := range models {
			log.Printf("  - %s (%.1f GB)", m.Name, float64(m.Size)/(1024*1024*1024))
		}
	} else {
		log.Println("Warning: no models installed")
	}

	// Initialize file store for document generation output
	dataDir := os.Getenv("RIGRUN_DATA_DIR")
	if dataDir == "" {
		homeDir, err := os.UserHomeDir()
		if err != nil {
			log.Printf("ERROR: failed to get home directory: %v; falling back to temp dir", err)
			homeDir = os.TempDir()
		}
		dataDir = filepath.Join(homeDir, ".rigrun")
	}
	fileStoragePath := filepath.Join(dataDir, "files")
	fileStore, err := files.NewFileMetadataStore(filepath.Join(dataDir, "file_metadata"))
	if err != nil {
		log.Printf("Warning: file store unavailable: %v", err)
	} else {
		if mkdirErr := os.MkdirAll(fileStoragePath, 0755); mkdirErr != nil {
			log.Fatalf("FATAL: failed to create file storage directory %s: %v", fileStoragePath, mkdirErr)
		}
		log.Printf("File store initialized at %s", fileStoragePath)
	}

	// Initialize LLM-assisted query classifier.
	// Uses the smallest available model (1B-3B) for ~100ms classification calls.
	// Falls back to keyword matching if no suitable model is found.
	//
	// Multi-model support: If RIGRUN_CLASSIFIER_URL is set, create a dedicated
	// LlamaCppClient for the classifier model (separate llama-server instance).
	// This avoids VRAM contention with the main 122B model.
	classifierModel := findClassifierModel(models)
	defaultChatModel := b.GetDefaultModel()
	var llmClassifier *router.LLMClassifier

	if classifierURL := os.Getenv("RIGRUN_CLASSIFIER_URL"); classifierURL != "" {
		// Dedicated classifier backend (separate llama-server on different port)
		classifierBackendCfg := backend.Config{
			Type:         backend.BackendLlamaCpp,
			BaseURL:      classifierURL,
			DefaultModel: "qwen3-0.6b",
			Timeout:      backendCfg.Timeout,
		}
		classifierBackend, classifierErr := backend.New(classifierBackendCfg)
		if classifierErr != nil {
			log.Printf("Warning: classifier backend failed: %v (using keyword fallback)", classifierErr)
		} else {
			// Auto-detect classifier model name from the dedicated server
			clsCtx, clsCancel := context.WithTimeout(context.Background(), 5*time.Second)
			clsModels, clsListErr := classifierBackend.ListModels(clsCtx)
			clsCancel()
			clsModelName := "qwen3-0.6b"
			if clsListErr == nil && len(clsModels) > 0 {
				clsModelName = clsModels[0].Name
			}

			classifierConfig := router.DefaultClassifierConfig()
			classifierConfig.Model = clsModelName
			llmClassifier = router.NewLLMClassifier(classifierBackend, classifierConfig)
			log.Printf("LLM classifier initialized with dedicated backend: %s (%s)", classifierURL, clsModelName)

			// Warm up the classifier in the background
			go llmClassifier.Warmup(context.Background())
		}
	} else if classifierModel != "" && classifierModel != defaultChatModel {
		// Same-server classifier (model available on main backend)
		classifierConfig := router.DefaultClassifierConfig()
		classifierConfig.Model = classifierModel
		llmClassifier = router.NewLLMClassifier(b, classifierConfig)
		log.Printf("LLM classifier initialized with model: %s", classifierModel)

		// Warm up the classifier in the background (loads model into VRAM)
		go llmClassifier.Warmup(context.Background())
	} else {
		log.Printf("LLM classifier: using keyword fallback (classifier=%s same as chat model or not found)", classifierModel)
	}

	// Warm up the default chat model in the background (loads into VRAM).
	// Uses NumPredict=1 to minimize generation — just triggers the model load.
	go func() {
		warmupModel := defaultChatModel
		log.Printf("MODEL_WARMUP | loading %s into VRAM...", warmupModel)
		warmupCtx, warmupCancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer warmupCancel()
		msgs := []ollama.Message{ollama.NewUserMessage("hi")}
		opts := &ollama.Options{NumPredict: 1, NumCtx: 128}
		_, err := b.ChatWithOptions(warmupCtx, warmupModel, msgs, opts)
		if err != nil {
			log.Printf("MODEL_WARMUP | %s failed: %v (will load on first request)", warmupModel, err)
		} else {
			log.Printf("MODEL_WARMUP | %s loaded and ready", warmupModel)
		}
	}()

	// Initialize v1 template store (Stage 11 Wave 2 — storage-backed)
	templateStoreV1, err := storage.NewTemplateStore()
	if err != nil {
		log.Printf("Warning: v1 template store unavailable: %v", err)
	} else {
		log.Printf("V1 template store initialized")
	}

	// Initialize skills store (CRUD handlers extracted to internal/server/skillsapi/,
	// but Server still needs read access for chat skill injection)
	skillsStore, err := storage.NewSkillStore()
	if err != nil {
		log.Printf("Warning: skills store unavailable: %v", err)
	} else {
		if err := skillsStore.SeedBuiltInSkills(); err != nil {
			log.Printf("Warning: failed to seed built-in skills: %v", err)
		}
		log.Printf("Skills store initialized")
	}

	// Initialize memory profile store (handlers extracted to internal/server/memoryprofile/)
	memoryProfileStore, err := storage.NewMemoryProfileStore()
	if err != nil {
		log.Printf("Warning: memory profile store unavailable: %v", err)
	} else {
		log.Printf("Memory profile store initialized")
	}

	// Initialize connector store (handlers extracted to internal/server/connectors/)
	connectorStore, err := storage.NewConnectorStore()
	if err != nil {
		log.Printf("Warning: connector store unavailable: %v", err)
	} else {
		if err := connectorStore.SeedBuiltInConnectors(); err != nil {
			log.Printf("Warning: failed to seed built-in connectors: %v", err)
		}
		log.Printf("Connector store initialized")
	}

	// Initialize project store
	projectStore, err := storage.NewProjectStore()
	if err != nil {
		log.Printf("Warning: project store unavailable: %v", err)
	} else {
		log.Printf("Project store initialized")
	}

	// Initialize project document store
	projectDocStore, err := storage.NewProjectDocumentStore(filepath.Join(dataDir, "project_docs"))
	if err != nil {
		log.Printf("Warning: project document store unavailable: %v", err)
	} else {
		log.Printf("Project document store initialized")
	}

	// Initialize research session store
	researchStore, err := storage.NewResearchSessionStore()
	if err != nil {
		log.Printf("Warning: research session store unavailable: %v", err)
	} else {
		log.Printf("Research session store initialized")
	}

	// Initialize feedback store (SQLite-backed, for Elite training pipeline)
	feedbackStore, err := feedback.NewStore("")
	if err != nil {
		log.Printf("Warning: feedback store unavailable: %v", err)
	} else {
		log.Printf("Feedback store initialized (SQLite)")
	}

	// Initialize dataset builder (requires feedback store)
	var datasetBuilder *training.DatasetBuilder
	if feedbackStore != nil {
		datasetBuilder = training.NewDatasetBuilder(feedbackStore)
		log.Printf("Dataset builder initialized")
	}

	// Initialize fine-tuning trainer (requires backend + dataset builder)
	var trainer *training.Trainer
	if datasetBuilder != nil {
		trainer, err = training.NewTrainer(b, datasetBuilder, "")
		if err != nil {
			log.Printf("Warning: trainer unavailable: %v", err)
		} else {
			log.Printf("Training pipeline initialized")
		}
	}

	// Initialize model quality evaluator (optional — needs test prompts file)
	var evaluator *training.Evaluator
	exePath, exeErr := os.Executable()
	if exeErr != nil {
		log.Printf("Warning: could not determine executable path: %v", exeErr)
		exePath = "."
	}
	promptsPath := os.Getenv("RIGRUN_TEST_PROMPTS")
	if promptsPath == "" {
		// Try relative to executable, then relative to data dir
		candidates := []string{
			filepath.Join(filepath.Dir(exePath), "tests", "model-quality", "test-prompts.json"),
			filepath.Join(filepath.Dir(exePath), "data", "test-prompts.json"),
			"/opt/rigrun/data/test-prompts.json",
		}
		for _, c := range candidates {
			if _, err := os.Stat(c); err == nil {
				promptsPath = c
				break
			}
		}
		if promptsPath == "" {
			promptsPath = candidates[0] // fallback for error message
		}
	}
	evaluator, err = training.NewEvaluator(b, promptsPath)
	if err != nil {
		log.Printf("Warning: evaluator unavailable: %v", err)
		evaluator = nil
	} else {
		log.Printf("Evaluator initialized (%d prompts)", evaluator.PromptCount())
	}

	// Initialize A/B test manager
	abManager := training.NewABManager()
	log.Printf("A/B test manager initialized")

	// Initialize sandbox manager (requires Docker — gracefully unavailable on laptop)
	sandboxMgr := sandbox.NewManager(sandbox.DefaultManagerConfig())
	var sandboxPool *sandbox.Pool
	if sandboxMgr.IsAvailable() {
		sandboxPool = sandbox.NewPool(sandboxMgr, 2)
		log.Printf("Sandbox manager initialized (Docker available)")
	} else {
		log.Printf("Sandbox manager initialized (Docker not available — host-based fallback)")
	}

	// Initialize vision backend (optional — requires separate llama-server with --mmproj)
	var visionBackend backend.FullBackend
	var visionModelName string
	if visionURL := os.Getenv("RIGRUN_VISION_URL"); visionURL != "" {
		visionModelName = os.Getenv("RIGRUN_VISION_MODEL")
		if visionModelName == "" {
			visionModelName = "qwen3-vl-4b"
		}
		visionBackendCfg := backend.Config{
			Type:         backend.BackendLlamaCpp,
			BaseURL:      visionURL,
			DefaultModel: visionModelName,
			Timeout:      backendCfg.Timeout,
		}
		visionBackend, err = backend.New(visionBackendCfg)
		if err != nil {
			log.Printf("Warning: vision backend failed: %v (vision queries will use main model)", err)
			visionBackend = nil
		} else {
			log.Printf("Vision backend initialized: %s (model: %s)", visionURL, visionModelName)
		}
	} else {
		log.Println("Vision backend: not configured (set RIGRUN_VISION_URL to enable)")
	}

	// Initialize SGLang backend (optional — MTP speculative decoding for 2-3x throughput).
	// SGLang serves the same model via OpenAI-compatible API on a separate port.
	// It cannot run simultaneously with llama-server (both need full GPU VRAM).
	var sglangBackend backend.FullBackend
	if sglangURL := os.Getenv("RIGRUN_SGLANG_URL"); sglangURL != "" {
		sglangModel := os.Getenv("RIGRUN_SGLANG_MODEL")
		if sglangModel == "" {
			sglangModel = "qwen3.5-122b"
		}
		sglangCfg := backend.Config{
			Type:         backend.BackendLlamaCpp, // SGLang is OpenAI-compatible
			BaseURL:      sglangURL,
			DefaultModel: sglangModel,
			Timeout:      backendCfg.Timeout,
		}
		sglangBackend, err = backend.New(sglangCfg)
		if err != nil {
			log.Printf("Warning: SGLang backend failed: %v (complex queries will use main backend)", err)
			sglangBackend = nil
		} else {
			log.Printf("SGLang backend initialized: %s (model: %s, MTP speculative decoding)", sglangURL, sglangModel)
		}
	} else {
		log.Println("SGLang backend: not configured (set RIGRUN_SGLANG_URL to enable)")
	}

	// Initialize image generation service (optional — requires ComfyUI or SD WebUI)
	comfyURL := os.Getenv("RIGRUN_COMFYUI_URL")
	sdwebuiURL := os.Getenv("RIGRUN_SDWEBUI_URL")
	var imagegenSvc *imagegen.Service
	if comfyURL != "" || sdwebuiURL != "" {
		imagegenCfg := imagegen.DefaultConfig()
		if comfyURL != "" {
			imagegenCfg.ComfyUIURL = comfyURL
		}
		if sdwebuiURL != "" {
			imagegenCfg.SDWebUIURL = sdwebuiURL
		}
		imagegenSvc = imagegen.NewService(imagegenCfg, nil)
		log.Printf("Image generation service initialized")
	} else {
		log.Printf("Image generation: not configured (set RIGRUN_COMFYUI_URL or RIGRUN_SDWEBUI_URL)")
	}

	// Initialize folder store (handlers extracted to internal/server/folders/)
	folderStore, err := storage.NewFolderStore()
	if err != nil {
		log.Printf("Warning: folder store unavailable: %v", err)
	} else {
		log.Printf("Folder store initialized")
	}

	// Initialize share store
	shareStore, err := storage.NewShareStore()
	if err != nil {
		log.Printf("Warning: share store unavailable: %v", err)
	} else {
		log.Printf("Share store initialized")
	}

	// Initialize session store
	sessionStorePath := filepath.Join(dataDir, "sessions.json")
	sessionStore, err := auth.NewSessionStore(sessionStorePath)
	if err != nil {
		log.Printf("Warning: session store unavailable: %v", err)
	} else {
		log.Printf("Session store initialized")
	}

	// Initialize streaming metrics
	streamMetrics := streaming.NewStreamMetrics()
	streamRegistry := streaming.NewStreamRegistry(streamMetrics)
	log.Printf("Streaming metrics initialized")

	// Initialize OpenRouter cloud client if API key is set
	// Check multiple env var names for compatibility
	apiKey := os.Getenv("OPENROUTER_API_KEY")
	if apiKey == "" {
		apiKey = os.Getenv("RIGRUN_OPENROUTER_KEY")
	}
	if apiKey == "" {
		apiKey = os.Getenv("RIGRUN_CLOUD_API_KEY")
	}
	var cloudClient *cloud.OpenRouterClient
	if apiKey != "" {
		cloudClient = cloud.NewOpenRouterClient(apiKey)
		log.Printf("OpenRouter cloud client configured (key: ...%s)", apiKey[len(apiKey)-4:])

		testCtx, testCancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, err := cloudClient.ListModels(testCtx)
		testCancel()
		if err != nil {
			log.Printf("Warning: OpenRouter connectivity test failed: %v", err)
		} else {
			log.Println("OpenRouter cloud client verified")
		}
	} else {
		log.Println("OpenRouter not configured (set OPENROUTER_API_KEY to enable cloud routing)")
	}

	// Set up login authentication (user store + JWT + refresh tokens)
	userStore := auth.NewUserStore()
	revocationSet := auth.NewRevocationSet()
	jwtSvc, err := auth.NewJWTService(auth.JWTConfig{
		Issuer:          "rigrun",
		AccessTokenTTL:  1 * time.Hour,
		RefreshTokenTTL: 7 * 24 * time.Hour,
	})
	if err != nil {
		log.Printf("Warning: JWT service unavailable: %v", err)
	}

	// Build server with all dependencies via ServerConfig
	cfg := server.ServerConfig{
		Backend:              b,
		CloudClient:          cloudClient,
		ConversationStore:    convStore,
		ChatService:          chatService,
		TemplateStore:        templateStore,
		ShareStore:           shareStore,
		TemplateStoreV1:      templateStoreV1,
		SkillsStore:          skillsStore,
		FileStore:            fileStore,
		FileStoragePath:      fileStoragePath,
		SessionStore:         sessionStore,
		JWTService:           jwtSvc,
		RevocationSet:        revocationSet,
		StreamRegistry:       streamRegistry,
		StreamMetrics:        streamMetrics,
		ProjectStore:         projectStore,
		ProjectDocStore:      projectDocStore,
		ResearchSessionStore: researchStore,
		SandboxManager:       sandboxMgr,
		SandboxPool:          sandboxPool,
		LLMClassifier:        llmClassifier,
		VisionBackend:        visionBackend,
		VisionModel:          visionModelName,
		SglangBackend:        sglangBackend,
	}
	srv := server.NewServerWithConfig(*port, cfg)

	// Optionally disable auth for development
	if *noAuth {
		srv.WithAuth(&server.AuthConfig{Enabled: false})
		log.Println("WARNING: Authentication disabled (development mode)")
	}

	// Register extracted service routes on the server mux.
	// These services own their own handlers and route registration,
	// reducing the Server struct's field count and setupRoutes() size.
	if connectorStore != nil {
		connectors.NewService(connectorStore).RegisterRoutes(srv.Mux())
	}
	if memoryProfileStore != nil {
		memoryprofile.NewService(memoryProfileStore).RegisterRoutes(srv.Mux())
	}
	if skillsStore != nil {
		skillsapi.NewService(skillsStore, nil).RegisterRoutes(srv.Mux())
	}
	if folderStore != nil {
		folders.NewService(folderStore, convStore).RegisterRoutes(srv.Mux())
	}
	if projectStore != nil {
		projects.NewService(projectStore, projectDocStore, server.Version).RegisterRoutes(srv.Mux())
	}

	// Initialize Elite model pool with GPU-aware VRAM config
	poolCfg := modelpool.DefaultConfig()
	gpuInfo, gpuErr := detect.DetectGPUCached()
	if gpuErr == nil && gpuInfo != nil && gpuInfo.VramGB > 0 {
		poolCfg.TotalVRAMMB = int64(gpuInfo.VramGB) * 1024
		poolCfg.Enabled = true // Auto-enable Elite when GPU is detected
		log.Printf("Model pool: detected %s (%d GB VRAM) — Elite mode ENABLED", gpuInfo.Name, gpuInfo.VramGB)
	} else {
		log.Printf("Model pool: GPU detection unavailable, using default VRAM config")
	}
	poolCfg.PrimaryModel = b.GetDefaultModel()
	if classifierModel != "" {
		poolCfg.ClassifierModel = classifierModel
	}
	elitePool := modelpool.New(b, poolCfg)

	// Phase 3-4 extracted services
	elite.NewService(elitePool, feedbackStore, datasetBuilder, trainer, evaluator, abManager).RegisterRoutes(srv.Mux())
	if imagegenSvc != nil {
		imagegenapi.NewService(imagegenSvc).RegisterRoutes(srv.Mux())
	}
	sandboxapi.NewService(sandboxMgr, sandboxPool).RegisterRoutes(srv.Mux())
	if fileStore != nil {
		fileapi.NewService(fileStore, fileStoragePath).RegisterRoutes(srv.Mux())
	}
	routingapi.NewService(
		routingapi.StatsProviderFunc(func() routingapi.RoutingStats {
			s := srv.Stats().GetStats()
			return routingapi.RoutingStats{
				TotalRequests:  s.TotalRequests,
				CacheHits:      s.CacheHits,
				LocalRequests:  s.LocalRequests,
				CloudRequests:  s.CloudRequests,
				TotalCostCents: s.TotalCostCents,
			}
		}),
		srv.GetParanoidMode,
		srv.SetParanoidMode,
	).RegisterRoutes(srv.Mux())
	log.Printf("Extracted services registered on server mux")

	// Register authapi service (handles login, register, refresh, MFA, etc.)
	if jwtSvc != nil {
		refreshStore := auth.NewRefreshTokenStore()

		// Wire password reset dependencies (persistable user store, reset tokens, notifier)
		persistableUserStorePath := filepath.Join(dataDir, "auth", "users.json")
		persistableUserStore, pusErr := auth.NewPersistableUserStore(persistableUserStorePath)
		if pusErr != nil {
			log.Printf("Warning: persistable user store unavailable: %v", pusErr)
		} else {
			log.Printf("Persistable user store initialized at %s", persistableUserStorePath)
		}
		resetTokenStore := auth.NewResetTokenStore()
		var notifier auth.Notifier = &auth.LogNotifier{}

		authapi.NewService(
			jwtSvc, userStore, revocationSet, refreshStore,
			nil, // apiKeyStore (optional)
			sessionStore,
			nil, // oauthService (optional)
			nil, // mfaService (optional)
			persistableUserStore,
			resetTokenStore,
			notifier,
		).RegisterRoutes(srv.Mux())
		log.Printf("Auth service registered (password reset enabled)")

		// Seed admin user from environment variables (no hardcoded defaults)
		demoUser := os.Getenv("RIGRUN_DEMO_USER")
		demoPass := os.Getenv("RIGRUN_DEMO_PASS")
		if demoUser != "" && demoPass != "" {
			if _, err := userStore.CreateUser(demoUser, demoPass, "admin"); err != nil {
				log.Printf("Warning: could not seed demo user: %v", err)
			} else {
				log.Printf("Demo user seeded: %s", demoUser)
			}
		} else {
			log.Printf("No RIGRUN_DEMO_USER/RIGRUN_DEMO_PASS set; skipping user seed")
		}
	}

	// Initialize incident manager with kill switch (IR-4, IR-6)
	incidentMgr, err := security.NewIncidentManager()
	if err != nil {
		log.Printf("Warning: incident manager unavailable: %v", err)
	} else {
		if sessionStore != nil {
			incidentMgr.WithSessionTerminator(sessionStore)
			log.Println("Incident manager initialized with session termination (IR-4)")
		} else {
			log.Println("Incident manager initialized (no session terminator)")
		}
	}

	// Initialize audit logger with HMAC chain protection (AU-9)
	auditLogger, err := security.NewAuditLogger("")
	if err != nil {
		log.Printf("Warning: audit logger unavailable: %v", err)
	} else {
		auditProtector, protErr := security.NewAuditProtector(auditLogger.Path())
		if protErr != nil {
			log.Printf("Warning: audit HMAC chain unavailable: %v", protErr)
			log.Println("Audit logging active WITHOUT tamper-evident chain")
		} else {
			auditLogger.WithProtector(auditProtector)
			log.Println("Audit HMAC chain protection enabled (AU-9)")
		}
	}

	// Optional Mycelium mesh integration. OFF by default to preserve
	// existing RigRun deployments. When enabled, loads node-config.yaml
	// (or whatever --mesh-config points at) and joins the mesh on the
	// API port. The mesh registers /mesh/* routes on the existing mux.
	meshInst, meshErr := maybeStartMesh(*enableMesh, *meshConfigPath, *port, srv.Mux())
	if meshErr != nil {
		log.Printf("mesh: integration failed: %v", meshErr)
	}
	if meshInst != nil {
		defer meshInst.Stop()
		log.Printf("mesh: integration active (peer discovery + routing on port %d)", *port)
	}

	// Start server in background goroutine
	serverErr := make(chan error, 1)
	go func() {
		if err := srv.Start(); err != nil && err != http.ErrServerClosed {
			serverErr <- err
		}
		close(serverErr)
	}()

	// Wait for shutdown signal or server error
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	// Kill switch shutdown channel (IR-4)
	var killSwitchChan <-chan struct{}
	if incidentMgr != nil {
		killSwitchChan = incidentMgr.ShutdownChan()
	} else {
		neverFires := make(chan struct{})
		killSwitchChan = neverFires
	}

	select {
	case sig := <-sigChan:
		log.Printf("Received signal %v, initiating graceful shutdown...", sig)
	case err := <-serverErr:
		if err != nil {
			log.Fatalf("Server error: %v", err)
		}
		return
	case <-killSwitchChan:
		log.Println("CRITICAL: Kill switch activated — initiating emergency shutdown (IR-4)")
	}

	// Graceful shutdown with 15-second timeout
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutdownCancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("Shutdown error: %v", err)
		os.Exit(1)
	}
	log.Println("Server shutdown complete")
}

// maybeStartMesh boots the mesh layer when enable is true and a node
// config exists at the requested path. The mesh registers its routes on
// the supplied mux so the existing RigRun listener answers /mesh/*. The
// returned *mesh.Mesh is nil when integration was skipped (disabled or
// config missing); callers should always nil-check before deferring Stop.
//
// Returns an error only when integration was explicitly requested AND
// the config exists AND boot failed. A missing config is treated as a
// skip, not an error, so production deployments without node-config.yaml
// can still receive --enable-mesh and degrade gracefully.
func maybeStartMesh(enable bool, configPath string, apiPort int, mux *http.ServeMux) (*mesh.Mesh, error) {
	if !enable {
		return nil, nil
	}
	cfg, err := nodeconfig.Load(configPath)
	if err != nil {
		if errors.Is(err, nodeconfig.ErrNotFound) {
			log.Printf("mesh: --enable-mesh set but no node-config at %s; run 'mycelium-node init' first (skipping mesh)",
				resolveMeshConfigPath(configPath))
			return nil, nil
		}
		return nil, err
	}
	if validErr := cfg.Validate(); validErr != nil {
		return nil, validErr
	}

	mc := mesh.DefaultConfig(cfg.NodeID)
	// Use the API port so mesh announcements + /mesh/* routes share the
	// same listener. Standalone mycelium-node uses 8092 by default; here
	// we co-locate on the API port.
	mc.ListenPort = apiPort
	mc.Model = cfg.Model.Model
	mc.Quantization = cfg.Model.Quantization
	mc.ContextWindow = cfg.Model.ContextWindow
	mc.Classification = cfg.Safety.Classification
	if cfg.Backend.TimeoutSeconds > 0 {
		mc.ForwardTimeoutSec = cfg.Backend.TimeoutSeconds
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	m, err := mesh.New(context.Background(), mc, logger)
	if err != nil {
		return nil, err
	}
	m.RegisterRoutes(mux)
	return m, nil
}

// resolveMeshConfigPath returns the actual path the loader will use for
// the mesh config, used in error messages.
func resolveMeshConfigPath(p string) string {
	if p != "" {
		return p
	}
	return nodeconfig.DefaultPath()
}

// findClassifierModel picks the best available model for query classification.
// Prefers the smallest model (1B-3B) to minimize latency. Returns "" if none found.
func findClassifierModel(models []ollama.ModelInfo) string {
	if len(models) == 0 {
		return ""
	}

	// First pass: look for known small classifier-friendly models
	preferredPrefixes := []string{
		"qwen3.5:0.8b", "qwen3.5:9b",
		"qwen3:0.6b", "qwen3:1.7b", "qwen3:4b",
		"phi-3:mini", "gemma:2b", "gemma2:2b",
	}
	for _, prefix := range preferredPrefixes {
		for _, m := range models {
			if m.Name == prefix || strings.HasPrefix(m.Name, prefix) {
				return m.Name
			}
		}
	}

	// Second pass: find the smallest model by file size (likely 1B-3B)
	var smallest ollama.ModelInfo
	for _, m := range models {
		if smallest.Name == "" || m.Size < smallest.Size {
			smallest = m
		}
	}

	// Only use if it's reasonably small (< 5GB = ~3B parameter model)
	const maxClassifierSize = 5 * 1024 * 1024 * 1024 // 5GB
	if smallest.Size > 0 && smallest.Size < maxClassifierSize {
		return smallest.Name
	}

	// Fallback: use the smallest model anyway — better than no classifier.
	// The LLM classifier has a 300ms timeout, so even a large model will
	// fall back to keywords if it can't respond fast enough.
	if smallest.Name != "" {
		return smallest.Name
	}

	return ""
}
