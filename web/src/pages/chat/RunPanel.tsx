import { clsx } from 'clsx';
import { useEffect, useMemo, useState } from 'react';
import { api, ApiError, type KBSource, type RedLineHit, type RunView, type StrategyCard } from '../../lib/api';
import { Badge, Icon, Spinner, useFeedback } from '../../components/ui';

/**
 * 策略卡流水线面板：匹配到的卡（可改选）→ 槽位表单 → 草稿 / 润色稿 / 差异 → 确认发送（桩）。
 * 关键数据只能由业务员在槽位里填，AI 不自动填。
 */
export function RunPanel({ view, cards, chatBusy, onChange, onSent, onGeneric }: {
  view: RunView;
  cards: StrategyCard[];
  chatBusy: boolean;
  onChange: (v: RunView) => void;
  onSent: () => void;
  /** 选了"不用卡"之后，通用草稿已生成，需要刷新消息 */
  onGeneric: () => void;
}) {
  const { toast, confirm } = useFeedback();
  const { run, card } = view;
  const [slots, setSlots] = useState<Record<string, string>>(run.slots ?? {});
  const [editSlots, setEditSlots] = useState(view.status === 'needs_input');
  const [final, setFinal] = useState(run.final);
  const [tab, setTab] = useState<'final' | 'draft' | 'polished' | 'diff'>('final');
  const [busy, setBusy] = useState<null | 'card' | 'slots' | 'send' | 'discard'>(null);
  const [showMissing, setShowMissing] = useState(false);

  useEffect(() => {
    setSlots(run.slots ?? {});
    setFinal(run.final);
    setEditSlots(view.status === 'needs_input');
    setTab('final');
  }, [run.id, run.updated_at, view.status, run.slots, run.final]);

  // 换了一次流水线（新消息或改选卡）才清掉"必填"提示
  useEffect(() => setShowMissing(false), [run.id, run.card_id]);

  const missing = useMemo(() => new Set(view.missing.map((m) => m.slot)), [view.missing]);
  const kb = useMemo(() => (run.tool_results.find((t) => t.name === 'kb_search' && t.ok)?.result as KBSource[] | undefined) ?? [], [run.tool_results]);
  const told = useMemo(() => {
    const h = run.tool_results.find((t) => t.name === 'customer_history' && t.ok)?.result as { already_told_us?: string[] } | undefined;
    return h?.already_told_us ?? [];
  }, [run.tool_results]);
  const working = busy !== null || chatBusy;

  const pick = async (cardId: string) => {
    setBusy('card');
    try {
      const r = await api.pickCard(run.id, cardId);
      if (cardId === '') {
        toast(r.draft_error ? `Generic draft failed: ${r.draft_error}` : 'Switched to the generic draft', r.draft_error ? 'err' : 'info');
        onGeneric();
      } else {
        toast(`Using card ${cardId}`);
      }
      onChange(r.run);
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), 'err');
    } finally {
      setBusy(null);
    }
  };

  const submit = async () => {
    setBusy('slots');
    setShowMissing(true);
    try {
      const r = await api.submitSlots(run.id, slots);
      onChange(r);
      if (r.status === 'needs_input') toast(`Fill in ${r.missing.length} required field${r.missing.length > 1 ? 's' : ''} first`, 'info');
      else toast(r.run.polish_meta.accepted ? 'Draft and polish ready' : 'Draft ready; the polish was discarded because it changed facts', r.run.polish_meta.accepted ? 'ok' : 'info');
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), 'err');
    } finally {
      setBusy(null);
    }
  };

  const send = async (override = false) => {
    setBusy('send');
    try {
      await api.sendRun(run.id, final, override);
      toast('Recorded as sent (stub: no email is sent)');
      onSent();
    } catch (e) {
      if (e instanceof ApiError && e.status === 409 && Array.isArray(e.body.red_line_hits)) {
        const hits = e.body.red_line_hits as RedLineHit[];
        setBusy(null);
        const ok = await confirm({
          title: 'The reply crosses a red line',
          body: <ul className="list-disc space-y-1 pl-5">{hits.map((h, i) => <li key={i}><b>{h.match}</b>: {h.red_line}</li>)}</ul>,
          okText: 'Send anyway', danger: true,
        });
        if (ok) await send(true);
        return;
      }
      toast(e instanceof Error ? e.message : String(e), 'err');
    } finally {
      setBusy(null);
    }
  };

  const discard = async () => {
    setBusy('discard');
    try {
      await api.discardRun(run.id);
      onSent();
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), 'err');
    } finally {
      setBusy(null);
    }
  };

  const m = run.match;
  const dm = run.draft_meta ?? {};
  const pm = run.polish_meta ?? {};
  const t = run.timings ?? {};

  return (
    <div className="anim-fade-up panel overflow-hidden border-teal/30">
      {/* ① 匹配到的卡 */}
      <div className="flex flex-wrap items-center gap-2 border-b border-smoke/60 bg-teal/[0.05] px-4 py-2.5">
        <Icon name="layers" className="h-4 w-4 text-teal" />
        <span className="text-[13px] font-semibold text-teal">Strategy card</span>
        {card ? (
          <>
            <span className="text-[13px] text-bone">{card.id} · {card.name}</span>
            <Badge tone={card.ai_mode === 'R2' ? 'amber' : 'teal'}>{card.ai_mode === 'R2' ? 'R2 · you decide' : 'R1 · AI drafts'}</Badge>
            <Badge tone="gray">{card.stage}</Badge>
          </>
        ) : <span className="text-[13px] text-fog">No card</span>}
        <select className="field ml-auto w-auto py-1 text-xs" value={run.card_id ?? ''} disabled={working}
          onChange={(e) => pick(e.target.value)} title="Change card">
          <option value="">No card (generic draft)</option>
          {cards.map((c) => <option key={c.id} value={c.id}>{c.id} · {c.name}</option>)}
        </select>
        {busy === 'card' && <Spinner className="h-3.5 w-3.5 text-teal" />}
      </div>

      <div className="space-y-4 p-4">
        <p className="text-xs leading-relaxed text-fog">
          {m.picked_by_rep !== undefined
            ? <>You picked this card. </>
            : m.matched
              ? <>Matched with similarity {m.score.toFixed(2)}, confidence {m.confidence.toFixed(2)}: {m.reason}</>
              : <>No confident match ({m.reason}).</>}
          {m.candidates?.length > 0 && <span className="text-ash"> Candidates: {m.candidates.map((c) => `${c.card_id} ${c.score.toFixed(2)}`).join(', ')}</span>}
        </p>

        {card && (
          <>
            {/* 卡片指引 */}
            <details className="rounded-lg border border-smoke/60 bg-carbon/60" open={card.ai_mode === 'R2' && view.status === 'needs_input'}>
              <summary className="cursor-pointer px-3 py-2 text-xs text-fog hover:text-mist">
                {card.ai_mode === 'R2' ? 'Options and risks (AI lists them; you decide)' : 'Card guidance'} · red lines {card.red_lines.length}
              </summary>
              <div className="grid gap-3 border-t border-smoke/60 px-3 py-3 text-xs leading-relaxed text-mist md:grid-cols-2">
                <List title="Possible approaches" items={card.options} />
                <List title="Pitfalls" items={card.pitfalls} tone="text-amber" />
                <List title="Red lines (never in the reply)" items={card.red_lines} tone="text-coral" />
                <List title="Questions for you" items={card.ask_salesperson} tone="text-fog" />
              </div>
            </details>

            {/* 工具结果 */}
            {(kb.length > 0 || told.length > 0) && (
              <details className="rounded-lg border border-smoke/60 bg-carbon/60">
                <summary className="cursor-pointer px-3 py-2 text-xs text-fog hover:text-mist">
                  References from tools · knowledge base {kb.length} · already told us {told.length}
                </summary>
                <div className="max-h-56 space-y-2 overflow-y-auto border-t border-smoke/60 px-3 py-2">
                  {told.map((x, i) => <div key={i} className="text-xs text-pulse">✓ {x}</div>)}
                  {kb.map((k) => (
                    <div key={k.id} className="rounded-md border border-smoke/50 bg-obsidian px-2.5 py-1.5">
                      <div className="text-[11px] text-ash">{k.id} · {k.doc_title}</div>
                      <div className="whitespace-pre-wrap text-xs text-mist">{k.content}</div>
                    </div>
                  ))}
                </div>
              </details>
            )}

            {/* ③ 槽位表单 */}
            {editSlots ? (
              <div className="space-y-3 rounded-lg border border-amber/30 bg-amber/[0.04] p-3">
                <div className="flex items-center gap-2 text-xs">
                  <Icon name="hand" className="h-3.5 w-3.5 text-amber" />
                  <span className="font-semibold text-amber">Fill in the key facts</span>
                  <span className="text-ash">AI never fills these. They are used word for word in the reply.</span>
                </div>
                {[...card.required_slots, ...card.optional_slots].map((s) => {
                  const req = card.required_slots.includes(s);
                  const bad = showMissing && missing.has(s.name);
                  return (
                    <div key={s.name}>
                      <label className="mb-1 flex flex-wrap items-center gap-1.5 text-xs text-mist">
                        <span className="font-medium">{s.name}</span>
                        {req ? <span className="text-coral">*</span> : <span className="text-ash">(optional)</span>}
                        {s.system && <Badge tone="amber" className="py-0 text-[10px]">your decision</Badge>}
                        {s.suggest_from && <Badge tone="gray" className="py-0 text-[10px]">see references: {s.suggest_from === 'kb' ? 'knowledge base' : 'customer history'}</Badge>}
                      </label>
                      {s.description !== s.name && <div className="mb-1 text-[11px] text-ash">{s.description}</div>}
                      <textarea rows={s.system ? 2 : 1} value={slots[s.name] ?? ''} disabled={working}
                        onChange={(e) => setSlots((x) => ({ ...x, [s.name]: e.target.value }))}
                        placeholder={s.example ? `e.g. ${s.example}` : s.system ? 'e.g. which approach you choose, and your numbers' : 'To be confirmed by you'}
                        className={clsx('field resize-y text-[13px]', bad && 'border-coral/70')} />
                      {bad && <div className="mt-0.5 text-[11px] text-coral">Required</div>}
                    </div>
                  );
                })}
                <div className="flex items-center gap-2">
                  <button className="btn-primary" disabled={working} onClick={submit}>
                    {busy === 'slots' ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="sparkle" />}Generate draft
                  </button>
                  {view.status === 'drafted' && <button className="btn-quiet" onClick={() => setEditSlots(false)} disabled={working}>Cancel</button>}
                  {busy === 'slots' && <span className="text-[11px] text-ash">Drafting, then polishing. The local model takes about 10–60 seconds.</span>}
                </div>
              </div>
            ) : (
              <div className="flex flex-wrap items-center gap-1.5 text-xs">
                <span className="text-ash">Facts used:</span>
                {Object.entries(run.slots ?? {}).filter(([, v]) => v.trim()).map(([k, v]) => (
                  <span key={k} className="max-w-[320px] truncate rounded-md border border-smoke bg-graphite px-2 py-0.5 text-mist" title={`${k}: ${v}`}>{k}: {v}</span>
                ))}
                <button className="btn-quiet px-2 py-0.5 text-xs" onClick={() => setEditSlots(true)} disabled={working}>Edit facts</button>
              </div>
            )}

            {/* ④ ⑤ 草稿与润色 */}
            {view.status === 'drafted' && !editSlots && (
              <div className="space-y-3">
                <Checks dm={dm} pm={pm} kb={kb} />
                <div className="flex gap-1">
                  {(['final', 'draft', 'polished', 'diff'] as const).map((k) => (
                    <button key={k} onClick={() => setTab(k)}
                      className={clsx('rounded-md px-2.5 py-1 text-xs transition-colors', tab === k ? 'bg-graphite text-bone' : 'text-fog hover:text-mist')}>
                      {{ final: 'Reply to send', draft: 'Draft', polished: 'Polished', diff: 'Draft vs polished' }[k]}
                    </button>
                  ))}
                </div>
                {tab === 'final' && (
                  <textarea value={final} onChange={(e) => setFinal(e.target.value)} disabled={working} rows={10}
                    className="field resize-y font-sans text-[13.5px] leading-[22px]" />
                )}
                {tab === 'draft' && <Readonly text={run.draft} />}
                {tab === 'polished' && <Readonly text={run.polished || '(no polished version)'} />}
                {tab === 'diff' && <Diff a={run.draft} b={run.polished} />}
                <div className="flex flex-wrap items-center gap-2">
                  <button className="btn-primary" onClick={() => send(false)} disabled={working || !final.trim()}>
                    {busy === 'send' ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="send" />}Confirm send
                  </button>
                  {pm.accepted && final !== run.draft && <button className="btn-quiet" onClick={() => setFinal(run.draft)} disabled={working}>Use the draft instead</button>}
                  {final !== run.polished && run.polished && pm.accepted && final === run.draft && <button className="btn-quiet" onClick={() => setFinal(run.polished)} disabled={working}>Use the polished version</button>}
                  <span className="flex-1" />
                  <span className="text-[11px] text-ash">
                    LLM time: match {(t.match_llm_ms ?? 0) / 1000}s · draft {(t.draft_llm_ms ?? 0) / 1000}s{t.draft_attempts && t.draft_attempts > 1 ? ` (${t.draft_attempts} tries)` : ''} · polish {(t.polish_llm_ms ?? 0) / 1000}s
                  </span>
                  <button className="btn-quiet hover:text-coral" onClick={discard} disabled={working}><Icon name="trash" />Discard</button>
                </div>
                <p className="text-[11px] text-ash">Sending is a stub: the reply is recorded in this conversation and stored with the draft and polished versions; no email goes out.</p>
              </div>
            )}
          </>
        )}
      </div>
    </div>
  );
}

