package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// UpsertCard 导入/更新一张策略卡。
func (s *Store) UpsertCard(ctx context.Context, id, version string, card, raw []byte, source string) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO strategy_cards (id, schema_version, card, raw, source_file) VALUES ($1,$2,$3,$4,$5)
		 ON CONFLICT (id) DO UPDATE SET schema_version=EXCLUDED.schema_version, card=EXCLUDED.card, raw=EXCLUDED.raw,
		   source_file=EXCLUDED.source_file, loaded_at=now()`,
		id, version, card, raw, source)
	return err
}

// Run 一次回复流水线的全部记录（JSONB 字段由 api 层定义结构）。
type Run struct {
	ID                int64           `json:"id"`
	ConversationID    int64           `json:"conversation_id"`
	CustomerMessageID *int64          `json:"customer_message_id"`
	Status            string          `json:"status"` // needs_input | drafted | no_card | sent | discarded
	CardID            *string         `json:"card_id"`
	Match             json.RawMessage `json:"match"`
	ToolResults       json.RawMessage `json:"tool_results"`
	Slots             json.RawMessage `json:"slots"`
	Draft             string          `json:"draft"`
	DraftMeta         json.RawMessage `json:"draft_meta"`
	Polished          string          `json:"polished"`
	PolishMeta        json.RawMessage `json:"polish_meta"`
	Final             string          `json:"final"`
	SentMessageID     *int64          `json:"sent_message_id"`
	Timings           json.RawMessage `json:"timings"`
	CreatedAt         time.Time       `json:"created_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
}

const runCols = `id, conversation_id, customer_message_id, status, card_id, match, tool_results, slots, draft, draft_meta,
  polished, polish_meta, final, sent_message_id, timings, created_at, updated_at`

func scanRun(row pgx.Row) (*Run, error) {
	var r Run
	err := row.Scan(&r.ID, &r.ConversationID, &r.CustomerMessageID, &r.Status, &r.CardID, &r.Match, &r.ToolResults, &r.Slots,
		&r.Draft, &r.DraftMeta, &r.Polished, &r.PolishMeta, &r.Final, &r.SentMessageID, &r.Timings, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// CreateRun 新建一次流水线记录。
func (s *Store) CreateRun(ctx context.Context, r *Run) (*Run, error) {
	return scanRun(s.pool.QueryRow(ctx,
		`INSERT INTO reply_runs (conversation_id, customer_message_id, status, card_id, match, tool_results, slots, timings)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING `+runCols,
		r.ConversationID, r.CustomerMessageID, r.Status, r.CardID, orEmpty(r.Match, "{}"), orEmpty(r.ToolResults, "[]"),
		orEmpty(r.Slots, "{}"), orEmpty(r.Timings, "{}")))
}

// SaveRun 保存流水线记录的全部可变字段。
func (s *Store) SaveRun(ctx context.Context, r *Run) (*Run, error) {
	return scanRun(s.pool.QueryRow(ctx,
		`UPDATE reply_runs SET status=$2, card_id=$3, match=$4, tool_results=$5, slots=$6, draft=$7, draft_meta=$8,
		   polished=$9, polish_meta=$10, final=$11, sent_message_id=$12, timings=$13, updated_at=now()
		 WHERE id=$1 RETURNING `+runCols,
		r.ID, r.Status, r.CardID, orEmpty(r.Match, "{}"), orEmpty(r.ToolResults, "[]"), orEmpty(r.Slots, "{}"), r.Draft,
		orEmpty(r.DraftMeta, "{}"), r.Polished, orEmpty(r.PolishMeta, "{}"), r.Final, r.SentMessageID, orEmpty(r.Timings, "{}")))
}

func (s *Store) GetRun(ctx context.Context, id int64) (*Run, error) {
	return scanRun(s.pool.QueryRow(ctx, `SELECT `+runCols+` FROM reply_runs WHERE id=$1`, id))
}

// OpenRun 会话里最近一条还没结束（未发送、未丢弃）的流水线；没有返回 (nil, nil)。
func (s *Store) OpenRun(ctx context.Context, convID int64) (*Run, error) {
	r, err := scanRun(s.pool.QueryRow(ctx,
		`SELECT `+runCols+` FROM reply_runs WHERE conversation_id=$1 AND status IN ('needs_input','drafted','no_card')
		 ORDER BY id DESC LIMIT 1`, convID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// CloseOpenRuns 客户来了新消息或业务员走了别的流程时，把旧的未完成流水线标记为丢弃。
func (s *Store) CloseOpenRuns(ctx context.Context, convID int64) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE reply_runs SET status='discarded', updated_at=now() WHERE conversation_id=$1 AND status IN ('needs_input','drafted','no_card')`, convID)
	return err
}

// ContactMessages 该客户在所有会话里已发送的往来（不含当前会话），最新的在后。
func (s *Store) ContactMessages(ctx context.Context, contactID, excludeConv int64, limit int) ([]Message, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT * FROM (
		   SELECT m.id, m.conversation_id, m.sender, m.content, m.status, m.created_at
		   FROM messages m JOIN conversations c ON c.id = m.conversation_id
		   WHERE c.contact_id=$1 AND m.conversation_id<>$2 AND m.status='sent'
		   ORDER BY m.id DESC LIMIT $3) t ORDER BY id`, contactID, excludeConv, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.ConversationID, &m.Sender, &m.Content, &m.Status, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// RecentSentReplies 业务员最近实际发出的回复（所有会话），用作润色的语气参考。
func (s *Store) RecentSentReplies(ctx context.Context, excludeConv int64, limit int) ([]string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT content FROM messages WHERE sender='agent' AND status='sent' AND conversation_id<>$1
		 ORDER BY id DESC LIMIT $2`, excludeConv, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func orEmpty(b json.RawMessage, def string) []byte {
	if len(b) == 0 {
		return []byte(def)
	}
	return b
}
