package main

import (
	// First, before anything that could reach bubbletea: its package
	// initialiser asks the terminal for its background colour and blocks for
	// five seconds per byte when nothing answers (cmd.exe, bare ssh). See
	// internal/boot.
	"github.com/8dia479/EasyCodeAI/internal/boot"

	"context"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/8dia479/EasyCodeAI/internal/agent"
	"github.com/8dia479/EasyCodeAI/internal/config"
	"github.com/8dia479/EasyCodeAI/internal/daemon"
	"github.com/8dia479/EasyCodeAI/internal/nim"
	"github.com/8dia479/EasyCodeAI/internal/project"
	"github.com/8dia479/EasyCodeAI/internal/tui"
	"github.com/8dia479/EasyCodeAI/internal/workspace"
)

// daemonRequested reports the -daemon flag before the flag package has run.
// Bubble Tea's package initialiser opens /dev/tty, which a daemon does not have,
// so the decision cannot wait for main().
func daemonRequested() bool {
	for _, a := range os.Args[1:] {
		name := strings.TrimLeft(a, "-")
		if strings.HasPrefix(name, "daemon=") {
			return !strings.EqualFold(strings.TrimPrefix(name, "daemon="), "false")
		}
		if name == "daemon" {
			return true
		}
	}
	return false
}

// subcommandRequested reports a leading /name argument before anything touches
// the terminal. The slash commands exist both inside the TUI and on the command
// line; only the command-line form may run without a terminal, so it has to be
// dispatched before Bubble Tea's initialiser opens /dev/tty.
// headlessVerbs are the slash commands that also work without a terminal. Only
// these take the command-line path: /help and /status belong to the TUI, and a
// person typing /help expects the panel, not a one-line usage message.
var headlessVerbs = map[string]bool{
	"/list": true, "/connect": true, "/serve": true, "/run": true, "/daemon": true,
}

func subcommandRequested() bool {
	// Bare subcommands ("easycode daemon …") as well as slash commands.
	if len(os.Args) > 1 && os.Args[1] == "daemon" {
		return true
	}
	for _, a := range os.Args[1:] {
		if headlessVerbs[a] {
			return true
		}
	}
	return false
}

func init() {
	if daemonRequested() || subcommandRequested() {
		boot.Quiet()
		if subcommandRequested() {
			os.Exit(runSubcommand(os.Args[1:]))
		}
	}
}

