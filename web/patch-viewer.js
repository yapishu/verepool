"use strict";

(() => {
  const contextLines = 2;
  const pageLines = 24;

  function pathFromHeader(line) {
    const path = line.slice(4).split("\t")[0];
    return path.replace(/^([ab])\//, "").replace(/^"([ab])\/(.*)"$/, '"$2"');
  }

  function parsePatch(text) {
    if (text.includes("\0")) return [];
    // Bound the preview before allocating a line array for an unusually dense artifact.
    let total = 0;
    for (let i = 0; i < text.length; i++) {
      if (text[i] === "\n" && ++total > 60000) throw new Error("This patch is too large for the inline preview.");
    }
    const lines = text.split(/\r?\n/);
    const files = [];
    let file, hunk, oldLeft = 0, newLeft = 0;
    const addFile = (name) => {
      file = {name, notes: [], hunks: [], added: 0, removed: 0};
      files.push(file);
      hunk = null;
    };
    for (let n = 0; n < lines.length; n++) {
      const line = lines[n];
      if (hunk && line.startsWith("\\ No newline at end of file")) {
        hunk.lines.push(line);
        continue;
      }
      if (hunk && (oldLeft || newLeft)) {
        const prefix = line[0];
        if (prefix === "-" || prefix === "+" || prefix === " ") {
          if ((prefix !== "+" && !oldLeft) || (prefix !== "-" && !newLeft)) {
            throw new Error("This patch has an incomplete or unsupported hunk.");
          }
          hunk.lines.push(line);
          if (prefix !== "+") oldLeft--;
          if (prefix !== "-") newLeft--;
          if (prefix === "+") file.added++;
          if (prefix === "-") file.removed++;
          continue;
        }
        throw new Error("This patch has an incomplete or unsupported hunk.");
      }
      if (line.startsWith("diff --git ")) {
        // ---/+++ and rename metadata supply paths even when they contain spaces.
        const names = line.slice(11);
        const boundary = names.indexOf(" b/");
        addFile(boundary < 0 ? names : names.slice(boundary + 3));
        continue;
      }
      if (line.startsWith("--- ") && lines[n + 1]?.startsWith("+++ ")) {
        if (!file || file.hasPaths) addFile("");
        const oldPath = pathFromHeader(line);
        const newPath = pathFromHeader(lines[++n]);
        file.name = newPath === "/dev/null" ? oldPath : newPath;
        file.hasPaths = true;
        hunk = null;
        continue;
      }
      if (!file) continue;
      const range = /^@@ -\d+(?:,(\d+))? \+\d+(?:,(\d+))? @@/.exec(line);
      if (range) {
        oldLeft = Number(range[1] ?? 1);
        newLeft = Number(range[2] ?? 1);
        hunk = {header: line, lines: []};
        file.hunks.push(hunk);
      } else if (/^(?:rename|copy) (?:from|to) |^(?:old|new|deleted file) mode /.test(line)) {
        file.notes.push(line);
      } else if (line === "GIT binary patch" || /^Binary files .* differ$/.test(line)) {
        file.notes.push("Binary change");
      }
    }
    if (hunk && (oldLeft || newLeft)) throw new Error("This patch has an incomplete hunk.");
    return files;
  }

  function* previewLines(file) {
    for (const note of file.notes) yield ["meta", note];
    for (const hunk of file.hunks) {
      yield ["hunk", hunk.header];
      const lines = hunk.lines;
      for (let i = 0; i < lines.length;) {
        const line = lines[i];
        if (!line.startsWith(" ")) {
          yield [line.startsWith("+") ? "add" : line.startsWith("-") ? "del" : "meta", line];
          i++;
          continue;
        }
        let end = i + 1;
        while (end < lines.length && lines[end].startsWith(" ")) end++;
        const first = i === 0 ? 0 : contextLines;
        const last = end === lines.length ? 0 : contextLines;
        if (end - i > first + last) {
          for (let j = i; j < i + first; j++) yield ["context", lines[j]];
          const omitted = end - i - first - last;
          yield ["gap", `⋯ ${omitted} unchanged ${omitted === 1 ? "line" : "lines"}`];
          i = end - last;
        }
        while (i < end) yield ["context", lines[i++]];
      }
    }
  }

  function element(tag, className, text) {
    const el = document.createElement(tag);
    if (className) el.className = className;
    if (text !== undefined) el.textContent = text;
    return el;
  }

  function fileView(file, open) {
    const details = element("details", "diff-file");
    const summary = element("summary");
    summary.append(element("code", "diff-path", file.name));
    if (file.hunks.length) {
      summary.append(element("span", "diff-add-count", "+" + file.added), element("span", "diff-del-count", "−" + file.removed));
    }
    details.append(summary);
    function render() {
      const pre = element("pre", "diff-code");
      const more = element("button", "quiet", "Show more lines");
      const rows = previewLines(file);
      let next = rows.next();
      function appendPage() {
        for (let i = 0; i < pageLines && !next.done; i++, next = rows.next()) {
          const [kind, value] = next.value;
          const display = value.length > 2000 ? value.slice(0, 2000) + " … [line truncated]" : value;
          pre.append(element("span", "diff-" + kind, display));
        }
        more.hidden = next.done;
      }
      more.addEventListener("click", appendPage);
      details.append(pre, more);
      appendPage();
      if (!pre.childElementCount) pre.textContent = "No unified hunks available. See the downloaded patch for this file.";
    }
    details.addEventListener("toggle", () => {
      if (details.open && details.childElementCount === 1) render();
    });
    details.open = open;
    if (open) render();
    return details;
  }

  customElements.define("pool-diff", class extends HTMLElement {
    connectedCallback() {
      if (this.firstChild) return;
      const hash = this.getAttribute("hash");
      if (!/^[0-9a-f]{64}$/.test(hash)) return;
      const url = "/api/v1/artifacts/" + hash;
      const panel = element("details", "diff-panel");
      const summary = element("summary", "", this.getAttribute("label") || "Patch changes");
      const body = element("div", "diff-body");
      const download = element("a", "diff-download", "Download patch");
      download.href = url;
      download.download = hash + ".diff";
      panel.append(summary, body, download);
      this.append(panel);
      let loaded = false;
      async function load() {
        if (!panel.open || loaded) return;
        loaded = true;
        body.textContent = "Loading patch…";
        try {
          const response = await fetch(url);
          if (!response.ok) throw new Error("Could not load the patch. Close and reopen to retry.");
          const bytes = await response.arrayBuffer();
          let text;
          try { text = new TextDecoder("utf-8", {fatal: true}).decode(bytes); }
          catch { throw new Error("Inline preview is unavailable for this encoding."); }
          const files = parsePatch(text);
          if (!files.length) throw new Error("Inline preview is unavailable for this patch format.");
          body.replaceChildren();
          summary.append(element("small", "", `${files.length} ${files.length === 1 ? "file" : "files"}`));
          const more = element("button", "quiet", "Show more files");
          let index = 0;
          function appendFiles() {
            const end = Math.min(index + 20, files.length);
            while (index < end) {
              body.insertBefore(fileView(files[index], index === 0), more);
              index++;
            }
            more.hidden = index === files.length;
          }
          more.addEventListener("click", appendFiles);
          body.append(more);
          appendFiles();
        } catch (error) {
          body.textContent = error.message;
          loaded = false;
        }
      }
      panel.addEventListener("toggle", load);
      panel.open = this.hasAttribute("expanded");
      load();
    }
  });
})();
