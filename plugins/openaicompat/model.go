// Package openaicompat is an ADK model.LLM over an OpenAI-compatible Chat Completions API: a
// hosted inference service, a gateway, or a local server (vLLM, llama.cpp, Ollama). It may be the
// primary backend (LLM_PRIMARY_PROVIDER=openai_compat) or the secondary one, which llm.Provider
// routes a request to only when the call's policy allows a second processor (as the primary's
// stand-in, or first with the primary as stand-in when the policy prefers it).
//
// Reasoning models behind this API put their chain of thought into reasoning_content or inline
// <think> tags; both are discarded and never reach callers or logs. When the caller asked for
// JSON, markdown fences and prose around the object are dropped too (DeepSeek-class models add
// them despite response_format), and an endpoint that rejects the json_schema response format
// (HTTP 400) is asked once more with json_object plus the schema in the system prompt.
package openaicompat

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/adk/model"
	"google.golang.org/genai"

	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// ProviderName labels this adapter's responses and metrics; it is also its registry id. Before
// 2026-12 it was "tokenfactory" (llm.CanonicalProvider still reads that).
const ProviderName = llm.ProviderOpenAICompat

// DefaultMaxTokens caps the completion budget. Reasoning models spend this same budget on hidden
// reasoning first; with a provider default of 8192 a long answer can burn it all and return
// finish_reason "length" with empty content.
const DefaultMaxTokens = 16000

// maxAttempts bounds retries of 429 and 5xx answers.
const maxAttempts = 3

// Model is one model on an OpenAI-compatible endpoint.
type Model struct {
	apiKey          string
	modelID         string
	baseURL         string
	maxTokens       int
	reasoningEffort string
	backoff         time.Duration
	http            *http.Client
}

// Option configures a Model.
type Option func(*Model)

// WithMaxTokens overrides the completion budget.
func WithMaxTokens(n int) Option {
	return func(m *Model) {
		if n > 0 {
			m.maxTokens = n
		}
	}
}

// WithReasoningEffort sets reasoning_effort ("low"/"medium"/"high"); empty omits the field for
// models that reject it.
func WithReasoningEffort(effort string) Option {
	return func(m *Model) { m.reasoningEffort = effort }
}

// WithHTTPClient replaces the HTTP client (timeouts, tests).
func WithHTTPClient(c *http.Client) Option {
	return func(m *Model) { m.http = c }
}

// WithBackoff sets the first retry delay; it doubles per attempt. Tests set it near zero.
func WithBackoff(d time.Duration) Option {
	return func(m *Model) { m.backoff = d }
}

// New builds a model. baseURL is the API root including /v1.
func New(apiKey, modelID, baseURL string, opts ...Option) *Model {
	m := &Model{
		apiKey:    apiKey,
		modelID:   modelID,
		baseURL:   strings.TrimRight(baseURL, "/"),
		maxTokens: DefaultMaxTokens,
		backoff:   2 * time.Second,
		// Long reasoning generations have been observed past 130 s.
		http: &http.Client{Timeout: 300 * time.Second},
	}
	for _, o := range opts {
		o(m)
	}
	return m
}

// Builder returns an llm.Builder making models on the same endpoint with the same options.
func Builder(apiKey, baseURL string, opts ...Option) llm.Builder {
	return func(modelID string) model.LLM { return New(apiKey, modelID, baseURL, opts...) }
}

// Name is the model id.
func (m *Model) Name() string { return m.modelID }

// GenerateContent answers with one final response; stream is ignored.
func (m *Model) GenerateContent(ctx context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		yield(m.generate(ctx, req))
	}
}

// --- wire types ---

type message struct {
	Role string `json:"role"`
	// Content is a string, or a list of parts when the message carries images.
	Content any `json:"content,omitempty"`
	// Name carries the function name on a role:"tool" message: stricter models (Kimi) reject the
	// result without it.
	Name       string     `json:"name,omitempty"`
	ToolCalls  []toolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type contentPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *imageURL `json:"image_url,omitempty"`
}

type imageURL struct {
	URL string `json:"url"`
}

type toolCall struct {
	ID       string   `json:"id"`
	Type     string   `json:"type"`
	Function function `json:"function"`
}

type function struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type toolDef struct {
	Type     string      `json:"type"`
	Function toolFuncDef `json:"function"`
}

type toolFuncDef struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Parameters  any    `json:"parameters,omitempty"`
}

type responseFormat struct {
	Type       string      `json:"type"`
	JSONSchema *jsonSchema `json:"json_schema,omitempty"`
}

type jsonSchema struct {
	Name   string `json:"name"`
	Schema any    `json:"schema"`
	Strict bool   `json:"strict"`
}