func main() {
	var prompt, model, baseURL, root, session string
	var resume, doctor, allowProjectExecution, allowOverwrite bool
	var serve bool
	var daemonAddr string
	var effort string
	var maxRounds int
	var showStats bool

	flag.StringVar(&prompt, "prompt", "", "task to give the coding agent")
	flag.StringVar(&model, "model", os.Getenv("NIM_MODEL"), "NVIDIA NIM model ID")
	flag.StringVar(&baseURL, "base-url", os.Getenv("NIM_BASE_URL"), "OpenAI-compatible NIM base URL")
	flag.StringVar(&root, "workspace", os.Getenv("EASYCODE_WORKSPACE"), "project workspace")
	flag.BoolVar(&resume, "resume", false, "resume the saved task for this workspace")
	flag.IntVar(&maxRounds, "max-rounds", 20, "maximum model rounds per invocation (1-200)")
	flag.BoolVar(&showStats, "stats", false, "print model request timing after the run")
	flag.BoolVar(&allowProjectExecution, "allow-project-execution", false, "allow Go tests/build to execute code from the workspace")
	flag.BoolVar(&allowOverwrite, "allow-overwrite", false, "allow the agent to replace existing workspace files")
	flag.StringVar(&session, "session", os.Getenv("EASYCODE_SESSION"), "named persistent task session (letters, digits, dot, dash, underscore)")
	flag.StringVar(&effort, "effort", "", "analysis effort: minimal|low|medium|high|maximum")
	flag.BoolVar(&doctor, "doctor", false, "check local configuration and tool availability without contacting NIM")
	flag.BoolVar(&serve, "daemon", false, "run headless: tasks execute on this machine and clients attach over HTTP, so disconnecting does not stop the work")
	flag.StringVar(&daemonAddr, "addr", "0.0.0.0:8010", "daemon listen address")
	// Value flags cannot be read after flag.Parse() rewrites os.Args, and the
	// daemon must be dispatched before anything touches the terminal.
	earlyAddr := flagValue(os.Args, "addr", "0.0.0.0:8010")
	earlyModel := flagValue(os.Args, "model", os.Getenv("NIM_MODEL"))
	earlyBase := flagValue(os.Args, "base-url", os.Getenv("NIM_BASE_URL"))
	earlyRoot := flagValue(os.Args, "workspace", os.Getenv("EASYCODE_WORKSPACE"))
	earlyEffort := flagValue(os.Args, "effort", "")
	flag.Parse()

	// The rest of main() writes to the terminal and eventually starts the TUI.
	// A daemon has neither, and must not touch either: with no controlling
	// terminal Bubble Tea aborts on /dev/tty, which is exactly the ssh or
	// nohup case a background server exists to serve.
	if daemonRequested() {
		runDaemon(earlyRoot, earlyBase, earlyModel, os.Getenv("NIM_API_KEY"), config.Effort(earlyEffort), earlyAddr)
		return
	}

	if len(session) > 64 {
		fmt.Fprintln(os.Stderr, "--session must be at most 64 characters")
		os.Exit(2)
	}
	for _, ch := range session {
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.') {
			fmt.Fprintln(os.Stderr, "--session may contain only letters, digits, dot, dash, and underscore")
			os.Exit(2)
		}
	}
	if session != "" {
		if err := os.Setenv("EASYCODE_SESSION", session); err != nil {
			fatal(err)
		}
	}
	if maxRounds < 1 || maxRounds > 200 {
		fmt.Fprintln(os.Stderr, "--max-rounds must be between 1 and 200")
		os.Exit(2)
	}
	if root == "" {
		root, _ = os.Getwd()
	}
	absRoot, err := filepath.Abs(root)
	if err == nil {
		root = absRoot
	}
	if baseURL == "" {
		baseURL = "https://integrate.api.nvidia.com/v1"
	}

	store := config.NewStore(root)
	settings, cfgWarnings := store.Load()
	for _, w := range cfgWarnings {
		fmt.Fprintln(os.Stderr, "easycode: warning:", w)
	}

	// Flag wins over config, config wins over the catalog default.
	if model == "" {
		model = settings.Model
	}
	if model == "" && len(settings.Models) > 0 {
		model = settings.Models[0].ID
	}
	effortLevel := settings.Effort
	if effort != "" {
		parsed, ok := config.ValidEffort(effort)
		if !ok {
			fmt.Fprintln(os.Stderr, "--effort must be one of: minimal, low, medium, high, maximum")
			os.Exit(2)
		}
		effortLevel = parsed
	}

	apiKey := os.Getenv("NIM_API_KEY")
	if doctor {
		if err := runDoctor(root, baseURL, model, apiKey != "", effortLevel); err != nil {
			fatal(err)
		}
		return
	}
	if model == "" {
		fmt.Fprintln(os.Stderr, "NIM_MODEL is required (or pass --model, or set it in ~/.easycode/config.json)")
		os.Exit(2)
	}
	if apiKey == "" {
		fmt.Fprintln(os.Stderr, "NIM_API_KEY is required")
		os.Exit(2)
	}

	ws, err := workspace.New(root)
	if err != nil {
		fatal(err)
	}
	client := nim.NewClient(baseURL, apiKey, model)
	// Timing is collected always and printed only on request: the numbers are
	// the difference between "the model is slow" and "this client is waiting
	// for a socket", and guessing at that has cost real hours.
	stats := &nim.Stats{}
	client.SetStats(stats)
	if showStats {
		defer printStats(stats)
	}
	engine := agent.New(client, ws, agent.Options{
		MaxRounds:             maxRounds,
		AllowProjectExecution: allowProjectExecution,
		AllowFileOverwrite:    allowOverwrite,
		Effort:                effortLevel,
		// The flag path has no dialog to answer, so it runs with the
		// permissions the user configured and never blocks on consent.
		Permissions: &settings.Permissions,
	})
	engine.SetServeOptions(settings.ServeHost, settings.ServeBase)
	defer engine.Close()

	if resume && prompt != "" {
		fatal(fmt.Errorf("--resume cannot be combined with --prompt"))
	}
	if resume || prompt != "" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if resume {
			if err := engine.Resume(ctx, os.Stdout); err != nil {
				fatal(err)
			}
		} else if err := engine.Run(ctx, prompt, os.Stdout); err != nil {
			fatal(err)
		}
		return
	}

	engine.BindState()
	// Apply the configured waiting policy before the first request. A first
	// token can legitimately take minutes; that must never be a startup
	// decision made by a hidden constant.
	engine.SetTimeouts(settings.TimeoutsOrDefault())
	svc := tui.Services{
		Engine:    engine,
		Config:    store,
		Project:   project.NewRegistry(),
		Root:      ws.Root,
		ModelID:   model,
		APIKeySet: apiKey != "",
		BaseURL:   baseURL,
		ListModels: func(ctx context.Context) ([]string, error) {
			infos, err := client.ListModels(ctx)
			if err != nil {
				return nil, err
			}
			ids := make([]string, 0, len(infos))
			for _, m := range infos {
				ids = append(ids, m.ID)
			}
			return ids, nil
		},
		Close: engine.Close,
		Ping: func(ctx context.Context) (string, error) {
			d, err := client.Ping(ctx)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("%s 응답 (%dms)", shortURL(baseURL), d.Milliseconds()), nil
		},
	}
	if err := tui.RunWithHook(svc, svc.SetHooks); err != nil {
		fatal(err)
	}
}

func shortURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	return u.Host + u.Path
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "easycode:", err)
	os.Exit(1)
}

// catalogSource describes the provenance of the loaded model list so --doctor
// cannot make four built-in entries look like a live catalog.
func catalogSource(root string, settings config.Settings) string {
	if cache, ok := config.LoadModelCache(root); ok {
		return "cached from API, " + cache.Age(time.Now())
	}
	if settings.ModelsFromAPI {
		return "from API"
	}
	return "built-in defaults, never synced"
}

func runDoctor(root, baseURL, model string, hasAPIKey bool, effort config.Effort) error {
	fmt.Println("EasyCodeAI environment check")
	fmt.Printf("Go runtime: %s\n", runtime.Version())
	if _, err := url.ParseRequestURI(baseURL); err != nil {
		fmt.Printf("NIM endpoint: invalid (%v)\n", err)
	} else {
		fmt.Printf("NIM endpoint: configured (%s)\n", baseURL)
	}
	if model == "" {
		fmt.Println("NIM model: missing (set NIM_MODEL or --model)")
	} else {
		fmt.Printf("NIM model: %s\n", model)
	}
	fmt.Printf("Effort: %s\n", effort)
	if hasAPIKey {
		fmt.Println("NIM API key: present (value hidden)")
	} else {
		fmt.Println("NIM API key: missing")
	}
	if _, err := workspace.New(root); err != nil {
		fmt.Printf("Workspace: invalid (%v)\n", err)
	} else {
		fmt.Printf("Workspace: accessible (%s)\n", root)
	}
	store := config.NewStore(root)
	settings, warnings := store.Load()
	fmt.Printf("Config: %s\n", store.GlobalPath)
	fmt.Printf("Project config: %s\n", store.ProjectPath)
	fmt.Printf("Permissions: read=%t write=%t delete=%t shell=%t network=%t ports=%t ask=%t\n",
		settings.Permissions.ReadFiles, settings.Permissions.WriteFiles,
		settings.Permissions.DeleteFiles, settings.Permissions.RunShell,
		settings.Permissions.Network, settings.Permissions.ServePorts,
		settings.Permissions.AskApproval)
	// Report where the catalog came from, not just its length: a seed list and
	// a synced endpoint produce very different answers at request time.
	fmt.Printf("Catalog: %d models (%s)\n", len(settings.Models), catalogSource(root, settings))
	fmt.Println("Waiting policy:")
	for _, line := range settings.TimeoutsOrDefault().Describe() {
		fmt.Println("  " + line)
	}
	for _, w := range warnings {
		fmt.Printf("Warning: %s\n", w)
	}
	for _, name := range []string{"go", "python3", "python", "node", "git"} {
		if path, err := exec.LookPath(name); err == nil {
			fmt.Printf("%s: %s\n", name, path)
		} else {
			fmt.Printf("%s: not found\n", name)
		}
	}
	fmt.Println("Note: this check does not send a request to NVIDIA NIM.")
	return nil
}

