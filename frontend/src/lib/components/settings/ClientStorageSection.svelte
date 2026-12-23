<script lang="ts">
  import { onMount } from 'svelte';
  import { apiClient, ApiClientError } from '../../api';
  import { t } from '../../i18n';
  import { isWailsClient } from '../../client-sync';
  import SettingsSection from '../ui/SettingsSection.svelte';
  import Skeleton from '../ui/Skeleton.svelte';
  import Button from '../ui/Button.svelte';
  import { toast } from '../ui/toast';

  type StorageStatus = {
    data_dir: string;
    webview_dir: string;
    source: string;
    configurable: boolean;
    restart_needed?: boolean;
  };

  let status = $state<StorageStatus | null>(null);
  let newDirectory = $state('');
  let loading = $state(true);
  let saving = $state(false);
  let restarting = $state(false);
  let errorKey = $state('');
  const visible = isWailsClient();

  function storageErrorKey(error: unknown): string {
    if (error instanceof ApiClientError) {
      switch (error.code) {
        case 'invalid_data_directory':
          return 'client_storage.error_invalid';
        case 'data_directory_not_empty':
          return 'client_storage.error_not_empty';
        case 'data_directory_overlap':
          return 'client_storage.error_overlap';
        case 'data_directory_unchanged':
          return 'client_storage.error_unchanged';
        case 'data_directory_overridden':
          return 'client_storage.error_overridden';
        case 'data_directory_unavailable':
          return 'client_storage.error_unavailable';
      }
    }
    return 'client_storage.error_generic';
  }

  async function load(): Promise<void> {
    if (!visible) return;
    loading = true;
    errorKey = '';
    try {
      status = await apiClient.request<StorageStatus>('/api/v1/client/storage');
      newDirectory = status.data_dir;
    } catch (error) {
      errorKey = storageErrorKey(error);
    } finally {
      loading = false;
    }
  }

  async function save(): Promise<void> {
    const target = newDirectory.trim();
    if (!status?.configurable || !target || saving || restarting) return;
    saving = true;
    errorKey = '';
    try {
      await apiClient.request<StorageStatus>('/api/v1/client/storage', {
        method: 'POST',
        body: JSON.stringify({ data_dir: target }),
      });
      restarting = true;
      toast.success($t('client_storage.restarting'));
      setTimeout(() => {
        const runtime = (window as Window & { runtime?: { Quit?: () => void } }).runtime;
        runtime?.Quit?.();
      }, 250);
    } catch (error) {
      errorKey = storageErrorKey(error);
    } finally {
      saving = false;
    }
  }

  onMount(() => {
    void load();
  });
</script>

{#if visible}
  <SettingsSection
    title={$t('client_storage.heading')}
    description={$t('client_storage.description')}
    testId="settings-client-storage"
  >
    {#if loading}
      <Skeleton testId="settings-client-storage-loading" label={$t('common.loading')} />
    {:else if status}
      <div class="max-w-2xl space-y-4 text-sm">
        <div>
          <div class="font-medium text-foreground">{$t('client_storage.current')}</div>
          <code class="mt-1 block break-all rounded-md bg-muted px-3 py-2 text-xs" data-testid="client-storage-current">{status.data_dir}</code>
        </div>
        <div>
          <div class="font-medium text-foreground">{$t('client_storage.webview')}</div>
          <code class="mt-1 block break-all rounded-md bg-muted px-3 py-2 text-xs" data-testid="client-storage-webview">{status.webview_dir}</code>
          <p class="mt-1.5 text-xs text-muted-foreground">{$t('client_storage.webview_hint')}</p>
        </div>
        {#if status.configurable}
          <form class="space-y-3" onsubmit={(event) => { event.preventDefault(); void save(); }}>
            <label class="block font-medium text-foreground" for="client-storage-directory">{$t('client_storage.new_label')}</label>
            <input
              id="client-storage-directory"
              data-testid="client-storage-directory"
              class="field-input w-full text-sm"
              type="text"
              placeholder={$t('client_storage.placeholder')}
              bind:value={newDirectory}
              disabled={saving || restarting}
            />
            <p class="text-xs leading-relaxed text-muted-foreground">{$t('client_storage.hint')}</p>
            {#if errorKey}
              <p class="text-xs text-destructive-foreground" role="alert" data-testid="client-storage-error">{$t(errorKey)}</p>
            {/if}
            <Button
              type="submit"
              testId="client-storage-save"
              loading={saving}
              disabled={restarting}
            >
              {$t(restarting ? 'client_storage.restarting' : 'client_storage.save')}
            </Button>
          </form>
        {:else}
          <p class="text-xs leading-relaxed text-muted-foreground" data-testid="client-storage-managed">{$t('client_storage.managed')}</p>
        {/if}
        {#if !status.configurable && errorKey}
          <p class="text-xs text-destructive-foreground" role="alert" data-testid="client-storage-error">{$t(errorKey)}</p>
        {/if}
      </div>
    {:else}
      <p class="text-xs text-destructive-foreground" role="alert" data-testid="client-storage-error">{$t(errorKey || 'client_storage.error_generic')}</p>
    {/if}
  </SettingsSection>
{/if}
