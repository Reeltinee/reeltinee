// Package assistanttest fakes the Messages API for the assistant's tests:
// no network, a script of answers, and every request kept to look at.
package assistanttest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// Fake answers each call with Script(n, request): n counts calls from 0.
type Fake struct {
	Script func(n int, req Request) (*anthropic.Message, error)

	mu    sync.Mutex
	calls []Request
}

// Request is a call's parameters, and the same as generic JSON.
type Request struct {
	Params anthropic.MessageNewParams
	JSON   map[string]any
}

// New implements assistant.Messages.
func (f *Fake) New(ctx context.Context, p anthropic.MessageNewParams, _ ...option.RequestOption) (*anthropic.Message, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	req := Request{Params: p, JSON: m}
	f.mu.Lock()
	n := len(f.calls)
	f.calls = append(f.calls, req)
	f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.Script == nil {
		return nil, errors.New("no script")
	}
	return f.Script(n, req)
}

// Calls are the requests so far.
func (f *Fake) Calls() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Request(nil), f.calls...)
}

// Usage is a response's token counts.
type Usage struct{ Input, Output, CacheRead, CacheWrite int64 }

// Block is a response content block, as the API sends it.
type Block map[string]any

// Text is a text block.
func Text(s string) Block { return Block{"type": "text", "text": s} }

// ToolUse is a tool_use block.
func ToolUse(id, name string, input map[string]any) Block {
	return Block{"type": "tool_use", "id": id, "name": name, "input": input}
}

// Message is a response with stop, usage and blocks, decoded as the SDK
// decodes the API's.
func Message(stop string, u Usage, blocks ...Block) *anthropic.Message {
	raw := map[string]any{
		"id": "msg_test", "type": "message", "role": "assistant", "model": "claude-haiku-5-5",
		"content": blocks, "stop_reason": stop, "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": u.Input, "output_tokens": u.Output,
			"cache_read_input_tokens": u.CacheRead, "cache_creation_input_tokens": u.CacheWrite},
	}
	if stop == "refusal" {
		raw["stop_details"] = map[string]any{"type": "refusal", "category": "cyber", "explanation": "test"}
	}
	b, err := json.Marshal(raw)
	if err != nil {
		panic(err)
	}
	var m anthropic.Message
	if err := json.Unmarshal(b, &m); err != nil {
		panic(fmt.Sprintf("decoding a fake message: %v", err))
	}
	return &m
}

// ToolResults are the tool_result blocks of the request's last message,
// by tool_use id: their text, and whether each is an error.
func (r Request) ToolResults() map[string]Result {
	out := map[string]Result{}
	msgs, _ := r.JSON["messages"].([]any)
	if len(msgs) == 0 {
		return out
	}
	last, _ := msgs[len(msgs)-1].(map[string]any)
	blocks, _ := last["content"].([]any)
	for _, b := range blocks {
		m, _ := b.(map[string]any)
		if m["type"] != "tool_result" {
			continue
		}
		res := Result{}
		res.IsError, _ = m["is_error"].(bool)
		switch c := m["content"].(type) {
		case string:
			res.Text = c
		case []any:
			for _, x := range c {
				if xm, ok := x.(map[string]any); ok {
					if t, ok := xm["text"].(string); ok {
						res.Text += t
					}
				}
			}
		}
		id, _ := m["tool_use_id"].(string)
		out[id] = res
	}
	return out
}

// Result is a tool's result.
type Result struct {
	Text    string
	IsError bool
}
