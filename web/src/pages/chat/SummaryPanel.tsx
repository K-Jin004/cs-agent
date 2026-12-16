import { clsx } from 'clsx';
import { useCallback, useEffect, useRef, useState } from 'react';
import { api, fmtTime, type SummaryItem, type SummaryResponse } from '../../lib/api';
import { Badge, Icon, Spinner, useFeedback, type IconName } from '../../components/ui';

type SectionKey = 'known' | 'needs' | 'we_told' | 'open' | 'customer';

const SECTIONS: { key: SectionKey; title: string; hint: string; icon: IconName; tone: string }[] = [
  { key: 'known', title: 'Already told us', hint: 'Don’t ask the customer again', icon: 'check', tone: 'text-pulse' },
  { key: 'open', title: 'Open questions', hint: 'Who is waiting on what', icon: 'info', tone: 'text-amber' },
  { key: 'needs', title: 'What they need', hint: 'Products, specs, quantities', icon: 'layers', tone: 'text-teal' },
  { key: 'we_told', title: 'What we said', hint: 'Answers, quotes and promises', icon: 'send', tone: 'text-lime' },
  { key: 'customer', title: 'About the customer', hint: 'Company, market, use case', icon: 'user', tone: 'text-violet' },
];

/**
 * Conversation summary on the right: the AI organizes what the customer already said, what we said and the open issues, so the customer is not asked twice.
 * When refreshKey changes (the salesperson just sent a reply) it updates incrementally; when msgCount changes it only refreshes the "out of date" hint.
 */
