import { clsx } from 'clsx';
import { useEffect, useMemo, useState } from 'react';
import { api, type CardMatch, type StrategyCard } from '../lib/api';
import { Badge, Drawer, EmptyState, Icon, PageHeader, Spinner, useFeedback } from '../components/ui';

/** 策略卡页：浏览全部卡片（只读，内容来自 data/strategy-cards.jsonl），以及测试一条消息会匹配到哪张卡。 */
export function CardsPage() {
  const { toast } = useFeedback();
  const [cards, setCards] = useState<StrategyCard[] | null>(null);
  const [enabled, setEnabled] = useState(true);
  const [stage, setStage] = useState<string | null>(null);
  const [mode, setMode] = useState<string | null>(null);
  const [q, setQ] = useState('');
  const [open, setOpen] = useState<StrategyCard | null>(null);

  useEffect(() => {
    api.cards()
      .then((r) => { setCards(r.cards); setEnabled(r.enabled); })
      .catch((e) => { toast(e instanceof Error ? e.message : String(e), 'err'); setCards([]); });
  }, [toast]);

  const stages = useMemo(() => [...new Set((cards ?? []).map((c) => c.stage))], [cards]);
  const list = useMemo(() => {
    const s = q.trim().toLowerCase();
    return (cards ?? []).filter((c) => (!stage || c.stage === stage) && (!mode || c.ai_mode === mode) &&
      (!s || [c.id, c.name, ...c.trigger, ...c.intent].some((x) => x.toLowerCase().includes(s))));
  }, [cards, stage, mode, q]);

  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto max-w-6xl px-8 py-8">
        <PageHeader title="Strategy cards"
          desc="Typical situations in a negotiation and how to handle them. When a customer message matches a card, the chat shows the card, asks you for the key facts it needs, and drafts within its red lines. Cards are read-only here: edit data/strategy-cards.jsonl and restart the server to change them." />

        {cards === null ? (
          <div className="flex justify-center py-16 text-fog"><Spinner /></div>
        ) : !enabled ? (
          <div className="panel"><EmptyState icon="layers" title="No strategy cards loaded"
            hint="Put the cards in data/strategy-cards.jsonl (or set CARDS_FILE) and restart the server. Without cards, every message uses the generic draft." /></div>
        ) : (
          <>
            <div className="mb-5 grid grid-cols-3 gap-3">
              <Stat label="Cards" value={cards.length} />
              <Stat label="R1 · AI drafts, you confirm" value={cards.filter((c) => c.ai_mode === 'R1').length} />
              <Stat label="R2 · AI lists options, you decide" value={cards.filter((c) => c.ai_mode === 'R2').length} />
            </div>

            <div className="mb-4 flex flex-wrap items-center gap-2">
              <div className="relative w-64">
                <Icon name="search" className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-ash" />
                <input className="field pl-8" placeholder="Search cards" value={q} onChange={(e) => setQ(e.target.value)} />
              </div>
              <Chip active={!stage} onClick={() => setStage(null)}>All stages</Chip>
              {stages.map((s) => <Chip key={s} active={stage === s} onClick={() => setStage(stage === s ? null : s)}>{s}</Chip>)}
              <span className="mx-1 h-4 w-px bg-smoke" />
              {['R1', 'R2'].map((m) => <Chip key={m} active={mode === m} onClick={() => setMode(mode === m ? null : m)}>{m}</Chip>)}
            </div>

            {!list.length ? (
              <p className="py-10 text-center text-sm text-ash">No matching cards</p>
            ) : (
              <div className="grid grid-cols-[repeat(auto-fill,minmax(300px,1fr))] gap-3">
                {list.map((c) => (
                  <button key={c.id} onClick={() => setOpen(c)}
                    className="anim-fade-up panel flex flex-col p-4 text-left transition-colors hover:border-smoke">
                    <div className="flex items-start gap-2">
                      <span className="rounded-md bg-teal/10 px-1.5 py-0.5 font-mono text-[11px] font-semibold text-teal">{c.id}</span>
                      <span className="flex-1 text-sm font-medium leading-snug text-bone">{c.name}</span>
                    </div>
                    <div className="mt-2 flex flex-wrap gap-1.5">
                      <Badge tone={c.ai_mode === 'R2' ? 'amber' : 'teal'}>{c.ai_mode === 'R2' ? 'R2 · you decide' : 'R1 · AI drafts'}</Badge>
                      <Badge tone="gray">{c.stage}</Badge>
                      {c.confidence.startsWith('B') && <Badge tone="violet">general practice</Badge>}
                    </div>
                    <p className="mt-3 line-clamp-2 text-xs leading-relaxed text-fog">{c.trigger[0]}</p>
                    <div className="mt-auto flex gap-3 pt-3 text-[11px] text-ash">
                      <span>{c.required_slots.length} facts to fill</span>
                      <span>{c.red_lines.length} red line{c.red_lines.length > 1 ? 's' : ''}</span>
                    </div>
                  </button>
                ))}
              </div>
            )}

            <MatchTest cards={cards} onOpen={setOpen} />
          </>
        )}
      </div>

      <Drawer open={!!open} onClose={() => setOpen(null)} title={open ? `${open.id} · ${open.name}` : ''}
        subtitle={open ? `${open.stage} · ${open.ai_mode === 'R2' ? 'R2: AI only lists options; you decide prices, concessions and terms' : 'R1: AI drafts, you review and send'}` : undefined}>
        {open && <CardDetail c={open} />}
      </Drawer>
    </div>
  );
}

