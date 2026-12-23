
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

  function open(deck?: string) {
    setLocale('en');
    instance = mount(SyncConflicts, { target: document.body, props: { deck, onresolved: vi.fn(), onclose: vi.fn() } });
  }

  function button(label: string) {
    const element = [...document.querySelectorAll('button')].find(node =>
      node.getAttribute('aria-label') === label || node.textContent?.trim() === label);
    expect(element).toBeTruthy();
    return element!;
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
    button('Keep local').click();
    await vi.waitFor(() => expect(document.querySelector('[role="alert"]')?.textContent).toContain('A version changed'));
    expect(button('Keep local').disabled).toBe(true);
    button('Retry').click();
    await vi.waitFor(() => expect(button('Use server version').disabled).toBe(false));
    button('Use server version').click();
    await vi.waitFor(() => expect(request).toHaveBeenCalledTimes(5));
    expect(request.mock.calls[3]?.[0]).toBe('/api/v1/sync/conflicts/42/resolve');
    expect(JSON.parse(String(request.mock.calls[3]?.[1]?.body))).toEqual({ action: 'keep_remote', expected_version: 'remote-2' });
  });
});
