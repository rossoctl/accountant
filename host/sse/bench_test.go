package sse

import (
	"fmt"
	"strings"
	"testing"
)

// benchStream builds a streamed response of n small data-line events, the shape of a real
// token-by-token response (one small JSON value per event). blank controls the framing:
//   - blank true: a blank line after each event, the ordinary spec framing. Each event flushes on
//     its blank line, so the whole-JSON heuristic never runs.
//   - blank false: no blank line between events. Then Data must tell one event from the next by the
//     whole-JSON heuristic, so this drives the gjson.ValidBytes check on every line. This is the
//     path whose cost must stay linear: a run of events with no blank line must not become
//     quadratic (the check is bounded at wholeJSONMax exactly to stop that).
func benchStream(n int, blank bool) []byte {
	var b strings.Builder
	sep := "\n"
	if blank {
		sep = "\n\n"
	}
	for i := 0; i < n; i++ {
		b.WriteString(fmt.Sprintf(`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"word%d"}}`, i))
		b.WriteString(sep)
	}
	return []byte(b.String())
}

// BenchmarkData measures Data over a streamed response of many small events, at a few sizes, with
// and without blank-line framing. The no-blank case is the pathological one #917 guards: it must
// stay linear in the number of events, not quadratic.
func BenchmarkData(b *testing.B) {
	for _, blank := range []bool{true, false} {
		for _, n := range []int{100, 1000, 2000} {
			raw := benchStream(n, blank)
			name := fmt.Sprintf("events=%d/blank-framed=%t", n, blank)
			b.Run(name, func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					count := 0
					Data(raw, func(_ []byte) bool { count++; return true })
					if count != n {
						b.Fatalf("read %d events, want %d", count, n)
					}
				}
			})
		}
	}
}
