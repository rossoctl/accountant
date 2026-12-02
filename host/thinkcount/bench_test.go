package thinkcount

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// benchThinkStream builds a streamed Anthropic response with n thinking blocks, each a
// content_block_start that carries a short signature, plus a message_delta with the thinking
// tokens. It models a long reasoning turn, so the Collector walks many events and holds one
// strings.Builder per block.
func benchThinkStream(n int) []byte {
	var b strings.Builder
	b.WriteString("event: x\ndata: " + `{"type":"message_start","message":{"usage":{"input_tokens":9,"output_tokens":1}}}` + "\n\n")
	for i := 0; i < n; i++ {
		b.WriteString("event: x\ndata: " +
			fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":{"type":"thinking","thinking":"","signature":"sig%d"}}`, i, i) +
			"\n\n")
	}
	b.WriteString("event: x\ndata: " +
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":400,"output_tokens_details":{"thinking_tokens":300}}}` +
		"\n\n")
	return []byte(b.String())
}

// BenchmarkFromJSON measures FromJSON over a response with many thinking blocks, up to a sizable
// fraction of maxBlocks (4096). The ForEach over content scales with the block count.
func BenchmarkFromJSON(b *testing.B) {
	for _, n := range []int{1, 64, 1000} {
		raw := thinkingBlocksJSON(n, 300)
		b.Run(fmt.Sprintf("blocks=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if r := FromJSON(raw); len(r.Opaques) != n {
					b.Fatalf("read %d opaques, want %d", len(r.Opaques), n)
				}
			}
		})
	}
}

// BenchmarkFromBodyStream measures FromBody over an SSE stream with many thinking blocks. It walks
// every line of the stream and keeps one builder per block.
func BenchmarkFromBodyStream(b *testing.B) {
	for _, n := range []int{1, 64, 1000} {
		raw := benchThinkStream(n)
		b.Run(fmt.Sprintf("blocks=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if r := FromBody("text/event-stream", raw); len(r.Opaques) != n {
					b.Fatalf("read %d opaques, want %d", len(r.Opaques), n)
				}
			}
		})
	}
}

// batchResponse builds a Response of maxRecord distinct signatures, each keyed off base so repeated
// calls insert fresh keys. It is the largest batch one Record call accepts (Countable caps it).
func batchResponse(base int) Response {
	ops := make([]string, maxRecord)
	for i := range ops {
		ops[i] = "sig-" + strconv.Itoa(base) + "-" + strconv.Itoa(i)
	}
	return Response{Opaques: ops, Tokens: 300, HasTokens: true}
}

// BenchmarkTableRecord measures Record under load: each call inserts maxRecord distinct keys, so a
// run past DefaultMax exercises the ring eviction and the map growth, the concurrency-safe path a
// busy host drives.
func BenchmarkTableRecord(b *testing.B) {
	t := NewTable(DefaultMax)
	batches := make([]Response, b.N)
	for i := range batches {
		batches[i] = batchResponse(i)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		t.Record(batches[i])
	}
}

// BenchmarkTableLookup measures Lookup on a table filled to DefaultMax distinct keys. Lookup takes
// the mutex and reads the map; it is the hot path on every request that rebuilds a counted body.
func BenchmarkTableLookup(b *testing.B) {
	t := NewTable(DefaultMax)
	for i := 0; i < DefaultMax/maxRecord+1; i++ {
		t.Record(batchResponse(i))
	}
	key := anyKey(t)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		t.Lookup(key)
	}
}

// anyKey returns some key present in t, so Lookup measures a hit.
func anyKey(t *Table) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k := range t.m {
		return k
	}
	return 0
}
