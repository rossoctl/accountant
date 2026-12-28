package providerfacts

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
)

// The classes of a provider 4xx answer. The list is fixed and short. A message that matches none of them
// has no class ("").
const (
	// ErrClassPromptTooLong: the prompt alone is over the model's window (PromptTokens, Limit).
	ErrClassPromptTooLong = "prompt_too_long"
	// ErrClassMaxTokensTooLarge: the prompt fits, but the prompt plus the requested output does not
	// (PromptTokens, MaxTokens, Limit). A lower max_tokens is enough.
	ErrClassMaxTokensTooLarge = "max_tokens_too_large"
	// ErrClassRequestTooLarge: the request body is over the provider's byte limit (status 413, or the
	// error type request_too_large). It has no numbers.
	ErrClassRequestTooLarge = "request_too_large"
)

// maxErrorBody bounds the parse. An error body is small, so a larger body is not an error document.
const maxErrorBody = 64 * 1024

// ProviderError is what a host may keep of a provider 4xx answer. Every field is a fixed class, a number
// or the provider's own error type. It holds no part of the message text.
//
// A message can quote tool names, field paths and parts of the input, so it is never kept
// (resp.error_kind is "never the error text" in the events spec). A known message is mapped to a Class,
// and only its numbers are kept.
//
// The events module maps it to the resp.error.* and call.error.* facts with
// events.ErrorClass(pe.Type, pe.Class, pe.PromptTokens, pe.MaxTokens, pe.Limit). This module may not import
// that one, so the host makes the call. The argument order and types follow the fields of this struct.
type ProviderError struct {
	// Type is the provider's error.type (for example invalid_request_error). It is "" when the body names
	// none, or when the value is not a plain lower-case identifier of at most 64 characters.
	Type string
	// Class is one of the ErrClass* values, or "" for an unknown message.
	Class string
	// PromptTokens, MaxTokens and Limit are the numbers of the message. Limit is the model's window in
	// tokens. 0 means that the message does not give the number.
	PromptTokens, MaxTokens, Limit int64
}

// ClassifyProviderError reads the body of an upstream answer. A status outside 400-499, a body that is
// not JSON, or a body over 64 KiB gives the zero value. An unknown 4xx message gives only Type. It reads
// error.type and error.message of the Anthropic error shape, and the flat message of the OpenAI-style
// shape. It never returns the message.
//
// The wordings it knows:
//
//   - `prompt is too long: 203,705 > 200,000`: the Anthropic API on a 400. A variant with the word
//     "tokens" after the first number is read the same way.
//   - `prompt is too long: this model's maximum context length is 8192 tokens, but the prompt contains
//     9000 tokens.` and the variant `... and the prompt contains N tokens, which leaves no room for
//     output.`: an Anthropic-compatible inference frontend.
//   - `... maximum context length is 8192 tokens. However, the request would use 4000 prompt tokens plus
//     5000 requested output tokens (9000 tokens total).`: the same frontend, for a prompt that fits and a
//     max_tokens that does not.
//
// The Anthropic API wording for the last case is not parsed, because no real sample of it is known. It
// gives only Type until a sample exists.
func ClassifyProviderError(status int, body []byte) ProviderError {
	if status < 400 || status > 499 || len(body) > maxErrorBody || !gjson.ValidBytes(body) {
		return ProviderError{}
	}
	var pe ProviderError
	// Only a JSON string counts: gjson's String() on an object gives its raw JSON.
	if t := gjson.GetBytes(body, "error.type"); t.Type == gjson.String && plainIdent.MatchString(t.Str) {
		pe.Type = t.Str
	}
	msg := gjson.GetBytes(body, "error.message")
	if msg.Type != gjson.String {
		msg = gjson.GetBytes(body, "message")
	}
	if msg.Type == gjson.String {
		classifyMessage(&pe, msg.Str)
	}
	if pe.Class == "" && (status == 413 || pe.Type == ErrClassRequestTooLarge) {
		pe.Class = ErrClassRequestTooLarge
	}
	return pe
}

// plainIdent bounds Type to a short lower-case identifier, so a body that puts text in the type field
// leaks none.
var plainIdent = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

var (
	// A number is read up to 15 characters, commas included. A longer number does not match, so the
	// result has only the type. The limit must not be followed by a digit, or by a comma and a digit.
	//
	// prompt is too long: 203,705 > 200,000   |   prompt is too long: 203,705 tokens > 200,000 maximum
	reTooLongPair = regexp.MustCompile(`prompt is too long: ([0-9][0-9,]{0,14}) (?:tokens )?> ([0-9][0-9,]{0,14})(?:[^0-9,]|,[^0-9]|,$|$)`)
	// prompt is too long: this model's maximum context length is L tokens, but the prompt contains N tokens
	// ... and the prompt contains N tokens, which leaves no room for output
	reTooLongCtx = regexp.MustCompile(`^prompt is too long: this model's maximum context length is ([0-9]{1,12}) tokens(?:, but| and) the prompt contains ([0-9]{1,12}) tokens`)
	// ... maximum context length is L tokens. However, the request would use P prompt tokens plus O
	// requested output tokens (T tokens total)
	reMaxTokens = regexp.MustCompile(`maximum context length is ([0-9]{1,12}) tokens\. However, the request would use ([0-9]{1,12}) prompt tokens plus ([0-9]{1,12}) requested output tokens`)
)

// classifyMessage sets Class and the numbers of pe from a known message. It keeps nothing else of msg.
func classifyMessage(pe *ProviderError, msg string) {
	if m := reTooLongPair.FindStringSubmatch(msg); m != nil {
		pe.Class, pe.PromptTokens, pe.Limit = ErrClassPromptTooLong, num(m[1]), num(m[2])
		return
	}
	if m := reTooLongCtx.FindStringSubmatch(msg); m != nil {
		pe.Class, pe.Limit, pe.PromptTokens = ErrClassPromptTooLong, num(m[1]), num(m[2])
		return
	}
	if m := reMaxTokens.FindStringSubmatch(msg); m != nil {
		pe.Class, pe.Limit, pe.PromptTokens, pe.MaxTokens = ErrClassMaxTokensTooLarge, num(m[1]), num(m[2]), num(m[3])
	}
}

// num parses a number with optional thousands commas. A value that does not parse is 0 (unknown).
func num(s string) int64 {
	n, err := strconv.ParseInt(strings.ReplaceAll(s, ",", ""), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}
