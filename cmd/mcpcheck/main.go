// Command mcpcheck lists the MCP tools a registry can see and optionally calls
// one. It exists so a phone can be asked the same question the daemon asks,
// using the same client code, instead of trusting a shell one-liner.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/8dia479/EasyCodeAI/internal/mcp"
)

func main() {
	reg, err := mcp.LoadRegistry()
	if err != nil {
		fmt.Println("load error:", err)
		os.Exit(1)
	}
	defer reg.Close()

	tools, failed := reg.Tools()
	fmt.Printf("tools: %d\n", len(tools))
	for _, t := range tools {
		fmt.Printf("  [%s] %s\n", t.Server, t.Name)
	}
	for _, f := range failed {
		fmt.Println("  failed:", f)
	}

	// Termux rewrites argv so that argv[1] is the binary's own absolute path
	// ("/data/data/com.termux/files/home/mcpcheck" for a run of ./mcpcheck).
	// Everything the user typed starts at 2. Detect it rather than assume,
	// because the same binary on a desktop does not do this.
	base := 1
	if len(os.Args) > 1 && os.Args[0] != os.Args[1] &&
		strings.HasPrefix(os.Args[1], "/") && strings.HasSuffix(os.Args[1], filepath.Base(os.Args[0])) {
		base = 2
	}
	args := os.Args[base:]
	if len(args) >= 3 {
		server, tool := args[0], args[1]
		params := map[string]interface{}{}
		// The arguments come from a file, not argv. JSON through a shell that
		// is itself reached over ssh loses a layer of quoting no matter which
		// escaping is chosen; a file has no quoting to lose.
		{
			raw, err := os.ReadFile(args[2])
			if err != nil {
				fmt.Println("cannot read args file:", err)
				os.Exit(2)
			}
			if err := json.Unmarshal(raw, &params); err != nil {
				fmt.Println("bad args:", err)
				os.Exit(2)
			}
		}
		out, err := reg.Call(server, tool, params)
		if err != nil {
			fmt.Printf("CALL FAILED: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("CALL OK: %s\n", string(out))
	}
}
