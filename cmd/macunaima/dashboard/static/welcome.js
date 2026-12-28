function closePreview(editor) {
  editor.querySelector(".markdown-preview").hidden = true;
  editor.querySelector("[data-preview]").setAttribute("aria-expanded", "false");
}

document.addEventListener("input", event => {
  if (event.target.matches(".welcome-tools + textarea")) closePreview(event.target.parentElement);
});

document.addEventListener("click", event => {
  const button = event.target.closest("[data-insert]");
  if (!button) return;
  const field = button.closest(".welcome-editor").querySelector("textarea");
  const {selectionStart: start, selectionEnd: end} = field;
  const text = button.dataset.insert;
  if (field.readOnly || field.value.length - end + start + text.length > field.maxLength) return;
  field.setRangeText(text, start, end, "end");
  field.focus();
  field.dispatchEvent(new Event("input", {bubbles: true}));
});

document.addEventListener("click", event => {
  const button = event.target.closest("[data-default-rules]");
  if (!button) return;
  const field = document.getElementById("group-rules");
  const text = document.getElementById("default-rules").content.textContent;
  if (field.value.trim() && field.value !== text && !confirm("Substituir o texto atual pela regra padrão?")) return;
  field.value = text;
  field.focus();
  field.dispatchEvent(new Event("input", {bubbles: true}));
});

document.addEventListener("click", async event => {
  const button = event.target.closest(".welcome-tools button");
  if (!button || button.hasAttribute("data-emoji")) return;
  const editor = button.parentElement.parentElement;
  const field = button.parentElement.nextElementSibling;
  if (field.readOnly) return;
  const mark = button.dataset.mark;
  if (mark) {
    const start = field.selectionStart;
    const end = field.selectionEnd;
    const label = field.value.slice(start, end) || "texto";
    const link = mark === "[";
    const suffix = link ? "](https://exemplo.com)" : mark;
    const replacement = mark + label + suffix;
    if (field.value.length - end + start + replacement.length > field.maxLength) return;
    field.setRangeText(replacement, start, end);
    field.focus();
    const from = start + mark.length;
    const to = from + label.length;
    if (link) field.setSelectionRange(to + 2, start + replacement.length - 1);
    else field.setSelectionRange(from, to);
    field.dispatchEvent(new Event("input", {bubbles: true}));
    return;
  }

  const preview = editor.querySelector(".markdown-preview");
  if (!preview.hidden) return closePreview(editor);
  preview.hidden = false;
  button.setAttribute("aria-expanded", "true");
  preview.textContent = "Carregando…";
  const body = new URLSearchParams({csrf: field.form.elements.csrf.value, welcome_text: field.value});
  if (field.name === "welcome_text") body.set("placeholders", "on");
  button.disabled = true;
  try {
    const response = await fetch(button.dataset.preview, {method: "POST", body});
    if (!response.ok) throw new Error();
    preview.innerHTML = await response.text();
  } catch {
    preview.textContent = "Não foi possível carregar a prévia.";
  } finally {
    button.disabled = false;
  }
});

document.addEventListener("change", event => {
  if (event.target.id !== "welcome-unit") return;
  const quantity = event.target.form.elements.welcome_amount;
  const unit = event.target.value;
  quantity.required = Boolean(unit);
  quantity.max = {minutes: 2879, hours: 47, days: 1}[unit] || 2879;
  if (!unit) quantity.value = "5";
  if (unit === "days") quantity.value = "1";
});
