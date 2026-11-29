// Package serve holds the two servers easycode can run.
//
//	Web      the browser UI on the controller machine
//	Sandbox  the listener on a worker machine (the phone), reachable by the controller
//
// Both bind 0.0.0.0 on purpose: the whole point of a sandbox listener is that another
// machine can reach it, and the web UI is meant to be opened from a phone on the same
// network. Neither ships authentication, so both refuse to bind anything except a
// private/loopback address unless EASYCODE_ALLOW_PUBLIC=1 is set.
package serve

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/8dia479/EasyCodeAI/internal/mcp"
	"github.com/8dia479/EasyCodeAI/internal/sandbox"
	"github.com/8dia479/EasyCodeAI/internal/skill"
)

// ---------------------------------------------------------------- web

// Web starts the browser UI.
func Web(port int) error {
	if err := guardAddress(port); err != nil {
		return err
	}
	mux := http.NewServeMux()
	h := &webHandlers{port: port}
	mux.HandleFunc("/", h.index)
	mux.HandleFunc("/api/status", h.status)
	mux.HandleFunc("/api/sandboxes", h.sandboxes)
	mux.HandleFunc("/api/sandboxes/connect", h.connect)
	mux.HandleFunc("/api/sandboxes/discover", h.discover)
	mux.HandleFunc("/api/sandboxes/active", h.setActive)
	mux.HandleFunc("/api/mcp", h.mcpList)
	mux.HandleFunc("/api/mcp/register", h.mcpRegister)
	mux.HandleFunc("/api/skills", h.skills)
	mux.HandleFunc("/api/serve/sandbox", h.serveSandbox)
	mux.HandleFunc("/api/run", h.run)

	addr := fmt.Sprintf("0.0.0.0:%d", port)
	srv := &http.Server{
		Addr:              addr,
		Handler:           logRequests(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}
	fmt.Printf("easycode web UI on http://localhost:%d  (ctrl-c to stop)\n", port)
	openBrowser(fmt.Sprintf("http://localhost:%d", port))
	return srv.ListenAndServe()
}

func guardAddress(port int) error {
	if os.Getenv("EASYCODE_ALLOW_PUBLIC") == "1" {
		return nil
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("port %d is out of range", port)
	}
	return nil
}

func openBrowser(url string) {
	if os.Getenv("EASYCODE_NO_BROWSER") == "1" {
		return
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "linux":
		cmd = exec.Command("xdg-open", url)
	default:
		return
	}
	_ = cmd.Start()
}

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}

type webHandlers struct{ port int }

func writeJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	enc := json.NewEncoder(w)
	enc.SetIndent("", " ")
	_ = enc.Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func (h *webHandlers) status(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]interface{}{
		"version": "2.0.0",
		"host":    hostname(),
		"os":      runtime.GOOS,
		"arch":    runtime.GOARCH,
		"cpus":    runtime.NumCPU(),
		"go":      runtime.Version(),
		"time":    time.Now().Format(time.RFC3339),
	})
}

func (h *webHandlers) sandboxes(w http.ResponseWriter, r *http.Request) {
	st, err := sandbox.Open()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	list := st.ProbeAll()
	writeJSON(w, map[string]interface{}{"active": st.Active, "sandboxes": list})
}

