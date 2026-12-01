package engine

import (
	"regexp"
	"strings"
)

// defaultWindows is the context window of a model, in tokens: what the provider documents as the most that a
// prompt can hold. It is provider knowledge, like a price list. It holds no client or product fact: the
// token count at which some client compacts is the host's to give (RequestMeta.CompactionPoint).
//
// Keys are normalized ids (see normalizeModel). An entry matches one whole id, never a prefix, so a model that
// is not listed has no default and keeps the old behavior: the baseline never compacts (R58).
//
// A model with a 200k window and a larger window behind an opt-in flag is listed at 200k. The smaller
// value compacts the baseline sooner, and that can only lower a saving (R45). A host that runs the larger
// window passes it in RequestMeta.Window.
//
// Source: the providers' model documentation. The values were confirmed by the owner, 2026-12-01. No OpenAI model is listed: their windows have a separate input limit and a price line (design
// §6.2), and a wrong window would be a wrong cap.
var defaultWindows = map[string]int{
	"claude-opus-5":     1_000_000,
	"claude-sonnet-5":   1_000_000,
	"claude-opus-5-5":   1_000_000,
	"claude-sonnet-5-5": 1_000_000,
	"claude-haiku-5-5":  1_000_000,
	"claude-opus-4-5":   200_000,
	"claude-sonnet-4-5": 200_000, // 1M behind an opt-in flag: the smaller value is the safe one
	"claude-haiku-4-5":  200_000,
}

var (
	dateSuffix    = regexp.MustCompile(`-\d{8}$`)
	versionSuffix = regexp.MustCompile(`-v\d+(:\d+)?$`)
)

// normalizeModel reduces an id to the form of defaultWindows: lower case, no "[1m]" mark, no gateway or vendor
// prefix ("aws/", "anthropic/", "us.anthropic."), no Bedrock version ("-v1:0") and no date ("-20250929").
func normalizeModel(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	id = strings.TrimSuffix(id, "[1m]")
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	if i := strings.Index(id, "anthropic."); i >= 0 {
		id = id[i+len("anthropic."):]
	}
	id = versionSuffix.ReplaceAllString(id, "")
	id = dateSuffix.ReplaceAllString(id, "")
	return id
}

// defaultWindow is the listed window of the model, or 0 when the model is not listed.
func (m RequestMeta) defaultWindow() int { return defaultWindows[normalizeModel(m.modelID())] }
