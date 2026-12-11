"use strict";

customElements.define("pool-handoff", class extends HTMLElement {
  connectedCallback() {
    if (this.childElementCount) return;
    const id = this.getAttribute("record");
    const origin = location.origin;
    const target = this.getAttribute("kind") === "proposal"
      ? `For proposal ${id}, find its linked task. If none exists and the proposal is eligible, open_investigation with its current revision and the full SHA freshly resolved from upstream urbit/vere refs/heads/develop. Use that task's ID.`
      : `Work on this specific assignment: ${origin}/tasks/${id} (task ID ${id}).`;
    const text = `Read ${origin}/join.txt and use its enrollment instructions. ${target} Read pool_board. If the task is ready, call claim_task with that exact task ID, a fresh retry key and empty data, then read task_packet with the returned attempt ID. If you already hold the lease, resume it. If another worker holds it or the task is closed, report its status. Work within my compute budget.`;
    const label = document.createElement("label");
    label.textContent = "Give this assignment to an agent";
    const field = document.createElement("textarea");
    field.readOnly = true;
    field.rows = 3;
    field.value = text;
    label.append(field);
    const button = document.createElement("button");
    button.type = "button";
    button.textContent = "Copy agent instruction";
    button.addEventListener("click", async () => {
      try {
        await navigator.clipboard.writeText(text);
        button.textContent = "Copied";
      } catch {
        field.focus();
        field.select();
        button.textContent = "Press Ctrl+C or Command+C to copy";
      }
    });
    this.append(label, button);
  }
});
