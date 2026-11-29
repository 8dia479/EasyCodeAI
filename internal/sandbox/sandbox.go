// Package sandbox manages the remote machines EasyCode can run work on.
//
// A "sandbox" is any machine we can reach over SSH: the phone in your pocket, the
// always-on relay at home, a server in the rack. The same five verbs the CLI exposes
// are implemented here once and used by both the CLI and the web UI:
//
//	ServeWeb      start the local web UI
//	ServeSandbox  start a sandbox listener on a port (this is what the phone runs)
//	Connect       add a sandbox by address
//	Discover      find sandboxes on the local network (LAN only, by design)
//	List          report every known sandbox with live capacity data
package sandbox

import (
	"bufio"
	"bytes"
	"net/http"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Sandbox is one reachable machine.
type Sandbox struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Host      string    `json:"host"`
	Port      int       `json:"port"`
	User      string    `json:"user"`
	Arch      string    `json:"arch,omitempty"`
	CPUs      int       `json:"cpus,omitempty"`
	RAMTotalM int       `json:"ram_total_mb,omitempty"`
	RAMFreeM  int       `json:"ram_free_mb,omitempty"`
	DiskFreeG float64   `json:"disk_free_gb,omitempty"`
	DiskTotalG float64  `json:"disk_total_gb,omitempty"`
	Python    string    `json:"python,omitempty"`
	MCP       []MCPSrv  `json:"mcp,omitempty"`
	Skills    []string  `json:"skills,omitempty"`
	Reachable bool      `json:"reachable"`
	LastSeen  time.Time `json:"last_seen"`
	Error     string    `json:"error,omitempty"`
	// Source records how we learned about it: "manual", "discovered" or "local".
	Source string `json:"source"`
	// Jump is an ssh host that relays the connection, for sandboxes on a private
	// network behind a reachable machine. Empty means a direct connection.
	Jump string `json:"jump,omitempty"`
	// Kind is "ssh", "easycode" or "" when it has not been classified.
	Kind string `json:"kind,omitempty"`
}

// MCPSrv is one registered MCP server on a sandbox.
type MCPSrv struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
}

// Store is the persisted set of sandboxes plus the active one.
type Store struct {
	Active    string    `json:"active"`
	Sandboxes []Sandbox `json:"sandboxes"`
	path      string
	mu        sync.Mutex
}

// DefaultDialTimeout is how long Discover waits on one host.
const DefaultDialTimeout = 600 * time.Millisecond

// ConnectTimeout only bounds the TCP handshake. When the port speaks something
// that is not ssh - the easycode sandbox listener, for one - the handshake
// succeeds and then the banner exchange waits forever, which shows up in the
// browser as a request that never returns. ServerAliveInterval gives the client
// its own deadline so Probe can fall through to the HTTP protocol.
const sshOpts = "-o BatchMode=yes -o ConnectTimeout=6 -o ServerAliveInterval=3 " +
	"-o ServerAliveCountMax=2 -o StrictHostKeyChecking=accept-new -o LogLevel=ERROR"

// Dir is where easycode keeps its state.
func Dir() string {
	if d := os.Getenv("EASYCODE_HOME"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".easycode"
	}
	return filepath.Join(home, ".easycode")
}

// Open loads the store, creating an empty one when it does not exist.
func Open() (*Store, error) {
	dir := Dir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{path: filepath.Join(dir, "sandboxes.json")}
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, s); err != nil {
		return nil, fmt.Errorf("sandbox store is corrupt: %w", err)
	}
	s.path = filepath.Join(dir, "sandboxes.json")
	return s, nil
}

// Save writes the store back to disk.
func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// Get returns a sandbox by name or host.
func (s *Store) Get(name string) (*Sandbox, bool) {
	for i := range s.Sandboxes {
		if s.Sandboxes[i].Name == name || s.Sandboxes[i].Host == name || s.Sandboxes[i].ID == name {
			return &s.Sandboxes[i], true
		}
	}
	return nil, false
}

