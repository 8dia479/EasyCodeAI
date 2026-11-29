package nim

// On Android, Termux has no /etc/resolv.conf: /etc is a symlink to /system/etc,
// which the app user cannot write, and Go's pure resolver then falls back to
// querying 127.0.0.1 and ::1 - both refused. curl works because Bionic asks the
// system directly.
//
// The fix is to read the nameserver Termux does keep ($PREFIX/etc/resolv.conf)
// and dial DNS ourselves.

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

// dnsServers returns the nameservers worth trying, system files first and
// public resolvers last so a phone with no local config still works.
func dnsServers() []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] || net.ParseIP(s) == nil {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	files := []string{
		os.Getenv("PREFIX") + "/etc/resolv.conf",
		"/data/data/com.termux/files/usr/etc/resolv.conf",
		"/etc/resolv.conf",
		"/system/etc/resolv.conf",
	}
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(fh)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if !strings.HasPrefix(line, "nameserver") {
				continue
			}
			if f := strings.Fields(line); len(f) >= 2 {
				add(f[1])
			}
		}
		fh.Close()
	}
	add("1.1.1.1")
	add("8.8.8.8")
	return out
}

// dial resolves host with our own resolver, then connects. When resolution
// fails the original dialer is used unchanged, so a normal desktop build keeps
// its host file and mDNS behaviour.
func dial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	dialer := &net.Dialer{KeepAlive: 30 * time.Second}
	if err != nil || net.ParseIP(host) != nil {
		return dialer.DialContext(ctx, network, addr)
	}
	ips := resolve(ctx, host)
	if len(ips) == 0 {
		return dialer.DialContext(ctx, network, addr)
	}
	var lastErr error
	for _, ip := range ips {
		c, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip, port))
		if err == nil {
			return c, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// resolve asks each configured nameserver in turn for A records.
func resolve(ctx context.Context, host string) []string {
	r := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var lastErr error
			for _, s := range dnsServers() {
				d := net.Dialer{Timeout: 3 * time.Second}
				c, err := d.DialContext(ctx, "udp", net.JoinHostPort(s, "53"))
				if err == nil {
					return c, nil
				}
				lastErr = err
			}
			return nil, fmt.Errorf("no nameserver reachable: %w", lastErr)
		},
	}
	addrs, err := r.LookupHost(ctx, host)
	if err != nil {
		return nil
	}
	// IPv4 first: the phone's IPv6 route is frequently broken.
	var v4, v6 []string
	for _, a := range addrs {
		if ip := net.ParseIP(a); ip != nil && ip.To4() != nil {
			v4 = append(v4, a)
		} else {
			v6 = append(v6, a)
		}
	}
	return append(v4, v6...)
}
