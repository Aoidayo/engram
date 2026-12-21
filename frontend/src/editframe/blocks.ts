import { Editor, Node as TipNode, Extension } from '@tiptap/core';
import StarterKit from '@tiptap/starter-kit';
import Image from '@tiptap/extension-image';
import { TableKit } from '@tiptap/extension-table';
import { TaskList, TaskItem } from '@tiptap/extension-list';
import Highlight from '@tiptap/extension-highlight';
import TextAlign from '@tiptap/extension-text-align';
import CodeBlockLowlight from '@tiptap/extension-code-block-lowlight';
import { createLowlight, common } from 'lowlight';
import { marked } from 'marked';
import type { LoadMessage } from './runtime';

import { Decoration, DecorationSet } from '@tiptap/pm/view';
import { get } from 'svelte/store';
import { t, localeStore } from '../lib/i18n';
import { clearOfficialUI, mountButton, mountFieldToolbar, mountInput, renderOfficialMenu, type MenuRow } from './official-ui';
import './blocks.css';

const lowlight = createLowlight(common);
const tr = (key: string) => get(t)('blocks.' + key);
// Each checkout gets a new editor, history, upload map, toolbar and event scope.
function startSession(recycled = false) {
  const controller = new AbortController();
  const { signal } = controller;
  const post = (msg: object) => {
    if (!signal.aborted) window.parent.postMessage(msg, '*');
  };
  const root = document.getElementById('editor')!;
  document.documentElement.classList.add('block-edit-frame');
  const fieldToolbar = document.createElement('div');
  fieldToolbar.className = 'block-field-toolbar';
  root.before(fieldToolbar);
  const panel = document.createElement('div');
  const menu = document.createElement('div');
  const handle = document.createElement('button');
  const file = document.createElement('input');
  file.type = 'file';
  file.hidden = true;
  panel.className = 'block-actions tiptap-toolbar';
  panel.dataset.variant = 'field-floating';
  menu.className = 'block-menu';
  menu.id = 'insert-block-menu';
  menu.setAttribute('role', 'group');
  handle.className = 'block-grip';
  const gripIcon = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  gripIcon.setAttribute('viewBox', '0 0 16 16');
  gripIcon.setAttribute('aria-hidden', 'true');
  for (const x of [5, 11]) {
    for (const y of [3, 8, 13]) {
      const dot = document.createElementNS(gripIcon.namespaceURI, 'circle');
      dot.setAttribute('cx', String(x));
      dot.setAttribute('cy', String(y));
      dot.setAttribute('r', '1.25');
      gripIcon.append(dot);
    }
  }
  handle.append(gripIcon);
  handle.draggable = true;
  handle.hidden = menu.hidden = panel.hidden = true;
  document.body.append(panel, menu, handle, file);
  let editor: Editor;
  let current = '',
    cloze = false,
    hover = -1,
    drag = -1,
    dragEnd = -1,
    selected = 0;
  let menuTrigger: HTMLButtonElement | null = null;
  let slash: { from: number; to: number } | null = null;
  const uploads = new Map<string, { file: File; pos: number }>();
  const md = TipNode.create({
    name: 'markdownBlock',
    group: 'block',
    atom: true,
    draggable: true,
    addAttributes: () => ({ source: { default: '' }, html: { default: '' } }),
    parseHTML: () => [
      {
        tag: 'div[data-engram-markdown]',
        getAttrs: (el) => ({ source: el.getAttribute('data-engram-markdown'), html: el.innerHTML }),
      },
    ],
    renderHTML({ node }) {
      const div = document.createElement('div');
      div.setAttribute('data-engram-markdown', node.attrs.source);
      div.innerHTML = node.attrs.html;
      return div;
    },
  });
  let languagePickerId = 0;
  const codeBlock = CodeBlockLowlight.extend({
    addNodeView() {
      return ({ node, getPos, editor: owner }) => {
        let current = node;
        const dom = document.createElement('div');
        dom.className = 'block-code';
        const pre = document.createElement('pre');
        const code = document.createElement('code');
        pre.append(code);
        const toolbar = document.createElement('div');
        toolbar.className = 'block-code-toolbar';
        toolbar.contentEditable = 'false';
        const language = mountButton(toolbar, { 'aria-label': tr('language') }, '', 'dropdown');
        const languageText = document.createElement('span');
        language.prepend(languageText);
        const copy = mountButton(toolbar, { 'aria-label': tr('copy'), tooltip: tr('copy'), tooltipDelay: 70 }, '', 'copy');
        copy.onmousedown = (event) => event.preventDefault();
        copy.onclick = () => post({ type: 'copyCode', text: current.textContent });
        const picker = document.createElement('div');
        picker.className = 'block-code-picker';
        const search = mountInput(picker, { type: 'search', placeholder: tr('search_language'), 'aria-label': tr('search_language') });
        const list = document.createElement('div');
        list.className = 'block-code-languages';
        list.id = `code-language-options-${++languagePickerId}`;
        list.setAttribute('role', 'listbox');
        search.setAttribute('role', 'combobox');
        search.setAttribute('aria-autocomplete', 'list');
        search.setAttribute('aria-expanded', 'false');
        search.setAttribute('aria-controls', list.id);
        let activeIndex = -1;
        let languageOptions: HTMLButtonElement[] = [];
        list.setAttribute('aria-label', tr('language'));
        picker.append(list);
        toolbar.append(picker);
        dom.append(toolbar, pre);
        function close() {
          picker.hidden = true;
          search.setAttribute('aria-expanded', 'false');
          search.removeAttribute('aria-activedescendant');
          language.setAttribute('aria-expanded', 'false');
          height();
        }
        function updateLabel() {
          languageText.textContent = current.attrs.language || tr('plain');
        }
        function choose(value: string | null) {
          const pos = getPos();
          if (typeof pos !== 'number') return;
          owner.view.dispatch(owner.state.tr.setNodeMarkup(pos, undefined, { ...current.attrs, language: value }));
          close();
          language.focus();
        }
        const languageNames: Record<string, string> = {
          cpp: 'C++', csharp: 'C#', javascript: 'JavaScript', typescript: 'TypeScript',
          bash: 'Bash', json: 'JSON', sql: 'SQL', xml: 'XML / HTML', css: 'CSS',
        };
        function setActiveOption(index: number, reveal = false) {
          languageOptions[activeIndex]?.removeAttribute('data-language-current');
          activeIndex = languageOptions[index] ? index : -1;
          const option = languageOptions[activeIndex];
          option?.setAttribute('data-language-current', '');
          if (option) {
            search.setAttribute('aria-activedescendant', option.id);
            if (reveal) option.scrollIntoView({ block: 'nearest' });
          } else search.removeAttribute('aria-activedescendant');
        }
        function renderOptions() {
          const values = new Set<string | null>([null, current.attrs.language || null, ...lowlight.listLanguages().sort()]);
          const query = search.value.trim().toLowerCase();
          setActiveOption(-1);
          const rows: MenuRow[] = [];
          for (const value of values) {
            const name = value === null ? tr('plain') : languageNames[value] ?? value;
            if (!name.toLowerCase().includes(query) && !value?.toLowerCase().includes(query)) continue;
            const optionIndex = rows.length;
            rows.push({ id: value ?? '', label: name, props: {
              role: 'option', id: `${list.id}-${optionIndex}`, tabIndex: -1,
              'aria-selected': (current.attrs.language || null) === value,
              onPointerEnter: () => setActiveOption(optionIndex),
              onMouseDown: (event) => event.preventDefault(),
              onClick: () => choose(value),
            } });
          }
          languageOptions = renderOfficialMenu(list, rows, tr('no_languages'));
          height();
        }
        picker.hidden = true;
        language.setAttribute('aria-expanded', 'false');
        updateLabel();
        language.onclick = () => {
          if (!picker.hidden) return close();
          picker.hidden = false;
          search.setAttribute('aria-expanded', 'true');
          language.setAttribute('aria-expanded', 'true');
          search.value = '';
          renderOptions();
          search.focus({ preventScroll: true });
        };
        let composing = false;
        search.addEventListener('compositionstart', () => { composing = true; });
        search.addEventListener('compositionend', () => { composing = false; renderOptions(); });
        search.oninput = () => { if (!composing) renderOptions(); };
        toolbar.addEventListener('focusout', (event) => {
          if (!toolbar.contains(event.relatedTarget as Node | null)) close();
        });
        toolbar.onkeydown = (event) => {
          if (composing || event.isComposing || event.keyCode === 229) return;
          if (event.key === 'Escape' && !picker.hidden) {
            event.preventDefault();
            event.stopPropagation();
            close();
            language.focus();
          } else if (!picker.hidden && (event.key === 'ArrowDown' || event.key === 'ArrowUp')) {
            const choices = languageOptions;
            if (!choices.length) return;
            event.preventDefault();
            event.stopPropagation();
            const next = activeIndex < 0 ? (event.key === 'ArrowDown' ? 0 : choices.length - 1)
              : (activeIndex + (event.key === 'ArrowDown' ? 1 : -1) + choices.length) % choices.length;
            setActiveOption(next, true);
          } else if (!picker.hidden && event.target === search && event.key === 'Enter') {
            event.preventDefault();
            event.stopPropagation();
            if (activeIndex >= 0) languageOptions[activeIndex]?.click();
          }
        };
        return {
          dom,
          contentDOM: code,
          destroy: () => clearOfficialUI(toolbar),
          stopEvent: (event) => toolbar.contains(event.target as Node),
          ignoreMutation: (record) => record.type !== 'selection' && toolbar.contains(record.target),
          update(next) {
            if (next.type !== current.type) return false;
            current = next;
            updateLabel();
            return true;
          },
        };
      };
    },
  }).configure({
    // A missing language is plain text, not automatic detection. Keep the saved HTML unchanged.
    lowlight: { ...lowlight, highlightAuto: (text: string) => lowlight.highlight('plaintext', text) },
  });

  const indent = Extension.create({
    name: 'paragraphIndent',
    addGlobalAttributes: () => [
      {
        types: ['paragraph', 'heading'],
        attributes: {
          indent: {
            default: 0,
            parseHTML: (el) => Number(el.dataset.indent) || 0,
            renderHTML: (attrs) =>
              attrs.indent
                ? { 'data-indent': attrs.indent, style: 'margin-left:' + attrs.indent * 2 + 'em' }
                : {},
          },
        },
      },
    ],
  });
  let heightFrame = 0;
  let lastHeight = -1;
  function height() {
    if (!heightFrame) heightFrame = requestAnimationFrame(measureHeight);
  }
  function measureHeight() {
    heightFrame = 0;
    const bottom = [panel, menu, ...root.querySelectorAll<HTMLElement>('.block-code-picker:not([hidden])')].reduce(
      (n, el) => (el.hidden ? n : Math.max(n, el.getBoundingClientRect().bottom + scrollY + 6)),
      root.getBoundingClientRect().bottom + scrollY,
    );
    // Leave room for subpixel rounding at browser zoom; the iframe itself never scrolls.
    const px = Math.ceil(bottom) + 2;
    if (px !== lastHeight) {
      lastHeight = px;
      post({ type: 'height', px });
    }
  }
  const resize = new ResizeObserver(height);
  resize.observe(root);
  resize.observe(fieldToolbar);
  function button(parent: HTMLElement, label: string, run: () => void, icon?: string, key?: string) {
    return mountButton(parent, {
      tooltip: parent === menu ? undefined : label,
      tooltipDelay: 70,
      'aria-label': label,
      onMouseDown: (event) => event.preventDefault(),
      onClick: () => { hide(); run(); },
    }, parent === menu || !key ? icon || label : '', key);
  }
  function hide() {
    panel.hidden = menu.hidden = true;
    slash = null;
    menuTrigger?.setAttribute('aria-expanded', 'false');
    menuTrigger = null;
    height();
  }
  function place(el: HTMLElement, x: number, y: number) {
    el.hidden = false;
    el.style.left = Math.max(3, Math.min(x, innerWidth - el.offsetWidth - 5)) + 'px';
    el.style.top = Math.max(2, y) + 'px';
    height();
  }
  function upload(f: File, pos = editor.state.selection.from) {
    if (!/^(image|audio|video)\//.test(f.type)) return;
    const id = crypto.getRandomValues(new Uint32Array(4)).join('-');
    uploads.set(id, { file: f, pos });
    post({ type: 'upload', id, file: f, kind: 'file' });
  }
  file.onchange = () => {
    for (const f of Array.from(file.files ?? [])) upload(f);
    file.value = '';
  };
  function pick(accept: string) {
    file.accept = accept;
    file.multiple = true;
    file.click();
  }
  function wrap(before: string, after: string) {
    const { from, to } = editor.state.selection;
    editor
      .chain()
      .focus()
      .insertContentAt(to, { type: 'text', text: after })
      .insertContentAt(from, { type: 'text', text: before })
      .setTextSelection({ from: from + before.length, to: to + before.length })
      .run();
  }
  function addCloze() {
    const ids = Array.from(editor.getText().matchAll(/\{\{c(\d+)::/g), (m) => Number(m[1]));
    const n = Math.max(0, ...ids) + 1;
    wrap('{{c' + n + '::', '}}');
  }
  type Action = [string, () => void, string?];
  function actions(): Action[] {
    const chain = () => editor.chain().focus();
    return [
      ['paragraph', () => chain().setParagraph().run(), '¶'],
      ...([1, 2, 3] as const).map((level): Action => [
        'h' + level,
        () => chain().toggleHeading({ level }).run(),
        'H' + level,
      ]),
      ['bullet', () => chain().toggleBulletList().run(), '•'],
      ['ordered', () => chain().toggleOrderedList().run(), '1.'],
      ['task', () => chain().toggleTaskList().run(), '☑'],
      ['quote', () => chain().toggleBlockquote().run(), '❝'],
      ['rule', () => chain().setHorizontalRule().run(), '—'],
      ['code', () => chain().toggleCodeBlock().run(), '</>'],
      ['table', () => chain().insertTable({ rows: 3, cols: 3, withHeaderRow: true }).run(), '▦'],
      ['image', () => pick('image/*'), '▧'],
      ['audio', () => pick('audio/*'), '♫'],
      ['math', () => wrap('\\[', '\\]'), '∑'],
      ['markdown', () => post({ type: 'markdownDialog', source: '' }), 'M↓'],
      ...(cloze ? [['cloze', addCloze, '[…]'] as Action] : []),
    ];
  }
  let menuOptions: HTMLButtonElement[] = [];
  function selectMenuOption(index: number, reveal = false) {
    const option = menuOptions[index];
    if (!option) return;
    menuOptions[selected]?.removeAttribute('data-block-current');
    selected = index;
    option.setAttribute('data-block-current', '');
    if (reveal) option.scrollIntoView({ block: 'nearest' });
  }

  function showMenu(query: string, x: number, y: number, trigger?: HTMLButtonElement, removable?: () => void) {
    menu.setAttribute('aria-label', tr('insert'));
    menuTrigger = trigger ?? null;
    menuTrigger?.setAttribute('aria-expanded', 'true');
    const rows: MenuRow[] = [];
    let section = '';
    let index = 0;
    const range = slash;
    const add = (id: string, label: string, run: () => void, symbol?: string) => {
      const optionIndex = index++;
      rows.push({ id, label, icon: id, symbol, props: {
        onPointerEnter: () => selectMenuOption(optionIndex),
        onFocus: () => selectMenuOption(optionIndex),
        onMouseDown: (event) => event.preventDefault(),
        onClick: () => { hide(); if (range) editor.commands.deleteRange(range); run(); },
      } });
    };
    const filter = query.toLowerCase();
    for (const [key, run, icon] of actions()) {
      const label = tr(key);
      if (!(label + ' ' + key + ' ' + icon).toLowerCase().includes(filter)) continue;
      const group = ['paragraph', 'h1', 'h2', 'h3', 'bullet', 'ordered', 'task', 'quote', 'rule'].includes(key) ? 'text' : 'content';
      if (!query && group !== section) {
        section = group;
        rows.push({ id: group, label: tr('menu_' + group), heading: true });
      }
      add(key, label, run, icon);
    }
    if (removable) add('remove', tr('remove'), removable);
    if (!index) {
      hide();
      return;
    }
    menuOptions[selected]?.removeAttribute('data-block-current');
    menuOptions = renderOfficialMenu(menu, rows);
    selectMenuOption(0);
    place(menu, x, y);
    if (trigger) menuOptions[0]?.focus({ preventScroll: true });
  }
  let selectionFrame = 0;
  function scheduleSelectionUI() {
    if (selectionFrame) return;
    selectionFrame = requestAnimationFrame(() => {
      selectionFrame = 0;
      if (drag < 0 && editor.isFocused) showHandle(editor.state.doc.resolve(editor.state.selection.head).index(0));
      selectionUI();
    });
  }
  function selectionUI() {
    if (!editor || editor.isDestroyed || editor.view.composing || !editor.isFocused) return;
    if (menuTrigger) return;
    hide();
    const { from, to, $from, empty } = editor.state.selection;
    const r = editor.view.coordsAtPos(from);
    const match =
      empty && !editor.isActive('codeBlock') && $from.parent.isTextblock
        ? $from.parent.textBetween(0, $from.parentOffset).match(/^\/([^\s/]*)$/)
        : null;
    if (match) {
      slash = { from: from - match[0].length, to: from };
      showMenu(match[1]!, r.left, r.bottom + 3);
      return;
    }
    clearOfficialUI(panel);
    const add = (k: string, run: () => void, icon?: string) => button(panel, tr(k), run, icon, ['bold','italic','underline','strike','inline','left','center','right','highlight','link','remove'].includes(k) ? k : undefined);
    const chain = () => editor.chain().focus();
    if (editor.isActive('image')) {
      for (const [k, v] of [
        ['left', 'left'],
        ['center', 'center'],
        ['right', 'right'],
      ] as const)
        add(k, () => chain().updateAttributes('image', { align: v }).run());
      add('remove', () => chain().deleteSelection().run(), '×');
    } else if (editor.isActive('codeBlock')) {
      return;
    } else if (!empty) {
      add('bold', () => chain().toggleBold().run(), '𝐁');
      add('italic', () => chain().toggleItalic().run(), '𝐼');
      add('underline', () => chain().toggleUnderline().run(), 'U̲');
      add('strike', () => chain().toggleStrike().run(), 'S̶');
      add('inline', () => chain().toggleCode().run(), '<>');
      add('left', () => chain().setTextAlign('left').run(), '⇤');
      add('center', () => chain().setTextAlign('center').run(), '↔');
      add('right', () => chain().setTextAlign('right').run(), '⇥');
      add('highlight', () => chain().toggleHighlight().run(), '▰');
      add(
        'link',
        () => {
          const input = document.createElement('input');
          input.placeholder = 'https://';
          input.value = editor.getAttributes('link').href || '';
          clearOfficialUI(panel);
          panel.append(input);
          place(panel, r.left, r.bottom + 3);
          input.focus();
          input.onkeydown = (e) => {
            if (e.key === 'Escape') {
              hide();
              editor.commands.focus();
            }
            if (e.key === 'Enter') {
              e.preventDefault();
              const url = input.value.trim();
              hide();
              if (!url) chain().unsetLink().run();
              else if (/^(https?:|mailto:)/i.test(url)) chain().setLink({ href: url }).run();
            }
          };
        },
        '↗',
      );
      if (cloze) {
        add('cloze', addCloze, '[…]');
        const ids = new Set(Array.from(editor.getText().matchAll(/\{\{c(\d+)::/g), (m) => m[1]));
        for (const id of ids) add('same', () => wrap('{{c' + id + '::', '}}'), 'c' + id);
      }
    } else if (editor.isActive('table')) {
      add('row', () => chain().addRowAfter().run());
      add('column', () => chain().addColumnAfter().run());
      add('removeRow', () => chain().deleteRow().run());
      add('removeColumn', () => chain().deleteColumn().run());
      add('removeTable', () => chain().deleteTable().run());
    }
    if (panel.children.length)
      place(panel, r.left, r.top > 45 ? r.top - 40 : editor.view.coordsAtPos(to).bottom + 4);
  }
  function tab(back: boolean) {
    if (editor.isActive('table')) return false;
    const chain = editor.chain();
    if (editor.isActive('listItem') || editor.isActive('taskItem')) {
      const kind = editor.isActive('taskItem') ? 'taskItem' : 'listItem';
      if (back) chain.liftListItem(kind).run();
      else chain.sinkListItem(kind).run();
      return true;
    }
    const { from, to, $from } = editor.state.selection;
    if (editor.isActive('codeBlock')) {
      const text = $from.parent.textContent;
      const start = text.lastIndexOf('\n', $from.parentOffset - 1) + 1;
      if (!back && from === to) editor.commands.insertContent('  ');
      else {
        const tr = editor.state.tr;
        for (let n = start; n <= to - $from.start();) {
          const pos = tr.mapping.map($from.start() + n);
          if (back) tr.delete(pos, pos + (text.slice(n).match(/^(?: {1,2}|\t)/)?.[0].length || 0));
          else tr.insertText('  ', pos);
          const next = text.indexOf('\n', n);
          if (next < 0) break;
          n = next + 1;
        }
        editor.view.dispatch(tr);
      }
      return true;
    }
    const tr = editor.state.tr;
    editor.state.doc.nodesBetween(from, to, (node, pos) => {
      if (['paragraph', 'heading'].includes(node.type.name))
        tr.setNodeMarkup(pos, undefined, {
          ...node.attrs,
          indent: Math.min(12, Math.max(0, (node.attrs.indent || 0) + (back ? -1 : 1))),
        });
    });
    editor.view.dispatch(tr);
    return true;
  }
  let loaded = false;
  function load(data: LoadMessage & { cloze?: boolean; library?: boolean; libraryLabel?: string; canUpload?: boolean }) {
    document.documentElement.dir = data.rtl ? 'rtl' : 'ltr';
    let base = document.querySelector('base');
    if (!base) {
      base = document.createElement('base');
      document.head.prepend(base);
    }
    base.href = data.mediaBase || location.href;
    cloze = data.cloze === true;
    root.dataset.hint = tr('hint');
    handle.title = tr('grip');
    handle.setAttribute('aria-label', tr('grip'));
    if (!loaded || current !== data.html) {
      current = data.html;
      editor.chain().setMeta('addToHistory', false).setMeta('skipTrailingNode', true)
        .setContent(current, { emitUpdate: false, parseOptions: { preserveWhitespace: true } })
        .setTextSelection(1).run();
    }
    if (loaded) return checkCompatibility();
    loaded = true;
    editor.view.dom.setAttribute('data-hint', tr('hint'));
    lastHeight = -1;
    fieldToolbar.setAttribute('aria-label', tr('insert'));
    const cmd = () => editor.chain().focus();
    mountFieldToolbar(fieldToolbar, [
      [
        { key: 'insert', label: '＋ ' + tr('insert'), run: (trigger) => {
          const wasOpen = !menu.hidden && menuTrigger === trigger;
          hide();
          if (wasOpen) return;
          const rect = trigger.getBoundingClientRect();
          showMenu('', rect.left, rect.bottom + scrollY + 5, trigger);
        } },
      ],
      [
        { key:'bold', label:tr('bold'), run:() => { cmd().toggleBold().run(); } },
        { key:'italic', label:tr('italic'), run:() => { cmd().toggleItalic().run(); } },
        { key:'underline', label:tr('underline'), run:() => { cmd().toggleUnderline().run(); } },
        { key:'bullet', label:tr('bullet'), run:() => { cmd().toggleBulletList().run(); } },
        { key:'ordered', label:tr('ordered'), run:() => { cmd().toggleOrderedList().run(); } },
        { key:'code', label:tr('code'), run:() => { cmd().toggleCodeBlock().run(); } },
      ],
      [
        ...(data.canUpload !== false ? [{ key: 'image', label: tr('image'), run: () => pick('image/*') }] : []),
        ...(data.library ? [{ key: 'library', label: data.libraryLabel ?? tr('image'), run: () => post({ type: 'mediaLibrary' }) }] : []),
      ],
    ]);
    if (data.font) editor.view.dom.style.fontFamily = data.font;
    if (data.size) editor.view.dom.style.fontSize = data.size + 'px';
    checkCompatibility();
  }
  function initialize() {
    editor = new Editor({
      element: root,
      injectCSS: true,
      content: current,
      parseOptions: { preserveWhitespace: true },
      extensions: [
        StarterKit.configure({ codeBlock: false, link: { openOnClick: false } }),
        md,
        indent,
        Highlight,
        TextAlign.configure({ types: ['paragraph', 'heading'] }),
        TaskList,
        TaskItem.configure({ nested: true }),
        Image.extend({
          addAttributes() {
            return {
              ...this.parent?.(),
              align: { default: null, parseHTML: (el) => el.getAttribute('align') },
            };
          },
        }).configure({
          resize: {
            enabled: true,
            directions: ['top-left', 'top-right', 'bottom-left', 'bottom-right'],
            alwaysPreserveAspectRatio: true,
            minWidth: 36,
            minHeight: 20,
          },
        }),
        TableKit.configure({ table: { resizable: true } }),
        codeBlock,
      ],
      onTransaction: ({ transaction }) => {
        for (const item of uploads.values()) item.pos = transaction.mapping.map(item.pos);
      },
      onUpdate: ({ editor: e }) => {
        current = e.isEmpty ? '' : e.getHTML();
        post({ type: 'change', html: current });
        scheduleSelectionUI();
      },
      onSelectionUpdate: scheduleSelectionUI,
      onBlur: ({ event }) => {
        if (!(
          event.relatedTarget instanceof HTMLElement &&
          (panel.contains(event.relatedTarget) ||
            menu.contains(event.relatedTarget) ||
            event.relatedTarget === handle)
        ))
          hide();
      },
      editorProps: {
        attributes: { class: 'edit-field blocks', 'data-hint': tr('hint') },
        decorations(state) {
          if (!cloze) return null;
          const items: Decoration[] = [];
          state.doc.descendants((n, p) => {
            if (n.isText)
              for (const m of n.text!.matchAll(/\{\{c\d+::.*?\}\}/g))
                items.push(Decoration.inline(p + m.index!, p + m.index! + m[0].length, { class: 'blank' }));
          });
          return DecorationSet.create(state.doc, items);
        },
        handleKeyDown(_view, e) {
          if (e.isComposing) return false;
          if (e.key === 'Escape') {
            if (menu.hidden && panel.hidden) post({ type: 'escape' });
            hide();
            return true;
          }
          if (!menu.hidden && ['Enter', 'ArrowDown', 'ArrowUp'].includes(e.key)) {
            const choices = menuOptions;
            if (e.key === 'Enter') choices[selected]!.click();
            else {
              selectMenuOption((selected + (e.key === 'ArrowUp' ? -1 : 1) + choices.length) % choices.length, true);
            }
            return true;
          }
          if (e.key === 'Tab') return tab(e.shiftKey);
          return false;
        },
        handlePaste(view, e) {
          const files = Array.from(e.clipboardData?.files || []).filter((f) =>
            /^(image|audio|video)\//.test(f.type),
          );
          if (files.length) {
            files.forEach((f) => upload(f));
            return true;
          }
          if (view.state.selection.$from.parent.type.name === 'codeBlock') return false;
          const text = e.clipboardData?.getData('text/plain') || '';
          if (
            !e.clipboardData?.getData('text/html') &&
            /(^|\n)(#{1,6} |[-*] |\d+\. |\x60{3}|> |\|.+\|)|\*\*.+\*\*|!?\[.+?\]\(.+?\)/.test(text)
          ) {
            const rendered = marked.parse(text, { async: false });
            editor.commands.insertContent(rendered);
            return true;
          }
          return false;
        },
        handleDrop(view, e) {
          if (!e.dataTransfer?.files.length) return false;
          const pos = view.posAtCoords({ left: e.clientX, top: e.clientY })?.pos;
          for (const f of Array.from(e.dataTransfer.files)) upload(f, pos);
          return true;
        },
        handleClickOn(_view, _pos, node, pos) {
          if (node.type.name !== 'markdownBlock') return false;
          editor.commands.setNodeSelection(pos);
          try {
            post({ type: 'markdownDialog', source: JSON.parse(decodeURIComponent(node.attrs.source)) });
          } catch {
            return false;
          }
          return true;
        },
      },
    });
  }
  function checkCompatibility() {
    // Never silently normalize existing HTML that the schema cannot round-trip.
    if (
      current &&
      editor.getHTML() !== current &&
      !(editor.getHTML() === '<p>' + current + '</p>' && !/[<>\r\n]/.test(current))
    ) {
      editor.setEditable(false, false);
      post({ type: 'fallback' });
    }
    height();
  }
  function showHandle(index: number) {
    const block = editor.view.dom.children[index];
    if (!block || index >= editor.state.doc.childCount) return;
    hover = index;
    const rect = block.getBoundingClientRect();
    const anchor = block.querySelector('.block-code-toolbar') ?? block;
    let center = rect.top + Math.min(parseFloat(getComputedStyle(block).lineHeight) || 24, rect.height) / 2;
    if (anchor !== block) {
      const bar = anchor.getBoundingClientRect();
      center = bar.top + bar.height / 2;
    } else if (block.matches('p, h1, h2, h3, h4, h5, h6')) {
      // Use the first visible text fragment, including inline highlight or other marks.
      const range = document.createRange();
      range.selectNodeContents(block);
      const line = Array.from(range.getClientRects()).find((part) => part.width > 0 && part.height > 0);
      if (line) center = line.top + line.height / 2;
    }
    handle.hidden = false;
    handle.style.top = Math.max(0, center + scrollY - handle.offsetHeight / 2) + 'px';
  }
  root.onpointermove = (e) => {
    if (!editor || drag >= 0 || !menu.hidden) return;
    const top = Array.from(editor.view.dom.children).findIndex((el) => el.contains(e.target as HTMLElement));
    if (top >= 0) showHandle(top);
  };
  function bounds(index: number) {
    let from = 0;
    for (let i = 0; i < index; i++) from += editor.state.doc.child(i).nodeSize;
    return from;
  }

  handle.onclick = () => {
    if (hover < 0 || hover >= editor.state.doc.childCount) return;
    const pos = bounds(hover),
      end = bounds(hover + 1);
    if (editor.state.doc.child(hover).isAtom) editor.commands.setNodeSelection(pos);
    else editor.commands.setTextSelection(pos + 1);
    showMenu('', 32, handle.offsetTop + 26, undefined, () => editor.chain().focus().deleteRange({ from: pos, to: end }).run());
  };
  handle.ondragstart = (e) => {
    const { from, to } = editor.state.selection;
    drag = hover;
    dragEnd = drag + 1;
    if (from !== to && from < bounds(dragEnd) && to > bounds(drag)) {
      while (drag > 0 && from < bounds(drag)) drag--;
      while (dragEnd < editor.state.doc.childCount && to > bounds(dragEnd)) dragEnd++;
    }
    hide();
    e.dataTransfer!.setData('text/plain', '');
    e.dataTransfer!.effectAllowed = 'move';
  };
  document.addEventListener(
    'dragover',
    (e) => {
      if (drag < 0) return;
      e.preventDefault();
      e.stopPropagation();
      const target = Array.from(editor.view.dom.children).find(
        (el) => el.getBoundingClientRect().bottom > e.clientY,
      );
      root.style.setProperty('--line', (target ? target.getBoundingClientRect().top + scrollY : root.offsetTop + root.offsetHeight - 3) + 'px');
      root.classList.add('dragging');
    },
    { capture: true, signal },
  );
  document.addEventListener(
    'drop',
    (e) => {
      if (drag < 0) return;
      e.preventDefault();
      e.stopPropagation();
      const blocks = Array.from(editor.view.dom.children);
      let target = blocks.findIndex((el) => el.getBoundingClientRect().bottom > e.clientY);
      if (target < 0) target = blocks.length;
      if (target >= drag && target <= dragEnd) {
        drag = -1;
        root.classList.remove('dragging');
        return;
      }
      const from = bounds(drag),
        end = bounds(dragEnd),
        node = editor.state.doc.slice(from, end).content,
        to = bounds(target);
      const tx = editor.state.tr.delete(from, end);
      editor.view.dispatch(tx.insert(tx.mapping.map(to), node));
      drag = -1;
      root.classList.remove('dragging');
      handle.hidden = true;
    },
    { capture: true, signal },
  );
  handle.ondragend = () => {
    drag = -1;
    root.classList.remove('dragging');
  };
  // The toolbar can open without focusing the editor, so dismissal cannot depend on editor blur.
  document.addEventListener('pointerdown', (event) => {
    const target = event.target;
    if (!menu.hidden && target instanceof Node && !menu.contains(target) &&
        !menuTrigger?.contains(target) && !handle.contains(target)) hide();
  }, { capture: true, signal });
  window.addEventListener('blur', () => { if (!menu.hidden) hide(); }, { signal });
  document.addEventListener('focusin', (event) => {
    if (menuTrigger && event.target instanceof Node && !menu.contains(event.target) &&
        !menuTrigger.contains(event.target)) hide();
  }, { signal });
  document.addEventListener('keydown', (event) => {
    if (!menuTrigger || menu.hidden || event.isComposing) return;
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      const trigger = menuTrigger;
      hide();
      trigger.focus({ preventScroll: true });
    } else if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault();
      event.stopPropagation();
      const choices = menuOptions;
      const next = (selected + (event.key === 'ArrowDown' ? 1 : -1) + choices.length) % choices.length;
      selectMenuOption(next, true);
      choices[next]?.focus({ preventScroll: true });
    }
  }, { capture: true, signal });
  window.addEventListener('message', (e) => {
    if (e.source !== parent || !e.data) return;
    const d = e.data;
    if (d.type === 'resetSession') {
      try {
        // Do not retain frames that rendered arbitrary embedded HTML or have pending files.
        if (uploads.size || root.querySelector('[data-engram-markdown],iframe,style,script,object')) {
          post({ type: 'fallback' });
          return;
        }
        controller.abort();
        resize.disconnect();
        cancelAnimationFrame(heightFrame);
        cancelAnimationFrame(selectionFrame);
        uploads.clear();
        editor.destroy();
        clearOfficialUI(fieldToolbar);
        clearOfficialUI(panel);
        clearOfficialUI(menu);
        document.getSelection()?.removeAllRanges();
        document.head.querySelectorAll('base').forEach(el => el.remove());
        const empty = document.createElement('div');
        empty.id = 'editor';
        document.body.replaceChildren(empty);
        document.documentElement.removeAttribute('style');
        document.documentElement.removeAttribute('dir');
        document.documentElement.classList.remove('dark');
        window.scrollTo(0, 0);
        startSession(true);
      } catch {
        parent.postMessage({ type: 'fallback' }, '*');
      }
      return;
    }
    if (d.type === 'dismissBlockMenu' && !menu.hidden) hide();
    if (d.type === 'theme' || d.type === 'load') {
      document.documentElement.classList.toggle('dark', !!d.dark);
      document.documentElement.style.colorScheme = d.dark ? 'dark' : 'light';
      for (const name of ['background', 'foreground', 'surface', 'muted', 'muted-foreground', 'border', 'input', 'ring', 'popover', 'selected', 'radius']) {
        const value = d.tokens?.[name];
        if (typeof value === 'string' && CSS.supports(name === 'radius' ? 'border-radius' : 'color', value)) {
          document.documentElement.style.setProperty('--eg-' + name, value);
        }
      }
      post({ type: 'themed' });
    }
    if (d.type === 'load' && typeof d.html === 'string') {
      document.documentElement.lang = d.locale === 'en' ? 'en' : 'zh-CN';
      localeStore.set(d.locale === 'en' ? 'en' : 'zh-CN');
      try { load(d); } catch { post({type:'fallback'}); }
    }
    if (d.type === 'uploaded' || d.type === 'uploadError') {
      const item = uploads.get(d.id);
      if (!item) return;
      uploads.delete(d.id);
      if (d.type === 'uploadError') {
        clearOfficialUI(panel);
        button(panel, tr('retry'), () => upload(item.file, item.pos));
        place(panel, 10, 5);
        return;
      }
      const chain = editor.chain().focus().setTextSelection(item.pos);
      if (d.mime.startsWith('image/')) chain.setImage({ src: d.name }).run();
      else chain.insertContent({ type: 'text', text: '[sound:' + d.name + ']' }).run();
    }
    if (d.type === 'command' && d.name === 'insertMedia') {
      if (d.media.mime.startsWith('image/')) editor.chain().focus().setImage({ src: d.media.name }).run();
      else
        editor
          .chain()
          .focus()
          .insertContent({ type: 'text', text: '[sound:' + d.media.name + ']' })
          .run();
    }
    if (d.type === 'command' && d.name === 'insertMarkdownBlock') {
      editor
        .chain()
        .focus()
        .insertContent({
          type: 'markdownBlock',
          attrs: { source: encodeURIComponent(JSON.stringify(d.text)), html: d.value },
        })
        .run();
    }
  }, { signal });
  initialize();
  post({ type: recycled ? 'resetDone' : 'ready' });
}

startSession();
