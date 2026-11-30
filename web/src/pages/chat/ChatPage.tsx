import { clsx } from 'clsx';
import { useCallback, useEffect, useRef, useState } from 'react';
import { api, ApiError, fmtTime, LANGUAGES, PLACEHOLDER_RE, type Conversation, type Memory, type Message, type RunView, type Sources, type StrategyCard } from '../../lib/api';
import { Avatar, Badge, Drawer, EmptyState, Icon, Spinner, Toggle, useFeedback } from '../../components/ui';
import { MemoryCard } from '../../components/MemoryCard';
import { ConversationList } from './ConversationList';
import { Composer } from './Composer';
import { DraftPanel, type Busy } from './DraftPanel';
import { SummaryPanel } from './SummaryPanel';
import { RunPanel } from './RunPanel';

const BUSY_TEXT: Partial<Record<NonNullable<Busy>, string>> = {
  customer: 'Matching a strategy card (or drafting a generic reply if none fits)…',
  regen: 'AI is regenerating the draft…',
  compose: 'AI is drafting from the conversation and documents…',
};

function loadCurrent(): number | null {
  try {
    const v = Number(localStorage.getItem('conv'));
    return v > 0 ? v : null;
  } catch {
    return null;
  }
}

export function ChatPage() {
  const { toast, confirm } = useFeedback();
  const [convs, setConvs] = useState<Conversation[]>([]);
  const [loadingList, setLoadingList] = useState(true);
  const [current, setCurrent] = useState<number | null>(loadCurrent);
  const [msgs, setMsgs] = useState<Message[]>([]);
  const [draft, setDraft] = useState<Message | null>(null);
  const [draftText, setDraftText] = useState('');
  const [prePolish, setPrePolish] = useState<string | null>(null);
  const [polishRefs, setPolishRefs] = useState<Memory[] | null>(null);
  const [sources, setSources] = useState<Record<number, Sources>>({});
  const [busy, setBusy] = useState<Busy>(null);
  const [memOpen, setMemOpen] = useState(false);
  const [contactMems, setContactMems] = useState<Memory[] | null>(null);
  const [remBusy, setRemBusy] = useState(false);
  const [showSummary, setShowSummary] = useState(() => {
    try {
      return localStorage.getItem('summary') !== '0';
    } catch {
      return true;
    }
  });
  const [summaryKey, setSummaryKey] = useState(0);
  const [runView, setRunView] = useState<RunView | null>(null);
  const [cardList, setCardList] = useState<StrategyCard[]>([]);
  const scrollRef = useRef<HTMLDivElement>(null);

  const conv = convs.find((c) => c.id === current) ?? null;
  const edited = !!draft && draftText !== draft.content;

  const fail = useCallback((e: unknown) => toast(e instanceof Error ? e.message : String(e), 'err'), [toast]);

  const loadList = useCallback(async () => {
    try {
      setConvs(await api.conversations());
    } catch (e) {
      fail(e);
    } finally {
      setLoadingList(false);
    }
  }, [fail]);

  const loadMsgs = useCallback(async (id: number) => {
    const list = await api.messages(id);
    const d = list.find((m) => m.status === 'draft') ?? null;
    setMsgs(list.filter((m) => m.status === 'sent'));
    setDraft(d);
    api.openRun(id).then((r) => setRunView(r.run)).catch(() => setRunView(null));
    setDraftText(d?.content ?? '');
    setPrePolish(null);
    setPolishRefs(null);
  }, []);

  useEffect(() => { loadList(); }, [loadList]);

  useEffect(() => {
    api.cards().then((r) => setCardList(r.cards)).catch(() => setCardList([]));
  }, []);

  useEffect(() => {
    try {
      localStorage.setItem('summary', showSummary ? '1' : '0');
    } catch {
      /* ignore */
    }
  }, [showSummary]);

  useEffect(() => {
    try {
      if (current) localStorage.setItem('conv', String(current));
    } catch {
      /* ignore */
    }
    setMsgs([]);
    setDraft(null);
    setRunView(null);
    setContactMems(null);
    setMemOpen(false);
    if (current) loadMsgs(current).catch(fail);
  }, [current, loadMsgs, fail]);

  // 新消息 / 草稿出现时滚到底部
  useEffect(() => {
    const el = scrollRef.current;
    if (el) el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' });
  }, [msgs.length, draft?.id, busy]);

  const applyResult = (id: number, r: Partial<Sources>) => {
    setSources((s) => ({ ...s, [id]: { memories: r.memories ?? [], kb: r.kb ?? [], warnings: r.warnings ?? [] } }));
  };

  /* ---------- 操作 ---------- */

  const createConv = async (name: string, email: string, language: string) => {
    try {
      const c = await api.createConversation(name, email, language);
      await loadList();
      setCurrent(c.id);
      toast(`Created conversation: ${c.contact_name}`);
    } catch (e) {
      fail(e);
      throw e;
    }
  };

  const customerSend = async (content: string) => {
    if (!current) return false;
    setBusy('customer');
    // 先把客户来信显示出来，草稿生成要等几十秒
    setMsgs((l) => [...l, { id: -Date.now(), conversation_id: current, sender: 'customer', content, status: 'sent', created_at: new Date().toISOString() }]);
    try {
      const r = await api.customerMessage(current, content);
      await loadMsgs(current);
      loadList();
      if (r.run) setRunView(r.run);
      if (r.run?.status === 'needs_input') toast(`Matched card ${r.run.card?.id}: fill in the key facts`, 'info');
      else if (r.draft_error) toast(`Customer email saved, but drafting failed: ${r.draft_error}`, 'err');
      if (!r.draft_error && r.draft) applyResult(current, r);
      return true;
    } catch (e) {
      fail(e);
      loadMsgs(current).catch(() => {});
      return false;
    } finally {
      setBusy(null);
    }
  };

  const compose = async (instruction: string) => {
    if (!current) return false;
    if (edited && !(await confirm({ title: 'Replace the current draft?', body: 'You have edited the current draft. A new AI draft replaces it and your edits are lost.', okText: 'Replace', danger: true }))) return false;
    setBusy('compose');
    try {
      const r = await api.compose(current, instruction);
      await loadMsgs(current);
      applyResult(current, r);
      return true;
    } catch (e) {
      fail(e);
      return false;
    } finally {
      setBusy(null);
    }
  };

  const regen = async () => {
    if (!current) return;
    if (edited && !(await confirm({ title: 'Regenerate the draft?', body: 'You have edited the draft. Regenerating discards your edits, including numbers you filled in.', okText: 'Regenerate', danger: true }))) return;
    setBusy('regen');
    try {
      const r = await api.regenerate(current);
      await loadMsgs(current);
      applyResult(current, r);
    } catch (e) {
      fail(e);
    } finally {
      setBusy(null);
    }
  };

  const send = async () => {
    if (!draft || !current) return;
    const left = (draftText.match(PLACEHOLDER_RE) ?? []).length;
    const nWarn = sources[current]?.warnings.length ?? 0;
    if (left > 0) {
      const ok = await confirm({
        title: `${left} placeholder${left > 1 ? 's' : ''} not filled in`,
        body: <>The customer will see text like <code className="rounded bg-graphite px-1 text-amber">[需业务员确认：…]</code>. Send anyway?</>,
        okText: 'Send anyway', danger: true,
      });
      if (!ok) return;
    } else if (nWarn > 0 && !edited) {
      const ok = await confirm({ title: 'The draft has warnings', body: `This draft has ${nWarn} warning${nWarn > 1 ? 's' : ''} and you haven’t edited it. Send it as is?`, okText: 'Send as is', danger: true });
      if (!ok) return;
    }
    setBusy('send');
    try {
      await api.send(draft.id, draftText);
      setSources((s) => {
        const n = { ...s };
        delete n[current];
        return n;
      });
      await loadMsgs(current);
      loadList();
      setSummaryKey((k) => k + 1); // 回复发出后，摘要自动增量更新
      toast(conv?.remember ? 'Sent and saved to memory' : 'Sent');
    } catch (e) {
      fail(e);
    } finally {
      setBusy(null);
    }
  };

  const discard = async () => {
    if (!draft || !current) return;
    if (edited && !(await confirm({ title: 'Discard the draft?', body: 'Your edits will be lost.', okText: 'Discard', danger: true }))) return;
    setBusy('discard');
    try {
      await api.discard(draft.id);
      await loadMsgs(current);
    } catch (e) {
      fail(e);
    } finally {
      setBusy(null);
    }
  };

  const polish = async () => {
    if (!draft) return;
    setBusy('polish');
    try {
      const r = await api.polish(draft.id, draftText);
      setPrePolish(draftText);
      setDraftText(r.content);
      setPolishRefs(r.references ?? []);
      const n = r.references?.length ?? 0;
      toast(`Polished${n ? ` using ${n} of your past replies` : ' (no similar past replies, generic style)'}. ${r.numbers_checked} number${r.numbers_checked === 1 ? '' : 's'} checked${r.attempts > 1 ? ` (passed on attempt ${r.attempts})` : ''}. Read it once more before sending.`);
    } catch (e) {
      if (e instanceof ApiError) {
        const b = e.body as { placeholders?: string[]; missing?: string[]; added?: string[]; added_terms?: string[]; added_denial?: boolean };
        let msg = e.message;
        if (b.placeholders?.length) msg += ':\n' + b.placeholders.join('\n');
        if (b.missing?.length) msg += `\nNumbers missing or changed after polishing: ${b.missing.join(', ')}`;
        if (b.added?.length) msg += `\nNumbers added by polishing: ${b.added.join(', ')}`;
        if (b.added_terms?.length) msg += `\nTerms added that the draft didn’t have: ${b.added_terms.join(', ')} (probably copied from a past reply)`;
        if (b.added_denial) msg += '\nPolishing added a denial (e.g. "we don’t have")';
        toast(msg, 'err');
      } else fail(e);
    } finally {
      setBusy(null);
    }
  };

  const undoPolish = () => {
    if (prePolish !== null) setDraftText(prePolish);
    setPrePolish(null);
    setPolishRefs(null);
    toast('Restored the text from before polishing', 'info');
  };

  const toggleRemember = async (on: boolean) => {
    if (!current) return;
    setRemBusy(true);
    try {
      const r = await api.setRemember(current, on);
      await loadList();
      toast(on ? `“Remember this conversation” is on: ${r.saved} new memor${r.saved === 1 ? 'y' : 'ies'}` : 'Off: future replies won’t be saved to memory (existing ones are kept)', on ? 'ok' : 'info');
      if (memOpen) setContactMems(await api.contactMemories(current));
    } catch (e) {
      fail(e);
    } finally {
      setRemBusy(false);
    }
  };

  const openMemories = async () => {
    if (!current) return;
    setMemOpen(true);
    setContactMems(null);
    try {
      setContactMems(await api.contactMemories(current));
    } catch (e) {
      fail(e);
    }
  };

  const deleteMemory = async (m: Memory) => {
    if (!(await confirm({ title: 'Delete this memory?', body: 'The original messages stay. It just won’t be used for drafting or polishing anymore.', okText: 'Delete', danger: true }))) return;
    try {
      await api.deleteMemory(m.id);
      setContactMems((l) => l?.filter((x) => x.id !== m.id) ?? null);
      toast('Memory deleted');
    } catch (e) {
      fail(e);
    }
  };

  /* ---------- 渲染 ---------- */

  return (
    <div className="flex h-full">
      <ConversationList convs={convs} loading={loadingList} current={current} onSelect={setCurrent} onCreate={createConv} />

      {!conv ? (
        <div className="flex flex-1 items-center justify-center">
          <EmptyState icon="chat" title={convs.length ? 'Pick a conversation' : 'Start with a new conversation'}
            hint="Enter a customer email. AI drafts a reply from this customer’s history and the knowledge base, leaving key figures as placeholders for you. After you fill them in, polishing follows how you answered similar questions before." />
        </div>
      ) : (
        <section className="flex min-w-0 flex-1 flex-col">
          <header className="flex h-14 shrink-0 items-center gap-3 border-b border-smoke/60 px-6">
            <Avatar name={conv.contact_name} />
            <div className="min-w-0">
              <div className="truncate text-sm font-semibold text-bone">{conv.contact_name}</div>
              <div className="flex items-center gap-1.5 text-[11px] text-ash">
                <Icon name="globe" className="h-3 w-3" />{LANGUAGES[conv.language] ?? conv.language} · conversation #{conv.id}
              </div>
            </div>
            <div className="ml-auto flex shrink-0 items-center gap-3">
              <span title="When on, replies sent in this conversation (past and future) are saved to memory. Drafts for this customer stay consistent with them, and polishing for any customer with a similar question follows your tone and approach.">
                <Toggle checked={conv.remember} disabled={remBusy} onChange={toggleRemember}
                  label={<span className="flex items-center gap-1.5 whitespace-nowrap text-xs text-mist">{remBusy && <Spinner className="h-3 w-3" />}Remember this conversation</span>} />
              </span>
              <button className="btn-ghost px-3 py-1.5 text-xs" onClick={openMemories}><Icon name="memory" className="h-3.5 w-3.5" />Customer memory</button>
              {!showSummary && (
                <button className="btn-ghost px-3 py-1.5 text-xs" onClick={() => setShowSummary(true)}><Icon name="notes" className="h-3.5 w-3.5" />Summary</button>
              )}
            </div>
          </header>

          <div ref={scrollRef} className="flex-1 overflow-y-auto px-6 py-5">
            <div className="mx-auto max-w-3xl space-y-4">
              {!msgs.length && !draft && !busy && (
                <EmptyState icon="mail" title="No messages yet" hint="Type a customer message under “Simulate customer email” below and AI drafts a reply. Or use “AI write for me” to write to the customer first." />
              )}
              {msgs.map((m) => <Bubble key={m.id} m={m} name={conv.contact_name} />)}

              {busy && BUSY_TEXT[busy] && (
                <div className="anim-fade-up panel relative overflow-hidden px-4 py-4">
                  <div className="shimmer absolute inset-0" />
                  <div className="relative flex items-center gap-2.5 text-sm text-lime"><Spinner className="h-4 w-4" />{BUSY_TEXT[busy]}</div>
                  <p className="relative mt-1.5 text-xs text-ash">The local model usually takes 20–60 seconds.</p>
                </div>
              )}

              {runView && runView.status !== 'no_card' && !(busy && BUSY_TEXT[busy]) && (
                <RunPanel view={runView} cards={cardList} chatBusy={busy !== null} onChange={setRunView}
                  onGeneric={() => current && loadMsgs(current)}
                  onSent={async () => {
                    if (!current) return;
                    await loadMsgs(current);
                    loadList();
                    setSummaryKey((k) => k + 1);
                  }} />
              )}

              {runView?.status === 'no_card' && draft && !(busy && BUSY_TEXT[busy]) && cardList.length > 0 && (
                <NoCardBar view={runView} cards={cardList} disabled={busy !== null} onPicked={(v) => { setRunView(v); if (current) loadMsgs(current); }} />
              )}

              {draft && !(runView && runView.status !== 'no_card') && !(busy && BUSY_TEXT[busy]) && (
                <DraftPanel text={draftText} setText={setDraftText} edited={edited} sources={sources[conv.id]} busy={busy}
                  canUndo={prePolish !== null} polishRefs={polishRefs} onSend={send} onPolish={polish} onUndo={undoPolish} onRegen={regen} onDiscard={discard} />
              )}
            </div>
          </div>

          <Composer busy={busy} onCompose={compose} onCustomer={customerSend} />
        </section>
      )}

      {conv && showSummary && (
        <SummaryPanel key={conv.id} convId={conv.id} msgCount={msgs.filter((m) => m.id > 0).length} refreshKey={summaryKey}
          chatBusy={busy !== null} onClose={() => setShowSummary(false)} />
      )}

      <Drawer open={memOpen} onClose={() => setMemOpen(false)} title={`Memory: ${conv?.contact_name ?? ''}`}
        subtitle="Saved Q&A from this customer’s conversations. Drafting uses it to stay consistent, and polishing uses it to match your writing. Only conversations with “Remember this conversation” turned on are saved.">
        {contactMems === null ? (
          <div className="flex justify-center py-10 text-fog"><Spinner /></div>
        ) : !contactMems.length ? (
          <EmptyState icon="memory" title="No memories for this customer" hint="Turn on “Remember this conversation” at the top and the replies you send are saved here." />
        ) : (
          <div className="space-y-3">
            {contactMems.map((m) => <MemoryCard key={m.id} m={m} onDelete={() => deleteMemory(m)} />)}
          </div>
        )}
      </Drawer>
    </div>
  );
}

