package provider

import (
	"context"

	"github.com/smallnest/pigo/internal/agentcore"
)

// CollectResult is the fully aggregated outcome of one assistant stream.
// Repo Wiki's semantic-card stage uses it instead of re-implementing the
// event loop; the interactive agent loop keeps consuming deltas directly.
type CollectResult struct {
	Text         string
	Thinking     string
	ToolCalls    []agentcore.ToolCallContent
	Usage        *agentcore.Usage
	StopReason   string
	ErrorMessage string
	Message      agentcore.AssistantMessage
}

// CollectStream drains a provider stream to completion and returns the final
// assistant message decomposed into text, thinking, tool calls and usage.
//
// The authoritative content is stream.Result's terminal message; deltas are
// tracked only as a fallback for a stream that closed without a result (a
// truncated upstream response), so text is never double-counted.
func CollectStream(ctx context.Context, stream *AssistantMessageEventStream) (CollectResult, error) {
	var out CollectResult
	var last agentcore.AssistantMessage

	for {
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case event, ok := <-stream.Events():
			if !ok {
				goto finished
			}
			switch e := event.(type) {
			case StreamStartEvent:
				last = e.Partial
			case StreamTextEvent:
				last = e.Partial
			case StreamThinkingEvent:
				last = e.Partial
			case StreamToolCallEvent:
				last = e.Partial
			case StreamDoneEvent:
				last = e.Message
			case StreamErrorEvent:
				last = e.Message
			}
		}
	}

finished:
	if msg, err := stream.Result(ctx); err == nil {
		last = msg
	} else if ctx.Err() != nil {
		return out, ctx.Err()
	}
	// A stream that closed without a result still yields the last partial;
	// callers can inspect StopReason/ErrorMessage to decide whether to keep it.

	out.Message = last
	out.StopReason = last.StopReason
	out.ErrorMessage = last.ErrorMessage
	out.Usage = last.Usage
	for _, block := range last.Content {
		switch b := block.(type) {
		case agentcore.TextContent:
			out.Text += b.Text
		case agentcore.ThinkingContent:
			out.Thinking += b.Thinking
		case agentcore.ToolCallContent:
			out.ToolCalls = append(out.ToolCalls, b)
		}
	}
	return out, nil
}
