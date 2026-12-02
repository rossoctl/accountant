package wire

import (
	"fmt"
	"testing"
)

// benchBody builds an Anthropic-shaped body with n messages, half of them carrying a
// cache_control mark, so the benchmark exercises WithoutCacheMarks's slow path (mark found and
// deleted) as often as its zero-copy fast path.
func benchBody(n int) []byte {
	msgs := ""
	for i := 0; i < n; i++ {
		if i > 0 {
			msgs += ","
		}
		if i%2 == 0 {
			msgs += `{"role":"user","content":"a message of ordinary length, long enough to be realistic"}`
		} else {
			msgs += `{"role":"assistant","content":[{"type":"text","text":"a reply of ordinary length, long enough to be realistic","cache_control":{"type":"ephemeral"}}]}`
		}
	}
	return []byte(`{"model":"claude-opus-4-8","tools":[{"name":"t","description":"a tool, with a modest description"}],` +
		`"system":[{"type":"text","text":"a system prompt of realistic length for an agent session","cache_control":{"type":"ephemeral","ttl":"1h"}}],` +
		`"messages":[` + msgs + `]}`)
}

// BenchmarkParse measures Parse over a body shaped like a real agent turn, at a few sizes.
func BenchmarkParse(b *testing.B) {
	for _, n := range []int{10, 100, 1000} {
		raw := benchBody(n)
		b.Run(fmt.Sprintf("messages=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, _, err := Parse(raw); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
