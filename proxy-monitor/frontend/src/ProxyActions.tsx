import { useEffect, useRef, useState } from 'preact/hooks';
import { api, UnauthorizedError } from './api';
import { ProxyEditor } from './ProxyEditor';
import type { CheckType, ProxyConfig, ProxyStatus } from './types';

export function ProxyActions({ proxy, token, onUpdate, onError }: {
  proxy: ProxyStatus; token: string;
  onUpdate: (id: string, changes: Partial<ProxyConfig>) => Promise<void>;
  onError: (error: unknown) => void;
}) {
  const [open, setOpen] = useState(false);
  const [editing, setEditing] = useState<ProxyConfig | null>(null);
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [saved, setSaved] = useState(false);
  const root = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    if (!open) return;
    const outside = (event: PointerEvent) => {
      if (!editing && !loading && !saving && !root.current?.contains(event.target as Node)) setOpen(false);
    };
    document.addEventListener('pointerdown', outside);
    return () => document.removeEventListener('pointerdown', outside);
  }, [open, editing, loading, saving]);

  const update = async (changes: Partial<ProxyConfig>) => {
    setSaving(true); setError(''); setSaved(false);
    try {
      await onUpdate(proxy.id, changes);
      setSaved(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not save proxy settings.');
      if (err instanceof UnauthorizedError) onError(err);
      throw err;
    } finally { setSaving(false); }
  };
  const toggle = async (type: CheckType) => {
    try { await update({ [`${type}_check`]: !proxy[`${type}_check`] }); }
    catch { /* The error is shown in the popover; keep the saved state unchanged. */ }
  };
  const edit = async () => {
    setLoading(true); setError(''); setSaved(false);
    try {
      const config = await api.config(token);
      const current = config.proxies.find(item => `${item.host}:${item.port}` === proxy.id);
      if (!current) throw new Error('This proxy no longer exists.');
      setEditing(current);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not load proxy settings.');
      if (err instanceof UnauthorizedError) onError(err);
    }
    finally { setLoading(false); }
  };

  return <div class="proxy-actions" ref={root} onKeyDown={event => {
    if (event.key === 'Escape' && open) {
      event.preventDefault(); event.stopPropagation();
      if (!saving && !loading) { setOpen(false); setEditing(null); trigger.current?.focus(); }
    }
  }}>
    <button ref={trigger} class={`icon-button toolbar-icon ${open ? 'active' : ''}`} title="Proxy settings" aria-label="Proxy settings"
      aria-expanded={open} aria-haspopup="dialog" disabled={saving || loading}
      onClick={() => { setOpen(!open); setEditing(null); setError(''); setSaved(false); }}>
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" aria-hidden="true">
        <path d="M4 7h16M4 17h16" /><circle cx="9" cy="7" r="3" fill="var(--bg2)" /><circle cx="15" cy="17" r="3" fill="var(--bg2)" />
      </svg>
    </button>
    {open && <div class="proxy-actions-popover" role="dialog" aria-label="Proxy settings" aria-busy={saving || loading}>
      {editing ? <ProxyEditor initial={editing} mode="edit" compact submitLabel="Save changes"
        onSave={async value => { await update(value); setEditing(null); }}
        onCancel={() => { setEditing(null); setError(''); }} />
        : <>
          <div class="proxy-actions-heading"><strong>Checks</strong><span aria-live="polite">{saving ? 'Saving…' : saved ? 'Saved' : 'Apply immediately'}</span></div>
          {(['tcp', 'udp'] as const).map(type => <label class="proxy-check-toggle" key={type}>
            <span><strong>{type.toUpperCase()}</strong><small>{type === 'tcp' ? 'Connection & external IP' : 'DNS through the proxy'}</small></span>
            <input type="checkbox" role="switch" aria-label={`${type.toUpperCase()} check`} checked={proxy[`${type}_check`]} disabled={saving || loading}
              onChange={() => void toggle(type)} />
          </label>)}
          {!proxy.tcp_check && !proxy.udp_check && <p class="proxy-check-hint">Checks are paused. History is still available.</p>}
          {error && <p class="form-error" role="alert">{error}</p>}
          <button class="proxy-edit-action" disabled={saving || loading} onClick={() => void edit()}>
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m16 3 5 5L8 21H3v-5L16 3Z"/><path d="m14 5 5 5"/></svg>
            <span>{loading ? 'Loading…' : 'Edit proxy'}<small>Name, address, credentials & tags</small></span><span aria-hidden="true">›</span>
          </button>
        </>}
    </div>}
  </div>;
}