export function SummaryPanel({ convId, msgCount, refreshKey, chatBusy, onClose }: {
  convId: number;
  msgCount: number;
  refreshKey: number;
  chatBusy: boolean;
  onClose: () => void;
}) {
  const { toast } = useFeedback();
  const [data, setData] = useState<SummaryResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const lastKey = useRef(refreshKey);

  const load = useCallback(async () => {
    try {
      setData(await api.summary(convId));
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), 'err');
    } finally {
      setLoading(false);
    }
  }, [convId, toast]);

  const refresh = useCallback(async (full = false, quiet = false) => {
    setBusy(true);
    try {
      const r = await api.refreshSummary(convId, full);
      setData(r);
      if (!quiet) toast('Summary updated');
    } catch (e) {
      if (!quiet) toast(e instanceof Error ? e.message : String(e), 'err');
    } finally {
      setBusy(false);
    }
  }, [convId, toast]);

  useEffect(() => {
    setLoading(true);
    setData(null);
    load();
  }, [load]);

  // a new message came in: update the "out of date" hint
  useEffect(() => {
    if (!loading) load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [msgCount]);

  // a reply was just sent: if a summary exists, update it incrementally
  useEffect(() => {
    if (refreshKey === lastKey.current) return;
    lastKey.current = refreshKey;
    if (data?.summary) refresh(false, true);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [refreshKey]);

  const s = data?.summary;
  const stale = (data?.new_messages ?? 0) > 0;
  const nothingToSummarize = !s && msgCount === 0;

  return (
    <aside className="flex w-72 shrink-0 2xl:w-80 flex-col border-l border-smoke/60 bg-carbon/60">
      <div className="flex h-14 shrink-0 items-center gap-2 border-b border-smoke/60 px-4">
        <Icon name="notes" className="h-4 w-4 text-lime" />
        <span className="text-sm font-semibold text-bone">Summary</span>
        {busy && <Spinner className="h-3.5 w-3.5 text-lime" />}
        <span className="ml-auto flex items-center gap-1">
          {s && (
            <button className="btn-quiet px-2 py-1 text-xs" disabled={busy} onClick={(e) => refresh(e.shiftKey)}
              title={stale ? 'Merge the new messages into the summary (Shift-click: rebuild from scratch)' : 'Up to date. Shift-click to rebuild it from scratch'}>
              <Icon name="refresh" className="h-3.5 w-3.5" />Update
            </button>
          )}
          <button className="btn-quiet px-1.5 py-1" onClick={onClose} aria-label="Hide summary" title="Hide summary"><Icon name="x" className="h-3.5 w-3.5" /></button>
        </span>
      </div>

      <div className="flex-1 overflow-y-auto px-4 py-4">
        {loading ? (
          <div className="flex justify-center py-10 text-fog"><Spinner /></div>
        ) : !s ? (
          <div className="flex flex-col items-center gap-3 px-2 py-10 text-center">
            <span className="flex h-10 w-10 items-center justify-center rounded-xl bg-lime/10 text-lime"><Icon name="notes" className="h-5 w-5" /></span>
            <div className="text-sm font-medium text-mist">No summary yet</div>
            <p className="text-xs leading-relaxed text-ash">
              {nothingToSummarize
                ? 'Once there are messages, AI can sum up what the customer already told you, what you said, and what is still open.'
                : 'AI sums up what the customer already told you, what you said, and what is still open, so you don’t ask the same thing twice. Drafts use it too.'}
            </p>
            <button className="btn-primary mt-1" disabled={busy || nothingToSummarize} onClick={() => refresh(true)}>
              {busy ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="sparkle" />}Summarize conversation
            </button>
            {busy && <p className="text-[11px] text-ash">The local model usually takes 20–60 seconds.</p>}
          </div>
        ) : (
          <div className={clsx('space-y-4 transition-opacity', busy && 'opacity-60')}>
            {stale && (
              <button onClick={() => refresh(false)} disabled={busy || chatBusy}
                className="flex w-full items-center gap-2 rounded-lg border border-amber/30 bg-amber/[0.07] px-3 py-2 text-left text-xs text-amber transition-colors hover:bg-amber/[0.12] disabled:opacity-60">
                <Icon name="info" className="h-3.5 w-3.5" />
                <span className="flex-1">{data!.new_messages} new message{data!.new_messages > 1 ? 's' : ''} since this summary</span>
                <span className="font-medium">Update</span>
              </button>
            )}

            {s.overview && <p className="text-[13px] leading-relaxed text-mist">{s.overview}</p>}

            {SECTIONS.map((sec) => (
              <Section key={sec.key} title={sec.title} hint={sec.hint} icon={sec.icon} tone={sec.tone} items={s[sec.key] ?? []} highlight={sec.key === 'known'} />
            ))}

            <p className="border-t border-smoke/60 pt-3 text-[11px] leading-relaxed text-ash">
              Written by AI from the messages{data?.updated_at ? ` · updated ${fmtTime(data.updated_at)}` : ''}. Items marked
              <Icon name="warn" className="mx-1 inline h-3 w-3 align-[-2px] text-amber" />
              have numbers that don’t appear in any message. Drafts skip those items.
            </p>
          </div>
        )}
      </div>
    </aside>
  );
}

function Section({ title, hint, icon, tone, items, highlight }: {
  title: string; hint: string; icon: IconName; tone: string; items: SummaryItem[]; highlight?: boolean;
}) {
  if (!items.length) return null;
  return (
    <div className={clsx(highlight && 'rounded-lg border border-pulse/25 bg-pulse/[0.05] p-3')}>
      <div className="mb-1.5 flex items-center gap-1.5">
        <Icon name={icon} className={clsx('h-3.5 w-3.5', tone)} />
        <span className="text-xs font-semibold text-bone">{title}</span>
        <Badge tone="gray" className="py-0 text-[10px]">{items.length}</Badge>
      </div>
      <div className="mb-2 text-[11px] text-ash">{hint}</div>
      <ul className="space-y-1.5">
        {items.map((it, i) => (
          <li key={i} className={clsx('flex gap-2 text-[12.5px] leading-relaxed', it.unverified ? 'text-amber' : 'text-mist')}
            title={it.unverified ? 'Has numbers that don’t appear in any message. Check before relying on it.' : undefined}>
            {it.unverified
              ? <Icon name="warn" className="mt-[3px] h-3 w-3 text-amber" />
              : <span className={clsx('mt-[7px] h-1 w-1 shrink-0 rounded-full', highlight ? 'bg-pulse' : 'bg-fog')} />}
            <span>{it.text}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}
