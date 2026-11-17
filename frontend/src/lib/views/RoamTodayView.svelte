<script lang="ts">
  import { onMount } from 'svelte';
  import { ArrowRight, Compass, Layers, RefreshCw } from '@lucide/svelte';
  import { apiClient, type RoamDeck } from '../api';
  import { formatNumber } from '../format';
  import { localeStore, t } from '../i18n';
  import Button from '../components/ui/Button.svelte';
  import EmptyState from '../components/ui/EmptyState.svelte';
  import Page from '../components/ui/Page.svelte';
  import PageHeader from '../components/ui/PageHeader.svelte';
  import Skeleton from '../components/ui/Skeleton.svelte';
  import { cn } from '../components/ui/utils';
  import { listClasses } from '../components/ui/variants';

  let decks = $state<RoamDeck[]>([]);
  let loading = $state(true);
  let failed = $state(false);
  const cardsTotal = $derived(decks.reduce((sum, deck) => sum + deck.card_count, 0));

  async function load(): Promise<void> {
    loading = true;
    failed = false;
    try {
      decks = (await apiClient.getRoamDecks()).decks;
    } catch {
      failed = true;
    } finally {
      loading = false;
    }
  }

  onMount(() => { void load(); });
</script>

<Page>
  {#if loading}
    <Skeleton testId="roam-today-loading" label={$t('home.loading')} />
  {:else if failed}
    <div class="space-y-3 py-16 text-center">
      <p role="alert" class="text-sm text-destructive-foreground">{$t('roam.failed')}</p>
      <Button type="button" variant="outline" onclick={load}>
        <RefreshCw class="size-4" aria-hidden="true" />
        {$t('common.retry')}
      </Button>
    </div>
  {:else}
    <div data-testid="roam-today">
      <PageHeader title={$t('roam.today_title')} description={$t('roam.hint')}>
        {#snippet actions()}
          {#if cardsTotal > 0}
            <Button href="/roam" testId="roam-today-start" variant="primary" size="lg">
              <Compass class="size-4" aria-hidden="true" />
              {$t('roam.start')}
            </Button>
          {/if}
        {/snippet}
      </PageHeader>

      <dl class="grid grid-cols-2 border-y border-border" data-testid="roam-today-summary">
        <div class="border-r border-border px-4 py-4 text-center">
          <dt class="text-xs text-muted-foreground">{$t('stats.metric_decks')}</dt>
          <dd class="mt-1 text-2xl font-semibold tabular-nums text-foreground">{formatNumber(decks.length, $localeStore)}</dd>
        </div>
        <div class="px-4 py-4 text-center">
          <dt class="text-xs text-muted-foreground">{$t('roam.cards_total')}</dt>
          <dd class="mt-1 text-2xl font-semibold tabular-nums text-foreground">{formatNumber(cardsTotal, $localeStore)}</dd>
        </div>
      </dl>

      <section class="mt-10">
        <div class="mb-3 flex items-center justify-between">
          <h2 class="text-base font-semibold text-foreground">{$t('home.decks_title')}</h2>
          <a href="/decks" class="inline-flex items-center gap-0.5 text-[13px] text-muted-foreground transition-colors hover:text-foreground">
            {$t('home.view_all_decks')}
            <ArrowRight class="size-3.5" aria-hidden="true" />
          </a>
        </div>

        {#if decks.length === 0}
          <EmptyState icon={Layers} class="py-10" text={$t('roam.no_decks')} />
        {:else}
          <div class={listClasses.root}>
            <div class={cn(listClasses.header, 'flex justify-between gap-4')}>
              <span>{$t('list.col.name')}</span>
              <span>{$t('roam.cards_total')}</span>
            </div>
            {#each decks as deck (deck.id)}
              <a
                href="/roam?deck={encodeURIComponent(deck.id)}"
                data-testid={`roam-today-deck-${deck.id}`}
                class={cn(listClasses.row, 'flex items-center justify-between gap-4 outline-none focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring')}
              >
                <div class="flex min-w-0 flex-col">
                  <span class="truncate font-medium text-foreground">{deck.name}</span>
                  {#if deck.description}
                    <span class="truncate text-[13px] text-muted-foreground">{deck.description}</span>
                  {/if}
                </div>
                <span class="shrink-0 text-[13px] tabular-nums" data-testid={`roam-today-card-count-${deck.id}`}>
                  {formatNumber(deck.card_count, $localeStore)}
                </span>
              </a>
            {/each}
          </div>
        {/if}
      </section>
    </div>
  {/if}
</Page>
