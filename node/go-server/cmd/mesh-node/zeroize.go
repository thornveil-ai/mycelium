// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package main

import (
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/jeranaias/mycelium/internal/mesh"
	"github.com/jeranaias/mycelium/internal/nodeconfig"
)

// runZeroize executes the `mycelium-node zeroize` subcommand. The
// gesture is intentionally simple: one command, one outcome. Operators
// hit it when capture is imminent. Idempotent. Fast. No prompts unless
// --confirm is required (and we OMIT confirmation in tactical mode by
// default because typing "yes" while being captured is bad UX).
//
// Usage:
//
//	mycelium-node zeroize                  # remove standard config dir contents
//	mycelium-node zeroize --config /path   # specify config dir
//	mycelium-node zeroize --json           # structured JSON output
//	mycelium-node zeroize --paths a,b,c    # explicit additional paths
//	mycelium-node zeroize --skip-overwrite # skip random-byte overwrite (SSD)
func runZeroize(args []string) error {
	fs := flag.NewFlagSet("zeroize", flag.ContinueOnError)
	configPath := fs.String("config", "", "Path to node-config.yaml (used to derive config dir)")
	extraPaths := fs.String("paths", "",
		"Additional comma-separated paths to wipe in addition to the standard set")
	skipOverwrite := fs.Bool("skip-overwrite", false,
		"Skip the random-byte overwrite pass (faster on SSD; less paranoid on spinning media)")
	emitJSON := fs.Bool("json", false, "Print the zeroize result as JSON")
	confirm := fs.Bool("confirm", false,
		"Require typed 'YES' confirmation before proceeding (default: no confirmation, capture-friendly)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	// Resolve the config directory from the supplied --config flag or
	// the platform default.
	cfgPath := *configPath
	if cfgPath == "" {
		cfgPath = nodeconfig.DefaultPath()
	}
	configDir := filepath.Dir(cfgPath)

	paths := mesh.CommonZeroizePaths(configDir)
	if *extraPaths != "" {
		// Split on commas; trim whitespace; skip empties.
		extra := splitTrim(*extraPaths)
		paths = append(paths, extra...)
	}

	if *confirm {
		fmt.Fprintln(os.Stderr, "ZEROIZE: about to wipe these paths:")
		for _, p := range paths {
			fmt.Fprintln(os.Stderr, "  ", p)
		}
		fmt.Fprint(os.Stderr, "Type YES to proceed: ")
		var resp string
		_, _ = fmt.Fscanln(os.Stdin, &resp)
		if resp != "YES" {
			return fmt.Errorf("aborted (response %q != YES)", resp)
		}
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	res := mesh.Zeroize(mesh.ZeroizeOptions{
		Paths:         paths,
		Logger:        logger.With("subsystem", "zeroize"),
		SkipOverwrite: *skipOverwrite,
	})

	if *emitJSON {
		printZeroizeJSON(res)
		return nil
	}
	printZeroizeHuman(res)
	return nil
}

// splitTrim splits a comma-separated string and trims whitespace.
func splitTrim(s string) []string {
	out := []string{}
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == ',' {
			seg := s[start:i]
			// trim leading/trailing whitespace manually to avoid pulling in strings package
			j := 0
			for j < len(seg) && (seg[j] == ' ' || seg[j] == '\t') {
				j++
			}
			k := len(seg)
			for k > j && (seg[k-1] == ' ' || seg[k-1] == '\t') {
				k--
			}
			if k > j {
				out = append(out, seg[j:k])
			}
			start = i + 1
		}
	}
	return out
}

func printZeroizeHuman(res *mesh.ZeroizeResult) {
	fmt.Println("Mycelium zeroize complete.")
	fmt.Printf("  Removed:    %d files\n", len(res.Removed))
	fmt.Printf("  Overwrote:  %d files\n", len(res.Overwrote))
	fmt.Printf("  Missing:    %d files (already absent)\n", len(res.Missing))
	fmt.Printf("  Failed:     %d files\n", len(res.Failed))
	if len(res.Failed) > 0 {
		for path, err := range res.Failed {
			fmt.Printf("    %s -> %v\n", path, err)
		}
	}
	if len(res.Removed) == 0 && len(res.Failed) == 0 {
		fmt.Println("\nNo files matched the zeroize set; either already wiped or wrong --config path.")
	}
}

func printZeroizeJSON(res *mesh.ZeroizeResult) {
	// Hand-roll JSON to keep zeroize free of any non-stdlib deps.
	fmt.Print("{")
	fmt.Printf(`"removed":%d,"overwrote":%d,"missing":%d,"failed":%d`,
		len(res.Removed), len(res.Overwrote), len(res.Missing), len(res.Failed))
	fmt.Print("}\n")
}
