package ai

// Client minimi (senza SDK, come per MCP) per Anthropic Messages e per le chat completions compatibili OpenAI,
// entrambi in streaming: il testo arriva al chiamante man mano (onText) e il messaggio completo alla fine.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
)

const (
	maxTokens   = 4096
	maxResponse = 8 << 20
)

// Nessun timeout globale (taglierebbe le risposte lunghe): la durata la limita il context del chiamante.
// Redirects are disabled so API keys (especially Anthropic's x-api-key) are never forwarded to another origin.
var httpClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type ToolCall struct {
	ID, Name string
	Args     json.RawMessage
}

type ToolResult struct {
	CallID, Text string
	IsError      bool
}

// Message è neutro rispetto al provider. Role: "user", "assistant" (Text e/o Calls) o "tool" (Results).
type Message struct {
	Role    string
	Text    string
	Calls   []ToolCall
	Results []ToolResult
}

type Tool struct {
	Name, Description string
	Schema            map[string]any
}

// Complete chiede al modello il prossimo messaggio dell'assistente. onText (può essere nil) riceve ogni pezzo di testo appena arriva.
func Complete(ctx context.Context, c Config, system string, msgs []Message, tools []Tool, onText func(string)) (Message, error) {
	if onText == nil {
		onText = func(string) {}
	}
	if c.Provider == ProviderAnthropic {
		return anthropic(ctx, c, system, msgs, tools, onText)
	}
	return openai(ctx, c, system, msgs, tools, onText)
}

// postStream invia il JSON e restituisce il corpo da leggere; gli errori non contengono mai la chiave.
func postStream(ctx context.Context, url string, headers map[string]string, body any) (io.ReadCloser, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach the model endpoint: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		out, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		msg := strings.TrimSpace(string(out))
		if len(msg) > 300 {
			msg = msg[:300] + "…"
		}
		return nil, fmt.Errorf("model endpoint returned HTTP %d: %s", resp.StatusCode, msg)
	}
	return resp.Body, nil
}

// readSSE chiama fn per ogni riga "data:" fino a "[DONE]" o alla fine del flusso.
func readSSE(r io.Reader, fn func(data []byte) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), maxResponse)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue
		}
		if data = strings.TrimSpace(data); data == "[DONE]" {
			return nil
		}
		if err := fn([]byte(data)); err != nil {
			return err
		}
	}
	return sc.Err()
}

// --- Anthropic --------------------------------------------------------------------------------------------