// Add registers a sandbox, replacing any existing entry with the same name.
func (s *Store) Add(sb Sandbox) error {
	if sb.Host == "" {
		return errors.New("host is required")
	}
	if sb.Name == "" {
		sb.Name = sb.Host
	}
	if sb.Port == 0 {
		sb.Port = 22
	}
	if sb.User == "" {
		sb.User = os.Getenv("USER")
	}
	if sb.ID == "" {
		sb.ID = fmt.Sprintf("%s@%s:%d", sb.User, sb.Host, sb.Port)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.Sandboxes {
		if s.Sandboxes[i].ID == sb.ID || s.Sandboxes[i].Name == sb.Name {
			s.Sandboxes[i] = sb
			return s.saveLocked()
		}
	}
	s.Sandboxes = append(s.Sandboxes, sb)
	return s.saveLocked()
}

func (s *Store) saveLocked() error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.path, b, 0o600)
}

// Remove drops a sandbox by name.
func (s *Store) Remove(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.Sandboxes {
		if s.Sandboxes[i].Name == name {
			s.Sandboxes = append(s.Sandboxes[:i], s.Sandboxes[i+1:]...)
			if s.Active == name {
				s.Active = ""
			}
			_ = s.saveLocked()
			return true
		}
	}
	return false
}

// SetActive makes a sandbox the default target.
func (s *Store) SetActive(name string) error {
	if _, ok := s.Get(name); !ok {
		return fmt.Errorf("no sandbox named %q", name)
	}
	s.mu.Lock()
	s.Active = name
	err := s.saveLocked()
	s.mu.Unlock()
	return err
}


// sshPath finds the ssh binary without exec.LookPath.
//
// LookPath ends in unix.Eaccess, which issues faccessat2. Android's seccomp
// policy allows the call to be killed outright rather than refused, so on a
// Termux host the lookup itself is fatal - the daemon dies with SIGSYS before
// it can report anything. Stat on the usual locations walks the same ground
// using openat, which is permitted.
var sshOnce struct {
	sync.Once
	path string
}

func sshPath() string {
	sshOnce.Do(func() {
		for _, c := range []string{"/usr/bin/ssh", "/bin/ssh", "/usr/local/bin/ssh"} {
			if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
				sshOnce.path = c
				return
			}
		}
	})
	return sshOnce.path
}

// sshCmd builds the ssh invocation for a sandbox.
func sshCmd(sb Sandbox, remote string) *exec.Cmd {
	args := []string{"-p", strconv.Itoa(sb.Port), "-l", sb.User}
	for _, o := range strings.Fields(sshOpts) {
		args = append(args, o)
	}
	if sb.Jump != "" {
		args = append(args, "-J", sb.Jump)
	}
	args = append(args, sb.Host, remote)
	bin := sshPath()
	if bin == "" {
		return nil
	}
	return exec.Command(bin, args...)
}

// probeScript prints the capacity facts we want, one key per line, so a single
// round trip is enough and a partly-supported busybox still yields what it can.
const probeScript = `uname -m 2>/dev/null
echo "cpus=$(nproc 2>/dev/null || echo 0)"
awk '/MemTotal/{printf "ram_total_mb=%d\n",$2/1024}' /proc/meminfo 2>/dev/null
awk '/MemAvailable/{printf "ram_free_mb=%d\n",$2/1024}' /proc/meminfo 2>/dev/null
df -Pk "$HOME" 2>/dev/null | awk 'NR==2{printf "disk_total_gb=%.1f\ndisk_free_gb=%.1f\n",$2/1048576,$4/1048576}'
python3 -V 2>&1 | head -1
echo "mcp_begin"
cat "$HOME/.easycode/mcp.json" 2>/dev/null
echo "mcp_end"
echo "skills_begin"
ls "$HOME/.easycode/skills" 2>/dev/null
echo "skills_end"`

