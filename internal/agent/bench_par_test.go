package agent

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/8dia479/EasyCodeAI/internal/nim"
)

// BenchmarkReadsSerialVsParallel measures the wall clock of the same batch
// run both ways. The tool bodies sleep, which stands in for a filesystem that
// takes real time - the point is the round-trip overhead, not disk speed.
func BenchmarkReadsSerialVsParallel(b *testing.B) {
	ws := newWorkspaceForBench(b)
	mk := func(n int) []nim.ToolCall {
		calls := make([]nim.ToolCall, n)
		for i := range calls {
			calls[i] = toolCall(fmt.Sprintf("id%d", i), "read_file", fmt.Sprintf(`{"path":"f%d.txt"}`, i))
		}
		return calls
	}
	exec := func(ctx context.Context, call nim.ToolCall) toolOutcome {
		time.Sleep(5 * time.Millisecond)
		return toolOutcome{result: "ok"}
	}

	b.Run("serial/8", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			for _, c := range mk(8) {
				exec(context.Background(), c)
			}
		}
	})
	b.Run("parallel/8", func(b *testing.B) {
		a := &Agent{}
		calls := mk(8)
		for i := 0; i < b.N; i++ {
			a.runParallel(context.Background(), calls, seq(8), 4, exec)
		}
	})
	_ = ws
}

func newWorkspaceForBench(b *testing.B) string { return b.TempDir() }
