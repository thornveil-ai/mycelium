// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package pricing provides a centralized pricing table for AI model cost tracking.
//
// Supports per-model input/output token costs with hardcoded defaults for known
// models and the ability to load custom pricing from configuration.
//
// # Key Types
//
//   - PricingTable: Registry of model pricing with thread-safe access
//   - ModelPricing: Per-model input/output cost rates
//   - PricingConfig: Custom pricing loaded from configuration files
//
// # Usage
//
// Get model cost:
//
//	table := pricing.DefaultPricingTable()
//	cost := table.GetModelCost("claude-3-5-sonnet-20241022", 1000, 500)
//	fmt.Println(pricing.FormatCost(cost))
//
// Use global singleton:
//
//	cost := pricing.GlobalTable().GetModelCost("haiku", 1000, 500)
package pricing