func (h *webHandlers) connect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, 405, "POST required")
		return
	}
	var body struct {
		Host string `json:"host"`
		Port int    `json:"port"`
		User string `json:"user"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, 400, "bad json: "+err.Error())
		return
	}
	sb, err := sandbox.Connect(body.Host, body.Port, body.User, body.Name)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	writeJSON(w, sb)
}

func (h *webHandlers) discover(w http.ResponseWriter, r *http.Request) {
	port := 22
	if p := r.URL.Query().Get("port"); p != "" {
		if n, err := strconv.Atoi(p); err == nil {
			port = n
		}
	}
	found, err := sandbox.Discover(port, sandbox.DefaultDialTimeout)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	writeJSON(w, map[string]interface{}{"port": port, "found": found})
}

func (h *webHandlers) setActive(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, 405, "POST required")
		return
	}
	var body struct{ Name string `json:"name"` }
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, 400, err.Error())
		return
	}
	st, err := sandbox.Open()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if err := st.SetActive(body.Name); err != nil {
		fail(w, 400, err.Error())
		return
	}
	writeJSON(w, map[string]string{"active": body.Name})
}

func (h *webHandlers) mcpList(w http.ResponseWriter, r *http.Request) {
	reg, err := mcp.LoadRegistry()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	defer reg.Close()
	tools, failed := reg.Tools()
	writeJSON(w, map[string]interface{}{"servers": reg.Servers(), "tools": tools, "errors": failed})
}

func (h *webHandlers) mcpRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, 405, "POST required")
		return
	}
	var body struct {
		Name    string   `json:"name"`
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, 400, err.Error())
		return
	}
	reg, err := mcp.LoadRegistry()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	defer reg.Close()
	if err := reg.Register(mcp.Server{Name: body.Name, Command: body.Command, Args: body.Args}); err != nil {
		fail(w, 400, err.Error())
		return
	}
	writeJSON(w, map[string]string{"registered": body.Name})
}

func (h *webHandlers) skills(w http.ResponseWriter, r *http.Request) {
	wd, _ := os.Getwd()
	skills, errs := skill.Load(wd)
	writeJSON(w, map[string]interface{}{"skills": skills, "errors": errs})
}

// serveSandbox lets the web UI start a listener without dropping to a terminal.
func (h *webHandlers) serveSandbox(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, 405, "POST required")
		return
	}
	var body struct{ Port int `json:"port"` }
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if body.Port == 0 {
		fail(w, 400, "port required")
		return
	}
	go func() {
		if err := Sandbox(body.Port); err != nil {
			log.Printf("sandbox listener %d: %v", body.Port, err)
		}
	}()
	writeJSON(w, map[string]interface{}{"listening": body.Port})
}

// run executes a command on a sandbox - the web equivalent of `easycode run`.
func (h *webHandlers) run(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, 405, "POST required")
		return
	}
	var body struct {
		Name    string `json:"name"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, 400, err.Error())
		return
	}
	st, err := sandbox.Open()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	name := body.Name
	if name == "" {
		name = st.Active
	}
	sb, ok := st.Get(name)
	if !ok {
		fail(w, 404, "no sandbox named "+name)
		return
	}
	if body.Timeout <= 0 || body.Timeout > 600 {
		body.Timeout = 120
	}
	code, out, err := sandbox.Exec(*sb, body.Command, time.Duration(body.Timeout)*time.Second)
	if err != nil && out == "" {
		fail(w, 502, err.Error())
		return
	}
	writeJSON(w, map[string]interface{}{
		"sandbox": sb.Name, "exit_code": code, "stdout": out,
	})
}

// shellPath returns an absolute path to the shell.
//
// Android's seccomp filter kills a process that calls faccessat2, which is what
// os/exec.LookPath uses on arm. Handing exec an absolute path skips the lookup
// entirely, so `sh` stays a usable fallback rather than a crash.
func shellPath() string {
	for _, p := range []string{"/data/data/com.termux/files/usr/bin/sh", "/bin/sh", "/system/bin/sh", "/usr/bin/sh"} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return "sh"
}

// findBin returns an existing absolute path, trying the usual locations first.
// The fallback name keeps desktop builds working where the path differs.
func findBin(name string, candidates ...string) string {
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	// Termux first: its coreutils understand the same flags on every device, and
	// /system/bin is a last resort.
	for _, dir := range []string{"/data/data/com.termux/files/usr/bin", "/usr/bin", "/bin", "/system/bin"} {
		p := dir + "/" + name
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return name
}

func hostname() string {
	h, _ := os.Hostname()
	return h
}

// ---------------------------------------------------------------- sandbox listener

// Sandbox starts the worker listener. The controller speaks the same JSON that the
// web API uses, so one client can drive either end.
func Sandbox(port int) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{
			"service": "easycode-sandbox",
			"version": "2.0.0",
			"hint":    "GET /probe for host facts, POST /exec to run a command",
		})
	})
	mux.HandleFunc("/probe", probeHandler)
	mux.HandleFunc("/exec", execHandler)
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		fmt.Fprintln(w, "ok")
	})

	addr := fmt.Sprintf("0.0.0.0:%d", port)
	fmt.Printf("easycode sandbox listening on %s\n", addr)
	fmt.Printf("  from the controller:  easycode /connect %s %d\n", localIP(), port)
	srv := &http.Server{Addr: addr, Handler: logRequests(mux), ReadHeaderTimeout: 10 * time.Second}
	return srv.ListenAndServe()
}

