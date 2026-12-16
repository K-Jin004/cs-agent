import { clsx } from 'clsx';
import { useState } from 'react';
import type { KBHit, Memory } from '../../lib/api';
import { Badge, Icon } from '../../components/ui';

type Tab = 'own' | 'kb';

/** Which material the draft consulted: this customer's past correspondence / the knowledge base */
export function SourcesView({ memories, kb }: { memories: Memory[]; kb: KBHit[] }) {
  const own = memories;
  const tabs: { id: Tab; label: string; n: number }[] = [
    { id: 'own', label: 'This customer', n: own.length },
    { id: 'kb', label: 'Knowledge base', n: kb.length },
  ];
  const [open, setOpen] = useState(false);
  const [tab, setTab] = useState<Tab>(own.length ? 'own' : 'kb');
  const total = memories.length + kb.length;

  if (!total) {
    return <p className="flex items-center gap-1.5 text-xs text-ash"><Icon name="info" className="h-3.5 w-3.5" />No related history or documents were found for this customer, so anything uncertain in the draft is a placeholder.</p>;
  }

  return (
    <div className="rounded-lg border border-smoke/60 bg-carbon/60">
      <button className="flex w-full items-center gap-2 px-3 py-2 text-left text-xs text-fog hover:text-mist" onClick={() => setOpen(!open)}>
        <Icon name="chevron" className={clsx('h-3.5 w-3.5 transition-transform', open && 'rotate-90')} />
        <Icon name="layers" className="h-3.5 w-3.5" />
        Draft sources
        <span className="flex gap-1.5">
          {own.length > 0 && <Badge tone="lime">This customer {own.length}</Badge>}
          {kb.length > 0 && <Badge tone="teal">Docs {kb.length}</Badge>}
        </span>
      </button>
      {open && (
        <div className="border-t border-smoke/60 px-3 pb-3 pt-2">
          <div className="mb-2 flex gap-1">
            {tabs.map((t) => (
              <button key={t.id} disabled={!t.n} onClick={() => setTab(t.id)}
                className={clsx('rounded-md px-2.5 py-1 text-xs transition-colors disabled:opacity-30',
                  tab === t.id ? 'bg-graphite text-bone' : 'text-fog hover:text-mist')}>
                {t.label} {t.n}
              </button>
            ))}
          </div>
          <div className="max-h-64 space-y-2 overflow-y-auto">
            {tab === 'own' && own.map((m) => (
              <SourceCard key={m.id} meta={`Conversation #${m.conversation_id} · similarity ${sim(m.distance)}`} text={m.content} />
            ))}
            {tab === 'kb' && kb.map((h) => (
              <SourceCard key={h.id} meta={`${h.doc_title} · chunk ${h.seq + 1} · ${h.via ?? ''} · similarity ${sim(h.distance)}`} text={h.content} />
            ))}
          </div>
        </div>
      )}
    </div>
  );
}

function sim(distance: number) {
  return `${Math.round((1 - distance) * 100)}%`;
}

function SourceCard({ meta, text }: { meta: string; text: string }) {
  return (
    <div className="rounded-lg border border-smoke/50 bg-obsidian px-3 py-2">
      <div className="mb-1 text-[11px] text-ash">{meta}</div>
      <div className="whitespace-pre-wrap text-xs leading-relaxed text-mist">{text}</div>
    </div>
  );
}

/** Which "my past replies" polishing consulted (all remembered conversations; style only) */
export function PolishRefs({ refs }: { refs: Memory[] }) {
  const [open, setOpen] = useState(false);
  if (!refs.length) {
    return <p className="flex items-center gap-1.5 text-xs text-ash"><Icon name="wand" className="h-3.5 w-3.5" />No similar past replies were found, so the polish used a generic style. The more conversations you save, the more it sounds like you.</p>;
  }
  return (
    <div className="rounded-lg border border-violet/30 bg-violet/[0.04]">
      <button className="flex w-full items-center gap-2 px-3 py-2 text-left text-xs text-fog hover:text-mist" onClick={() => setOpen(!open)}>
        <Icon name="chevron" className={clsx('h-3.5 w-3.5 transition-transform', open && 'rotate-90')} />
        <Icon name="wand" className="h-3.5 w-3.5 text-violet" />
        Polish used <Badge tone="violet">{refs.length} of your past replies</Badge>
        <span className="text-ash">tone and approach only, no content copied</span>
      </button>
      {open && (
        <div className="max-h-64 space-y-2 overflow-y-auto border-t border-violet/20 px-3 pb-3 pt-2">
          {refs.map((m) => (
            <SourceCard key={m.id}
              meta={`${m.other_customer ? `Other customer ${m.contact_name ?? ''} (prices and names hidden)` : 'This customer'} · conversation #${m.conversation_id} · similarity ${sim(m.distance)}`}
              text={m.content} />
          ))}
        </div>
      )}
    </div>
  );
}
