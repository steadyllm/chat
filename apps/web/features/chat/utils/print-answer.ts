const PRINTING_CLASS = "chat-printing";
const INTERACTIVE_SELECTOR = "button, input, textarea, [data-screenshot-exclude], .chat-message-meta, .chat-screenshot-meta";

/**
 * Opens the browser's print dialog, where the user saves the rendered answer as a PDF. Printing
 * keeps the text selectable and needs no PDF library or CJK font download.
 */
export function printAnswer({ content, title, subtitle }: { content: HTMLElement; title: string; subtitle: string }) {
  const root = document.createElement("div");
  root.className = "chat-print-root";
  const heading = document.createElement("h1");
  heading.textContent = title;
  const details = document.createElement("p");
  details.textContent = subtitle;
  const body = document.importNode(content, true);
  for (const element of body.querySelectorAll(INTERACTIVE_SELECTOR)) element.remove();
  root.append(heading, details, body);
  document.body.append(root);

  const page = document.documentElement;
  const pageTitle = document.title;
  const dark = page.classList.contains("dark");
  // The browser proposes the page title as the file name; paper is white in either theme.
  document.title = title;
  page.classList.add(PRINTING_CLASS);
  page.classList.remove("dark");

  const restore = () => {
    window.removeEventListener("afterprint", restore);
    window.removeEventListener("focus", restore);
    root.remove();
    page.classList.remove(PRINTING_CLASS);
    if (dark) page.classList.add("dark");
    document.title = pageTitle;
  };
  window.addEventListener("afterprint", restore);
  // Safari on iOS does not always report the end of printing.
  window.addEventListener("focus", restore);
  window.print();
}