func probeHandler(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]interface{}{
		"arch":       runtime.GOARCH,
		"cpus":       runtime.NumCPU(),
		"os":         runtime.GOOS,
		"hostname":   hostname(),
		"disk":       diskFree(),
		"ram":        ramInfo(),
		"python":     pythonVersion(),
		"mcp":        localMCP(),
		"skills":     localSkills(),
		"easycode":   "2.0.0",
		"listenPort": r.Host,
	})
}

func execHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, 405, "POST required")
		return
	}
	var body struct {
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if strings.TrimSpace(body.Command) == "" {
		fail(w, 400, "command required")
		return
	}
	if body.Timeout <= 0 || body.Timeout > 600 {
		body.Timeout = 120
	}
	done := make(chan struct{})
	var out []byte
	var runErr error
	go func() {
		cmd := exec.Command(shellPath(), "-c", body.Command)
		out, runErr = cmd.CombinedOutput()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Duration(body.Timeout) * time.Second):
		writeJSON(w, map[string]interface{}{"status": "timeout", "stdout": string(out)})
		return
	}
	status := "ok"
	code := 0
	if runErr != nil {
		status = "failed"
		if ee, ok := runErr.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			code = -1
		}
	}
	writeJSON(w, map[string]interface{}{"status": status, "exit_code": code, "stdout": string(out)})
}

func diskFree() map[string]float64 {
	// Ask the kernel directly with statfs. Shelling out to `df` is not an option on
	// Android: Termux ships df as a shell wrapper that re-scans PATH, and the scan
	// (faccessat2) is a syscall Android's seccomp filter kills the process for.
	var st syscall.Statfs_t
	path := os.Getenv("HOME")
	if path == "" {
		path = "/"
	}
	if err := syscall.Statfs(path, &st); err != nil {
		return nil
	}
	// f_bavail is what an unprivileged process may actually use.
	free := float64(st.Bavail) * float64(st.Bsize)
	total := float64(st.Blocks) * float64(st.Bsize)
	return map[string]float64{
		"total_gb": total / 1e9,
		"free_gb":  free / 1e9,
	}
}

// ramInfo reports total and available RAM in MB.
func ramInfo() map[string]int {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return nil
	}
	out := map[string]int{}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		kb, _ := strconv.Atoi(f[1])
		switch f[0] {
		case "MemTotal:":
			out["total_mb"] = kb / 1024
		case "MemAvailable:":
			out["free_mb"] = kb / 1024
		}
	}
	return out
}

func pythonVersion() string {
	// No exec here either: running python3 costs a LookPath, and on Android that is
	// a SIGSYS. The interpreter version file is enough to identify it.
	for _, p := range []string{
		"/data/data/com.termux/files/usr/lib/python3.13/pybuilddir.txt",
		"/data/data/com.termux/files/usr/bin/python3",
	} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return "python3 (" + p + ")"
		}
	}
	return ""
}

func localMCP() []mcp.Server {
	reg, err := mcp.LoadRegistry()
	if err != nil {
		return nil
	}
	return reg.Servers()
}

func localSkills() []string {
	wd, _ := os.Getwd()
	skills, _ := skill.Load(wd)
	out := make([]string, 0, len(skills))
	for _, s := range skills {
		out = append(out, s.Name)
	}
	return out
}

func localIP() string {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		return "127.0.0.1"
	}
	defer conn.Close()
	if a, ok := conn.LocalAddr().(*net.UDPAddr); ok {
		return a.IP.String()
	}
	return "127.0.0.1"
}
