const messageForm = document.getElementById("group-message");
messageForm?.addEventListener("submit", async event => {
  event.preventDefault();
  const button = messageForm.querySelector('button[type="submit"]');
  if (button.disabled) return;
  const field = messageForm.elements.message;
  const status = messageForm.querySelector('[role="status"]');
  const show = (kind, text) => {
    status.className = "notice " + kind;
    status.textContent = text;
  };
  if (!field.value.trim()) {
    show("error", "Escreva uma mensagem antes de enviar.");
    field.focus();
    return;
  }
  button.disabled = true;
  field.readOnly = true;
  show("info", "Enviando…");
  try {
    const response = await fetch(messageForm.action, {
      method: "POST",
      headers: {Accept: "application/json"},
      body: new URLSearchParams(new FormData(messageForm))
    });
    if (response.status === 204) {
      field.value = "";
      field.dispatchEvent(new Event("input", {bubbles: true}));
      show("success", "Mensagem enviada.");
    } else if ([403, 404, 409].includes(response.status)) {
      show("error", "Copie o texto e reabra o grupo para confirmar o destino.");
    } else {
      show("error", "Não foi possível confirmar o envio. Confira o grupo antes de tentar novamente.");
    }
  } catch {
    show("error", "Conexão interrompida. Confira o grupo antes de tentar novamente.");
  } finally {
    button.disabled = false;
    field.readOnly = false;
  }
});