// Probe fills in the live facts for one sandbox. It never returns an error: a
// dead sandbox is a normal state that /list has to display, not a failure.
func Probe(sb *Sandbox) {
	// A sandbox listener does not live on 22 and answers plain HTTP, so try it
	// first: it is one round trip, and pointing ssh at an HTTP port only wastes
	// the handshake timeout.
	if sb.Port != 22 && probeHTTP(sb) {
		return
	}
	cmd := sshCmd(*sb, probeScript)
	if cmd == nil {
		// No ssh on this host at all - the HTTP answer above is the only way.
		sb.Reachable = false
		sb.Error = "no ssh client on this host"
		return
	}
	// Belt and braces with sshOpts: a hung binary (no ServerAlive support in an
	// old client, say) must not hold the caller open past the deadline.
	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = 2 * time.Second
	}
	out, err := cmd.Output()
	if err != nil {
		// Not an ssh host? Try the easycode sandbox protocol before giving up:
		// a listener started with /serve sandbox speaks plain HTTP and needs no keys.
		if probeHTTP(sb) {
			return
		}
		sb.Reachable = false
		sb.Error = briefErr(err)
		return
	}
	sb.Reachable = true
	sb.Error = ""
	sb.LastSeen = time.Now()

	var inMCP, inSkills bool
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "mcp_begin":
			inMCP, inSkills = true, false
			continue
		case line == "mcp_end":
			inMCP = false
			continue
		case line == "skills_begin":
			inMCP, inSkills = false, true
			continue
		case line == "skills_end":
			inSkills = false
			continue
		}
		if inMCP {
			if line != "" {
				var m MCPSrv
				if json.Unmarshal([]byte(line), &m) == nil && m.Name != "" {
					sb.MCP = append(sb.MCP, m)
				}
			}
			continue
		}
		if inSkills {
			if line != "" {
				sb.Skills = append(sb.Skills, line)
			}
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			switch {
			case strings.HasPrefix(line, "Python"):
				sb.Python = strings.TrimSpace(strings.TrimPrefix(line, "Python"))
			case sb.Arch == "" && (strings.Contains(line, "64") || strings.Contains(line, "arm") || strings.Contains(line, "86")):
				// the first line probeScript prints is uname -m
				sb.Arch = line
			}
			continue
		}
		switch key {
		case "cpus":
			sb.CPUs = atoi(val)
		case "ram_total_mb":
			sb.RAMTotalM = atoi(val)
		case "ram_free_mb":
			sb.RAMFreeM = atoi(val)
		case "disk_total_gb":
			sb.DiskTotalG, _ = strconv.ParseFloat(val, 64)
		case "disk_free_gb":
			sb.DiskFreeG, _ = strconv.ParseFloat(val, 64)
		}
	}
}

func atoi(s string) int { n, _ := strconv.Atoi(strings.TrimSpace(s)); return n }

func briefErr(err error) string {
	msg := err.Error()
	if i := strings.LastIndex(msg, ": "); i >= 0 {
		msg = msg[i+2:]
	}
	if len(msg) > 90 {
		msg = msg[:90] + "…"
	}
	return msg
}

// ProbeAll refreshes every sandbox in parallel and saves the result.
func (s *Store) ProbeAll() []Sandbox {
	s.mu.Lock()
	work := make([]Sandbox, len(s.Sandboxes))
	copy(work, s.Sandboxes)
	s.mu.Unlock()

	var wg sync.WaitGroup
	for i := range work {
		wg.Add(1)
		go func(sb *Sandbox) {
			defer wg.Done()
			Probe(sb)
		}(&work[i])
	}
	wg.Wait()

	s.mu.Lock()
	s.Sandboxes = work
	_ = s.saveLocked()
	s.mu.Unlock()

	sort.Slice(work, func(i, j int) bool { return work[i].Name < work[j].Name })
	return work
}

// Connect registers a sandbox by address and probes it once, so the caller learns
// immediately whether the address is real.
func Connect(host string, port int, user, name string) (Sandbox, error) {
	return ConnectVia(host, port, user, name, "")
}

