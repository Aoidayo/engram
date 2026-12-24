
import { afterEach, describe, expect, it, onTestFinished, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import SyncConflicts from '../lib/components/SyncConflicts.svelte';
import { apiClient, ApiClientError } from '../lib/api';
import { setLocale } from '../lib/i18n';

const conflict = {
  id: 'conflict-id',
  entity: 'note',
  entity_id: 'note-id',
  local_version: 'local-1',
  remote_version: 'remote-1',
  field_names: { front: 'Front' },
  local_payload: JSON.stringify({ note_type_id: 'type-id', fields: { front: '<b>local</b>' }, tags: [] }),
  remote_payload: JSON.stringify({ note_type_id: 'type-id', fields: { front: '<i>server</i>' }, tags: [] }),
};

describe('sync conflict merge view', () => {
  let instance: ReturnType<typeof mount> | undefined;
  const onclose = vi.fn();

  function open(deck?: string) {
    setLocale('en');
    onclose.mockClear();
    instance = mount(SyncConflicts, { target: document.body, props: { deck, onresolved: vi.fn(), onclose } });
  }

  function button(label: string) {
    const element = [...document.querySelectorAll('button')].find(node =>
      node.getAttribute('aria-label') === label || node.textContent?.trim() === label);
    expect(element).toBeTruthy();
    return element!;
  }

  async function click(label: string) {
    button(label).click();
    await Promise.resolve();
    flushSync();
  }

  function edit(value: string) {
    const area = document.querySelector<HTMLTextAreaElement>('[data-testid="sync-conflict-merge"]')!;
    area.value = value;
    area.dispatchEvent(new Event('input', { bubbles: true }));
    flushSync();
  }

  afterEach(async () => {
    if (instance) await unmount(instance);
    instance = undefined;
    document.body.innerHTML = '';
    vi.restoreAllMocks();
  });

  it('copies a server field into the middle pane and submits an edited merge with both versions', async () => {
    const request = vi.spyOn(apiClient, 'request')
      .mockResolvedValueOnce({ conflicts: [conflict] })
      .mockResolvedValueOnce({ resolved: true })
      .mockResolvedValueOnce({ conflicts: [] });
    open('deck-id');
    await vi.waitFor(() => expect(document.querySelector('[data-testid="sync-conflict-local"]')?.textContent).toContain('<b>local</b>'));
    expect(document.querySelector('[data-testid="sync-conflict-local"] b')).toBeNull();
    button('Take server value for Front').click();
    flushSync();
    const edit = document.querySelector<HTMLTextAreaElement>('[data-testid="sync-conflict-merge"]')!;
    expect(edit.value).toBe('<i>server</i>');
    edit.value = '<b>combined</b>';
    edit.dispatchEvent(new Event('input', { bubbles: true }));
    flushSync();
    button('Save merge').click();
    await vi.waitFor(() => expect(request).toHaveBeenCalledTimes(3));
    expect(request.mock.calls[1]?.[0]).toBe('/api/v1/client/sync');
    expect(JSON.parse(String(request.mock.calls[1]?.[1]?.body))).toMatchObject({
      action: 'resolve_conflict', deck: 'deck-id',
      resolution: { action: 'merge', id: conflict.id, expected_version: 'remote-1', expected_local_version: 'local-1',
        payload: { fields: { front: '<b>combined</b>' } } },
    });
  });

  it('requires a fresh comparison after the server rejects a stale version', async () => {
    const request = vi.spyOn(apiClient, 'request')
      .mockResolvedValueOnce({ conflicts: [{ ...conflict, id: 42 }] })
      .mockRejectedValueOnce(new ApiClientError('Conflict', { status: 409, code: 'version_conflict' }))
      .mockResolvedValueOnce({ conflicts: [{ ...conflict, id: 42, remote_version: 'remote-2' }] })
      .mockResolvedValueOnce({ resolved: true })
      .mockResolvedValueOnce({ conflicts: [] });
    open();
    await vi.waitFor(() => expect(document.querySelector('[data-testid="sync-conflict-merge"]')).toBeTruthy());
    edit('keep this draft');
    button('Keep local').click();
    await vi.waitFor(() => expect(document.querySelector('[role="alert"]')?.textContent).toContain('A version changed'));
    expect(button('Keep local').disabled).toBe(true);
    button('Retry').click();
    await vi.waitFor(() => expect(button('Confirm new versions')).toBeTruthy());
    expect((document.querySelector('[data-testid="sync-conflict-merge"]') as HTMLTextAreaElement).value).toBe('keep this draft');
    expect(button('Use server version').disabled).toBe(true);
    await click('Confirm new versions');
    await vi.waitFor(() => expect(button('Use server version').disabled).toBe(false));
    button('Use server version').click();
    await vi.waitFor(() => expect(request).toHaveBeenCalledTimes(5));
    expect(request.mock.calls[3]?.[0]).toBe('/api/v1/sync/conflicts/42/resolve');
    expect(JSON.parse(String(request.mock.calls[3]?.[1]?.body))).toEqual({ action: 'keep_remote', expected_version: 'remote-2' });
  });

  it('protects drafts across records, field replacement, and closing', async () => {
    const other = {
      ...conflict, id: 'other', local_payload: JSON.stringify({ fields: { front: 'Another record' } }),
    };
    const request = vi.spyOn(apiClient, 'request').mockResolvedValueOnce({ conflicts: [conflict, other] });
    open();
    await vi.waitFor(() => expect(button('Take server value for Front')).toBeTruthy());
    edit('hand edited');
    await click('Take server value for Front');
    expect(document.querySelector('[role="alert"]')?.textContent).toContain('Replace your edits');
    await click('Keep editing');
    const records = document.querySelector('nav[aria-label="Conflict list"]')!;
    (records.querySelectorAll('button')[1] as HTMLButtonElement).click();
    flushSync();
    expect((document.querySelector('[data-testid="sync-conflict-merge"]') as HTMLTextAreaElement).value).toBe('Another record');
    (records.querySelectorAll('button')[0] as HTMLButtonElement).click();
    flushSync();
    expect((document.querySelector('[data-testid="sync-conflict-merge"]') as HTMLTextAreaElement).value).toBe('hand edited');
    await click('Close');
    expect(onclose).not.toHaveBeenCalled();
    await click('Discard drafts');
    expect(onclose).toHaveBeenCalledOnce();
    expect(request).toHaveBeenCalledOnce();
  });

  it('restores field picks and typing with per-conflict undo and redo', async () => {
    vi.spyOn(apiClient, 'request').mockResolvedValueOnce({ conflicts: [conflict] });
    open();
    await vi.waitFor(() => expect(button('Take server value for Front')).toBeTruthy());
    const editor = document.querySelector<HTMLTextAreaElement>('[data-testid="sync-conflict-merge"]')!;
    await click('Take server value for Front');
    editor.focus();
    editor.setSelectionRange(3, 5);
    editor.dispatchEvent(new Event('beforeinput', { bubbles: true }));
    edit('combined');
    editor.setSelectionRange(8, 8);
    editor.dispatchEvent(new KeyboardEvent('keydown', { key: 'z', ctrlKey: true, bubbles: true }));
    await Promise.resolve();
    flushSync();
    expect(editor.value).toBe('<i>server</i>');
    expect(document.activeElement).toBe(editor);
    await vi.waitFor(() => expect([editor.selectionStart, editor.selectionEnd]).toEqual([3, 5]));
    await click('Undo edit');
    expect(editor.value).toBe('<b>local</b>');
    expect(button('Save merge').disabled).toBe(true);
    await click('Redo edit');
    expect(editor.value).toBe('<i>server</i>');
    edit('new branch');
    expect(button('Redo edit').disabled).toBe(true);
  });

  it('links scroll within one field and preserves independent scrolling when disabled', async () => {
    vi.spyOn(apiClient, 'request').mockResolvedValueOnce({ conflicts: [conflict] });
    open();
    await vi.waitFor(() => expect(document.querySelectorAll('[data-merge-scroll]')).toHaveLength(3));
    const [local, remote, result] = document.querySelectorAll<HTMLElement>('[data-merge-scroll]');
    for (const [element, height] of [[local!, 200], [remote!, 600], [result!, 300]] as const) {
      Object.defineProperties(element, { clientHeight: { value: 100 }, scrollHeight: { value: height } });
    }
    local!.scrollTop = 50;
    local!.dispatchEvent(new Event('scroll'));
    expect(remote!.scrollTop).toBe(250);
    expect(result!.scrollTop).toBe(100);
    await click('Link scrolling');
    local!.scrollTop = 100;
    local!.dispatchEvent(new Event('scroll'));
    expect(remote!.scrollTop).toBe(250);
  });

  it('marks inline Unicode differences and preserves the exact source text', async () => {
    const longHTML = '<span>共同内容</span>'.repeat(512);
    const local = '<p>内膜😀</p>\n' + longHTML + '\n- 本地附注';
    const remote = '<p>内膜😎</p>\n' + longHTML + '\n- 远端附注';
    vi.spyOn(apiClient, 'request').mockResolvedValueOnce({ conflicts: [{
      ...conflict, local_payload: JSON.stringify({ fields: { front: local } }),
      remote_payload: JSON.stringify({ fields: { front: remote } }),
    }] });
    open();
    const source = () => document.querySelector('[data-testid="sync-conflict-local"] pre');
    await vi.waitFor(() => expect(source()?.textContent).toBe(local));
    expect([...source()!.querySelectorAll('mark')].map(mark => mark.textContent)).toEqual(['😀', '本地']);
  });

  it('renders draft Markdown and translated fields inside the card frame without resolving', async () => {
    const { settings } = (window as unknown as { happyDOM: { settings: { disableIframePageLoading: boolean } } }).happyDOM;
    const loadingDisabled = settings.disableIframePageLoading;
    settings.disableIframePageLoading = true;
    onTestFinished(() => { settings.disableIframePageLoading = loadingDisabled; });
    const payload = { note_type_id: 'type-id', fields: { front: '<p>stale</p>' }, markdown_fields: { front: '**left**' }, tags: [] };
    const request = vi.spyOn(apiClient, 'request').mockResolvedValueOnce({ conflicts: [{
      ...conflict, preview_deck_id: 'replica-id', preview_types: { 'type-id': { id: 'replica-type', fields: { front: 'replica-field' } } },
      local_payload: JSON.stringify(payload),
      remote_payload: JSON.stringify({ ...payload, markdown_fields: { front: '**right**' } }),
    }] });
    const face = { html: '<p data-unsafe-card>rendered</p>', css: '', body_class: 'card', side: 'front', media_base: '/fm/token/' };
    const render = vi.spyOn(apiClient, 'previewNote').mockResolvedValue({
      cards: [{ template: 'Basic', cloze_ordinal: 0, front: face, back: face }],
    });
    open('deck-id');
    await vi.waitFor(() => expect(document.querySelector('[data-testid="sync-conflict-merge"]')).toBeTruthy());
    edit('**draft**');
    await click('Rendered preview');
    await vi.waitFor(() => expect(render).toHaveBeenCalledTimes(3));
    expect(render).toHaveBeenCalledWith('replica-id', 'replica-type', { 'replica-field': { markdown: '**draft**' } },
      expect.objectContaining({ frame: true, signal: expect.any(AbortSignal) }));
    expect(document.querySelectorAll('[data-testid^="sync-conflict-preview-"] iframe[sandbox]')).toHaveLength(3);
    expect(document.querySelector('[data-unsafe-card]')).toBeNull();
    expect(request).toHaveBeenCalledOnce();
    await click('Rendered preview');
    expect(render.mock.calls.every(call => call[3]?.signal?.aborted)).toBe(true);
    expect(document.querySelector<HTMLTextAreaElement>('[data-testid="sync-conflict-merge"]')?.value).toBe('**draft**');
  });

  it('keeps an invalid note type draft editable when preview is unavailable', async () => {
    const row = {
      ...conflict, entity: 'note_type', preview_deck_id: 'deck-id',
      local_payload: JSON.stringify({ config: { fields: [], templates: [] } }),
      remote_payload: JSON.stringify({ config: { fields: [], templates: [{ id: 'front' }] } }),
    };
    vi.spyOn(apiClient, 'request').mockResolvedValueOnce({ conflicts: [row] });
    vi.spyOn(apiClient, 'previewNoteDraft').mockResolvedValue({ cards: [] });
    open();
    await vi.waitFor(() => expect(document.querySelector('[data-testid="sync-conflict-merge"]')).toBeTruthy());
    const invalid = '{"fields":[null],"templates":[]}';
    edit(invalid);
    await click('Rendered preview');
    expect(document.querySelector('[data-testid="sync-conflict-preview-result"]')?.textContent)
      .toContain('No compatible card preview');
    await click('Rendered preview');
    expect(document.querySelector<HTMLTextAreaElement>('[data-testid="sync-conflict-merge"]')?.value).toBe(invalid);
  });

  it('keeps Markdown and its HTML together when taking a field', async () => {
    const row = {
      ...conflict,
      remote_payload: JSON.stringify({ note_type_id: 'type-id', fields: { front: '<p><b>chosen</b></p>' }, markdown_fields: { front: '**chosen**' }, tags: [] }),
    };
    const request = vi.spyOn(apiClient, 'request')
      .mockResolvedValueOnce({ conflicts: [row] })
      .mockResolvedValueOnce({ resolved: true })
      .mockResolvedValueOnce({ conflicts: [] });
    open();
    await vi.waitFor(() => expect(button('Take server value for Front')).toBeTruthy());
    await click('Take server value for Front');
    expect((document.querySelector('[data-testid="sync-conflict-merge"]') as HTMLTextAreaElement).value).toBe('**chosen**');
    edit('**edited after taking**');
    await click('Save merge');
    await vi.waitFor(() => expect(request).toHaveBeenCalledTimes(3));
    expect(JSON.parse(String(request.mock.calls[1]?.[1]?.body)).payload).toMatchObject({
      fields: { front: '<p><b>chosen</b></p>' }, markdown_fields: { front: '**edited after taking**' },
    });
  });
});
