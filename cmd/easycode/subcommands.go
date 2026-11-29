package main

// The five sandbox commands, usable without a terminal.
//
// They exist twice on purpose: "/list" typed at the prompt opens the TUI panel,
// while "/list" given as an argument prints the table and exits. A phone running
// under nohup has no terminal, so the command-line form must not initialise the
// TUI - hence the dispatch from main's init().

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/8dia479/EasyCodeAI/internal/sandbox"
	"github.com/8dia479/EasyCodeAI/internal/serve"
)

func runSubcommand(args []string) int {
	verb := strings.TrimPrefix(args[0], "/")
	rest := args[1:]
	switch verb {
	case "list":
		return cmdList(rest)
	case "connect":
		return cmdConnect(rest)
	case "serve":
		return cmdServe(rest)
	case "run":
		return cmdRun(rest)
	case "daemon":
		return runDaemonCommand(rest)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", args[0])
		fmt.Fprintln(os.Stderr, "commands: /list /connect /serve /run")
		return 2
	}
}

func openStore() (*sandbox.Store, int) {
	st, err := sandbox.Open()
	if err != nil {
		fmt.Fprintln(os.Stderr, "easycode:", err)
		return nil, 1
	}
	return st, 0
}

// cmdList prints every sandbox with what it last reported about itself.
func cmdList(args []string) int {
	st, code := openStore()
	if st == nil {
		return code
	}
	all := st.Sandboxes
	if len(all) == 0 {
		fmt.Println("no sandboxes — /connect <host> <port> [user]")
		return 1
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "   NAME\tADDRESS\tARCH\tCPU\tRAM FREE\tDISK FREE")
	for _, sb := range all {
		mark := " "
		if sb.Name == st.Active {
			mark = "*"
		}
		fmt.Fprintf(w, "%s  %s\t%s:%d\t%s\t%d\t%d MB\t%.1f GB\n",
			mark, sb.Name, sb.Host, sb.Port, sb.Arch, sb.CPUs, sb.RAMFreeM, sb.DiskFreeG)
	}
	w.Flush()
	return 0
}

// cmdConnect attaches a sandbox, or selects one by name.
func cmdConnect(args []string) int {
	if len(args) > 0 && (args[0] == "list" || args[0] == "ls") {
		return cmdDiscover()
	}
	if len(args) == 0 {
		st, code := openStore()
		if st == nil {
			return code
		}
		fmt.Printf("active: %s\n", st.Active)
		return 0
	}
	// A single name selects what is already known.
	if len(args) == 1 {
		if _, err := strconv.Atoi(args[0]); err != nil && !strings.Contains(args[0], ".") {
			st, code := openStore()
			if st == nil {
				return code
			}
			if err := st.SetActive(args[0]); err != nil {
				fmt.Fprintln(os.Stderr, "easycode:", err)
				return 1
			}
			fmt.Printf("active sandbox is now %s\n", args[0])
			return 0
		}
	}

	host, port, user, name, jump := "", 0, "", "", ""
	var positional []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-J", "--jump":
			if i+1 < len(args) {
				jump = args[i+1]
				i++
			}
		case "-n", "--name":
			if i+1 < len(args) {
				name = args[i+1]
				i++
			}
		default:
			positional = append(positional, args[i])
		}
	}
	for _, a := range positional {
		if n, err := strconv.Atoi(a); err == nil && port == 0 {
			port = n
		} else if host == "" {
			host = a
		} else if user == "" {
			user = a
		}
	}
	if host == "" {
		fmt.Fprintln(os.Stderr, "usage: easycode /connect <host> <port> [user] [-n name] [-J jump]")
		return 2
	}
	if user == "" {
		user = "root"
	}
	sb, err := sandbox.ConnectVia(host, port, user, name, jump)
	if err != nil {
		fmt.Fprintln(os.Stderr, "easycode:", err)
		return 1
	}
	fmt.Printf("connected %s (%s)  %s  %d cores  RAM %d MB free  disk %.1f GB free\n",
		sb.Name, sb.Host, sb.Arch, sb.CPUs, sb.RAMFreeM, sb.DiskFreeG)
	return 0
}

// cmdDiscover finds listeners on this machine and on the local network.
func cmdDiscover() int {
	fmt.Println("scanning…")
	found, err := sandbox.Discover(8022, 400*time.Millisecond)
	if err != nil {
		fmt.Fprintln(os.Stderr, "easycode:", err)
		return 1
	}
	if len(found) == 0 {
		fmt.Println("nothing found")
		return 1
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "HOST\tPORT\tKIND\tARCH")
	for _, sb := range found {
		fmt.Fprintf(w, "%s\t%d\t%s\t%s\n", sb.Host, sb.Port, sb.Kind, sb.Arch)
	}
	w.Flush()
	return 0
}

// cmdServe starts a listener: "/serve sandbox [port]" or "/serve web [port]".
func cmdServe(args []string) int {
	kind := "sandbox"
	port := 8022
	if len(args) > 0 {
		switch args[0] {
		case "web", "sandbox":
			kind = args[0]
			args = args[1:]
		}
	}
	for _, a := range args {
		if n, err := strconv.Atoi(a); err == nil {
			port = n
		}
	}
	if kind == "web" {
		return serveWeb(port)
	}
	return serveSandbox(port)
}

// cmdRun executes a command on the active or named sandbox.
func cmdRun(args []string) int {
	on := ""
	var positional []string
	for i := 0; i < len(args); i++ {
		if (args[i] == "-on" || args[i] == "--on") && i+1 < len(args) {
			on = args[i+1]
			i++
			continue
		}
		positional = append(positional, args[i])
	}
	command := strings.TrimSpace(strings.Join(positional, " "))
	if command == "" {
		fmt.Fprintln(os.Stderr, `usage: easycode /run [-on <sandbox>] "<command>"`)
		return 2
	}
	st, code := openStore()
	if st == nil {
		return code
	}
	name := on
	if name == "" {
		name = st.Active
	}
	sb, ok := st.Get(name)
	if !ok {
		fmt.Fprintf(os.Stderr, "no sandbox named %q\n", name)
		return 1
	}
	exit, out, err := sandbox.Exec(*sb, command, 300*time.Second)
	if err != nil && out == "" {
		fmt.Fprintf(os.Stderr, "easycode: %v\n", err)
		return 1
	}
	fmt.Print(out)
	if !strings.HasSuffix(out, "\n") {
		fmt.Println()
	}
	fmt.Fprintf(os.Stderr, "--- exit %d on %s (%s) ---\n", exit, sb.Name, sb.Arch)
	if exit != 0 {
		return exit
	}
	return 0
}

// serveWeb runs the browser UI. It is the same server /serve web starts inside
// the TUI, minus the browser launch: a headless phone must not try to open one.
func serveWeb(port int) int {
	if port == 0 {
		port = 9999
	}
	if err := serve.Web(port); err != nil {
		fmt.Fprintln(os.Stderr, "easycode:", err)
		return 1
	}
	return 0
}

// serveSandbox runs this machine's probe/exec listener, the endpoint another
// easycode reaches with /connect.
func serveSandbox(port int) int {
	if port == 0 {
		port = 8022
	}
	if err := serve.Sandbox(port); err != nil {
		fmt.Fprintln(os.Stderr, "easycode:", err)
		return 1
	}
	return 0
}