type request struct {
	Model           string          `json:"model"`
	Messages        []message       `json:"messages"`
	Tools           []toolDef       `json:"tools,omitempty"`
	MaxTokens       int             `json:"max_tokens,omitempty"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
	ResponseFormat  *responseFormat `json:"response_format,omitempty"`
}

type response struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content   string     `json:"content"`
			ToolCalls []toolCall `json:"tool_calls"`
			// reasoning_content / reasoning are deliberately not decoded: they must never
			// reach users.
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens        int64 `json:"prompt_tokens"`
		CompletionTokens    int64 `json:"completion_tokens"`
		PromptTokensDetails struct {
			CachedTokens int64 `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
}

// StatusError is a non-2xx answer. The body is not kept: providers echo request content in
// error messages, and errors end up in logs.
type StatusError struct {
	Model      string
	StatusCode int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("openai-compat %s: HTTP %d", e.Model, e.StatusCode)
}

func (m *Model) generate(ctx context.Context, req *model.LLMRequest) (*model.LLMResponse, error) {
	msgs, err := convertMessages(req)
	if err != nil {
		return nil, fmt.Errorf("openai-compat %s: %w", m.modelID, err)
	}
	body := request{
		Model:           m.modelID,
		Messages:        msgs,
		Tools:           convertTools(req),
		MaxTokens:       m.maxTokens,
		ReasoningEffort: m.reasoningEffort,
	}
	if req.Config != nil {
		if req.Config.MaxOutputTokens > 0 {
			body.MaxTokens = int(req.Config.MaxOutputTokens)
		}
		body.ResponseFormat = responseFormatOf(req.Config)
	}
	resp, err := m.send(ctx, body)
	var se *StatusError
	if errors.As(err, &se) && se.StatusCode == http.StatusBadRequest && body.ResponseFormat != nil &&
		body.ResponseFormat.Type == "json_schema" {
		resp, err = m.send(ctx, downgradeToJSONObject(body))
	}
	if err != nil {
		return nil, err
	}
	return m.convertResponse(resp, body.MaxTokens, body.ResponseFormat != nil)
}

// downgradeToJSONObject asks for json_object instead of json_schema and states the schema in the
// system prompt, for models whose endpoint does not support constrained decoding.
func downgradeToJSONObject(body request) request {
	schema, _ := json.Marshal(body.ResponseFormat.JSONSchema.Schema)
	note := "Answer with one JSON object only, no markdown and no prose, that validates against this JSON schema:\n" + string(schema)
	msgs := slices.Clone(body.Messages)
	if len(msgs) > 0 && msgs[0].Role == "system" {
		text, _ := msgs[0].Content.(string)
		msgs[0].Content = text + "\n\n" + note
	} else {
		msgs = append([]message{{Role: "system", Content: note}}, msgs...)
	}
	body.Messages = msgs
	body.ResponseFormat = &responseFormat{Type: "json_object"}
	return body
}

// send posts body, retrying 429 and 5xx answers with backoff.
func (m *Model) send(ctx context.Context, body request) (*response, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	backoff := m.backoff
	var lastErr error
	for attempt := range maxAttempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff):
			}
			backoff *= 2
		}
		resp, err := m.do(ctx, data)
		if err == nil {
			return resp, nil
		}
		lastErr = err
		var se *StatusError
		if !errors.As(err, &se) || (se.StatusCode != http.StatusTooManyRequests && se.StatusCode < 500) {
			return nil, err
		}
	}
	return nil, fmt.Errorf("openai-compat %s: %d attempts: %w", m.modelID, maxAttempts, lastErr)
}

func (m *Model) do(ctx context.Context, data []byte) (*response, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, m.baseURL+"/chat/completions", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	// A local server often needs no key; then no Authorization header at all.
	if m.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+m.apiKey)
	}
	resp, err := m.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("openai-compat %s: %w", m.modelID, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return nil, &StatusError{Model: m.modelID, StatusCode: resp.StatusCode}
	}
	var out response
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("openai-compat %s: decode response: %w", m.modelID, err)
	}
	return &out, nil
}

// responseFormatOf asks for JSON that follows the caller's schema, as Claude's structured output
// does; servers that do not support OpenAI's json_schema response format get json_object instead
// (see the 400 retry).
func responseFormatOf(cfg *genai.GenerateContentConfig) *responseFormat {
	var schema any
	switch {
	case cfg.ResponseJsonSchema != nil:
		schema = cfg.ResponseJsonSchema
	case cfg.ResponseSchema != nil:
		schema = schemaToMap(cfg.ResponseSchema)
	case cfg.ResponseMIMEType == "application/json":
		return &responseFormat{Type: "json_object"}
	default:
		return nil
	}
	return &responseFormat{Type: "json_schema", JSONSchema: &jsonSchema{Name: "answer", Schema: schema, Strict: true}}
}

