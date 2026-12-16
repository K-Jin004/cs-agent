package llm

import "context"

// Completer is the common interface of LLM providers: both the Claude API and local Ollama implement it.
type Completer interface {
	Enabled() bool
	// Complete sends the conversation and returns the model text. turns must start with a user turn.
	Complete(ctx context.Context, system string, turns []Turn, maxTokens int) (string, error)
}

// JSONCompleter is optional: providers that can force JSON output (Ollama's format:"json").
// Providers without it use plain Complete, and the caller extracts the JSON from the text.
type JSONCompleter interface {
	CompleteJSON(ctx context.Context, system string, turns []Turn, maxTokens int) (string, error)
}
