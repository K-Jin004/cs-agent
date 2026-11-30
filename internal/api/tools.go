package api

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"cs-agent/internal/cards"
	"cs-agent/internal/store"
)

// 工具：卡片声明要调用哪些工具，编排器按声明的顺序确定性执行，LLM 不参与选择。

// Tool 一个可被策略卡调用的工具。
type Tool interface {
	Name() string
	Run(ctx context.Context, args map[string]string) (any, error)
}

// ToolRegistry 按名字查找工具。
type ToolRegistry map[string]Tool

func (r ToolRegistry) Register(t Tool) { r[t.Name()] = t }

// ToolResult 一次工具调用的记录（存进 reply_runs.tool_results）。
type ToolResult struct {
	Name   string            `json:"name"`
	Args   map[string]string `json:"args"`
	OK     bool              `json:"ok"`
	Error  string            `json:"error,omitempty"`
	Result any               `json:"result,omitempty"`
	Millis int64             `json:"ms"`
}

// toolEnv 渲染 args_mapping 模板用的值。
type toolEnv struct {
	Message        string
	ConversationID int64
	Slots          map[string]string
}

// renderArgs 支持 {{message}}、{{conversation_id}}、{{slot:名称}}。
func renderArgs(mapping map[string]string, env toolEnv) map[string]string {
	out := map[string]string{}
	for k, tmpl := range mapping {
		v := strings.ReplaceAll(tmpl, "{{message}}", env.Message)
		v = strings.ReplaceAll(v, "{{conversation_id}}", strconv.FormatInt(env.ConversationID, 10))
		for name, val := range env.Slots {
			v = strings.ReplaceAll(v, "{{slot:"+name+"}}", val)
		}
		out[k] = v
	}
	return out
}

// runTools 按卡片声明的顺序执行工具。单个工具失败不影响其他工具，错误记在结果里。
func (s *Server) runTools(ctx context.Context, specs []cards.ToolSpec, env toolEnv) []ToolResult {
	out := []ToolResult{}
	for _, spec := range specs {
		args := renderArgs(spec.ArgsMapping, env)
		res := ToolResult{Name: spec.Name, Args: args}
		t, ok := s.tools[spec.Name]
		if !ok {
			res.Error = "unknown tool"
			out = append(out, res)
			continue
		}
		t0 := time.Now()
		v, err := t.Run(ctx, args)
		res.Millis = time.Since(t0).Milliseconds()
		if err != nil {
			res.Error = err.Error()
		} else {
			res.OK, res.Result = true, v
		}
		out = append(out, res)
	}
	return out
}

// ---------- kb_search：现有知识库混合检索 ----------

type kbSearchTool struct{ s *Server }

func (kbSearchTool) Name() string { return "kb_search" }

// KBSource 草稿可引用的知识库片段，ID 形如 K12（kb_chunks.id）。
type KBSource struct {
	ID       string  `json:"id"`
	DocTitle string  `json:"doc_title"`
	Content  string  `json:"content"`
	Distance float64 `json:"distance"`
}

func (t kbSearchTool) Run(ctx context.Context, args map[string]string) (any, error) {
	q := strings.TrimSpace(args["query"])
	if q == "" {
		return nil, errors.New("query is empty")
	}
	hits, err := t.s.searchKB(ctx, q)
	if err != nil {
		return nil, err
	}
	out := []KBSource{}
	for _, h := range hits {
		out = append(out, KBSource{ID: fmt.Sprintf("K%d", h.ID), DocTitle: h.DocTitle, Content: h.Content, Distance: h.Distance})
	}
	return out, nil
}

// ---------- customer_history：该客户的历史往来 ----------

type customerHistoryTool struct{ s *Server }

func (customerHistoryTool) Name() string { return "customer_history" }

// HistoryResult 当前会话最近的往来 + 该客户其他会话的往来 + 会话摘要里客户已经告诉过我们的事。
type HistoryResult struct {
	Customer      string         `json:"customer"`
	Recent        []historyEntry `json:"recent"`
	OtherConvs    []historyEntry `json:"other_conversations"`
	AlreadyToldUs []string       `json:"already_told_us"`
}

type historyEntry struct {
	ConversationID int64  `json:"conversation_id"`
	Who            string `json:"who"`
	Date           string `json:"date"`
	Text           string `json:"text"`
}

const historyRecent, historyOther = 12, 10

func (t customerHistoryTool) Run(ctx context.Context, args map[string]string) (any, error) {
	convID, err := strconv.ParseInt(args["conversation_id"], 10, 64)
	if err != nil {
		return nil, fmt.Errorf("bad conversation_id: %w", err)
	}
	conv, err := t.s.store.GetConversation(ctx, convID)
	if err != nil {
		return nil, err
	}
	msgs, err := t.s.store.ListMessages(ctx, convID)
	if err != nil {
		return nil, err
	}
	sent := sentMessages(msgs)
	if len(sent) > historyRecent {
		sent = sent[len(sent)-historyRecent:]
	}
	res := HistoryResult{Customer: conv.ContactName, Recent: entries(sent), OtherConvs: []historyEntry{}, AlreadyToldUs: []string{}}
	other, err := t.s.store.ContactMessages(ctx, conv.ContactID, convID, historyOther)
	if err != nil {
		return nil, err
	}
	res.OtherConvs = entries(other)
	if sm, err := t.s.store.GetSummary(ctx, convID); err == nil && sm != nil {
		var c conversationSummary
		if jsonUnmarshal(sm.Content, &c) == nil {
			for _, it := range c.Known {
				if !it.Unverified {
					res.AlreadyToldUs = append(res.AlreadyToldUs, it.Text)
				}
			}
		}
	}
	return res, nil
}

func entries(ms []store.Message) []historyEntry {
	out := []historyEntry{}
	for _, m := range ms {
		who := "customer"
		if m.Sender == "agent" {
			who = "us"
		}
		out = append(out, historyEntry{ConversationID: m.ConversationID, Who: who, Date: m.CreatedAt.Format("2006-01-02"), Text: m.Content})
	}
	return out
}

// ---------- 桩：以后接 ERP/CRM、汇率源。目前没有卡片声明它们，也不会被调用 ----------

type stubTool struct{ name, todo string }

func (t stubTool) Name() string { return t.name }

func (t stubTool) Run(context.Context, map[string]string) (any, error) {
	return nil, fmt.Errorf("not implemented: %s", t.todo)
}

func defaultTools(s *Server) ToolRegistry {
	r := ToolRegistry{}
	r.Register(kbSearchTool{s})
	r.Register(customerHistoryTool{s})
	// TODO: 接入 ERP/CRM 后实现：按客户查订单、发货和付款状态。
	r.Register(stubTool{"order_status", "TODO: look up order, shipping and payment status in the ERP/CRM"})
	// TODO: 接入汇率源后实现：查基准汇率（S12 汇率条款会用到，但汇率仍须业务员确认）。
	r.Register(stubTool{"exchange_rate", "TODO: fetch a reference exchange rate; the rep still confirms it"})
	return r
}