function List({ title, items, tone = 'text-mist' }: { title: string; items: string[]; tone?: string }) {
  if (!items?.length) return null;
  return (
    <div>
      <div className="mb-1 text-[11px] font-semibold text-ash">{title}</div>
      <ul className="space-y-1">{items.map((x, i) => <li key={i} className={tone}>· {x}</li>)}</ul>
    </div>
  );
}

function Readonly({ text }: { text: string }) {
  return <div className="whitespace-pre-wrap rounded-lg border border-smoke/60 bg-obsidian px-3 py-2.5 text-[13.5px] leading-[22px] text-mist">{text}</div>;
}

function Checks({ dm, pm, kb }: { dm: RunView['run']['draft_meta']; pm: RunView['run']['polish_meta']; kb: KBSource[] }) {
  const titles = new Map(kb.map((k) => [k.id, k.doc_title]));
  const rows: { tone: 'coral' | 'amber' | 'pulse' | 'gray'; text: string }[] = [];
  for (const h of dm.red_line_hits ?? []) rows.push({ tone: 'coral', text: `Red line: "${h.match}" — ${h.red_line}. Sending is blocked unless you confirm.` });
  for (const f of dm.missing_facts ?? []) rows.push({ tone: 'coral', text: `Not used word for word: ${f}` });
  for (const w of dm.warnings ?? []) rows.push({ tone: 'amber', text: w });
  if (pm.accepted === false) rows.push({ tone: 'amber', text: pm.reason ?? 'The polish was discarded' });
  if (pm.accepted) rows.push({ tone: 'pulse', text: `Polish kept every fact (style from ${pm.refs_used ?? 0} past replies)` });
  return (
    <div className="space-y-1.5">
      {rows.map((r, i) => (
        <div key={i} className={clsx('flex gap-2 rounded-lg border px-3 py-1.5 text-xs leading-relaxed',
          r.tone === 'coral' ? 'border-coral/30 bg-coral/[0.07] text-mist' : r.tone === 'amber' ? 'border-amber/30 bg-amber/[0.06] text-mist' : 'border-pulse/30 bg-pulse/[0.06] text-mist')}>
          <Icon name={r.tone === 'pulse' ? 'check' : 'warn'} className={clsx('mt-0.5 h-3.5 w-3.5', r.tone === 'coral' ? 'text-coral' : r.tone === 'amber' ? 'text-amber' : 'text-pulse')} />
          <span>{r.text}</span>
        </div>
      ))}
      {(dm.manual_red_lines?.length ?? 0) > 0 && (
        <div className="rounded-lg border border-smoke/60 px-3 py-2 text-xs text-mist">
          <div className="mb-1 text-[11px] text-ash">Check these yourself (can’t be checked automatically):</div>
          {dm.manual_red_lines!.map((x, i) => <label key={i} className="flex items-center gap-2"><input type="checkbox" className="accent-lime" />{x}</label>)}
        </div>
      )}
      {(dm.kb_sources?.length ?? 0) > 0 && (
        <div className="text-[11px] text-ash">Knowledge base used: {dm.kb_sources!.map((id) => `${id} ${titles.get(id) ?? ''}`).join(' · ')}
          {(dm.kb_unknown?.length ?? 0) > 0 && <span className="text-amber"> · cited but not retrieved: {dm.kb_unknown!.join(', ')}</span>}
        </div>
      )}
    </div>
  );
}

