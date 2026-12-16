package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// DefaultModel is the model live calls use.
const DefaultModel = "claude-opus-5-5"

// Claude calls the Anthropic API, spending one unit of the daily cap per call.
type Claude struct {
	API   anthropic.Client
	Cap   Cap
	Model string
}

// Complete implements Client.
func (c Claude) Complete(ctx context.Context, r Request) (Response, error) {
	if err := c.Cap.Take(ctx); err != nil {
		return Response{}, err
	}
	model := c.Model
	if model == "" {
		model = DefaultModel
	}
	msg, err := c.API.Beta.Messages.New(ctx, anthropic.BetaMessageNewParams{
		Model:     model,
		MaxTokens: 16000,
		System:    []anthropic.BetaTextBlockParam{{Text: r.System}},
		Messages:  []anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(r.Prompt))},
		OutputConfig: anthropic.BetaOutputConfigParam{
			Effort: anthropic.BetaOutputConfigEffortLow,
			Format: anthropic.BetaJSONOutputFormatParam{Schema: r.Schema},
		},
		Betas:     []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01},
		Fallbacks: anthropic.BetaFallbacksParamOfDefault(),
	})
	if err != nil {
		return Response{}, fmt.Errorf("%s: %w", r.Task, err)
	}
	if msg.StopReason == anthropic.BetaStopReasonRefusal {
		return Response{}, fmt.Errorf("%s: model declined", r.Task)
	}
	for _, block := range msg.Content {
		if t, ok := block.AsAny().(anthropic.BetaTextBlock); ok {
			var out map[string]any
			if err := json.Unmarshal([]byte(t.Text), &out); err != nil {
				return Response{}, fmt.Errorf("%s: output is not JSON: %w", r.Task, err)
			}
			return Response{Output: out, Source: Live, Model: msg.Model}, nil
		}
	}
	return Response{}, errors.New(r.Task + ": no text in response")
}
