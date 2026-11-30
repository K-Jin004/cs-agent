import { clsx } from 'clsx';
import { useCallback, useEffect, useRef, useState } from 'react';
import { api, fmtDate, type KBDocument, type KBHit } from '../lib/api';
import { Badge, Drawer, EmptyState, Icon, Modal, PageHeader, Spinner, useFeedback } from '../components/ui';

export function KBPage() {
  const { toast, confirm } = useFeedback();
  const [docs, setDocs] = useState<KBDocument[] | null>(null);
  const [newOpen, setNewOpen] = useState(false);
  const [detail, setDetail] = useState<KBDocument | null>(null);
  const [detailOpen, setDetailOpen] = useState(false);

  const load = useCallback(async () => {
    try {
      setDocs(await api.kbDocuments());
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), 'err');
      setDocs([]);
    }
  }, [toast]);

  useEffect(() => { load(); }, [load]);

  const show = async (id: number) => {
    setDetail(null);
    setDetailOpen(true);
    try {
      setDetail(await api.kbDocument(id));
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), 'err');
    }
  };

  const del = async (d: KBDocument) => {
    if (!(await confirm({ title: `Delete “${d.title}”?`, body: `Its ${d.chunks} chunks are deleted too, and drafts will no longer use this document.`, okText: 'Delete', danger: true }))) return;
    try {
      await api.deleteKBDocument(d.id);
      toast(`Deleted “${d.title}”`);
      load();
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), 'err');
    }
  };

  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto max-w-6xl px-8 py-8">
        <PageHeader title="Knowledge base"
          desc="Company facts (product specs, certifications, company profile and so on), shared across all customers. Documents are chunked and searched with hybrid vector + keyword retrieval (RRF fusion), so drafts can check product facts."
          action={<button className="btn-primary" onClick={() => setNewOpen(true)}><Icon name="plus" />New document</button>} />

        {docs === null ? (
          <div className="flex justify-center py-16 text-fog"><Spinner /></div>
        ) : !docs.length ? (
          <div className="panel">
            <EmptyState icon="book" title="The knowledge base is empty" hint="Upload .txt / .md files such as spec sheets or a company profile, or paste text."
              action={<button className="btn-primary" onClick={() => setNewOpen(true)}><Icon name="plus" />New document</button>} />
          </div>
        ) : (
          <div className="grid grid-cols-[repeat(auto-fill,minmax(280px,1fr))] gap-3">
            {docs.map((d) => (
              <div key={d.id} className="anim-fade-up group panel flex flex-col p-4 transition-colors hover:border-smoke">
                <div className="flex items-start gap-3">
                  <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-teal/10 text-teal"><Icon name="doc" /></span>
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-sm font-medium text-bone" title={d.title}>{d.title}</div>
                    <div className="mt-0.5 truncate text-[11px] text-ash">{d.source || 'Pasted'} · {fmtDate(d.created_at)}</div>
                  </div>
                  <Badge tone="pulse">Indexed</Badge>
                </div>
                <div className="mt-4 flex items-center gap-3 text-xs text-fog">
                  <span>{d.chars.toLocaleString()} chars</span>
                  <span className="h-1 w-1 rounded-full bg-smoke" />
                  <span>{d.chunks} chunks</span>
                  <span className="flex-1" />
                  <button className="btn-quiet px-2 py-1 text-xs" onClick={() => show(d.id)}>View chunks</button>
                  <button className="btn-quiet px-2 py-1 text-xs hover:text-coral" onClick={() => del(d)} aria-label="Delete"><Icon name="trash" className="h-3.5 w-3.5" /></button>
                </div>
              </div>
            ))}
          </div>
        )}

        <SearchTest />
      </div>

      <NewDocModal open={newOpen} onClose={() => setNewOpen(false)} onDone={load} />
      <Drawer open={detailOpen} onClose={() => setDetailOpen(false)} title={detail ? detail.title : 'Loading…'}
        subtitle={detail ? `${detail.chunks} chunks · ${detail.chars.toLocaleString()} chars · about 800 chars each, 100-char overlap` : undefined}>
        {!detail ? (
          <div className="flex justify-center py-10 text-fog"><Spinner /></div>
        ) : (
          <div className="space-y-3">
            {detail.chunk_list?.map((c) => (
              <div key={c.id} className="panel p-3">
                <div className="mb-1.5 text-[11px] text-ash">Chunk {c.seq + 1} · {c.content.length} chars</div>
                <div className="whitespace-pre-wrap text-[13px] leading-relaxed text-mist">{c.content}</div>
              </div>
            ))}
          </div>
        )}
      </Drawer>
    </div>
  );
}