// convertMessages builds the chat history. All calls of one model content become one assistant
// message, followed by their tool results, as the API requires.
func convertMessages(req *model.LLMRequest) ([]message, error) {
	var msgs []message
	if req.Config != nil && req.Config.SystemInstruction != nil {
		if text := joinText(req.Config.SystemInstruction.Parts); text != "" {
			msgs = append(msgs, message{Role: "system", Content: text})
		}
	}
	for _, c := range req.Contents {
		if c == nil {
			continue
		}
		if c.Role == genai.RoleModel {
			am := message{Role: "assistant"}
			if text := joinText(c.Parts); text != "" {
				am.Content = text
			}
			for _, p := range c.Parts {
				if p != nil && p.FunctionCall != nil {
					args, _ := json.Marshal(p.FunctionCall.Args)
					if p.FunctionCall.Args == nil {
						args = []byte("{}")
					}
					am.ToolCalls = append(am.ToolCalls, toolCall{ID: p.FunctionCall.ID, Type: "function",
						Function: function{Name: p.FunctionCall.Name, Arguments: string(args)}})
				}
			}
			if am.Content != nil || len(am.ToolCalls) > 0 {
				msgs = append(msgs, am)
			}
			continue
		}
		var parts []contentPart
		hasImage := false
		for _, p := range c.Parts {
			switch {
			case p == nil || p.Thought:
			case p.FunctionResponse != nil:
				out, _ := json.Marshal(p.FunctionResponse.Response)
				msgs = append(msgs, message{Role: "tool", Content: string(out), Name: p.FunctionResponse.Name, ToolCallID: p.FunctionResponse.ID})
			case p.InlineData != nil:
				switch p.InlineData.MIMEType {
				case "image/jpeg", "image/png", "image/gif", "image/webp":
					hasImage = true
					parts = append(parts, contentPart{Type: "image_url", ImageURL: &imageURL{
						URL: "data:" + p.InlineData.MIMEType + ";base64," + base64.StdEncoding.EncodeToString(p.InlineData.Data)}})
				default:
					// PDFs have no OpenAI-compatible input form; failing loudly beats answering
					// without the document.
					return nil, fmt.Errorf("unsupported attachment type %s", p.InlineData.MIMEType)
				}
			case p.Text != "":
				parts = append(parts, contentPart{Type: "text", Text: p.Text})
			}
		}
		if len(parts) == 0 {
			continue
		}
		if hasImage {
			msgs = append(msgs, message{Role: "user", Content: parts})
			continue
		}
		var b strings.Builder
		for i, p := range parts {
			if i > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString(p.Text)
		}
		msgs = append(msgs, message{Role: "user", Content: b.String()})
	}
	return msgs, nil
}

func joinText(parts []*genai.Part) string {
	var texts []string
	for _, p := range parts {
		if p != nil && !p.Thought && p.Text != "" {
			texts = append(texts, p.Text)
		}
	}
	return strings.Join(texts, "\n\n")
}

// convertTools takes ADK function tools (ParametersJsonSchema) and genai.Schema declarations.
func convertTools(req *model.LLMRequest) []toolDef {
	if req.Config == nil {
		return nil
	}
	var tools []toolDef
	for _, t := range req.Config.Tools {
		if t == nil {
			continue
		}
		for _, fd := range t.FunctionDeclarations {
			if fd == nil {
				continue
			}
			var params any
			switch {
			case fd.ParametersJsonSchema != nil:
				params = fd.ParametersJsonSchema
			default:
				params = schemaToMap(fd.Parameters)
			}
			tools = append(tools, toolDef{Type: "function", Function: toolFuncDef{Name: fd.Name, Description: fd.Description, Parameters: params}})
		}
	}
	return tools
}

func schemaToMap(s *genai.Schema) map[string]any {
	if s == nil {
		return map[string]any{"type": "object", "properties": map[string]any{}}
	}
	result := map[string]any{}
	if s.Type != "" {
		result["type"] = strings.ToLower(string(s.Type))
	}
	if s.Description != "" {
		result["description"] = s.Description
	}
	if len(s.Required) > 0 {
		result["required"] = s.Required
	}
	if s.Properties != nil {
		props := map[string]any{}
		for k, v := range s.Properties {
			props[k] = schemaToMap(v)
		}
		result["properties"] = props
	}
	if s.Items != nil {
		result["items"] = schemaToMap(s.Items)
	}
	if len(s.Enum) > 0 {
		result["enum"] = s.Enum
	}
	return result
}