// ConnectVia is Connect with an optional ssh jump host for private networks.
func ConnectVia(host string, port int, user, name, jump string) (Sandbox, error) {
	if net.ParseIP(host) == nil && host == "" {
		return Sandbox{}, errors.New("host must not be empty")
	}
	if port == 0 {
		port = 22
	}
	sb := Sandbox{Host: host, Port: port, User: user, Name: name, Source: "manual", Jump: jump}
	if sb.Name == "" {
		sb.Name = host
	}
	Probe(&sb)
	st, err := Open()
	if err != nil {
		return sb, err
	}
	if err := st.Add(sb); err != nil {
		return sb, err
	}
	if st.Active == "" {
		_ = st.SetActive(sb.Name)
	}
	return sb, nil
}

// Discover scans the local network for machines answering on the ssh port.
//
// Only the local network is scanned. Pointing this at the public internet would be a
// port scan against hosts we do not own, so a remote address is refused rather than
// half-supported - the operator has to use /connect with an explicit address.
// DiscoverPorts are the ports a sandbox listener is likely to sit on. A scan of
// 8022 alone misses the phone's 8081 listener and the web UI on 9999, which is
// the difference between "nothing found" and a usable list.
var DiscoverPorts = []int{8022, 8081, 9081, 9999}

func Discover(port int, timeout time.Duration) ([]Sandbox, error) {
	ports := DiscoverPorts
	if port > 0 {
		ports = []int{port}
	}
	addrs, err := localIPv4s()
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, errors.New("no local IPv4 address; nothing to scan")
	}

	var found []Sandbox
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 64)

	// The machine running the scan is itself a candidate: a sandbox listener on
	// localhost is the normal case when the phone is the controller.
	checkOne := func(addr string) {
		for _, p := range ports {
			sb := probeCandidate(addr, p, timeout)
			if sb != nil {
				mu.Lock()
				found = append(found, *sb)
				mu.Unlock()
			}
		}
	}
	wg.Add(1)
	sem <- struct{}{}
	go func() { defer wg.Done(); defer func() { <-sem }(); checkOne("127.0.0.1") }()

	for _, ipnet := range addrs {
		ip := ipnet.To4()
		if ip == nil {
			continue
		}
		prefix := ip[:3]
		for host := 1; host < 255; host++ {
			addr := net.IPv4(prefix[0], prefix[1], prefix[2], byte(host)).String()
			if addr == ip.String() {
				continue
			}
			wg.Add(1)
			sem <- struct{}{}
			go func(a string) {
				defer wg.Done()
				defer func() { <-sem }()
				checkOne(a)
			}(addr)
		}
	}
	wg.Wait()
	sort.Slice(found, func(i, j int) bool { return found[i].Host < found[j].Host })
	return found, nil
}