// runDaemon starts the headless server and blocks until it stops.
func runDaemon(root, baseURL, model, apiKey string, effort config.Effort, addr string) {
	if root == "" {
		if cwd, err := os.Getwd(); err == nil {
			root = cwd
		}
	}
	settings, _ := config.NewStore(root).Load()
	if model == "" {
		model = settings.Model
	}
	if model == "" {
		model = "moonshotai/kimi-k3.1-pro"
	}
	if apiKey == "" {
		// Say it now rather than on the first task, hours later.
		fmt.Fprintln(os.Stderr, "경고: NIM_API_KEY 가 없습니다. 서버는 뜨지만 작업은 시작되지 않습니다.")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := daemon.New(daemon.Options{
		Addr: addr, Root: root, Model: model, BaseURL: baseURL,
		APIKey: apiKey, Effort: effort, StateDir: daemon.DefaultStateDir(),
	})
	if err := srv.Listen(ctx, os.Stdout); err != nil {
		fatal(err)
	}
}

// flagValue finds --name value or --name=value in the raw argument list.
func flagValue(args []string, name, fallback string) string {
	for i, a := range args {
		trimmed := strings.TrimLeft(a, "-")
		if trimmed == name && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(trimmed, name+"=") {
			return strings.TrimPrefix(trimmed, name+"=")
		}
	}
	return fallback
}

// printStats writes the request timing summary. Each line names a phase this
// client can actually observe; the provider's own queue is not among them.
func printStats(s *nim.Stats) {
	if s == nil || s.Requests == 0 {
		fmt.Fprintln(os.Stderr, "\n[stats] no model requests were made")
		return
	}
	out := os.Stderr
	fmt.Fprintf(out, "\n[stats] %d requests", s.Requests)
	if s.Failed > 0 {
		fmt.Fprintf(out, ", %d failed", s.Failed)
	}
	if s.RateLimited > 0 {
		fmt.Fprintf(out, ", %d rate limited", s.RateLimited)
	}
	if s.Retries > 0 {
		fmt.Fprintf(out, ", %d retries", s.Retries)
	}
	fmt.Fprintln(out)
	fmt.Fprintf(out, "[stats] wait to headers  median %s  mean %s\n",
		nim.Median(s.Waits).Round(time.Millisecond), nim.Average(s.Waits).Round(time.Millisecond))
	fmt.Fprintf(out, "[stats] headers to first token  median %s  mean %s\n",
		nim.Median(s.Ttfts).Round(time.Millisecond), nim.Average(s.Ttfts).Round(time.Millisecond))
	if s.Requests > 0 {
		fmt.Fprintf(out, "[stats] generating  mean %s\n",
			(s.GenerateTotal / time.Duration(s.Requests)).Round(time.Millisecond))
		fmt.Fprintf(out, "[stats] total  mean %s\n",
			(s.TotalTotal / time.Duration(s.Requests)).Round(time.Millisecond))
	}
	fmt.Fprintln(out, "[stats] the provider's internal queue is not observable from here and is not included")
}
