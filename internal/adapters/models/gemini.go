package models

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"net/url"
	"slices"
	"strings"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/harness"
)

// gemini speaks to a model through Google's Gemini API.
type gemini struct {
	caller
	url      string
	settings Settings
}

// geminiRequest is a request of the Gemini API's generateContent.
type geminiRequest struct {
	SystemInstruction *geminiContent   `json:"systemInstruction,omitempty"`
	Contents          []geminiContent  `json:"contents"`
	Tools             []geminiTools    `json:"tools,omitempty"`
	GenerationConfig  geminiGeneration `json:"generationConfig"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

// geminiPart is a part of a content: text, a function's call, or its response. A thought is the model's own, which
// it isn't sent back; a signature is.
type geminiPart struct {
	Text             string              `json:"text,omitempty"`
	Thought          bool                `json:"thought,omitempty"`
	FunctionCall     *geminiFunctionCall `json:"functionCall,omitempty"`
	FunctionResponse *geminiFunctionCall `json:"functionResponse,omitempty"`
	ThoughtSignature string              `json:"thoughtSignature,omitempty"`
}

// geminiFunctionCall is a function's call, with its arguments, or its response.
type geminiFunctionCall struct {
	ID       string          `json:"id,omitempty"`
	Name     string          `json:"name"`
	Args     json.RawMessage `json:"args,omitempty"`
	Response json.RawMessage `json:"response,omitempty"`
}

type geminiTools struct {
	FunctionDeclarations []geminiFunction `json:"functionDeclarations"`
}

type geminiFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type geminiGeneration struct {
	MaxOutputTokens int `json:"maxOutputTokens"`
}

type geminiResponse struct {
	ModelVersion string `json:"modelVersion"`
	Candidates   []struct {
		Content      geminiContent `json:"content"`
		FinishReason string        `json:"finishReason"`
	} `json:"candidates"`
	PromptFeedback struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	UsageMetadata geminiUsage `json:"usageMetadata"`
}

// geminiUsage is what an answer of the Gemini API says its turn read and wrote: the input it read, with what of it came
// from the cache, the input its tools read, and its output and thinking, counted apart.
type geminiUsage struct {
	PromptTokenCount        int64 `json:"promptTokenCount"`
	CachedContentTokenCount int64 `json:"cachedContentTokenCount"`
	ToolUsePromptTokenCount int64 `json:"toolUsePromptTokenCount"`
	CandidatesTokenCount    int64 `json:"candidatesTokenCount"`
	ThoughtsTokenCount      int64 `json:"thoughtsTokenCount"`
	TotalTokenCount         int64 `json:"totalTokenCount"`
}

// tokens are the turn's tokens by kind, the input its tools read among its input. The output counts the thinking only
// when the total does not hold it apart.
func (u geminiUsage) tokens() agents.Usage {
	out := agents.Usage{InputTokens: u.PromptTokenCount + u.ToolUsePromptTokenCount, CacheReadTokens: u.CachedContentTokenCount,
		OutputTokens: u.CandidatesTokenCount, ReasoningTokens: u.ThoughtsTokenCount}
	if u.PromptTokenCount+u.CandidatesTokenCount+u.ToolUsePromptTokenCount != u.TotalTokenCount {
		out.OutputTokens += u.ThoughtsTokenCount
	}
	return clamped(out)
}

// geminiBlocks are the reasons a candidate finishes that Gemini's filters stopped it: asked again, they stop it again.
var geminiBlocks = []string{"SAFETY", "RECITATION", "LANGUAGE", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY"}

// chat asks the model for its next turn (adapter).
func (g gemini) chat(ctx context.Context, r harness.Request) (harness.Turn, answerMeta, error) {
	req := geminiRequest{GenerationConfig: geminiGeneration{MaxOutputTokens: g.settings.MaxTokens}}
	if r.System != "" {
		req.SystemInstruction = &geminiContent{Parts: []geminiPart{{Text: r.System}}}
	}
	for _, m := range r.Messages {
		req.Contents = append(req.Contents, geminiContentOf(m))
	}
	if len(r.Tools) > 0 {
		var declared geminiTools
		for _, t := range r.Tools {
			declared.FunctionDeclarations = append(declared.FunctionDeclarations, geminiFunction{Name: t.Name, Description: t.Description, Parameters: t.Parameters})
		}
		req.Tools = []geminiTools{declared}
	}
	var resp geminiResponse
	endpoint := g.url + "/v1beta/models/" + url.PathEscape(g.settings.Model) + ":generateContent"
	if err := g.post(ctx, endpoint, keyHeader(g.settings.Provider, g.settings.Key), req, &resp); err != nil {
		return harness.Turn{}, answerMeta{}, err
	}
	meta := answerMeta{model: resp.ModelVersion, tokens: resp.UsageMetadata.tokens()}
	if len(resp.Candidates) == 0 {
		meta.blockReason = "the prompt was blocked: " + cmp.Or(resp.PromptFeedback.BlockReason, "no reason given")
		return harness.Turn{Stop: "blocked"}, meta, nil
	}
	if stop := resp.Candidates[0].FinishReason; slices.Contains(geminiBlocks, stop) {
		meta.blockReason = stop
	}
	return geminiTurn(resp.Candidates[0].Content, resp.Candidates[0].FinishReason), meta, nil
}

// geminiTurn is the turn a candidate's content holds. A call without an ID gets one, for its result to name.
func geminiTurn(c geminiContent, stop string) harness.Turn {
	t := harness.Turn{Stop: stop}
	var text []string
	for _, p := range c.Parts {
		switch {
		case p.FunctionCall != nil:
			id := p.FunctionCall.ID
			if id == "" {
				id = "call_" + rand.Text()[:12]
			}
			t.Calls = append(t.Calls, harness.Call{ID: id, Name: p.FunctionCall.Name, Arguments: object(p.FunctionCall.Args), Signature: p.ThoughtSignature})
		case p.Thought:
		default:
			text = append(text, p.Text)
			if t.Signature == "" {
				t.Signature = p.ThoughtSignature
			}
		}
	}
	t.Text = strings.Join(text, "")
	return t
}

// geminiContentOf is m as the Gemini API takes it: a user's results before its text, the model's text before its
// calls, each with the signature it came with.
func geminiContentOf(m harness.Message) geminiContent {
	if m.Role == harness.RoleAssistant {
		out := geminiContent{Role: "model"}
		if m.Text != "" || len(m.Calls) == 0 {
			out.Parts = append(out.Parts, geminiPart{Text: nonEmpty(m.Text), ThoughtSignature: m.Signature})
		}
		for _, c := range m.Calls {
			out.Parts = append(out.Parts, geminiPart{FunctionCall: &geminiFunctionCall{ID: c.ID, Name: c.Name, Args: object(c.Arguments)}, ThoughtSignature: c.Signature})
		}
		return out
	}
	out := geminiContent{Role: "user"}
	for _, r := range m.Results {
		key := "output"
		if r.Failed {
			key = "error"
		}
		response, _ := json.Marshal(map[string]string{key: r.Text}) // a map of strings always marshals
		out.Parts = append(out.Parts, geminiPart{FunctionResponse: &geminiFunctionCall{ID: r.CallID, Name: r.Name, Response: response}})
	}
	if m.Text != "" {
		out.Parts = append(out.Parts, geminiPart{Text: m.Text})
	}
	return out
}

// nonEmpty is text, or emptyTurn for none.
func nonEmpty(text string) string {
	if text == "" {
		return emptyTurn
	}
	return text
}
