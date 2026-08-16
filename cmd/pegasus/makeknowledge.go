package main

import (
	"context"
	"flag"
	"fmt"
	"path/filepath"

	"pegasus/internal/knowledge"
	plog "pegasus/internal/log"
)

// makeKnowledge implements `pegasus make_knowledge -dir <docs> -out <kb>`: it
// ingests an existing document directory into a hierarchical knowledge base
// (same index/page structure as agent memory) that the agent can query via
// `-kb` or the config file's `knowledge_bases`.
func makeKnowledge(args []string) error {
	fs := flag.NewFlagSet("make_knowledge", flag.ContinueOnError)
	dir := fs.String("dir", "", "directory of documents to index (required)")
	out := fs.String("out", "", "output knowledge-base directory (default <dir>/.pegasus-kb)")
	verbose := fs.Bool("v", false, "verbose logging")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" {
		fs.Usage()
		return fmt.Errorf("-dir is required")
	}
	outDir := *out
	if outDir == "" {
		outDir = filepath.Join(*dir, ".pegasus-kb")
	}

	logger := plog.New(*verbose)
	stats, err := knowledge.BuildKB(context.Background(), *dir, outDir, logger)
	if err != nil {
		return err
	}
	fmt.Printf("knowledge base built at %s (incremental by md5)\n", outDir)
	fmt.Printf("  added=%d updated=%d unchanged=%d removed=%d — %d chunk(s) written this run\n",
		stats.Added, stats.Updated, stats.Unchanged, stats.Removed, stats.Chunks)
	fmt.Printf("use it with:  pegasus -kb %s -p \"...\"   (or add to knowledge_bases in the config file)\n", outDir)
	return nil
}
