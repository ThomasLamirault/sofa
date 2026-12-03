package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ThomasLamirault/SoFa/internal/board"
)

// LLMEvaluator evaluates a TransitionGate via a direct read-only structured JSON LLM API call
// using the selected AgentProfile's provider, model, base URL, and OpenBao API key.
type LLMEvaluator struct {
	Client *http.Client
}

func NewLLMEvaluator() *LLMEvaluator {
	return &LLMEvaluator{
		Client: &http.Client{Timeout: 60 * time.Second},
	}
}

func (e *LLMEvaluator) Evaluate(ctx context.Context, req EvaluationRequest) (EvaluationResult, error) {
	if req.Profile == nil {
		return EvaluationResult{}, errors.New("agent profile not found for transition gate")
	}
	client := e.Client
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}

	stateRaw, err := json.MarshalIndent(BuildStatePayload(req), "", "  ")
	if err != nil {
		return EvaluationResult{}, err
	}

	sysPrompt := "You are a strict software factory Transition Gate evaluator. " +
		"Evaluate whether the ticket should ADVANCE to the next stage, REJECT back to the fallback stage, or ESCALATE for human review. " +
		"Reply ONLY with a single JSON object matching: " +
		`{"decision":"advance"|"reject"|"escalate","confidence":0.0-1.0,"reason":"concise explanation"}.`

	userPrompt := fmt.Sprintf(
		"Evaluate transition %s -> %s (fallback: %s).\nCriteria: %s\n\nState:\n%s",
		req.FromStage, req.NextStage, req.Fallback, EffectiveCriteria(req.FromStage, req.Gate.Criteria), string(stateRaw),
	)

	var content string
	provider := strings.ToLower(strings.TrimSpace(req.Profile.Provider))
	if provider == "anthropic" {
		content, err = e.callAnthropic(ctx, client, req.Profile, req.APIKey, sysPrompt, userPrompt)
	} else {
		content, err = e.callOpenAICompat(ctx, client, req.Profile, req.APIKey, sysPrompt, userPrompt)
	}
	if err != nil {
		return EvaluationResult{}, err
	}
	return parseLLMDecision(content)
}

func (e *LLMEvaluator) callAnthropic(ctx context.Context, client *http.Client, prof *board.AgentProfile, apiKey, sysPrompt, userPrompt string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(prof.BaseURL), "/")
	if base == "" {
		base = "https://api.anthropic.com"
	}
	payload := map[string]any{
		"model":      prof.Model,
		"max_tokens": 512,
		"system":     sysPrompt,
		"messages": []map[string]string{
			{"role": "user", "content": userPrompt},
		},
	}
	raw, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/messages", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("anthropic-version", "2023-06-01")
	if apiKey != "" {
		httpReq.Header.Set("x-api-key", apiKey)
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("anthropic HTTP %d: %s", resp.StatusCode, string(body))
	}
	var parsed struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", err
	}
	for _, block := range parsed.Content {
		if block.Type == "text" && strings.TrimSpace(block.Text) != "" {
			return block.Text, nil
		}
	}
	return "", errors.New("empty anthropic response")
}

func (e *LLMEvaluator) callOpenAICompat(ctx context.Context, client *http.Client, prof *board.AgentProfile, apiKey, sysPrompt, userPrompt string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(prof.BaseURL), "/")
	if base == "" {
		if strings.EqualFold(prof.Provider, "ollama") {
			base = "http://127.0.0.1:11434/v1"
		} else {
			base = "https://api.openai.com/v1"
		}
	} else if !strings.HasSuffix(base, "/v1") && !strings.Contains(base, "/chat/completions") {
		base += "/v1"
	}
	endpoint := base
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		endpoint += "/chat/completions"
	}

	payload := map[string]any{
		"model": prof.Model,
		"messages": []map[string]string{
			{"role": "system", "content": sysPrompt},
			{"role": "user", "content": userPrompt},
		},
		"temperature": 0,
	}
	raw, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("llm HTTP %d: %s", resp.StatusCode, string(body))
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", err
	}
	if len(parsed.Choices) == 0 {
		return "", errors.New("empty llm choices")
	}
	return parsed.Choices[0].Message.Content, nil
}

func parseLLMDecision(raw string) (EvaluationResult, error) {
	cleaned := strings.TrimSpace(raw)
	// Strip optional <think>...</think> blocks from thinking models (e.g. qwen3)
	if idx := strings.LastIndex(cleaned, "</think>"); idx >= 0 {
		cleaned = strings.TrimSpace(cleaned[idx+len("</think>"):])
	}
	cleaned = strings.TrimPrefix(cleaned, "```json")
	cleaned = strings.TrimPrefix(cleaned, "```")
	cleaned = strings.TrimSuffix(cleaned, "```")
	cleaned = strings.TrimSpace(cleaned)

	// Extract outermost JSON object if extra prose surrounds it
	if start := strings.IndexByte(cleaned, '{'); start >= 0 {
		if end := strings.LastIndexByte(cleaned, '}'); end > start {
			cleaned = cleaned[start : end+1]
		}
	}

	var parsed struct {
		Decision   string  `json:"decision"`
		Verdict    string  `json:"verdict"`
		Confidence float64 `json:"confidence"`
		Reason     string  `json:"reason"`
	}
	if err := json.Unmarshal([]byte(cleaned), &parsed); err != nil {
		return EvaluationResult{}, fmt.Errorf("parse structured decision JSON: %w", err)
	}
	v := strings.ToLower(strings.TrimSpace(parsed.Decision))
	if v == "" {
		v = strings.ToLower(strings.TrimSpace(parsed.Verdict))
	}
	return EvaluationResult{
		Verdict:    board.GateVerdict(v),
		Confidence: clamp01(parsed.Confidence),
		Reason:     strings.TrimSpace(parsed.Reason),
	}, nil
}
