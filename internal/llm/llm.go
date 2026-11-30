package llm

import "context"

// Completer 是 LLM 提供方的统一接口：Claude API、本地 Ollama 都实现它。
type Completer interface {
	Enabled() bool
	// Complete 发送对话并返回模型文本。turns 必须以 user 开头。
	Complete(ctx context.Context, system string, turns []Turn, maxTokens int) (string, error)
}

// JSONCompleter 可选：支持强制输出 JSON 的提供方（Ollama 的 format:"json"）。
// 不支持的提供方用普通 Complete，再由调用方从文本里截取 JSON。
type JSONCompleter interface {
	CompleteJSON(ctx context.Context, system string, turns []Turn, maxTokens int) (string, error)
}
