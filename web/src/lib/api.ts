// 后端接口与数据类型（对应 internal/api 与 internal/store 的 JSON）。

export interface Conversation {
  id: number;
  contact_id: number;
  contact_name: string;
  language: string;
  status: string;
  remember: boolean;
  last_message: string;
  created_at: string;
}

export interface Message {
  id: number;
  conversation_id: number;
  sender: 'customer' | 'agent' | 'ai_draft';
  content: string;
  status: 'sent' | 'draft' | 'discarded';
  created_at: string;
}

export interface Memory {
  id: number;
  conversation_id: number;
  content: string;
  distance: number;
  created_at: string;
  contact_name?: string;
  other_customer: boolean;
}

export interface MemoryRow extends Memory {
  contact_id: number;
  contact_email: string;
}

export interface KBHit {
  id: number;
  doc_id: number;
  doc_title: string;
  seq: number;
  content: string;
  distance: number;
  score: number;
  via?: string;
}

export interface KBDocument {
  id: number;
  title: string;
  source: string;
  chars: number;
  chunks: number;
  created_at: string;
  content?: string;
  chunk_list?: KBHit[];
}

/** 生成草稿时返回的参考来源（后端不持久化，前端按会话缓存） */
export interface Sources {
  memories: Memory[];
  kb: KBHit[];
  warnings: string[];
}

export interface DraftResult extends Sources {
  draft: Message;
}

export interface SummaryItem {
  text: string;
  /** 条目里有数字在原始消息里找不到 */
  unverified?: boolean;
}

export interface ConversationSummary {
  overview: string;
  customer: SummaryItem[];
  needs: SummaryItem[];
  known: SummaryItem[];
  we_told: SummaryItem[];
  open: SummaryItem[];
}

export interface SummaryResponse {
  summary: ConversationSummary | null;
  upto_message_id: number;
  updated_at: string | null;
  new_messages: number;
}

export interface CardSlot {
  name: string;
  type: string;
  description: string;
  validation?: string;
  example?: string;
  /** 这个槽位的信息通常来自哪里：kb / history；仅作参考，不会自动填入 */
  suggest_from?: string;
  verbatim: boolean;
  /** 迁移时补充的槽位（R2 卡的"业务员的决定"） */
  system?: boolean;
}

export interface StrategyCard {
  id: string;
  name: string;
  stage: string;
  trigger: string[];
  intent: string[];
  ai_mode: 'R1' | 'R2' | string;
  required_slots: CardSlot[];
  optional_slots: CardSlot[];
  draft_instructions: string[];
  red_lines: string[];
  options: string[];
  pitfalls: string[];
  ask_salesperson: string[];
  evidence: string[];
  confidence: string;
  defaults: string[];
}

export interface CardMatch {
  matched: boolean;
  card_id?: string;
  name?: string;
  score: number;
  confidence: number;
  reason: string;
  candidates: { card_id: string; name: string; score: number }[];
  llm_ms: number;
  picked_by_rep?: string;
}

export interface ToolResult {
  name: string;
  args: Record<string, string>;
  ok: boolean;
  error?: string;
  result?: unknown;
  ms: number;
}

export interface KBSource { id: string; doc_title: string; content: string; distance: number }

export interface RedLineHit { red_line: string; match: string }

export interface ReplyRun {
  id: number;
  conversation_id: number;
  status: 'needs_input' | 'drafted' | 'no_card' | 'sent' | 'discarded';
  card_id: string | null;
  match: CardMatch;
  tool_results: ToolResult[];
  slots: Record<string, string>;
  draft: string;
  draft_meta: {
    kb_sources?: string[];
    kb_unknown?: string[];
    slots_used?: string[];
    missing_facts?: string[];
    red_line_hits?: RedLineHit[];
    manual_red_lines?: string[];
    warnings?: string[];
    attempts?: number;
  };
  polished: string;
  polish_meta: {
    accepted?: boolean;
    reason?: string;
    refs_used?: number;
  };
  final: string;
  updated_at: string;
  timings: { match_ms?: number; match_llm_ms?: number; tools_ms?: number; draft_llm_ms?: number; draft_attempts?: number; polish_llm_ms?: number };
}

export interface RunView {
  status: ReplyRun['status'];
  run: ReplyRun;
  card: StrategyCard | null;
  missing: { slot: string; problem: string }[];
}

export class ApiError extends Error {
  constructor(message: string, public status: number, public body: Record<string, unknown>) {
    super(message);
  }
}