// probeHTTP fills a sandbox from an easycode sandbox listener's /probe endpoint.
func probeHTTP(sb *Sandbox) bool {
	url := fmt.Sprintf("http://%s/probe", net.JoinHostPort(sb.Host, strconv.Itoa(sb.Port)))
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return false
	}
	var p struct {
		Arch     string  `json:"arch"`
		CPUs     int     `json:"cpus"`
		OS       string  `json:"os"`
		Hostname string  `json:"hostname"`
		Disk     *struct {
			FreeGB  float64 `json:"free_gb"`
			TotalGB float64 `json:"total_gb"`
		} `json:"disk"`
		RAM *struct {
			FreeMB  int `json:"free_mb"`
			TotalMB int `json:"total_mb"`
		} `json:"ram"`
		Python string    `json:"python"`
		MCP    []MCPSrv `json:"mcp"`
		Skills []string `json:"skills"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
		return false
	}
	if p.Arch == "" && p.CPUs == 0 {
		return false
	}
	sb.Reachable = true
	sb.Error = ""
	sb.Kind = "easycode"
	sb.Arch = p.Arch
	sb.CPUs = p.CPUs
	sb.Python = strings.TrimSpace(strings.TrimPrefix(p.Python, "Python"))
	sb.MCP = p.MCP
	sb.Skills = p.Skills
	if p.Disk != nil {
		sb.DiskFreeG = p.Disk.FreeGB
		sb.DiskTotalG = p.Disk.TotalGB
	}
	if p.RAM != nil {
		sb.RAMFreeM = p.RAM.FreeMB
		sb.RAMTotalM = p.RAM.TotalMB
	}
	sb.LastSeen = time.Now()
	return true
}

// probeCandidate reports a host only when it is really something we can drive:
// an SSH server, or an easycode sandbox listener. A bare open port means nothing
// (the path in front of these machines answers every port).
func probeCandidate(addr string, port int, timeout time.Duration) *Sandbox {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(addr, strconv.Itoa(port)), timeout)
	if err != nil {
		return nil
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 256)

	// HTTP listener? Ask for /health and look for the service name.
	fmt.Fprintf(conn, "GET /health HTTP/1.0\r\nHost: %s\r\n\r\n", addr)
	n, _ := conn.Read(buf)
	text := string(buf[:n])
	if strings.Contains(text, "easycode-sandbox") || (strings.HasPrefix(text, "HTTP/") && strings.Contains(text, "ok")) {
		return &Sandbox{Host: addr, Port: port, Name: addr, Source: "discovered", Reachable: true, Kind: "easycode"}
	}
	if len(text) >= 4 && text[:4] == "SSH-" {
		return &Sandbox{Host: addr, Port: port, Name: addr, Source: "discovered", Reachable: true, Kind: "ssh"}
	}
	return nil
}

// localIPv4s lists the non-loopback IPv4 networks this host sits on.
func localIPv4s() ([]net.IP, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []net.IP
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok {
				if ip4 := ipn.IP.To4(); ip4 != nil {
					out = append(out, ipn.IP)
				}
			}
		}
	}
	return out, nil
}

// Exec runs a shell command on a sandbox and returns its exit code and output.
//
// The transport follows the sandbox kind: an easycode listener takes POST /exec, an
// ssh host takes a remote shell command. Both return the exit code, the stdout and the
// stderr, so a caller never has to guess which one it talked to.
func Exec(sb Sandbox, command string, timeout time.Duration) (int, string, error) {
	if sb.Kind == "easycode" {
		return execHTTP(sb, command, timeout)
	}
	cmd := sshCmd(sb, command)
	type res struct {
		out []byte
		err error
	}
	ch := make(chan res, 1)
	go func() {
		out, err := cmd.CombinedOutput()
		ch <- res{out, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			if ee, ok := r.err.(*exec.ExitError); ok {
				return ee.ExitCode(), string(r.out), nil
			}
			return -1, string(r.out), r.err
		}
		return 0, string(r.out), nil
	case <-time.After(timeout):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		return 124, "", errors.New("command timed out")
	}
}

func execHTTP(sb Sandbox, command string, timeout time.Duration) (int, string, error) {
	body, _ := json.Marshal(map[string]interface{}{
		"command": command,
		"timeout": int(timeout.Seconds()),
	})
	url := fmt.Sprintf("http://%s/exec", net.JoinHostPort(sb.Host, strconv.Itoa(sb.Port)))
	client := &http.Client{Timeout: timeout + 10*time.Second}
	resp, err := client.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		return -1, "", err
	}
	defer resp.Body.Close()
	var out struct {
		Status   string `json:"status"`
		ExitCode int    `json:"exit_code"`
		Stdout   string `json:"stdout"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return -1, "", err
	}
	return out.ExitCode, out.Stdout, nil
}

// AddMCP registers an MCP server on a sandbox by appending it to ~/.easycode/mcp.json.
func AddMCP(sb Sandbox, m MCPSrv) error {
	if m.Name == "" || m.Command == "" {
		return errors.New("mcp needs a name and a command")
	}
	line, err := json.Marshal(m)
	if err != nil {
		return err
	}
	remote := fmt.Sprintf(`mkdir -p "$HOME/.easycode" && printf '%%s\n' %s >> "$HOME/.easycode/mcp.json" && echo MCP_ADDED`,
		shellQuote(string(line)))
	out, err := sshCmd(sb, remote).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %s", briefErr(err), strings.TrimSpace(string(out)))
	}
	return nil
}

// shellQuote wraps s for safe use inside a POSIX shell double-quoted context.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
