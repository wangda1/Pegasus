// Command pegasus is a governable code agent CLI. It routes each task to a
// runtime policy, drives a Fast-Path or Plan-Act loop under a layered
// permission engine, and records a full trajectory to disk.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"pegasus/internal/agent"
	"pegasus/internal/config"
	"pegasus/internal/knowledge"
	plog "pegasus/internal/log"
	"pegasus/internal/llm"
	"pegasus/internal/permission"
	"pegasus/internal/plan"
	"pegasus/internal/router"
	"pegasus/internal/sandbox"
	"pegasus/internal/tool"
	"pegasus/internal/trajectory"
)

func main() {
	var (
		workspace = flag.String("workspace", ".", "workspace directory the agent is confined to")
		prompt    = flag.String("p", "", "run a single task non-interactively and exit")
		autoYes   = flag.Bool("yes", false, "auto-approve all high-risk actions")
		modelName = flag.String("model", "", "override model name (default from env/config)")
		maxIter   = flag.Int("max-iter", 0, "override max ReAct iterations")
		traceDir  = flag.String("trace-dir", "", "override trajectory output directory")
		verbose   = flag.Bool("v", false, "verbose (debug) logging")
		hideThink = flag.Bool("hide-reasoning", false, "do not stream the model's reasoning/thinking tokens")
		cfgPath   = flag.String("config", "", "path to a JSON config file (default <workspace>/pegasus.json)")
		kbCSV     = flag.String("kb", "", "comma-separated knowledge-base directories (built by make_knowledge)")
		topN      = flag.Int("topn", 0, "override number of memory/KB clues retrieved for Plan-Act")
		temp      = flag.Float64("temp", 0, "override sampling temperature (>0)")
	)

	// Subcommand: `pegasus make_knowledge -dir <docs> -out <kb>`.
	if len(os.Args) > 1 && os.Args[1] == "make_knowledge" {
		if err := makeKnowledge(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}

	flag.Parse()

	showReasoning = !*hideThink
	opts := runOptions{
		workspace: *workspace, prompt: *prompt, modelName: *modelName, traceDir: *traceDir,
		maxIter: *maxIter, autoYes: *autoYes, verbose: *verbose,
		configPath: *cfgPath, kbCSV: *kbCSV, topN: *topN, temperature: *temp,
	}
	if err := run(opts); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// runOptions bundles the parsed CLI flags for the agent run.
type runOptions struct {
	workspace, prompt, modelName, traceDir string
	maxIter                                int
	autoYes, verbose                       bool
	configPath, kbCSV                      string
	topN                                   int
	temperature                            float64
}

func run(o runOptions) error {
	logger := plog.New(o.verbose)

	// Resolve the auth fallback relative to the current directory.
	authFile := "deeepseek.auth"
	cfg, err := config.Load(o.workspace, authFile, o.configPath)
	if err != nil {
		return err
	}
	if o.modelName != "" {
		cfg.Model = o.modelName
	}
	if o.traceDir != "" {
		cfg.TraceDir = o.traceDir
	}
	if o.maxIter > 0 {
		cfg.MaxIter = o.maxIter
	}
	if o.topN > 0 {
		cfg.TopN = o.topN
	}
	if o.temperature > 0 {
		cfg.Temperature = o.temperature
	}
	for _, kb := range strings.Split(o.kbCSV, ",") {
		if kb = strings.TrimSpace(kb); kb != "" {
			cfg.KnowledgeBases = append(cfg.KnowledgeBases, kb)
		}
	}
	cfg.AutoYes = o.autoYes
	cfg.Verbose = o.verbose
	if cfg.APIKey == "" {
		return fmt.Errorf("no API key: set DEEPSEEK_API_KEY or add api-key to %s", authFile)
	}
	if err := os.MkdirAll(cfg.Workspace, 0o755); err != nil {
		return err
	}

	// --- assemble the runtime from interfaces (all swappable) ---
	model := llm.NewDeepSeek(cfg.APIKey, cfg.BaseURL, cfg.Model)

	rec, err := trajectory.NewFileRecorder(cfg.TraceDir, logger)
	if err != nil {
		return err
	}
	defer rec.Close()

	exec := sandbox.NewLocal(cfg.Workspace)

	// Knowledge subsystem: file-backed memory store, RAG retriever (memory +
	// configured knowledge bases + stubbed web search), consolidator, maintainer.
	memStore, err := knowledge.NewFileStore(filepath.Join(cfg.Workspace, ".pegasus", "memory"), logger)
	if err != nil {
		return err
	}
	sources := []knowledge.Source{knowledge.NewMemorySource(memStore, knowledge.ScopeLongTerm, "memory")}
	for _, kbPath := range cfg.KnowledgeBases {
		kbStore, err := knowledge.NewFileStore(kbPath, logger)
		if err != nil {
			return fmt.Errorf("open knowledge base %s: %w", kbPath, err)
		}
		label := "kb:" + filepath.Base(kbPath)
		sources = append(sources, knowledge.NewMemorySource(kbStore, "", label))
		logger.Info("knowledge base loaded", "path", kbPath)
	}
	sources = append(sources, knowledge.NewWebSearch()) // external web stub (skipped)
	retriever := knowledge.NewRetriever(logger, sources...)

	consolidator := knowledge.NewConsolidator(memStore, model, logger)
	maintainer := knowledge.NewMaintainer(memStore, consolidator, logger, knowledge.MaintainerConfig{
		CountThreshold: 100, PerCategoryCap: 50, // amount-based only (no time trigger)
	})

	registry := buildRegistry(cfg.Workspace, exec, memStore, retriever)

	var approver permission.Approver = permission.NewCLIApprover(os.Stdin, os.Stdout)
	if o.autoYes {
		approver = permission.AutoApprover{}
	}
	engine := permission.NewLayered(approver)
	rt := router.New(model, logger, o.autoYes, cfg.MaxIter)
	planner := plan.NewPipeline(model, logger, rec)

	orch := agent.New(agent.Config{
		Model: model, Registry: registry, Engine: engine, Router: rt,
		Recorder: rec, Logger: logger, Plan: planner,
		Retriever: retriever, Consolidator: consolidator, Maintainer: maintainer,
		TopN: cfg.TopN, Temperature: cfg.Temperature,
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	maintainer.Start(ctx) // background memory maintenance (forgetting/compression)

	fmt.Printf("Pegasus code agent — workspace=%s model=%s trace=%s topn=%d kb=%d\n",
		cfg.Workspace, cfg.Model, cfg.TraceDir, cfg.TopN, len(cfg.KnowledgeBases))

	if o.prompt != "" {
		return runOnce(ctx, orch, o.prompt)
	}
	return repl(ctx, orch)
}

// buildRegistry registers the default tool set, including the knowledge tools.
func buildRegistry(workspace string, exec sandbox.Executor, memStore knowledge.Store, retriever knowledge.Retriever) *tool.Registry {
	r := tool.NewRegistry()
	r.Register(tool.NewBash(exec))
	r.Register(tool.NewReadFile(workspace))
	r.Register(tool.NewWriteFile(workspace))
	r.Register(tool.NewEditFile(workspace))
	r.Register(tool.NewListDir(workspace))
	r.Register(tool.NewGrep(workspace))
	r.Register(tool.NewGlob(workspace))
	r.Register(tool.NewTaskDone())
	// Knowledge / RAG tools.
	r.Register(tool.NewRemember(memStore))
	r.Register(tool.NewMemorySearch(retriever))
	r.Register(tool.NewWebSearch(knowledge.NewWebSearch()))
	return r
}

func runOnce(ctx context.Context, orch agent.Loop, task string) error {
	events, err := orch.Run(ctx, agent.UserInput{Task: task})
	if err != nil {
		return err
	}
	printEvents(events)
	return nil
}

func repl(ctx context.Context, orch agent.Loop) error {
	fmt.Println("Enter a task (or 'exit'). Ctrl-C to abort a running task.")
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for {
		fmt.Print("\npegasus> ")
		if !sc.Scan() {
			return nil
		}
		task := strings.TrimSpace(sc.Text())
		if task == "" {
			continue
		}
		if task == "exit" || task == "quit" {
			return nil
		}
		events, err := orch.Run(ctx, agent.UserInput{Task: task})
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			continue
		}
		printEvents(events)
	}
}

// showReasoning controls whether streamed reasoning tokens are displayed.
var showReasoning = true

// printEvents renders the agent's event stream to the terminal, handling live
// token streaming inline while keeping structured events on their own lines.
func printEvents(events <-chan agent.Event) {
	out := os.Stdout
	midLine := false        // currently printing an inline (unterminated) line
	streamedContent := false // saw streamed content tokens this run
	lastToken := ""          // "content" | "reasoning" — to break between them

	// flush ends any inline line before printing a structured event.
	flush := func() {
		if midLine {
			fmt.Fprint(out, "\x1b[0m\n")
			midLine = false
		}
		lastToken = ""
	}

	for e := range events {
		switch e.Kind {
		case agent.EventToken:
			if lastToken == "reasoning" {
				flush() // separate thinking from the answer
			}
			fmt.Fprint(out, e.Text)
			midLine, streamedContent, lastToken = true, true, "content"
		case agent.EventReasoning:
			if !showReasoning {
				continue
			}
			if lastToken != "reasoning" {
				flush()
				fmt.Fprint(out, "\x1b[90m") // dim thinking
			}
			fmt.Fprint(out, e.Text)
			midLine, lastToken = true, "reasoning"
		case agent.EventPhase:
			flush()
			fmt.Fprintf(out, "\x1b[90m· %s\x1b[0m\n", e.Text)
		case agent.EventRoute:
			flush()
			fmt.Fprintf(out, "\x1b[36m▸ route\x1b[0m %s\n", e.Text)
		case agent.EventPlan:
			flush()
			fmt.Fprintf(out, "\x1b[35m▸ plan\x1b[0m\n%s\n", e.Text)
		case agent.EventPlanReview:
			flush()
			fmt.Fprintf(out, "\x1b[35m▸ plan review\x1b[0m %s\n", e.Text)
		case agent.EventAssistant:
			flush()
			fmt.Fprintf(out, "%s\n", e.Text)
		case agent.EventToolStart:
			flush()
			fmt.Fprintf(out, "\x1b[33m  ⚙ %s\x1b[0m %s\n", e.Tool, e.Text)
		case agent.EventToolEnd:
			flush()
			fmt.Fprintf(out, "\x1b[90m    ↳ %s\x1b[0m\n", e.Text)
		case agent.EventPermission:
			flush()
			fmt.Fprintf(out, "\x1b[31m  ✗ %s: %s\x1b[0m\n", e.Tool, e.Text)
		case agent.EventVerify:
			flush()
			fmt.Fprintf(out, "\x1b[32m  ✓ verify\x1b[0m %s\n", e.Text)
		case agent.EventInfo:
			flush()
			fmt.Fprintf(out, "\x1b[90m  · %s\x1b[0m\n", e.Text)
		case agent.EventFinal:
			flush()
			if streamedContent {
				fmt.Fprint(out, "\x1b[32m✔ done\x1b[0m\n")
			} else {
				fmt.Fprintf(out, "\x1b[32m✔ done\x1b[0m %s\n", e.Text)
			}
		case agent.EventError:
			flush()
			fmt.Fprintf(out, "\x1b[31m✘ error\x1b[0m %s\n", e.Text)
		}
	}
	if midLine {
		fmt.Fprint(out, "\x1b[0m\n")
	}
}
