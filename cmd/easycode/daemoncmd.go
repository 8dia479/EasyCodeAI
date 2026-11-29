package main

// The "daemon" subcommand, matching what the 9443 deployment runs:
//
//	easycode daemon --addr 0.0.0.0:9090 --tls --tls-cert … --tls-key … --tls-port 9443
//
// The -daemon flag still works; this form exists because the running service on
// the relay uses it and its start script must keep working unchanged.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/8dia479/EasyCodeAI/internal/config"
	"github.com/8dia479/EasyCodeAI/internal/daemon"
)

func runDaemonCommand(args []string) int {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	addr := fs.String("addr", "0.0.0.0:9090", "daemon listen address")
	root := fs.String("workspace", os.Getenv("EASYCODE_WORKSPACE"), "project workspace")
	baseURL := fs.String("base-url", os.Getenv("NIM_BASE_URL"), "OpenAI-compatible NIM base URL")
	model := fs.String("model", os.Getenv("NIM_MODEL"), "NVIDIA NIM model ID")
	effort := fs.String("effort", "", "analysis effort: minimal|low|medium|high|maximum")
	tlsOn := fs.Bool("tls", false, "also serve HTTPS")
	cert := fs.String("tls-cert", "", "certificate chain for HTTPS")
	key := fs.String("tls-key", "", "private key for HTTPS")
	tlsPort := fs.String("tls-port", "9443", "HTTPS listen port")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	projectRoot := *root
	if projectRoot == "" {
		if cwd, err := os.Getwd(); err == nil {
			projectRoot = cwd
		}
	}
	settings, _ := config.NewStore(projectRoot).Load()
	if *model == "" {
		*model = settings.Model
	}
	if *model == "" {
		*model = "nvidia/nemotron-3-ultra-550b-a55b"
	}
	apiKey := os.Getenv("NIM_API_KEY")
	if apiKey == "" {
		fmt.Fprintln(os.Stderr, "경고: NIM_API_KEY 가 없습니다. 서버는 뜨지만 작업은 시작되지 않습니다.")
	}
	if *tlsOn && (*cert == "" || *key == "") {
		fmt.Fprintln(os.Stderr, "easycode daemon: --tls needs --tls-cert and --tls-key")
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := daemon.New(daemon.Options{
		Addr: *addr, Root: projectRoot, Model: *model, BaseURL: *baseURL,
		APIKey: apiKey, Effort: config.Effort(*effort), StateDir: daemon.DefaultStateDir(),
	})

	if *tlsOn {
		// Both sockets from one process: the LAN keeps plain HTTP, the public
		// name gets TLS with the certificate that already exists.
		errs := make(chan error, 2)
		go func() { errs <- srv.Listen(ctx, os.Stdout) }()
		go func() {
			err := srv.ListenTLS(ctx, daemon.TLSOptions{Cert: *cert, Key: *key, Port: *tlsPort}, os.Stdout)
			if err != nil {
				// A TLS failure must be loud: the plain socket keeps working, so
				// a silent error here looks like "https just does not respond".
				fmt.Fprintln(os.Stderr, "easycode: tls:", err)
			}
			errs <- err
		}()
		// Only a plain-HTTP failure is fatal; TLS can fail on its own.
		if err := <-errs; err != nil {
			fmt.Fprintln(os.Stderr, "easycode:", err)
			return 1
		}
		return 0
	}
	if err := srv.Listen(ctx, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "easycode:", err)
		return 1
	}
	return 0
}
