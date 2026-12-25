package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Body is the request that Turn sends. It is also shown to people, so both always agree.
func (m Model) Body(msgs []Message, tools []Tool) map[string]any {
	body := map[string]any{"model": m.Name, "messages": msgs, "stream": true}
	if m.Temperature != nil {
		body["temperature"] = *m.Temperature
	}
	if m.MaxTokens > 0 {
		body["max_tokens"] = m.MaxTokens
	}
	if len(tools) > 0 {
		body["tools"] = Schema(tools)
	}
	return body
}

// Schema describes tools in the function-calling format.
func Schema(tools []Tool) []any {
	ts := []any{}
	for _, t := range tools {
		props, req := map[string]any{}, []string{}
		for k, d := range t.Params {
			props[k] = map[string]string{"type": "string", "description": d}
			req = append(req, k)
		}
		slices.Sort(req)
		ts = append(ts, map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.Desc, "parameters": map[string]any{"type": "object", "properties": props, "required": req}}})
	}
	return ts
}

// Turn sends one request with tools and passes text on while it is written.
// The number is the prompt size counted by the model, or 0 when it does not say.
func (m Model) Turn(ctx context.Context, msgs []Message, tools []Tool, emit func(string)) (Message, int64, error) {
	out := Message{Role: "assistant"}
	b, err := json.Marshal(m.Body(msgs, tools))
	if err != nil {
		return out, 0, err
	}
	rq, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(m.Base, "/")+"/chat/completions", bytes.NewReader(b))
	if err != nil {
		return out, 0, err
	}
	rq.Header.Set("Content-Type", "application/json")
	rq.Header.Set("Accept", "text/event-stream")
	if m.Key != "" {
		rq.Header.Set("Authorization", "Bearer "+m.Key)
	}
	rs, err := Client(m.AllowPrivate, 3*time.Minute).Do(rq)
	if err != nil {
		return out, 0, fmt.Errorf("model request failed: %w", err)
	}
	defer rs.Body.Close()
	if rs.StatusCode != 200 {
		raw, _ := io.ReadAll(io.LimitReader(rs.Body, 4096))
		return out, 0, fmt.Errorf("model returned %d: %s", rs.StatusCode, cut(string(raw), 300))
	}
	type piece struct {
		Content   string
		ToolCalls []struct {
			Index *int
			ToolCall
		} `json:"tool_calls"`
	}
	type packet struct {
		Choices []struct{ Delta, Message piece }
		Usage   struct {
			Prompt int64 `json:"prompt_tokens"`
		}
	}
	var text strings.Builder
	var prompt int64
	add := func(p piece) {
		if p.Content != "" && text.Len() < 60000 {
			text.WriteString(p.Content)
			emit(p.Content)
		}
		for n, c := range p.ToolCalls {
			i := n
			if c.Index != nil {
				i = *c.Index
			} else if c.ID != "" && len(out.ToolCalls) > n {
				i = len(out.ToolCalls) // servers without an index send complete calls
			}
			if i < 0 || i > 31 {
				continue
			}
			for len(out.ToolCalls) <= i {
				out.ToolCalls = append(out.ToolCalls, ToolCall{Type: "function"})
			}
			t := &out.ToolCalls[i]
			if c.ID != "" {
				t.ID = c.ID
			}
			if c.Function.Name != "" {
				t.Function.Name = c.Function.Name
			}
			if len(t.Function.Arguments) < 200000 {
				t.Function.Arguments += c.Function.Arguments
			}
		}
	}
	finish := func() (Message, int64, error) {
		out.Content = strings.TrimSpace(text.String())
		out.ToolCalls = slices.DeleteFunc(out.ToolCalls, func(t ToolCall) bool { return t.Function.Name == "" })
		for i := range out.ToolCalls {
			if out.ToolCalls[i].ID == "" {
				out.ToolCalls[i].ID = fmt.Sprintf("call_%d_%d", time.Now().UnixNano(), i)
			}
			if !json.Valid([]byte(out.ToolCalls[i].Function.Arguments)) {
				out.ToolCalls[i].Function.Arguments = "{}"
			}
		}
		if out.Content == "" && len(out.ToolCalls) == 0 {
			return out, prompt, errors.New("model returned an empty answer")
		}
		return out, prompt, nil
	}
	if !strings.Contains(rs.Header.Get("Content-Type"), "event-stream") {
		// some servers ignore the stream option
		var p packet
		if err := json.NewDecoder(io.LimitReader(rs.Body, 8<<20)).Decode(&p); err != nil || len(p.Choices) == 0 {
			return out, 0, errors.New("model returned an unreadable answer")
		}
		prompt = p.Usage.Prompt
		add(p.Choices[0].Message)
		return finish()
	}
	sc := bufio.NewScanner(io.LimitReader(rs.Body, 16<<20))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		d, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue
		}
		if d = strings.TrimSpace(d); d == "[DONE]" {
			break
		}
		var p packet
		if json.Unmarshal([]byte(d), &p) != nil {
			continue
		}
		if p.Usage.Prompt > 0 {
			prompt = p.Usage.Prompt
		}
		if len(p.Choices) > 0 {
			add(p.Choices[0].Delta)
		}
	}
	if err := sc.Err(); err != nil {
		out.Content, out.ToolCalls = strings.TrimSpace(text.String()), nil
		return out, prompt, fmt.Errorf("the answer was interrupted: %w", err)
	}
	return finish()
}

// Embed turns texts into vectors.
func (m Model) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	b, err := json.Marshal(map[string]any{"model": m.Name, "input": texts})
	if err != nil {
		return nil, err
	}
	rq, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(m.Base, "/")+"/embeddings", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	rq.Header.Set("Content-Type", "application/json")
	if m.Key != "" {
		rq.Header.Set("Authorization", "Bearer "+m.Key)
	}
	rs, err := Client(m.AllowPrivate, 15*time.Second).Do(rq)
	if err != nil {
		return nil, fmt.Errorf("embeddings request failed: %w", err)
	}
	defer rs.Body.Close()
	if rs.StatusCode != 200 {
		return nil, fmt.Errorf("embeddings endpoint returned %d", rs.StatusCode)
	}
	var x struct {
		Data []struct {
			Index     int
			Embedding []float32
		}
	}
	if err := json.NewDecoder(io.LimitReader(rs.Body, 32<<20)).Decode(&x); err != nil {
		return nil, errors.New("embeddings endpoint returned an unreadable answer")
	}
	out := make([][]float32, len(texts))
	for _, d := range x.Data {
		if d.Index >= 0 && d.Index < len(out) {
			out[d.Index] = d.Embedding
		}
	}
	for _, v := range out {
		if len(v) == 0 || len(v) > 8192 {
			return nil, errors.New("embeddings endpoint returned an incomplete answer")
		}
	}
	return out, nil
}
