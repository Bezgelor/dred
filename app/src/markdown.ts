// Only use Marked's lexer. Catalogue text never enters an HTML parser or
// supplies a resource URL to the webview.
import { Lexer, type MarkedToken, type Token } from "./marked.js";

function webAddress(href: string): string | undefined {
  if (!/^https?:\/\/[^/?#]/i.test(href) || /[\s\\]/.test(href)) return;
  try {
    const url = new URL(href);
    if (url.hostname && !url.username && !url.password) return url.href;
  } catch {
    // A bad destination still has a readable label.
  }
  return undefined;
}

export function renderMarkdown(text: string, link: (url: string) => HTMLButtonElement): HTMLElement {
  const root = document.createElement("div");
  root.className = "overview";

  function write(parent: HTMLElement, tokens: Token[]): void {
    function add(tag: string, children?: Token[]): HTMLElement {
      const node = document.createElement(tag);
      parent.append(node);
      if (children) write(node, children);
      return node;
    }
    // No extensions are registered, so the lexer only returns built-in tokens.
    for (const t of tokens as MarkedToken[]) {
      switch (t.type) {
        case "space": case "def": break;
        case "html": if (!t.block) parent.append(t.text); break;
        case "escape": case "image": parent.append(t.text); break;
        case "text":
          if (t.tokens) write(parent, t.tokens);
          else parent.append(t.text);
          break;
        case "heading": add("h" + Math.min(6, t.depth + 2), t.tokens); break;
        case "paragraph": add("p", t.tokens); break;
        case "strong": case "em": case "del": case "blockquote": add(t.type, t.tokens); break;
        case "br": case "hr": add(t.type); break;
        case "codespan": add("code").textContent = t.text; break;
        case "code": {
          const code = document.createElement("code");
          code.textContent = t.text;
          add("pre").append(code);
          break;
        }
        case "link": {
          const url = webAddress(t.href);
          if (!url) {
            write(parent, t.tokens);
            break;
          }
          const button = link(url);
          button.title = url;
          write(button, t.tokens);
          parent.append(button);
          break;
        }
        case "list": {
          const list = add(t.ordered ? "ol" : "ul", t.items);
          if (t.ordered && t.start !== "") list.setAttribute("start", String(t.start));
          break;
        }
        case "list_item": add("li", t.tokens); break;
        case "checkbox": parent.append(t.checked ? "☑ " : "☐ "); break;
        case "table": {
          const table = add("table");
          for (const cells of [t.header, ...t.rows]) {
            const row = document.createElement("tr");
            table.append(row);
            for (const cell of cells) {
              const td = document.createElement(cell.header ? "th" : "td");
              write(td, cell.tokens);
              row.append(td);
            }
          }
          break;
        }
      }
    }
  }

  try {
    write(root, Lexer.lex(text, { gfm: true, breaks: true }));
  } catch {
    // Even a pathologically nested Markdown document must leave the page usable.
    root.classList.add("text");
    root.textContent = text;
  }
  return root;
}