func anthropic(ctx context.Context, c Config, system string, msgs []Message, tools []Tool, onText func(string)) (Message, error) {
	type block = map[string]any
	var wire []map[string]any
	for _, m := range msgs {
		var out []block
		switch m.Role {
		case "user":
			wire = append(wire, map[string]any{"role": "user", "content": m.Text})
		case "assistant":
			if m.Text != "" {
				out = append(out, block{"type": "text", "text": m.Text})
			}
			for _, tc := range m.Calls {
				out = append(out, block{"type": "tool_use", "id": tc.ID, "name": tc.Name, "input": rawOrEmpty(tc.Args)})
			}
			wire = append(wire, map[string]any{"role": "assistant", "content": out})
		case "tool":
			for _, r := range m.Results {
				out = append(out, block{"type": "tool_result", "tool_use_id": r.CallID, "content": r.Text, "is_error": r.IsError})
			}
			wire = append(wire, map[string]any{"role": "user", "content": out})
		}
	}
	wt := make([]map[string]any, len(tools))
	for i, t := range tools {
		wt[i] = map[string]any{"name": t.Name, "description": t.Description, "input_schema": t.Schema}
	}
	body, err := postStream(ctx, c.BaseURL+"/v1/messages",
		map[string]string{"x-api-key": c.APIKey, "anthropic-version": "2023-06-01"},
		map[string]any{"model": c.Model, "max_tokens": maxTokens, "system": system, "messages": wire, "tools": wt, "stream": true})
	if err != nil {
		return Message{}, err
	}
	defer body.Close()

	type blk struct {
		typ, id, name string
		text, args    strings.Builder
	}
	blocks := map[int]*blk{}
	err = readSSE(io.LimitReader(body, maxResponse), func(data []byte) error {
		var ev struct {
			Type         string
			Index        int
			ContentBlock struct{ Type, ID, Name string } `json:"content_block"`
			Delta        struct {
				Type, Text  string
				PartialJSON string `json:"partial_json"`
			}
			Error struct{ Message string }
		}
		if err := json.Unmarshal(data, &ev); err != nil {
			return nil // riga non JSON: ignorata
		}
		switch ev.Type {
		case "content_block_start":
			blocks[ev.Index] = &blk{typ: ev.ContentBlock.Type, id: ev.ContentBlock.ID, name: ev.ContentBlock.Name}
		case "content_block_delta":
			b := blocks[ev.Index]
			if b == nil {
				return nil
			}
			if ev.Delta.Type == "text_delta" {
				b.text.WriteString(ev.Delta.Text)
				onText(ev.Delta.Text)
			} else if ev.Delta.Type == "input_json_delta" {
				b.args.WriteString(ev.Delta.PartialJSON)
			}
		case "error":
			return fmt.Errorf("model endpoint error: %s", ev.Error.Message)
		}
		return nil
	})
	if err != nil {
		return Message{}, err
	}
	idx := make([]int, 0, len(blocks))
	for i := range blocks {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	res := Message{Role: "assistant"}
	for _, i := range idx {
		b := blocks[i]
		switch b.typ {
		case "text":
			res.Text += b.text.String()
		case "tool_use":
			res.Calls = append(res.Calls, ToolCall{b.id, b.name, json.RawMessage(b.args.String())})
		}
	}
	return res, nil
}

// --- OpenAI-compatibile -----------------------------------------------------------------------------------

func openai(ctx context.Context, c Config, system string, msgs []Message, tools []Tool, onText func(string)) (Message, error) {
	wire := []map[string]any{{"role": "system", "content": system}}
	for _, m := range msgs {
		switch m.Role {
		case "user":
			wire = append(wire, map[string]any{"role": "user", "content": m.Text})
		case "assistant":
			am := map[string]any{"role": "assistant", "content": m.Text}
			var calls []map[string]any
			for _, tc := range m.Calls {
				calls = append(calls, map[string]any{"id": tc.ID, "type": "function",
					"function": map[string]any{"name": tc.Name, "arguments": string(rawOrEmpty(tc.Args))}})
			}
			if calls != nil {
				am["tool_calls"] = calls
			}
			wire = append(wire, am)
		case "tool":
			for _, r := range m.Results {
				wire = append(wire, map[string]any{"role": "tool", "tool_call_id": r.CallID, "content": r.Text})
			}
		}
	}
	wt := make([]map[string]any, len(tools))
	for i, t := range tools {
		wt[i] = map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.Description, "parameters": t.Schema}}
	}
	hdr := map[string]string{}
	if c.APIKey != "" {
		hdr["Authorization"] = "Bearer " + c.APIKey
	}
	body, err := postStream(ctx, c.BaseURL+"/chat/completions", hdr,
		map[string]any{"model": c.Model, "messages": wire, "tools": wt, "stream": true})
	if err != nil {
		return Message{}, err
	}
	defer body.Close()

	res := Message{Role: "assistant"}
	var args []*strings.Builder
	err = readSSE(io.LimitReader(body, maxResponse), func(data []byte) error {
		var ev struct {
			Choices []struct {
				Delta struct {
					Content   string
					ToolCalls []struct {
						Index    int
						ID       string
						Function struct{ Name, Arguments string }
					} `json:"tool_calls"`
				}
			}
			Error struct{ Message string }
		}
		if err := json.Unmarshal(data, &ev); err != nil {
			return nil
		}
		if ev.Error.Message != "" {
			return fmt.Errorf("model endpoint error: %s", ev.Error.Message)
		}
		for _, ch := range ev.Choices {
			if ch.Delta.Content != "" {
				res.Text += ch.Delta.Content
				onText(ch.Delta.Content)
			}
			for _, tc := range ch.Delta.ToolCalls {
				i := tc.Index
				if i < 0 || i >= 64 {
					return fmt.Errorf("invalid tool call index %d", i)
				}
				// alcuni server (Ollama) mandano ogni chiamata intera, con lo stesso indice
				if tc.ID != "" && i < len(res.Calls) && res.Calls[i].ID != "" && res.Calls[i].ID != tc.ID {
					i = len(res.Calls)
				}
				for len(res.Calls) <= i {
					res.Calls = append(res.Calls, ToolCall{})
					args = append(args, &strings.Builder{})
				}
				if tc.ID != "" {
					res.Calls[i].ID = tc.ID
				}
				if tc.Function.Name != "" {
					res.Calls[i].Name = tc.Function.Name
				}
				args[i].WriteString(tc.Function.Arguments)
			}
		}
		return nil
	})
	if err != nil {
		return Message{}, err
	}
	for i := range res.Calls {
		res.Calls[i].Args = json.RawMessage(args[i].String())
		if res.Calls[i].ID == "" {
			res.Calls[i].ID = fmt.Sprintf("call_%d", i)
		}
	}
	return res, nil
}

func rawOrEmpty(r json.RawMessage) json.RawMessage {
	if len(r) == 0 {
		return json.RawMessage("{}")
	}
	return r
}
