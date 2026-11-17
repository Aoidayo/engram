import hljs from 'highlight.js/lib/core';
import bash from 'highlight.js/lib/languages/bash';
import c from 'highlight.js/lib/languages/c';
import cpp from 'highlight.js/lib/languages/cpp';
import css from 'highlight.js/lib/languages/css';
import go from 'highlight.js/lib/languages/go';
import java from 'highlight.js/lib/languages/java';
import javascript from 'highlight.js/lib/languages/javascript';
import json from 'highlight.js/lib/languages/json';
import kotlin from 'highlight.js/lib/languages/kotlin';
import python from 'highlight.js/lib/languages/python';
import rust from 'highlight.js/lib/languages/rust';
import sql from 'highlight.js/lib/languages/sql';
import typescript from 'highlight.js/lib/languages/typescript';
import xml from 'highlight.js/lib/languages/xml';
import yaml from 'highlight.js/lib/languages/yaml';

// Load only the grammars we offer so every card frame does not download the complete registry.
for (const [name, grammar] of Object.entries({
  bash, c, cpp, css, go, java, javascript, json, kotlin, python, rust, sql, typescript, xml, yaml,
})) {
  hljs.registerLanguage(name, grammar);
}

export function highlightCodeBlocks(root: HTMLElement): void {
  for (const block of root.querySelectorAll<HTMLElement>('pre > code')) {
    // Skip authors' nested markup and oversized snippets; syntax colors must not replace a template's own nodes.
    if (block.children.length !== 0 || (block.textContent?.length ?? 0) > 20_000) continue;
    const language = Array.from(block.classList).find((name) => name.startsWith('language-'))?.slice(9);
    if (language && hljs.getLanguage(language)) hljs.highlightElement(block);
  }
}
