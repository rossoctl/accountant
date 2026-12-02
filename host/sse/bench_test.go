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
// and without blank-line framing. Neither of these actually exercises the heuristic's growing-buffer
// join: every data line here is already a whole JSON value on its own, so cur never grows past one
// line regardless of framing. They stay in place as the ordinary-traffic shape.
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

// benchFragmentedStream builds nEvents events, each one JSON text-delta value of totalSize bytes,
// split into fragSize-byte fragments with NO blank line between fragments: each fragment alone is
// not valid JSON, so Data must join it onto cur and run the whole-JSON heuristic again on the
// grown buffer, which is the path #917's wholeJSONMax cap exists to bound (see sse.go's comment at
// the check). A single blank line ends each event, so the event count stays checkable by blank-line
// framing alone, independent of whether the heuristic ever fires inside the event.
func benchFragmentedStream(nEvents, fragSize, totalSize int) []byte {
	full := `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"` +
		strings.Repeat("a", totalSize) + `"}}`
	var b strings.Builder
	for e := 0; e < nEvents; e++ {
		for i := 0; i < len(full); i += fragSize {
			end := i + fragSize
			if end > len(full) {
				end = len(full)
			}
			b.WriteString("data: ")
			b.WriteString(full[i:end])
			b.WriteByte('\n')
		}
		b.WriteByte('\n') // the blank line that ends this event
	}
	return []byte(b.String())
}

// BenchmarkDataFragmented measures Data over the growing-buffer join the cap bounds: many small
// fragments under wholeJSONMax (so the heuristic runs and re-validates a buffer that grows with
// each fragment, inside the cap), and one case whose total size is past wholeJSONMax (so the cap
// skips the check entirely once cur passes it, and the event is instead read whole off the final
// blank line). Both must stay linear in the number of fragments; removing the cap would make the
// second case, and any run of many sub-cap fragments, cost quadratic in the fragment count.
func BenchmarkDataFragmented(b *testing.B) {
	for _, c := range []struct {
		name                         string
		nEvents, fragSize, totalSize int
	}{
		{"under_cap", 50, 64, 4096},
		{"under_cap_more_fragments", 50, 32, 16384},
		{"past_cap", 2, 1024, 1 << 17}, // totalSize > wholeJSONMax (64 KiB): the cap skips the check
	} {
		raw := benchFragmentedStream(c.nEvents, c.fragSize, c.totalSize)
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				count := 0
				Data(raw, func(_ []byte) bool { count++; return true })
				if count != c.nEvents {
					b.Fatalf("read %d events, want %d", count, c.nEvents)
				}
			}
		})
	}
}
