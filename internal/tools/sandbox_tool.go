package tools

// Sandbox tools let the model work on another machine - a phone over ssh, a daemon
// over HTTP - using the same registry it uses for local files.
//
// The active sandbox is what the user selected; these two tools never pick one on
// their own initiative, they only act on the selection or on an explicit name.

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/8dia479/EasyCodeAI/internal/sandbox"
)

func runOnSandbox(command, which string) (string, error) {
	st, err := sandbox.Open()
	if err != nil {
		return "", err
	}
	name := which
	if name == "" {
		name = st.Active
	}
	if name == "" {
		return "", fmt.Errorf("no sandbox selected - run /connect first")
	}
	sb, ok := st.Get(name)
	if !ok {
		return "", fmt.Errorf("no sandbox named %q", name)
	}
	code, out, err := sandbox.Exec(*sb, command, 300*time.Second)
	if err != nil && out == "" {
		return "", fmt.Errorf("%s: %w", sb.Name, err)
	}
	return fmt.Sprintf("sandbox=%s host=%s arch=%s exit=%d\n%s", sb.Name, sb.Host, sb.Arch, code, out), nil
}

func sandboxAction(action, which string) (string, error) {
	st, err := sandbox.Open()
	if err != nil {
		return "", err
	}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "switch", "select", "use":
		if which == "" {
			return "", fmt.Errorf("name is required for switch")
		}
		if _, ok := st.Get(which); !ok {
			return "", fmt.Errorf("no sandbox named %q", which)
		}
		if err := st.SetActive(which); err != nil {
			return "", err
		}
		return fmt.Sprintf("active sandbox is now %s", which), nil

	case "list", "":
		all := st.Sandboxes
		sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })
		var b strings.Builder
		fmt.Fprintf(&b, "%-16s %-24s %-9s %4s %10s %10s\n",
			"NAME", "ADDRESS", "ARCH", "CPU", "RAM FREE", "DISK FREE")
		for _, sb := range all {
			mark := " "
			if sb.Name == st.Active {
				mark = "*"
			}
			fmt.Fprintf(&b, "%s %-16s %-24s %-9s %4d %7d MB %7.1f GB\n", mark, sb.Name,
				fmt.Sprintf("%s:%d", sb.Host, sb.Port), sb.Arch, sb.CPUs,
				sb.RAMFreeM, sb.DiskFreeG)
		}
		if len(all) == 0 {
			b.WriteString("(none - run /connect)\n")
		}
		return b.String(), nil
	}
	return "", fmt.Errorf("unknown action %q (list, switch)", action)
}