func (m *Model) convertResponse(r *response, maxTokens int, wantJSON bool) (*model.LLMResponse, error) {
	if len(r.Choices) == 0 {
		return nil, fmt.Errorf("openai-compat %s: no choices in response", m.modelID)
	}
	choice := r.Choices[0]
	text := answerText(choice.Message.Content, wantJSON)

	// A reasoning model that hits the cap before an answer returns "length" with empty content:
	// report it plainly so the caller (and Fallback) see a reason, not a blank completion.
	if choice.FinishReason == "length" && text == "" && len(choice.Message.ToolCalls) == 0 {
		return nil, fmt.Errorf("openai-compat %s: the %d-token budget ran out before an answer", m.modelID, maxTokens)
	}

	content := &genai.Content{Role: genai.RoleModel}
	if text != "" {
		content.Parts = append(content.Parts, genai.NewPartFromText(text))
	}
	for i, tc := range choice.Message.ToolCalls {
		args := map[string]any{}
		if strings.TrimSpace(tc.Function.Arguments) != "" {
			if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
				return nil, fmt.Errorf("openai-compat %s: tool call %s: arguments are not JSON: %w", m.modelID, tc.Function.Name, err)
			}
		}
		id := tc.ID
		if id == "" {
			id = "call_" + strconv.Itoa(i)
		}
		content.Parts = append(content.Parts, &genai.Part{FunctionCall: &genai.FunctionCall{ID: id, Name: tc.Function.Name, Args: args}})
	}

	resp := &model.LLMResponse{Content: content, TurnComplete: true, ModelVersion: m.modelID}
	switch choice.FinishReason {
	case "stop", "tool_calls":
		resp.FinishReason = genai.FinishReasonStop
	case "length":
		resp.FinishReason = genai.FinishReasonMaxTokens
	case "content_filter":
		resp.FinishReason = genai.FinishReasonSafety
		resp.ErrorCode = "refusal"
	}
	cached := r.Usage.PromptTokensDetails.CachedTokens
	resp.UsageMetadata = &genai.GenerateContentResponseUsageMetadata{
		PromptTokenCount:        int32(r.Usage.PromptTokens),
		CachedContentTokenCount: int32(cached),
		CandidatesTokenCount:    int32(r.Usage.CompletionTokens),
		TotalTokenCount:         int32(r.Usage.PromptTokens + r.Usage.CompletionTokens),
	}
	llm.Annotate(resp, ProviderName, llm.Usage{
		InputTokens:     max(r.Usage.PromptTokens-cached, 0),
		OutputTokens:    r.Usage.CompletionTokens,
		CacheReadTokens: cached,
	})
	return resp, nil
}

// thinkRE / reasoningRE strip inline reasoning blocks some models emit inside content.
var (
	thinkRE     = regexp.MustCompile(`(?si)<think>.*?</think>`)
	reasoningRE = regexp.MustCompile(`(?si)<reasoning>.*?</reasoning>`)
	// closeThinkRE / openThinkRE find a lone closing or opening tag left after the pairs are gone.
	closeThinkRE = regexp.MustCompile(`(?i)</(?:think|reasoning)>`)
	openThinkRE  = regexp.MustCompile(`(?i)<(?:think|reasoning)>`)
)

// answerText reduces raw completion content to the answer. A JSON answer that is already one
// valid JSON value is returned as is, so a literal "<think>" or "</think>" inside one of its
// strings (an email can quote one) is never mistaken for a reasoning block.
func answerText(raw string, wantJSON bool) string {
	if !wantJSON {
		return stripReasoningTags(raw)
	}
	if t := strings.TrimSpace(raw); strings.HasPrefix(t, "{") && json.Valid([]byte(t)) {
		return t
	}
	return cleanJSON(stripReasoningTags(raw))
}

func stripReasoningTags(s string) string {
	s = thinkRE.ReplaceAllString(s, "")
	s = reasoningRE.ReplaceAllString(s, "")
	// DeepSeek-R1-style templates open the reasoning block in the prompt, so the completion
	// carries only the closing tag: everything before it is reasoning.
	if loc := closeThinkRE.FindAllStringIndex(s, -1); len(loc) > 0 {
		s = s[loc[len(loc)-1][1]:]
	}
	// An opening tag that never closes (reasoning cut off at the token cap) leaves no answer:
	// drop it all, so a draft object inside the reasoning is never taken for the answer.
	if loc := openThinkRE.FindStringIndex(s); loc != nil {
		s = s[:loc[0]]
	}
	return strings.TrimSpace(s)
}

// fenceRE finds a fenced code block (``` or ```json) anywhere in the answer.
var fenceRE = regexp.MustCompile("(?s)```[a-zA-Z]*[ \t]*\n?(.*?)```")

// cleanJSON reduces an answer that should be one JSON value to that value: the content of the
// first fenced block if there is one, else the span from the first { to the last }. Text without
// any object is returned unchanged for the caller's validator to reject.
func cleanJSON(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
		return s
	}
	if m := fenceRE.FindStringSubmatch(s); m != nil {
		s = strings.TrimSpace(m[1])
	}
	start, end := strings.IndexByte(s, '{'), strings.LastIndexByte(s, '}')
	if start >= 0 && end > start {
		return s[start : end+1]
	}
	return s
}
