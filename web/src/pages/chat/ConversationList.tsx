import { clsx } from 'clsx';
import { useMemo, useState } from 'react';
import { LANGUAGES, type Conversation } from '../../lib/api';
import { Avatar, EmptyState, Icon, Modal, Spinner } from '../../components/ui';

export function ConversationList({ convs, loading, current, onSelect, onCreate }: {
  convs: Conversation[];
  loading: boolean;
  current: number | null;
  onSelect: (id: number) => void;
  onCreate: (name: string, email: string, language: string) => Promise<void>;
}) {
  const [q, setQ] = useState('');
  const [open, setOpen] = useState(false);

  const list = useMemo(() => {
    const s = q.trim().toLowerCase();
    if (!s) return convs;
    return convs.filter((c) => c.contact_name.toLowerCase().includes(s) || c.last_message.toLowerCase().includes(s));
  }, [convs, q]);

  return (
    <section className="flex w-72 shrink-0 2xl:w-80 flex-col border-r border-smoke/60 bg-carbon/60">
      <div className="flex h-14 items-center justify-between px-4">
        <h2 className="text-sm font-semibold text-bone">
          Conversations <span className="ml-1 text-xs font-normal text-ash">{convs.length}</span>
        </h2>
        <button className="btn-primary px-2.5 py-1.5 text-xs" onClick={() => setOpen(true)}>
          <Icon name="plus" className="h-3.5 w-3.5" /> New
        </button>
      </div>
      <div className="px-3 pb-3">
        <div className="relative">
          <Icon name="search" className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-ash" />
          <input className="field pl-8" placeholder="Search customers or messages" value={q} onChange={(e) => setQ(e.target.value)} />
        </div>
      </div>
      <div className="flex-1 overflow-y-auto px-2 pb-3">
        {loading && !convs.length ? (
          <div className="flex justify-center py-10 text-fog"><Spinner /></div>
        ) : !list.length ? (
          q ? <p className="py-10 text-center text-xs text-ash">No matching conversations</p> : (
            <EmptyState icon="chat" title="No conversations yet" hint="Create a customer conversation, then type a customer message under “Simulate customer email” and AI drafts a reply."
              action={<button className="btn-primary" onClick={() => setOpen(true)}><Icon name="plus" /> New conversation</button>} />
          )
        ) : (
          list.map((c) => (
            <button key={c.id} onClick={() => onSelect(c.id)}
              className={clsx('mb-0.5 flex w-full items-start gap-3 rounded-lg px-3 py-2.5 text-left transition-colors duration-150',
                c.id === current ? 'bg-graphite' : 'hover:bg-obsidian')}>
              <Avatar name={c.contact_name} />
              <span className="min-w-0 flex-1">
                <span className="flex items-center gap-1.5">
                  <span className={clsx('truncate text-[13px] font-medium', c.id === current ? 'text-bone' : 'text-mist')}>{c.contact_name}</span>
                  {c.remember && <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-lime" title="Remember this conversation: on" />}
                  <span className="ml-auto shrink-0 text-[10px] uppercase text-ash">{c.language}</span>
                </span>
                <span className="mt-0.5 block truncate text-xs text-ash">{c.last_message || 'No messages yet'}</span>
              </span>
            </button>
          ))
        )}
      </div>
      <NewConversationModal open={open} onClose={() => setOpen(false)} onCreate={onCreate} />
    </section>
  );
}

function NewConversationModal({ open, onClose, onCreate }: { open: boolean; onClose: () => void; onCreate: (n: string, e: string, l: string) => Promise<void> }) {
  const [name, setName] = useState('');
  const [email, setEmail] = useState('');
  const [lang, setLang] = useState('en');
  const [busy, setBusy] = useState(false);

  const submit = async () => {
    if (!name.trim()) return;
    setBusy(true);
    try {
      await onCreate(name.trim(), email.trim(), lang);
      setName('');
      setEmail('');
      onClose();
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal open={open} onClose={onClose} title="New conversation"
      footer={<>
        <button className="btn-ghost" onClick={onClose}>Cancel</button>
        <button className="btn-primary" disabled={!name.trim() || busy} onClick={submit}>{busy && <Spinner className="h-3.5 w-3.5" />}Create</button>
      </>}>
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); submit(); }}>
        <div>
          <label className="field-label">Customer name *</label>
          <input className="field" autoFocus placeholder="e.g. John (ACME Ltd)" value={name} onChange={(e) => setName(e.target.value)} />
        </div>
        <div>
          <label className="field-label">Customer email</label>
          <input className="field" type="email" placeholder="Optional: the same email is treated as the same customer and shares history" value={email} onChange={(e) => setEmail(e.target.value)} />
        </div>
        <div>
          <label className="field-label">Reply language</label>
          <div className="flex flex-wrap gap-2">
            {Object.entries(LANGUAGES).map(([k, v]) => (
              <button type="button" key={k} onClick={() => setLang(k)}
                className={clsx('rounded-lg border px-3 py-1.5 text-xs transition-colors', lang === k ? 'border-lime/60 bg-lime/10 text-lime' : 'border-smoke text-fog hover:text-mist')}>
                {v}
              </button>
            ))}
          </div>
        </div>
        <button type="submit" className="hidden" />
      </form>
    </Modal>
  );
}
