
import { afterEach, describe, expect, it, vi } from 'vitest';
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