async function req<T>(path: string, method = 'GET', body?: unknown): Promise<T> {
  const r = await fetch(path, {
    method,
    headers: { 'content-type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (r.status === 204) return null as T;
  let j: Record<string, unknown> = {};
  try {
    j = await r.json();
  } catch {
    /* 非 JSON 响应 */
  }
  if (!r.ok) throw new ApiError(String(j.error ?? `HTTP ${r.status}`), r.status, j);
  return j as T;
}

export const api = {
  conversations: () => req<Conversation[]>('/api/conversations'),
  createConversation: (name: string, email: string, language: string) =>
    req<Conversation>('/api/conversations', 'POST', { name, email, language }),
  messages: (id: number) => req<Message[]>(`/api/conversations/${id}/messages`),
  customerMessage: (id: number, content: string) =>
    req<Partial<DraftResult> & { message: Message; draft_error?: string; run?: RunView; run_error?: string }>(`/api/conversations/${id}/messages`, 'POST', { content }),
  cards: () => req<{ enabled: boolean; cards: StrategyCard[] }>('/api/cards'),
  matchCard: (message: string) => req<CardMatch>('/api/cards/match', 'POST', { message }),
  openRun: (convId: number) => req<{ run: RunView | null }>(`/api/conversations/${convId}/run`),
  pickCard: (runId: number, cardId: string) =>
    req<Partial<DraftResult> & { run: RunView; draft_error?: string }>(`/api/runs/${runId}/card`, 'POST', { card_id: cardId }),
  submitSlots: (runId: number, slots: Record<string, string>) => req<RunView>(`/api/runs/${runId}/slots`, 'POST', { slots }),
  sendRun: (runId: number, content: string, override = false) =>
    req<{ run: RunView; message: Message }>(`/api/runs/${runId}/send`, 'POST', { content, override_red_lines: override }),
  discardRun: (runId: number) => req<null>(`/api/runs/${runId}/discard`, 'POST', {}),
  regenerate: (id: number) => req<DraftResult>(`/api/conversations/${id}/draft`, 'POST'),
  compose: (id: number, instruction: string) => req<DraftResult>(`/api/conversations/${id}/compose`, 'POST', { instruction }),
  send: (msgId: number, content: string) => req<Message>(`/api/messages/${msgId}/send`, 'POST', { content }),
  discard: (msgId: number) => req<null>(`/api/messages/${msgId}/discard`, 'POST'),
  polish: (msgId: number, content: string) =>
    req<{ content: string; numbers_checked: number; attempts: number; references: Memory[] }>(`/api/messages/${msgId}/polish`, 'POST', { content }),
  setRemember: (id: number, remember: boolean) =>
    req<{ remember: boolean; saved: number }>(`/api/conversations/${id}/remember`, 'POST', { remember }),
  contactMemories: (id: number) => req<Memory[]>(`/api/conversations/${id}/memories`),
  summary: (id: number) => req<SummaryResponse>(`/api/conversations/${id}/summary`),
  refreshSummary: (id: number, full = false) => req<SummaryResponse>(`/api/conversations/${id}/summary`, 'POST', { full }),
  allMemories: () => req<MemoryRow[]>('/api/memories'),
  deleteMemory: (id: number) => req<null>(`/api/memories/${id}`, 'DELETE'),
  kbDocuments: () => req<KBDocument[]>('/api/kb/documents'),
  kbDocument: (id: number) => req<KBDocument>(`/api/kb/documents/${id}`),
  createKBDocument: (title: string, content: string, source: string) =>
    req<KBDocument>('/api/kb/documents', 'POST', { title, content, source }),
  deleteKBDocument: (id: number) => req<null>(`/api/kb/documents/${id}`, 'DELETE'),
  kbSearch: (query: string) => req<KBHit[]>('/api/kb/search', 'POST', { query }),
};

export const LANGUAGES: Record<string, string> = {
  en: 'English',
  es: 'Spanish',
  fr: 'French',
  de: 'German',
  ru: 'Russian',
  ar: 'Arabic',
};

export function fmtDate(iso: string) {
  const d = new Date(iso);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
}

export function fmtTime(iso: string) {
  const d = new Date(iso);
  const today = new Date();
  const hm = `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
  return d.toDateString() === today.toDateString() ? hm : `${d.toLocaleDateString('en-US', { month: 'short', day: 'numeric' })} ${hm}`;
}

/** 草稿里的占位符，和后端 placeholderRe 一致 */
export const PLACEHOLDER_RE = /\[需业务员确认[:：][^\]]*\]/g;
