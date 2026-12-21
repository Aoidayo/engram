import { describe, it, expect, beforeEach, afterEach } from 'vitest';
import { render } from 'svelte/server';
import AppSidebar from '../lib/components/shell/AppSidebar.svelte';
import { authStore } from '../lib/auth';
import { routeStore, matchRoute } from '../lib/router';
import { setLocale } from '../lib/i18n';
import { buildSidebarDecks, sidebarDecks, SIDEBAR_DECK_LIMIT } from '../lib/components/shell/sidebar';
import type { Deck, User } from '../lib/api';

function deck(id: string, name: string, extra: Partial<Deck> = {}): Deck {
  return {
    id,
    name,
    description: '',
    new_per_day: 20,
    reviews_per_day: 200,
    preset_id: '1',
    created_at: '2026-01-01T00:00:00Z',
    role: 'owner',
    ...extra,
  };
}

function signIn(role: string): void {
  const user: User = { id: '1', username: 'demo', email: 'demo@example.com', role, locale: 'zh-CN', timezone: 'UTC', has_password: true };
  authStore.set({ initialized: true, loading: false, authenticated: true, user, error: null });
}

describe('buildSidebarDecks', () => {
  it('orders decks by due count, then by name, and sums the total', () => {
    const state = buildSidebarDecks(
      [deck('a', 'Beta'), deck('b', 'Alpha'), deck('c', 'Gamma')],
      {
        decks: [
          { deck_id: 'a', new_count: 1, review_count: 2, studied_count: 0, remaining_count: 0 },
          { deck_id: 'c', new_count: 10, review_count: 0, studied_count: 0, remaining_count: 0 },
        ],
      }
    );
    expect(state.decks.map((d) => d.name)).toEqual(['Gamma', 'Beta', 'Alpha']);
    expect(state.decks.map((d) => d.due)).toEqual([10, 3, 0]);
    expect(state.totalDue).toBe(13);
  });

  it('caps the list', () => {
    const many = Array.from({ length: SIDEBAR_DECK_LIMIT + 3 }, (_, i) => deck(String(i), `Deck ${i}`));
    const state = buildSidebarDecks(many, { decks: [] });
    expect(state.decks).toHaveLength(SIDEBAR_DECK_LIMIT);
  });

  it('drops paused decks and leaves their due cards out of the total', () => {
    const state = buildSidebarDecks([deck('a', 'Alpha'), deck('p', 'Paused', { paused: true })], {
      decks: [
        { deck_id: 'a', new_count: 1, review_count: 1, studied_count: 0, remaining_count: 0 },
        { deck_id: 'p', new_count: 5, review_count: 5, studied_count: 0, remaining_count: 0 },
      ],
    });
    expect(state.decks.map((d) => d.id)).toEqual(['a']);
    expect(state.totalDue).toBe(2);
  });

  it('shows names without numbers when queue counts are unavailable', () => {
    const state = buildSidebarDecks([deck('a', 'Alpha')], null);
    expect(state.decks[0]?.due).toBeNull();
    expect(state.totalDue).toBeNull();
  });
});

describe('AppSidebar', () => {
  beforeEach(() => {
    setLocale('zh-CN');
    sidebarDecks.set({ decks: [], totalDue: null });
    routeStore.set(matchRoute('/'));
  });

  afterEach(() => {
    authStore.set({ initialized: false, loading: false, authenticated: false, user: null, error: null });
  });

  it('lists Roam before Study in the sidebar navigation', () => {
    signIn('user');
    const { html } = render(AppSidebar);
    expect(html).toMatch(/data-testid="sidebar-roam"[\s\S]*data-testid="sidebar-study"/);
  });

  it.each([false, true])('omits the study due count when collapsed is %s', (collapsed) => {
    signIn('user');
    sidebarDecks.set({ decks: [], totalDue: 36 });
    const { html } = render(AppSidebar, { props: { collapsed } });
    const studyLink = html.match(/<a href="\/review"[^>]*>[\s\S]*?<\/a>/)?.[0];
    expect(studyLink).toContain('学习');
    expect(studyLink).not.toContain('36');
  });

  it('hides the admin entry from a non-admin user', () => {
    signIn('user');
    const { html } = render(AppSidebar);
    expect(html).not.toContain('href="/admin/users"');
    expect(html).toContain('href="/settings"');
  });

  it('shows the admin entry to an admin, pointing at the first admin page', () => {
    signIn('admin');
    const { html } = render(AppSidebar);
    expect(html).toContain('href="/admin/users"');
  });

  it('lists deck shortcuts and marks the current deck as the active page', () => {
    signIn('user');
    sidebarDecks.set({ decks: [{ id: 'd1', name: '日语 N2 词汇', due: 36 }], totalDue: 36 });
    routeStore.set(matchRoute('/decks/d1'));
    const { html } = render(AppSidebar);
    expect(html).toContain('data-testid="sidebar-decks"');
    expect(html).toMatch(/href="\/decks\/d1"[^>]*aria-current="page"/);
    // When the current deck is already listed below, the parent "decks" item is no longer highlighted at the same time.
    expect(html).not.toMatch(/href="\/decks"[^>]*aria-current="page"/);
    expect(html).toContain('36 张待学习');
  });

  it('hides labels and deck shortcuts when collapsed, keeping accessible names', () => {
    signIn('user');
    sidebarDecks.set({ decks: [{ id: 'd1', name: 'Alpha', due: 2 }], totalDue: 2 });
    const { html } = render(AppSidebar, { props: { collapsed: true, onToggleCollapse: () => {} } });
    expect(html).not.toContain('data-testid="sidebar-decks"');
    expect(html).toContain('title="统计"');
    expect(html).toContain('title="设置"');
    expect(html).toContain('展开侧边栏');
  });

  it('keeps the expanded brand row and the drawer brand row clear of the macOS traffic lights', () => {
    signIn('user');
    for (const props of [{ overlayTitlebar: true }, { overlayTitlebar: true, inDrawer: true }]) {
      const { html } = render(AppSidebar, { props });
      expect(html).toMatch(/padding-left:\s*5\.875rem/);
      expect(html).toContain('data-tauri-drag-region="deep"');
    }
  });

  it('leaves room above the collapsed rail toggle for the traffic lights and keeps a drag strip', () => {
    signIn('user');
    const { html } = render(AppSidebar, { props: { collapsed: true, overlayTitlebar: true, onToggleCollapse: () => {} } });
    expect(html).toContain('pt-[3.25rem]');
    expect(html).toContain('h-[3.25rem] w-16 border-b border-border bg-background');
    expect(html).not.toContain('5.875rem');
  });

  it('adds no macOS titlebar offsets in the plain web build', () => {
    signIn('user');
    const { html } = render(AppSidebar);
    expect(html).not.toContain('5.875rem');
    expect(html).not.toContain('data-tauri-drag-region');
  });
});
