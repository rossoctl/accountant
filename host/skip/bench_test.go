package skip

import (
	"fmt"
	"strings"
	"testing"
)

// benchResponsesBody builds an OpenAI Responses body with an input array of n items, none of them
// an item_reference. This is the worst case for ServerHeldHistory: its ForEach must walk every
// item before it can answer false. It models a long agent turn whose whole history is inline.
func benchResponsesBody(n int) []byte {
	var b strings.Builder
	b.WriteString(`{"model":"gpt-5.6","input":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_text","text":"turn %d of an ordinary agent session"}]}`, i))
	}
	b.WriteString(`]}`)
	return []byte(b.String())
}

// BenchmarkServerHeldHistory measures ServerHeldHistory over a body with a long input array, the
// path whose cost scales with the turn count. The gjson walk must stay linear in the array length.
func BenchmarkServerHeldHistory(b *testing.B) {
	for _, n := range []int{10, 100, 1000} {
		raw := benchResponsesBody(n)
		b.Run(fmt.Sprintf("items=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if ServerHeldHistory(raw) {
					b.Fatal("no item_reference, want false")
				}
			}
		})
	}
}