function CardDetail({ c }: { c: StrategyCard }) {
  return (
    <div className="space-y-5 text-[13px] leading-relaxed">
      <Section title="When to use it" items={c.trigger} />
      <Section title="What the customer may be doing" items={c.intent} />
      <div>
        <div className="section-title mb-2">Facts you fill in before drafting</div>
        <ul className="space-y-1.5">
          {c.required_slots.map((s) => (
            <li key={s.name} className="flex flex-wrap items-center gap-1.5 text-mist">
              <span>· {s.name}</span>
              {s.system && <Badge tone="amber" className="py-0 text-[10px]">your decision (added for R2)</Badge>}
              {s.suggest_from && <Badge tone="gray" className="py-0 text-[10px]">usually from {s.suggest_from === 'kb' ? 'the knowledge base' : 'what the customer said'}</Badge>}
              {s.type !== 'text' && <Badge tone="teal" className="py-0 text-[10px]">{s.type}</Badge>}
            </li>
          ))}
        </ul>
      </div>
      <Section title="Possible approaches" items={c.options} />
      <Section title="Pitfalls" items={c.pitfalls} tone="text-amber" />
      <Section title="Red lines (never in the reply)" items={c.red_lines} tone="text-coral" />
      <Section title="Questions for you" items={c.ask_salesperson} tone="text-fog" />
      <Section title="Evidence in the source conversations" items={c.evidence} tone="text-fog" />
      <p className="border-t border-smoke/60 pt-3 text-[11px] text-ash">
        Confidence: {c.confidence}. Filled with defaults (not written by the card author): {c.defaults.join(', ')}.
      </p>
    </div>
  );
}

function MatchTest({ cards, onOpen }: { cards: StrategyCard[]; onOpen: (c: StrategyCard) => void }) {
  const [q, setQ] = useState('');
  const [res, setRes] = useState<CardMatch | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');

  const run = async () => {
    if (!q.trim()) return;
    setBusy(true);
    setErr('');
    try {
      setRes(await api.matchCard(q.trim()));
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  const find = (id?: string) => cards.find((c) => c.id === id);

  return (
    <div className="mt-10">
      <div className="mb-3 flex items-center gap-2">
        <Icon name="search" className="text-fog" />
        <h2 className="text-[15px] font-semibold text-bone">Match test</h2>
        <span className="text-xs text-ash">Paste a customer message to see which card it would use</span>
      </div>
      <form className="flex gap-2" onSubmit={(e) => { e.preventDefault(); run(); }}>
        <textarea rows={2} className="field resize-y" placeholder="e.g. This is our final price, please confirm today."
          value={q} onChange={(e) => setQ(e.target.value)}
          onKeyDown={(e) => { if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) { e.preventDefault(); run(); } }} />
        <button className="btn-ghost self-start" disabled={busy || !q.trim()}>{busy ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="search" />}Match</button>
      </form>
      {err && <p className="mt-3 text-sm text-coral">{err}</p>}
      {res && (
        <div className="anim-fade-up panel mt-4 space-y-2 p-4 text-xs">
          {res.matched ? (
            <div className="flex flex-wrap items-center gap-2">
              <Badge tone="pulse"><Icon name="check" className="h-3 w-3" />Matched</Badge>
              <button className="text-sm font-medium text-bone hover:text-lime" onClick={() => { const c = find(res.card_id); if (c) onOpen(c); }}>
                {res.card_id} · {res.name}
              </button>
              <span className="text-ash">similarity {res.score.toFixed(2)} · confidence {res.confidence.toFixed(2)} · {(res.llm_ms / 1000).toFixed(1)}s</span>
            </div>
          ) : (
            <div className="flex items-center gap-2"><Badge tone="gray">No match</Badge><span className="text-ash">The generic draft would be used, and you can still pick a card in the chat.</span></div>
          )}
          <p className="leading-relaxed text-mist">{res.reason}</p>
          <div className="flex flex-wrap gap-1.5 text-ash">
            Candidates:
            {res.candidates.map((c) => (
              <button key={c.card_id} onClick={() => { const x = find(c.card_id); if (x) onOpen(x); }}
                className={clsx('rounded-md border px-1.5 py-0.5 hover:text-mist', c.card_id === res.card_id ? 'border-pulse/40 text-pulse' : 'border-smoke')}>
                {c.card_id} {c.score.toFixed(2)}
              </button>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}

function Section({ title, items, tone = 'text-mist' }: { title: string; items: string[]; tone?: string }) {
  if (!items?.length) return null;
  return (
    <div>
      <div className="section-title mb-2">{title}</div>
      <ul className="space-y-1">{items.map((x, i) => <li key={i} className={tone}>· {x}</li>)}</ul>
    </div>
  );
}

function Chip({ active, onClick, children }: { active: boolean; onClick: () => void; children: string }) {
  return (
    <button onClick={onClick}
      className={clsx('rounded-full border px-2.5 py-1 text-xs transition-colors', active ? 'border-teal/50 bg-teal/10 text-teal' : 'border-smoke text-fog hover:text-mist')}>
      {children}
    </button>
  );
}

function Stat({ label, value }: { label: string; value: number }) {
  return (
    <div className="panel px-4 py-3">
      <div className="text-[11px] text-ash">{label}</div>
      <div className="mt-1 text-2xl font-semibold text-bone">{value}</div>
    </div>
  );
}
