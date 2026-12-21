import type { ComponentType, ComponentProps, ReactNode, SVGProps } from 'react';
import { flushSync } from 'react-dom';
import { createRoot, type Root } from 'react-dom/client';
import { Button, type ButtonProps } from './tiptap-ui/button';
import { Input } from './tiptap-ui/input';
import { Toolbar, ToolbarGroup, ToolbarSeparator } from './tiptap-ui/toolbar';
import { BoldIcon } from './tiptap-ui/icons/bold-icon';
import { ItalicIcon } from './tiptap-ui/icons/italic-icon';
import { UnderlineIcon } from './tiptap-ui/icons/underline-icon';
import { StrikeIcon } from './tiptap-ui/icons/strike-icon';
import { Code2Icon } from './tiptap-ui/icons/code2-icon';
import { CodeBlockIcon } from './tiptap-ui/icons/code-block-icon';
import { AlignLeftIcon } from './tiptap-ui/icons/align-left-icon';
import { AlignCenterIcon } from './tiptap-ui/icons/align-center-icon';
import { AlignRightIcon } from './tiptap-ui/icons/align-right-icon';
import { HighlighterIcon } from './tiptap-ui/icons/highlighter-icon';
import { LinkIcon } from './tiptap-ui/icons/link-icon';
import { HeadingOneIcon } from './tiptap-ui/icons/heading-one-icon';
import { HeadingTwoIcon } from './tiptap-ui/icons/heading-two-icon';
import { HeadingThreeIcon } from './tiptap-ui/icons/heading-three-icon';
import { BlockquoteIcon } from './tiptap-ui/icons/blockquote-icon';
import { ListIcon } from './tiptap-ui/icons/list-icon';
import { ListOrderedIcon } from './tiptap-ui/icons/list-ordered-icon';
import { ListTodoIcon } from './tiptap-ui/icons/list-todo-icon';
import { ImagePlusIcon } from './tiptap-ui/icons/image-plus-icon';
import { TrashIcon } from './tiptap-ui/icons/trash-icon';
import { ChevronDownIcon } from './tiptap-ui/icons/chevron-down-icon';
import './tiptap-ui/_variables.scss';

function CopyIcon(props: SVGProps<SVGSVGElement>) {
  return <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" {...props}>
    <rect x="8" y="8" width="12" height="12" rx="2" /><path d="M16 5a1 1 0 0 0-1-1H6a2 2 0 0 0-2 2v9a1 1 0 0 0 1 1" />
  </svg>;
}
import './tiptap-ui/_keyframe-animations.scss';
import './tiptap-ui/card/card.scss';

function MediaLibraryIcon(props: SVGProps<SVGSVGElement>) {
  return <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" {...props}>
    <rect x="6" y="3" width="15" height="14" rx="2" />
    <path d="M3 8v11a2 2 0 0 0 2 2h12M6 14l4-4 3 3 3-4 5 6" />
    <circle cx="11" cy="7" r="1" fill="currentColor" stroke="none" />
  </svg>;
}

const icons: Record<string, ComponentType<SVGProps<SVGSVGElement>>> = {
  copy: CopyIcon, library: MediaLibraryIcon, bold: BoldIcon, italic: ItalicIcon, underline: UnderlineIcon, strike: StrikeIcon, inline: Code2Icon,
  code: CodeBlockIcon, left: AlignLeftIcon, center: AlignCenterIcon, right: AlignRightIcon,
  highlight: HighlighterIcon, link: LinkIcon, h1: HeadingOneIcon, h2: HeadingTwoIcon, h3: HeadingThreeIcon,
  quote: BlockquoteIcon, bullet: ListIcon, ordered: ListOrderedIcon, task: ListTodoIcon,
  image: ImagePlusIcon, remove: TrashIcon, dropdown: ChevronDownIcon,
};
const roots = new WeakMap<HTMLElement, Root>();

function render(host: HTMLElement, ui: ReactNode) {
  let root = roots.get(host);
  if (!root) {
    root = createRoot(host);
    roots.set(host, root);
  }
  const target = root;
  // The ProseMirror adapter needs the actual elements immediately to wire keyboard and layout behavior.
  flushSync(() => target.render(ui));
}

export function clearOfficialUI(parent: HTMLElement) {
  roots.get(parent)?.unmount();
  roots.delete(parent);
  for (const host of Array.from(parent.querySelectorAll<HTMLElement>('[data-ui-host]'))) {
    roots.get(host)?.unmount();
  }
  parent.replaceChildren();
}

function append(parent: HTMLElement, ui: ReactNode) {
  const host = document.createElement('div');
  host.dataset.uiHost = '';
  parent.append(host);
  render(host, ui);
  return host.firstElementChild;
}

export function mountButton(parent: HTMLElement, props: ButtonProps & { 'data-active-state'?: string }, label: string, key?: string) {
  const Icon = key ? icons[key] : undefined;
  return append(parent, <Button type="button" data-style="ghost" {...props}>
    {Icon && <Icon className="tiptap-button-icon" aria-hidden="true" />}
    {label && <span className="tiptap-button-text">{label}</span>}
  </Button>) as HTMLButtonElement;
}

export type MenuRow = { id: string; label: string; heading?: boolean; symbol?: string; icon?: string; props?: ButtonProps };

export function renderOfficialMenu(parent: HTMLElement, rows: MenuRow[], empty?: string) {
  // A stable React root for the entire list: search updates reuse existing rows by key.
  let host = parent.firstElementChild as HTMLElement | null;
  if (!host?.hasAttribute('data-ui-host')) {
    host = document.createElement('div');
    host.dataset.uiHost = '';
    parent.prepend(host);
  }
  render(host, rows.length ? rows.map(({ id, label, heading, symbol, icon, props }) => {
    if (heading) return <div key={id} className="block-menu-heading">{label}</div>;
    const Icon = icon ? icons[icon] : undefined;
    return <Button key={id} type="button" data-style="ghost" {...props}>
      {Icon ? <Icon className="tiptap-button-icon" aria-hidden="true" /> : symbol && <span className="block-menu-symbol" aria-hidden="true">{symbol}</span>}
      <span className="tiptap-button-text">{label}</span>
    </Button>;
  }) : empty ? <div className="block-code-empty">{empty}</div> : null);
  return Array.from(host.querySelectorAll('button'));
}

export function mountInput(parent: HTMLElement, props: ComponentProps<'input'>) {
  return append(parent, <Input {...props} />) as HTMLInputElement;
}

export function mountFieldToolbar(parent: HTMLElement, actions: { label: string; key: string; run: (trigger: HTMLButtonElement) => void }[][]) {
  render(parent, <Toolbar variant="inline" aria-label={parent.getAttribute('aria-label') ?? undefined}>
    {actions.map((group, i) => <ToolbarGroup key={i} className={i === 2 ? 'block-media-tools' : undefined}>
      {i > 0 && <ToolbarSeparator />}
      {group.map(({ label, key, run }) => {
        const Icon = icons[key];
        return <Button key={key} type="button" data-style="ghost" aria-label={label} tooltip={Icon ? label : undefined} tooltipDelay={70}
          aria-controls={key === 'insert' ? 'insert-block-menu' : undefined}
          aria-expanded={key === 'insert' ? false : undefined}
          onMouseDown={(event) => event.preventDefault()} onClick={(event) => run(event.currentTarget)}>
          {Icon ? <Icon className="tiptap-button-icon" aria-hidden="true" /> : <span>{label}</span>}
        </Button>;
      })}
    </ToolbarGroup>)}
  </Toolbar>);
}
