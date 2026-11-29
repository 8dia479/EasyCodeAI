package tui

import (
	"context"
	"fmt"

	"github.com/8dia479/EasyCodeAI/internal/tools"
)

// portEntry is what /ports prints, filled from the same scanner the agent's
// list_ports tool uses so the two can never disagree.
type portEntry struct {
	Port    int
	Address string
	Process string
	PID     int
}

func (p portEntry) process() string {
	if p.Process == "" {
		if p.PID != 0 {
			return fmt.Sprintf("pid %d", p.PID)
		}
		return "-"
	}
	if p.PID != 0 {
		return fmt.Sprintf("%s (%d)", p.Process, p.PID)
	}
	return p.Process
}

// scanPorts reads the listening table. root is accepted for symmetry with the
// tools registry; the scan itself is machine-wide on purpose.
func scanPorts(root string) ([]portEntry, error) {
	found, err := tools.ScanPorts(context.Background())
	if err != nil {
		return nil, err
	}
	out := make([]portEntry, 0, len(found))
	for _, p := range found {
		out = append(out, portEntry{Port: p.Port, Address: p.Address, Process: p.Process, PID: p.PID})
	}
	return out, nil
}
