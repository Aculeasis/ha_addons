import { useRef, useState } from 'preact/hooks';
import { normalizeProxy } from './proxyConfig';
import type { ProxyConfig } from './types';

export function ProxyEditor({ initial, mode, onSave, onCancel, submitLabel = 'Apply to draft', compact = false }: {
  initial: ProxyConfig; mode: 'add' | 'edit' | 'copy';
  onSave: (proxy: ProxyConfig) => string | void | Promise<string | void>; onCancel: () => void;
  submitLabel?: string; compact?: boolean;
}) {
  const [value, setValue] = useState<ProxyConfig>({
    ...initial, name: initial.name || initial.host, tcp_check: initial.tcp_check ?? true, udp_check: initial.udp_check ?? false,
    tags: [...(initial.tags ?? [])],
  });
  const [tagText, setTagText] = useState('');
  const tagInput = useRef<HTMLInputElement>(null);
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const field = (key: keyof ProxyConfig, next: unknown) => setValue(current => ({ ...current, [key]: next }));
  const addTags = (text: string) => {
    const added = text.split(',').map(tag => tag.trim()).filter(Boolean);
    if (added.length) setValue(current => ({ ...current, tags: [...new Set([...current.tags, ...added])] }));
  };
  const tagInputChanged = (text: string) => {
    if (text.includes(',')) {
      const parts = text.split(',');
      setTagText(parts.pop() ?? '');
      addTags(parts.join(','));
    } else setTagText(text);
  };
  const save = async (event: Event) => {
    event.preventDefault();
    if (saving) return;
    setError('');
    try {
      const proxy = normalizeProxy({ ...value, tags: [...value.tags, ...tagText.split(',')] });
      setSaving(true);
      const message = await onSave(proxy);
      if (message) setError(message);
    } catch (err) { setError(err instanceof Error ? err.message : 'Could not save proxy settings.'); }
    finally { setSaving(false); }
  };
  return <form class={`proxy-editor ${compact ? 'compact' : ''}`} onSubmit={save}>
    <h4>{mode === 'copy' ? 'Copy proxy' : mode === 'edit' ? 'Edit proxy' : 'Add proxy'}</h4>
    <fieldset disabled={saving}>
      <div class="form-grid">
        <label class="field">Name *<input required value={value.name} onInput={event => field('name', event.currentTarget.value)} /></label>
        <label class="field">Host *<input required value={value.host} onInput={event => field('host', event.currentTarget.value)} /></label>
        <label class="field">Port *<input required type="number" min="1" max="65535" step="1" value={value.port} onInput={event => field('port', Number(event.currentTarget.value))} /></label>
        <label class="field">Username<input autoComplete="off" value={value.username ?? ''} onInput={event => field('username', event.currentTarget.value)} /></label>
        <label class="field">Password<input type="password" autoComplete="new-password" value={value.password ?? ''} onInput={event => field('password', event.currentTarget.value)} /></label>
        <div class="field field-wide">
          <span>Tags</span>
          <div class="tags-input" onClick={() => tagInput.current?.focus()}>
            {value.tags.map(tag => <span class="tag-chip" key={tag} title={tag}><span>{tag}</span><button type="button" aria-label={`Remove tag ${tag}`} onClick={event => { event.stopPropagation(); setValue(current => ({ ...current, tags: current.tags.filter(item => item !== tag) })); }}>×</button></span>)}
            <input ref={tagInput} value={tagText} onInput={event => tagInputChanged(event.currentTarget.value)}
              onKeyDown={event => {
                if (event.key === 'Enter' || event.key === ',') { event.preventDefault(); addTags(tagText); setTagText(''); }
                else if (event.key === 'Backspace' && !tagText) setValue(current => ({ ...current, tags: current.tags.slice(0, -1) }));
              }} onBlur={() => { addTags(tagText); setTagText(''); }} placeholder={value.tags.length ? 'Add a tag…' : 'Type a tag and press Enter'} aria-label="Add tag" />
          </div>
        </div>
      </div>
      <div class="check-options">
        <label><input type="checkbox" checked={value.tcp_check} onChange={event => field('tcp_check', event.currentTarget.checked)} /> TCP check</label>
        <label><input type="checkbox" checked={value.udp_check} onChange={event => field('udp_check', event.currentTarget.checked)} /> UDP check</label>
      </div>
      {error && <p class="form-error" role="alert">{error}</p>}
      <div class="form-actions"><button type="submit" class="btn btn-primary">{saving ? 'Saving…' : submitLabel}</button><button type="button" class="btn btn-ghost" onClick={onCancel}>Cancel</button></div>
    </fieldset>
  </form>;
}