function NoCardBar({ view, cards, disabled, onPicked }: { view: RunView; cards: StrategyCard[]; disabled: boolean; onPicked: (v: RunView) => void }) {
  const { toast } = useFeedback();
  const [busy, setBusy] = useState(false);
  const pick = async (id: string) => {
    if (!id) return;
    setBusy(true);
    try {
      const r = await api.pickCard(view.run.id, id);
      onPicked(r.run);
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), 'err');
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="flex flex-wrap items-center gap-2 rounded-lg border border-smoke/60 bg-carbon/60 px-3 py-2 text-xs text-fog">
      <Icon name="layers" className="h-3.5 w-3.5 text-teal" />
      <span>No strategy card matched, so this is a generic draft.</span>
      <span className="text-ash">{view.run.match.reason}</span>
      <select className="field ml-auto w-auto py-1 text-xs" value="" disabled={disabled || busy} onChange={(e) => pick(e.target.value)}>
        <option value="">Use a card instead…</option>
        {cards.map((c) => <option key={c.id} value={c.id}>{c.id} · {c.name}</option>)}
      </select>
      {busy && <Spinner className="h-3.5 w-3.5" />}
    </div>
  );
}

function Bubble({ m, name }: { m: Message; name: string }) {
  const agent = m.sender === 'agent';
  return (
    <div className={clsx('anim-fade-up flex gap-2.5', agent && 'flex-row-reverse')}>
      {agent ? (
        <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-lime/15 text-lime"><Icon name="user" className="h-3.5 w-3.5" /></span>
      ) : (
        <Avatar name={name} size="sm" />
      )}
      <div className={clsx('flex max-w-[78%] flex-col', agent && 'items-end')}>
        <div className={clsx('whitespace-pre-wrap break-words rounded-2xl px-4 py-2.5 text-[13.5px] leading-relaxed',
          agent ? 'rounded-tr-md border border-lime/20 bg-lime/[0.08] text-bone' : 'rounded-tl-md border border-smoke/60 bg-obsidian text-mist')}>
          {m.content}
        </div>
        <span className="mt-1 flex items-center gap-1.5 px-1 text-[10px] text-ash">
          {agent ? 'Me' : 'Customer'} · {fmtTime(m.created_at)}
          {agent && <Badge tone="gray" className="py-0 text-[9px]">Sent</Badge>}
        </span>
      </div>
    </div>
  );
}
