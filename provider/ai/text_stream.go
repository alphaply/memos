package ai

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/openai/openai-go/v3"
	"github.com/pkg/errors"
	"google.golang.org/genai"
)

// streamGenerationTimeout bounds a streamed text generation call. Streaming
// replies can take longer than a single reply, and a local service often has
// to load the model into memory before it starts answering.
func streamGenerationTimeout(spec ProviderSpec) time.Duration {
	if spec.Local {
		return 5 * time.Minute
	}
	return 2 * time.Minute
}

// streamText requests a text reply from the configured text model and calls
// onDelta with each content chunk as it arrives. It returns the full text.
func streamText(ctx context.Context, cfg ProviderConfig, model, instruction, input string, onDelta func(string) error) (string, error) {
	spec, _ := LookupSpec(cfg.Type)
	timeout := streamGenerationTimeout(spec)
	streamCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := NewHTTPClient(timeout)
	switch spec.Protocol {
	case ProtocolOpenAI:
		return streamOpenAIText(streamCtx, cfg, client, model, instruction, input, onDelta)
	case ProtocolGemini:
		return streamGeminiText(streamCtx, cfg, client, model, instruction, input, onDelta)
	case ProtocolAnthropic:
		return streamAnthropicText(streamCtx, cfg, client, model, instruction, input, onDelta)
	default:
		return "", errors.Wrap(ErrCapabilityUnsupported, "text generation")
	}
}

func streamOpenAIText(ctx context.Context, cfg ProviderConfig, client *http.Client, model, instruction, input string, onDelta func(string) error) (string, error) {
	sdk, err := NewOpenAIClient(cfg, client)
	if err != nil {
		return "", err
	}
	params := openai.ChatCompletionNewParams{
		Model:    model,
		Messages: []openai.ChatCompletionMessageParamUnion{openai.SystemMessage(instruction), openai.UserMessage(input)},
	}
	stream := sdk.Chat.Completions.NewStreaming(ctx, params, RequestOptions(ctx)...)
	defer func() { _ = stream.Close() }()
	var text strings.Builder
	for stream.Next() {
		chunk := stream.Current()
		for _, choice := range chunk.Choices {
			delta := choice.Delta.Content
			if delta == "" {
				continue
			}
			if err := onDelta(delta); err != nil {
				return "", err
			}
			text.WriteString(delta)
		}
	}
	if err := stream.Err(); err != nil {
		return "", err
	}
	return finishStreamedText(text.String())
}

func streamGeminiText(ctx context.Context, cfg ProviderConfig, client *http.Client, model, instruction, input string, onDelta func(string) error) (string, error) {
	sdk, err := NewGeminiClient(ctx, cfg, client)
	if err != nil {
		return "", err
	}
	config := &genai.GenerateContentConfig{
		SystemInstruction: genai.NewContentFromText(instruction, genai.RoleUser),
	}
	var text strings.Builder
	for response, err := range sdk.Models.GenerateContentStream(ctx, strings.TrimPrefix(model, "models/"), genai.Text(input), config) {
		if err != nil {
			return "", err
		}
		if response == nil || len(response.Candidates) == 0 {
			continue
		}
		delta := response.Text()
		if delta == "" {
			continue
		}
		if err := onDelta(delta); err != nil {
			return "", err
		}
		text.WriteString(delta)
	}
	return finishStreamedText(text.String())
}

func streamAnthropicText(ctx context.Context, cfg ProviderConfig, client *http.Client, model, instruction, input string, onDelta func(string) error) (string, error) {
	sdk, err := NewAnthropicClient(cfg, client)
	if err != nil {
		return "", err
	}
	params := anthropic.MessageNewParams{
		Model:     anthropic.Model(model),
		MaxTokens: anthropicMaxTokens,
		System:    []anthropic.TextBlockParam{{Text: instruction}},
		Messages:  []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock(input))},
	}
	stream := sdk.Messages.NewStreaming(ctx, params, anthropicRequestOptions(ctx)...)
	defer func() { _ = stream.Close() }()
	var text strings.Builder
	for stream.Next() {
		event := stream.Current()
		if event.Type != "content_block_delta" {
			continue
		}
		delta := event.AsContentBlockDelta().Delta
		if delta.Type != "text_delta" || delta.Text == "" {
			continue
		}
		if err := onDelta(delta.Text); err != nil {
			return "", err
		}
		text.WriteString(delta.Text)
	}
	if err := stream.Err(); err != nil {
		return "", err
	}
	return finishStreamedText(text.String())
}

func finishStreamedText(text string) (string, error) {
	if strings.TrimSpace(text) == "" {
		return "", errors.Wrap(ErrUnusableResponse, "incomplete text generation")
	}
	return text, nil
}
