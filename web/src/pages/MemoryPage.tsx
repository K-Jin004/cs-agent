import { clsx } from 'clsx';
import { useCallback, useEffect, useMemo, useState } from 'react';
import { api, type Conversation, type MemoryRow } from '../lib/api';
import { Avatar, Badge, EmptyState, Icon, Modal, PageHeader, Spinner, useFeedback } from '../components/ui';
import { MemoryCard } from '../components/MemoryCard';

export function MemoryPage() {
  const { toast, confirm } = useFeedback();
  const [mems, setMems] = useState<MemoryRow[] | null>(null);
  const [filter, setFilter] = useState<number | null>(null);
  const [q, setQ] = useState('');
  const [pickOpen, setPickOpen] = useState(false);

  const load = useCallback(async () => {
    try {
      setMems(await api.allMemories());
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), 'err');
      setMems([]);
    }
  }, [toast]);

  useEffect(() => { load(); }, [load]);

  const contacts = useMemo(() => {
    const m = new Map<number, { name: string; email: string; n: number }>();
    for (const r of mems ?? []) {
      const c = m.get(r.contact_id) ?? { name: r.contact_name ?? '', email: r.contact_email, n: 0 };
      c.n++;
      m.set(r.contact_id, c);
    }
    return [...m.entries()];
  }, [mems]);

  const list = useMemo(() => {
    const s = q.trim().toLowerCase();
    return (mems ?? []).filter((m) => (filter === null || m.contact_id === filter) && (!s || m.content.toLowerCase().includes(s)));
  }, [mems, filter, q]);

  const del = async (m: MemoryRow) => {
    if (!(await confirm({ title: 'Delete this memory?', body: 'The original messages stay. It just won’t be used for drafting or polishing anymore.', okText: 'Delete', danger: true }))) return;
    try {
      await api.deleteMemory(m.id);
      setMems((l) => l?.filter((x) => x.id !== m.id) ?? null);
      toast('Memory deleted');
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), 'err');
    }
  };

  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto max-w-6xl px-8 py-8">
        <PageHeader title="Long-term memory"
          desc="Replies you send in remembered conversations are embedded as vectors. Drafting only uses this customer’s own history (to stay consistent). Polishing searches all memories for similar questions to learn your tone and how you answer. Other customers’ prices, percentages and names are hidden first, and their content is never copied into a new email."
          action={<button className="btn-primary" onClick={() => setPickOpen(true)}><Icon name="plus" />Remember a conversation</button>} />

        <div className="mb-6 grid grid-cols-3 gap-3">
          <Stat label="Memories" value={mems?.length ?? '—'} />
          <Stat label="Customers" value={mems ? contacts.length : '—'} />
          <Stat label="Retrieval" value="bge-m3 vectors" small />
        </div>

        <div className="flex gap-6">
          <aside className="w-56 shrink-0">
            <div className="section-title mb-2 px-2">Filter by customer</div>
            <div className="space-y-0.5">
              <FilterItem active={filter === null} onClick={() => setFilter(null)} label="All customers" n={mems?.length ?? 0} />
              {contacts.map(([id, c]) => (
                <FilterItem key={id} active={filter === id} onClick={() => setFilter(id)} label={c.name} n={c.n} avatar />
              ))}
            </div>
          </aside>

          <div className="min-w-0 flex-1">
            <div className="relative mb-4">
              <Icon name="search" className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-ash" />
              <input className="field pl-8" placeholder="Search memory content" value={q} onChange={(e) => setQ(e.target.value)} />
            </div>
            {mems === null ? (
              <div className="flex justify-center py-16 text-fog"><Spinner /></div>
            ) : !list.length ? (
              <EmptyState icon="memory" title={mems.length ? 'No matching memories' : 'No memories yet'}
                hint={mems.length ? undefined : 'Click “Remember a conversation” at the top right, or turn on “Remember this conversation” in a chat.'} />
            ) : (
              <div className="space-y-3">
                {list.map((m) => (
                  <MemoryCard key={m.id} m={m} contact={{ name: m.contact_name ?? '', email: m.contact_email }} onDelete={() => del(m)} />
                ))}
              </div>
            )}
          </div>
        </div>
      </div>
      <RememberModal open={pickOpen} onClose={() => setPickOpen(false)} onDone={load} />
    </div>
  );
}