/** 词级差异：删掉的标红划线，新增的标绿 */
function Diff({ a, b }: { a: string; b: string }) {
  const parts = useMemo(() => wordDiff(a, b || a), [a, b]);
  return (
    <div className="whitespace-pre-wrap rounded-lg border border-smoke/60 bg-obsidian px-3 py-2.5 text-[13.5px] leading-[22px] text-mist">
      {parts.map((p, i) => p.op === '=' ? <span key={i}>{p.text}</span>
        : p.op === '-' ? <del key={i} className="bg-coral/15 text-coral">{p.text}</del>
          : <ins key={i} className="bg-pulse/15 text-pulse no-underline">{p.text}</ins>)}
    </div>
  );
}

function wordDiff(a: string, b: string): { op: '=' | '-' | '+'; text: string }[] {
  const A = a.split(/(\s+)/), B = b.split(/(\s+)/);
  const n = A.length, m = B.length;
  const dp: number[][] = Array.from({ length: n + 1 }, () => new Array(m + 1).fill(0));
  for (let i = n - 1; i >= 0; i--) for (let j = m - 1; j >= 0; j--) dp[i][j] = A[i] === B[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1]);
  const out: { op: '=' | '-' | '+'; text: string }[] = [];
  const push = (op: '=' | '-' | '+', text: string) => {
    const last = out[out.length - 1];
    if (last && last.op === op) last.text += text; else out.push({ op, text });
  };
  let i = 0, j = 0;
  while (i < n && j < m) {
    if (A[i] === B[j]) { push('=', A[i]); i++; j++; } else if (dp[i + 1][j] >= dp[i][j + 1]) { push('-', A[i]); i++; } else { push('+', B[j]); j++; }
  }
  while (i < n) push('-', A[i++]);
  while (j < m) push('+', B[j++]);
  return out;
}