function SearchTest() {
  const [q, setQ] = useState('');
  const [hits, setHits] = useState<KBHit[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');

  const run = async () => {
    if (!q.trim()) return;
    setBusy(true);
    setErr('');
    try {
      setHits(await api.kbSearch(q.trim()));
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="mt-10">
      <div className="mb-3 flex items-center gap-2">
        <Icon name="search" className="text-fog" />
        <h2 className="text-[15px] font-semibold text-bone">Search test</h2>
        <span className="text-xs text-ash">Type something a customer might ask and see which documents match</span>
      </div>
      <form className="flex gap-2" onSubmit={(e) => { e.preventDefault(); run(); }}>
        <input className="field" placeholder="e.g. Is the 60x60 panel IP65 rated?" value={q} onChange={(e) => setQ(e.target.value)} />
        <button className="btn-ghost" disabled={busy || !q.trim()}>{busy ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="search" />}Search</button>
      </form>
      {err && <p className="mt-3 text-sm text-coral">{err}</p>}
      {hits && (
        <div className="mt-4 space-y-2">
          {!hits.length ? (
            <p className="rounded-lg border border-smoke/60 bg-obsidian px-4 py-3 text-sm text-fog">Nothing relevant enough. Drafts will use placeholders for this.</p>
          ) : hits.map((h, i) => (
            <div key={h.id} className="anim-fade-up panel p-3">
              <div className="mb-1.5 flex flex-wrap items-center gap-2 text-[11px] text-ash">
                <span className="font-semibold text-lime">#{i + 1}</span>
                <span className="text-mist">{h.doc_title} · chunk {h.seq + 1}</span>
                {h.via && <Badge tone={h.via.includes('+') ? 'lime' : 'teal'}>{h.via}</Badge>}
                <span>vector distance {h.distance.toFixed(3)}</span>
                <span>RRF {h.score.toFixed(4)}</span>
              </div>
              <div className="whitespace-pre-wrap text-[13px] leading-relaxed text-mist">{h.content}</div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

function NewDocModal({ open, onClose, onDone }: { open: boolean; onClose: () => void; onDone: () => void }) {
  const { toast } = useFeedback();
  const [title, setTitle] = useState('');
  const [content, setContent] = useState('');
  const [source, setSource] = useState('');
  const [drag, setDrag] = useState(false);
  const [busy, setBusy] = useState(false);
  const fileRef = useRef<HTMLInputElement>(null);

  const readFile = (f: File) => {
    if (f.size > 1024 * 1024) {
      toast('File is over 1 MB. Split it and upload again', 'err');
      return;
    }
    const r = new FileReader();
    r.onload = () => {
      setContent(String(r.result));
      setSource(f.name);
      setTitle((t) => t || f.name.replace(/\.[^.]+$/, ''));
    };
    r.readAsText(f, 'utf-8');
  };

  const save = async () => {
    if (!title.trim() || !content.trim()) return;
    setBusy(true);
    try {
      const d = await api.createKBDocument(title.trim(), content.trim(), source || 'Pasted');
      toast(`Saved “${d.title}”: ${d.chunks} chunks indexed`);
      setTitle('');
      setContent('');
      setSource('');
      onDone();
      onClose();
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), 'err');
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal open={open} onClose={onClose} title="New document" width="max-w-2xl"
      footer={<>
        <span className="mr-auto self-center text-[11px] text-ash">Only add facts you can tell customers. Price lists are fine, but drafts still leave prices as placeholders.</span>
        <button className="btn-ghost" onClick={onClose}>Cancel</button>
        <button className="btn-primary" disabled={!title.trim() || !content.trim() || busy} onClick={save}>
          {busy && <Spinner className="h-3.5 w-3.5" />}{busy ? 'Chunking and embedding…' : 'Save and index'}
        </button>
      </>}>
      <div className="space-y-4">
        <div>
          <label className="field-label">Title *</label>
          <input className="field" placeholder="e.g. IP65 panel spec sheet" value={title} onChange={(e) => setTitle(e.target.value)} />
        </div>
        <div
          onDragOver={(e) => { e.preventDefault(); setDrag(true); }}
          onDragLeave={() => setDrag(false)}
          onDrop={(e) => { e.preventDefault(); setDrag(false); const f = e.dataTransfer.files[0]; if (f) readFile(f); }}
          onClick={() => fileRef.current?.click()}
          className={clsx('flex cursor-pointer flex-col items-center gap-1.5 rounded-xl border border-dashed px-4 py-5 text-center transition-colors',
            drag ? 'border-lime/60 bg-lime/[0.05]' : 'border-smoke hover:border-fog')}>
          <Icon name="upload" className="h-5 w-5 text-fog" />
          <span className="text-sm text-mist">{source ? `Loaded: ${source}` : 'Drop a file here, or click to choose'}</span>
          <span className="text-[11px] text-ash">.txt / .md / .csv, up to 1 MB</span>
          <input ref={fileRef} type="file" className="hidden" accept=".txt,.md,.markdown,.csv,text/plain,text/markdown"
            onChange={(e) => { const f = e.target.files?.[0]; if (f) readFile(f); e.target.value = ''; }} />
        </div>
        <div>
          <label className="field-label">Content *</label>
          <textarea className="field h-56 resize-y font-mono text-xs leading-relaxed" placeholder="Or paste the text (# headings split sections)"
            value={content} onChange={(e) => setContent(e.target.value)} />
          <div className="mt-1 text-right text-[11px] text-ash">{content.length.toLocaleString()} chars</div>
        </div>
      </div>
    </Modal>
  );
}
