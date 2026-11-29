package tui

// Exported helpers for the headless server.
//
// The daemon has no TUI Model but needs the same port scan; rather than copy the
// logic (and let the two disagree about what "listening" means), it borrows it.

// PortRow is one listening port, flattened for JSON.
type PortRow struct {
	Port    int    `json:"port"`
	Process string `json:"process"`
	Hint    string `json:"hint,omitempty"`
}

// ScanPorts lists what is listening, in the daemon's shape.
func ScanPorts(root string) []PortRow {
	entries, err := scanPorts(root)
	if err != nil {
		return nil
	}
	out := make([]PortRow, 0, len(entries))
	for _, e := range entries {
		row := PortRow{Port: e.Port, Process: e.process(), Hint: portHint(e.Port)}
		out = append(out, row)
	}
	return out
}
