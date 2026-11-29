package tools

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// serve_ports starts a static file server so a generated web app can be opened
// in a browser. The agent writes index.html and its modules, calls this tool,
// and gets back a URL. Without it every front-end task ended with "open the
// file yourself", which does not work for ES modules and does not work at all
// on a phone.
//
// The server outlives the tool call — that is the point — so it is tracked on
// the registry and can be replaced or stopped.

// serveCandidatePorts is the range a bare `serve_ports` call picks from.
var serveCandidatePorts = []int{8080, 8000, 3000, 5173, 8888, 8081, 8090}

// servePortsTool implements serve_ports.
func (r *Registry) servePortsTool(ctx context.Context, input map[string]any) (string, error) {
	root := "."
	if v, _ := input["root"].(string); strings.TrimSpace(v) != "" {
		root = v
	}
	// "." is the workspace itself, which Resolve() rejects as escaping.
	dir := r.ws.Root
	if clean := strings.TrimSpace(root); clean != "" && clean != "." && clean != "./" {
		var err error
		dir, err = r.ws.Resolve(clean)
		if err != nil {
			return "", err
		}
	}
	info, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("root %q is not a directory", root)
	}
	entry := ""
	if v, _ := input["entry"].(string); strings.TrimSpace(v) != "" {
		entry = filepath.Clean(v)
		if strings.HasPrefix(entry, "..") {
			return "", fmt.Errorf("entry must stay inside root")
		}
	}

	host := r.serveHost
	if host == "" {
		host = "0.0.0.0"
	}
	if v, _ := input["host"].(string); strings.TrimSpace(v) != "" {
		host = strings.TrimSpace(v)
	}
	want := 0
	if _, ok := input["port"]; ok {
		port, err := intArgument(input, "port", 0)
		if err != nil {
			return "", err
		}
		if port < 0 || port > 65535 {
			return "", fmt.Errorf("port must be between 1 and 65535")
		}
		want = port
	}

	// Replacing a server for the same root is the common case: the agent fixes
	// a file and serves again. Starting a second one would leak a listener and
	// confuse the port list, so stop the old one first.
	r.serve.mu.Lock()
	if cur := r.serve.server; cur != nil {
		if cur.root == dir {
			cur.stop()
			r.serve.server = nil
		}
	}
	r.serve.mu.Unlock()

	srv, err := startStaticServer(dir, host, want, entry)
	if err != nil {
		return "", err
	}
	r.serve.mu.Lock()
	prev := r.serve.server
	r.serve.server = srv
	r.serve.mu.Unlock()
	if prev != nil {
		prev.stop()
	}

	lines := []string{
		fmt.Sprintf("serving %s on http://%s:%d", root, displayHost(host), srv.port),
		"press nothing: the server keeps running until serve_ports is called with action=stop or the app exits",
	}
	// The user is very often on another device (this runs on a phone), so the
	// address that matters is the machine's own, not localhost.
	for _, addr := range lanAddresses() {
		lines = append(lines, fmt.Sprintf("open from another device: http://%s:%d", addr, srv.port))
	}
	if entry != "" {
		lines = append(lines, "entry: /"+filepath.ToSlash(entry))
	}
	if files, err := os.ReadDir(dir); err == nil {
		var names []string
		for i, f := range files {
			if i >= 8 {
				names = append(names, "…")
				break
			}
			names = append(names, f.Name())
		}
		lines = append(lines, "files: "+strings.Join(names, " "))
	}
	return strings.Join(lines, "\n"), nil
}

// displayHost turns a bind address into something clickable.
func displayHost(host string) string {
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		return "localhost"
	}
	return host
}

// ServeStatus describes the running server, or "" when none is.
func (r *Registry) ServeStatus() string {
	r.serve.mu.Lock()
	defer r.serve.mu.Unlock()
	if r.serve.server == nil {
		return ""
	}
	s := r.serve.server
	return fmt.Sprintf("%s  ·  %s", displayURL(s.host, s.port), s.root)
}

// lanAddresses lists the non-loopback IPv4 addresses this machine has.
func lanAddresses() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipnet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			out = append(out, ip4.String())
		}
	}
	return out
}

// displayURL is the address a person should open, never 0.0.0.0.
func displayURL(host string, port int) string {
	return fmt.Sprintf("http://%s:%d", displayHost(host), port)
}

// stopServing ends the static server if one is running.
func (r *Registry) stopServing() string {
	r.serve.mu.Lock()
	defer r.serve.mu.Unlock()
	if r.serve.server == nil {
		return "no server is running"
	}
	srv := r.serve.server
	srv.stop()
	r.serve.server = nil
	return fmt.Sprintf("stopped the server on port %d", srv.port)
}

// Close releases anything the registry started. Called when the workspace goes
// away so a replaced project does not keep a port open.
func (r *Registry) Close() {
	_ = r.stopServing()
}

// startStaticServer binds a port and serves dir in the background.
func startStaticServer(dir, host string, want int, entry string) (*staticServer, error) {
	handler := http.FileServer(http.Dir(dir))
	if entry != "" {
		// FileServer redirects "/index.html" back to "/", so rewriting the
		// request path would bounce forever. Serve the entry file directly
		// for / and hand everything else to the file server.
		inner := handler
		entryPath := filepath.Join(dir, entry)
		handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/" || req.URL.Path == "" {
				http.ServeFile(w, req, entryPath)
				return
			}
			inner.ServeHTTP(w, req)
		})
	}

	var listener net.Listener
	var err error
	var port int
	if want > 0 {
		listener, err = net.Listen("tcp", net.JoinHostPort(host, fmt.Sprint(want)))
		if err != nil {
			return nil, fmt.Errorf("port %d: %w", want, err)
		}
		port = want
	} else {
		// Prefer the conventional ports, then any port the OS hands out.
		for _, candidate := range serveCandidatePorts {
			listener, err = net.Listen("tcp", net.JoinHostPort(host, fmt.Sprint(candidate)))
			if err == nil {
				port = candidate
				break
			}
		}
		if listener == nil {
			listener, err = net.Listen("tcp", net.JoinHostPort(host, "0"))
			if err != nil {
				return nil, err
			}
			port = listener.Addr().(*net.TCPAddr).Port
		}
	}

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	done := make(chan struct{})
	go func() {
		_ = srv.Serve(listener)
		close(done)
	}()
	stop := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		<-done
	}
	return &staticServer{root: dir, host: host, port: port, started: time.Now(), stop: stop}, nil
}