function Stat({ label, value, small }: { label: string; value: string | number; small?: boolean }) {
  return (
    <div className="panel px-4 py-3">
      <div className="text-[11px] text-ash">{label}</div>
      <div className={clsx('mt-1 font-semibold text-bone', small ? 'text-sm' : 'text-2xl')}>{value}</div>
    </div>
  );
}

function FilterItem({ active, onClick, label, n, avatar }: { active: boolean; onClick: () => void; label: string; n: number; avatar?: boolean }) {
  return (
    <button onClick={onClick}
      className={clsx('flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-[13px] transition-colors',
        active ? 'bg-graphite text-bone' : 'text-fog hover:bg-obsidian hover:text-mist')}>
      {avatar ? <Avatar name={label} size="sm" /> : <span className="flex h-7 w-7 items-center justify-center"><Icon name="layers" className="h-3.5 w-3.5" /></span>}
      <span className="flex-1 truncate">{label}</span>
      <span className="text-[11px] text-ash">{n}</span>
    </button>
  );
}

function RememberModal({ open, onClose, onDone }: { open: boolean; onClose: () => void; onDone: () => void }) {
  const { toast } = useFeedback();
  const [convs, setConvs] = useState<Conversation[] | null>(null);
  const [sel, setSel] = useState<number | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!open) return;
    setConvs(null);
    setSel(null);
    api.conversations().then(setConvs).catch((e) => toast(String(e.message ?? e), 'err'));
  }, [open, toast]);

  const go = async () => {
    if (!sel) return;
    setBusy(true);
    try {
      const r = await api.setRemember(sel, true);
      toast(`Remembered conversation #${sel}: ${r.saved} new memor${r.saved === 1 ? 'y' : 'ies'}${r.saved === 0 ? ' (it has no sent replies yet, or they were already saved)' : ''}`);
      onDone();
      onClose();
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), 'err');
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal open={open} onClose={onClose} title="Remember a conversation" width="max-w-xl"
      footer={<>
        <button className="btn-ghost" onClick={onClose}>Cancel</button>
        <button className="btn-primary" disabled={!sel || busy} onClick={go}>{busy && <Spinner className="h-3.5 w-3.5" />}Remember</button>
      </>}>
      <p className="mb-3 text-xs leading-relaxed text-fog">Saves the replies you already sent in this conversation (with the customer emails they answer) as memories, and keeps saving future replies.</p>
      {convs === null ? (
        <div className="flex justify-center py-8 text-fog"><Spinner /></div>
      ) : !convs.length ? (
        <p className="py-6 text-center text-sm text-ash">No conversations yet</p>
      ) : (
        <div className="max-h-80 space-y-1 overflow-y-auto">
          {convs.map((c) => (
            <button key={c.id} onClick={() => setSel(c.id)}
              className={clsx('flex w-full items-center gap-3 rounded-lg border px-3 py-2 text-left transition-colors',
                sel === c.id ? 'border-lime/50 bg-lime/[0.06]' : 'border-transparent hover:bg-graphite')}>
              <Avatar name={c.contact_name} size="sm" />
              <span className="min-w-0 flex-1">
                <span className="flex items-center gap-2 text-[13px] text-mist">
                  #{c.id} {c.contact_name}
                  {c.remember && <Badge tone="lime">Remembered</Badge>}
                </span>
                <span className="block truncate text-xs text-ash">{c.last_message || 'No messages yet'}</span>
              </span>
            </button>
          ))}
        </div>
      )}
    </Modal>
  );
}
