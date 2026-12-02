// Command examplehost is a worked, runnable skeleton of the wiring a provider-API proxy does around
// the accountant and accountant/host libraries. It is about 140 lines and NOT a real proxy: it has
// no network, no real provider body and no host-specific rewriting. It shows the SHAPE of the four
// steps a host repeats for each request, so a new host can copy it instead of reading a real host's
// much larger code. The README beside this file names the real hosts that do this for real.
//
// Run it from the host module:
//
//	cd host && go run ./examplehost
//
// It prices two turns of one thread. Turn 1 writes a prompt prefix to the provider cache. Turn 2
// reads that prefix and the host shrinks one message before it forwards it. The program prints the
// saving the accountant books for the shrink.
package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/rossoctl/accountant"
	"github.com/rossoctl/accountant/host/providerfacts"
	"github.com/rossoctl/accountant/host/record"
	"github.com/rossoctl/accountant/host/usage"
	"github.com/rossoctl/accountant/host/wire"
	"github.com/tidwall/gjson"
)

const (
	model   = "claude-sonnet-4-5"
	session = "demo-session"
	thread  = "main" // the id the library gives the first thread; a host maps its own name onto it.
)

func main() {
	// STEP 0: one Recorder, made once and shared. It holds the Trackers (each thread's state across
	// turns) and the bounded ping/sibling/tier stores. A host keeps one for its whole run.
	rec := record.NewRecorder()
	th := record.ThreadOf(thread, "", false)
	t0 := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)

	// TURN 1: the client sends a two-message prompt with a cache breakpoint on the last message. The
	// host forwards it unchanged, so the provider writes the whole prefix to its cache.
	body1 := messages([]int{2000, 2000})
	resp1 := anthropicUsage(0, 0, 4000) // cache_creation_input_tokens: the provider wrote 4,000 tokens.
	priceTurn(rec, th, t0, body1, body1, nil, resp1)

	// TURN 2: the conversation grew by one large message (8,000 bytes). The host shrinks that message
	// to 1,000 bytes before it forwards it -- a stand-in for whatever a real host's components do.
	t1 := t0.Add(10 * time.Second)
	client2 := messages([]int{2000, 2000, 8000})
	forwarded2 := messages([]int{2000, 2000, 1000})

	// STEP (the host's own rewrite): the host reports the change it made as one accountant.Operation. A
	// real host builds this from its own component output (or from wire.EnvelopeOps for the request
	// envelope); here it is by hand.
	at := accountant.Position{Section: accountant.SectionMessages, Index: 2}
	shrink := accountant.Operation{
		ID: "op-shrink", Kind: accountant.KindRewrite, Operator: "shrink", ChangeID: "shrink:turn2:msg2",
		At: at, SizeBefore: accountant.Size{Bytes: 8000}, SizeAfter: accountant.Size{Bytes: 1000},
	}
	// The provider read the 4,000-token prefix and wrote the shrunk tail (1,000 tokens).
	resp2 := anthropicUsage(0, 4000, 1000)
	res := priceTurn(rec, th, t1, client2, forwarded2, []accountant.Operation{shrink}, resp2)

	// STEP 5: show a real figure. Result.Ops[0] is the shrink; Saved is its tokens per tier. The host
	// turns tokens into money with accountant.Figure and its own rate table; that is out of scope here.
	if len(res.Ops) == 0 {
		fmt.Println("no operation was priced")
		return
	}
	op := res.Ops[0]
	fmt.Printf("operator=%s changeID=%s\n", op.Operator, op.ChangeID)
	fmt.Printf("saved tokens: %+v\n", op.Saved)
	fmt.Printf("checks failed: %d\n", len(res.Checks))
}

// priceTurn runs the four accountant calls for one request and returns the priced Result.
func priceTurn(rec *record.Recorder, th accountant.Thread, at time.Time, client, forwarded []byte,
	ops []accountant.Operation, resp []byte) accountant.Result {

	// STEP 1: Begin, with the client body exactly as it arrived, before any component ran.
	meta := accountant.RequestMeta{RequestID: "req-" + at.Format("150405"), Session: session, Model: model, At: at}
	req := rec.Begin(meta, client)

	// STEP 2: the cache facts the provider's dialect promises. providerfacts.For needs only the wire
	// dialect and whether every cache mark asked for the 1h tier (wire.AllMarksAsk1h over the raw body).
	facts := providerfacts.For(providerfacts.Anthropic, model, wire.AllMarksAsk1h(forwarded))

	// STEP 3: End, with the forwarded body, the thread, the reported operations and the facts.
	rec.End(req, th, forwarded, ops, facts)

	// STEP 4: parse the provider's usage into neutral tiers, then Price. Price gates on the structural
	// reasons a finished request books no figure (a rejected status, several rounds), then computes.
	tiers, _, ok := usage.Parse(gjson.GetBytes(resp, "usage"))
	if !ok {
		fmt.Println("usage block not recognized")
		return accountant.Result{}
	}
	out := rec.Price(req, record.PriceIn{
		Status: 200, Rounds: 1, Session: session, Thread: th.ID,
		Usage: record.Usage{FreshInput: tiers.FreshInput, CacheRead: tiers.CacheRead,
			CacheWrite: tiers.CacheWrite, CacheWrite1h: tiers.CacheWrite1h},
	})
	if !out.Priced {
		fmt.Printf("turn booked no figure: %s\n", out.NoResult)
	}
	return out.Result
}

// messages builds a minimal Anthropic request body: one text message for each size (in bytes), with a
// cache_control breakpoint on the last one.
func messages(sizes []int) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, `{"model":%q,"messages":[`, model)
	for i, n := range sizes {
		if i > 0 {
			b.WriteByte(',')
		}
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		text := fmt.Sprintf("m%d", i) + strings.Repeat(".", n)
		mark := ""
		if i == len(sizes)-1 {
			mark = `,"cache_control":{"type":"ephemeral"}`
		}
		fmt.Fprintf(&b, `{"role":%q,"content":[{"type":"text","text":%q%s}]}`, role, text, mark)
	}
	b.WriteString(`]}`)
	return []byte(b.String())
}

// anthropicUsage builds a minimal provider response usage block, the shape host/usage.Parse reads.
func anthropicUsage(input, cacheRead, cacheWrite int) []byte {
	return []byte(fmt.Sprintf(
		`{"usage":{"input_tokens":%d,"cache_read_input_tokens":%d,"cache_creation_input_tokens":%d}}`,
		input, cacheRead, cacheWrite))
}
