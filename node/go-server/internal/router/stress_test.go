// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary
//go:build stress

package router_test

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/jeranaias/mycelium/internal/router"
	"github.com/jeranaias/mycelium/internal/security"
)

// TestStress_1000SequentialQueries routes 1000 queries through the router
// and verifies that heap allocation growth stays within 2x of the baseline.
func TestStress_1000SequentialQueries(t *testing.T) {
	// Force GC and capture baseline memory
	runtime.GC()
	var memBefore runtime.MemStats
	runtime.ReadMemStats(&memBefore)

	classification := security.ClassificationUnclassified

	for i := 0; i < 1000; i++ {
		query := fmt.Sprintf("What is the drilling parameter for well %d at depth %d feet?", i, i*100)
		_ = router.RouteQuery(query, classification, false, nil)
	}

	// Force GC and capture final memory
	runtime.GC()
	var memAfter runtime.MemStats
	runtime.ReadMemStats(&memAfter)

	heapBefore := memBefore.HeapAlloc
	heapAfter := memAfter.HeapAlloc

	t.Logf("HeapAlloc before: %d bytes, after: %d bytes", heapBefore, heapAfter)

	// Allow a minimum baseline of 1MB to avoid false failures when heapBefore is small
	baseline := heapBefore
	if baseline < 1024*1024 {
		baseline = 1024 * 1024
	}

	if heapAfter > baseline*2 {
		t.Errorf("HeapAlloc grew more than 2x: before=%d after=%d (baseline=%d)",
			heapBefore, heapAfter, baseline)
	}
}

// TestStress_ConfigHotReload simulates modifying routing options 100 times
// while queries are in-flight. Since the router is stateless (takes options per
// call), this verifies that concurrent RouteQueryDetailed calls with varying
// options do not race or panic.
func TestStress_ConfigHotReload(t *testing.T) {
	classification := security.ClassificationUnclassified
	queries := []string{
		"simple lookup",
		"compare the performance of two drilling techniques across multiple wells with statistical analysis",
		"what is mud weight?",
		"analyze the trend of ROP versus depth for the last 50 wells drilled in the Permian Basin",
	}

	errCh := make(chan error, 100)

	for i := 0; i < 100; i++ {
		go func(idx int) {
			defer func() {
				if r := recover(); r != nil {
					errCh <- fmt.Errorf("panic during routing iteration %d: %v", idx, r)
					return
				}
				errCh <- nil
			}()

			query := queries[idx%len(queries)]
			// Alternate between different option configurations
			switch idx % 4 {
			case 0:
				_ = router.RouteQuery(query, classification, false, nil)
			case 1:
				_ = router.RouteQuery(query, classification, true, nil)
			case 2:
				_ = router.RouteQueryDetailed(query, classification, nil)
			case 3:
				_ = router.RouteQueryAuto(query, classification, false, false, 0)
			}
		}(i)
	}

	for i := 0; i < 100; i++ {
		if err := <-errCh; err != nil {
			t.Error(err)
		}
	}
}
