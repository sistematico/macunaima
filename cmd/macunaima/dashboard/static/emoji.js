(() => {
  const groups = [
    ["🕘", "Recentes", ""],
    ["😀", "Rostos", {
      "alegria sorriso feliz risada": "😀 😃 😄 😁 😆 😅 😂 🤣 🥲 ☺️ 😊 😇 🙂 🙃 😉 😌 😋 😛 😜 🤪 😝 🤭 🥳 😎 🤓 🥸",
      "amor carinho beijo": "🥰 😍 🤩 😘 😗 😚 😙 🥹 🤗 🫶",
      "pensando dúvida silêncio": "🤔 🫡 🤫 🤥 🤨 🧐 😐 😑 😶 🙄 😏 😒 😬 🫠",
      "triste choro medo raiva": "😔 😞 😟 😕 🙁 ☹️ 😣 😖 😫 😩 🥺 😢 😭 😤 😠 😡 🤬 😱 😨 😰 😥 😓",
      "surpresa sono saúde": "😳 🥵 🥶 😶‍🌫️ 😮 😲 😴 🥱 🤯 😵 🤢 🤮 🤧 😷 🤒 🤕",
      "personagens gato": "😈 👿 🤡 💩 👻 💀 👽 🤖 🎃 😺 😸 😹 😻 😼 😽 🙀 😿 😾 🙈 🙉 🙊"
    }],
    ["👍", "Gestos", {
      "mão oi olá tchau boas vindas": "👋 🤚 🖐️ ✋ 🖖 🫱 🫲 🫴 🫳 👐 🙌",
      "ok legal positivo negativo joinha força aplausos obrigado": "👍 👎 👌 🤌 🤏 ✌️ 🤞 🤟 🤘 🤙 ✊ 👊 🤛 🤜 👏 🤝 🙏 💪",
      "apontar atenção olhos": "👈 👉 👆 👇 ☝️ 🫵 ✍️ 👀 👁️ 👂 🧠 🗣️ 👤 👥 🫂",
      "pessoas família": "👶 🧒 👦 👧 🧑 👨 👩 👴 👵 👪 👫 👬 👭 🤷 🤦 🙋 🙅 🙆 💁 🧑‍💻 👩‍💻 👨‍💻 💃 🕺"
    }],
    ["❤️", "Símbolos", {
      "amor coração vermelho": "❤️ 🧡 💛 💚 💙 💜 🖤 🤍 🤎 💔 ❤️‍🔥 ❤️‍🩹 ❣️ 💕 💞 💓 💗 💖 💘 💝 💟 💌 💋",
      "aviso atenção alerta proibido regras perigo": "⚠️ 🚨 ⛔ 🚫 🔞 ❌ ❎ 🛑 ❗ ❓ ⁉️ ‼️ 🆘 🔕 🔇 📵 🚷 🚭",
      "confirmar certo check sucesso correto": "✅ ✔️ ☑️ 💯 🆗 🆕 🆓 🆒 ℹ️ ♻️ ⚕️ ⚜️ ♾️ ☮️",
      "seta direção": "⬆️ ↗️ ➡️ ↘️ ⬇️ ↙️ ⬅️ ↖️ ↔️ ↕️ 🔄 🔙 🔝 ▶️ ⏸️ ⏹️ ⏩ ⏪",
      "cores número": "🔴 🟠 🟡 🟢 🔵 🟣 ⚫ ⚪ 🟤 🔷 🔶 🔹 🔸 🔺 🔻 0️⃣ 1️⃣ 2️⃣ 3️⃣ 4️⃣ 5️⃣ 6️⃣ 7️⃣ 8️⃣ 9️⃣ 🔟"
    }],
    ["🌿", "Natureza", {
      "animais cachorro gato": "🐶 🐱 🐭 🐹 🐰 🦊 🐻 🐼 🐨 🐯 🦁 🐮 🐷 🐸 🐵 🐔 🐧 🐦 🦉 🦜 🦋 🐝 🐞 🐢 🐍 🦖 🐙 🐠 🐬 🐳 🐘 🐎 🐾",
      "plantas flores árvore": "🌱 🌿 🍃 🍀 ☘️ 🌵 🌳 🌴 🍁 🍂 🌺 🌻 🌹 🌷 🌸 🌼 💐 🍄",
      "sol lua estrela brilho fogo raio tempo": "☀️ 🌤️ 🌧️ 🌩️ ⚡ ❄️ ☃️ 🌈 🔥 💥 ☄️ 🌊 💧 🌎 🌍 🌏 🌙 🌕 ⭐ 🌟 ✨ 💫"
    }],
    ["🍕", "Comida", {
      "frutas verduras": "🍏 🍎 🍐 🍊 🍋 🍌 🍉 🍇 🍓 🥭 🍍 🥥 🥝 🍅 🥑 🌽 🥕 🌶️",
      "lanche doce bolo café bebida cerveja": "🍞 🧀 🍳 🥓 🍔 🍟 🍕 🌭 🥪 🌮 🍜 🍣 🍿 🍩 🍪 🎂 🍰 🍫 🍬 🍦 ☕ 🧉 🍵 🥤 🍺 🍻 🥂 🍷 🍹 🍽️"
    }],
    ["🎉", "Atividades", {
      "festa aniversário presente": "🎉 🎊 🎈 🎁 🪅 🎀 🪩 🎄 🎇 🎆 🧨",
      "esporte futebol jogos prêmio": "⚽ 🏀 🏈 ⚾ 🎾 🏐 🎱 🏓 🏆 🥇 🥈 🥉 🏅 🎯 🎲 🧩 🎮 🕹️ ♟️",
      "música filme arte": "🎧 🎤 🎵 🎶 🎸 🎹 🥁 🎷 🎨 🎭 🎬 🎥 🎟️"
    }],
    ["💡", "Objetos", {
      "aviso anúncio som sino mensagem": "📢 📣 🔔 🔊 📯 📩 ✉️ 📬 💬 💭 🗯️ 📞 📱 💻 🖥️ ⌨️ 📷 📸",
      "livro regras notas link calendário horário": "📖 📚 📜 📋 📝 ✏️ 🖊️ 📌 📍 📎 🔗 📁 📅 🗓️ ⏰ ⌚ ⏳ 🔎 🔍",
      "ideia segurança dinheiro ferramentas": "💡 🔒 🔓 🔑 🛡️ ⚔️ ⚖️ ⚙️ 🔧 🛠️ 🧰 💰 💵 💳 💎 👑 👓"
    }],
    ["🚀", "Viagens", {
      "transporte foguete": "🚗 🚕 🚌 🚓 🚑 🚒 🏍️ 🚲 🚂 🚆 ✈️ 🚀 🛸 🚁 ⛵ 🚢",
      "lugar casa cidade praia": "🏠 🏡 🏢 🏫 🏥 ⛪ 🏟️ 🏖️ 🏝️ ⛰️ 🌅 🌃 🏕️ 🗺️",
      "bandeira brasil portugal": "🇧🇷 🇵🇹 🇦🇷 🇵🇾 🇧🇴 🇺🇾 🇨🇱 🇨🇴 🇵🇪 🇲🇽 🇺🇸 🇨🇦 🇪🇸 🇫🇷 🇮🇹 🇬🇧 🇩🇪 🇯🇵 🏳️‍🌈 🏁 🚩"
    }]
  ];
  const normalize = text => text.toLowerCase().normalize("NFD").replace(/\p{M}/gu, "");
  const catalog = groups.slice(1).flatMap(([, name, rows], index) =>
    Object.entries(rows).flatMap(([tags, icons]) => icons.split(" ").map(icon =>
      ({icon, category: index + 1, keywords: normalize(name + " " + tags + " " + icon)}))));
  const key = "macunaima.recentEmoji";
  let recent = [];
  try {
    recent = JSON.parse(localStorage.getItem(key) || "[]").filter(icon => catalog.some(item => item.icon === icon)).slice(0, 24);
  } catch {}

  const picker = document.createElement("div");
  picker.popover = "auto";
  picker.className = "emoji-picker";
  picker.setAttribute("role", "dialog");
  picker.setAttribute("aria-label", "Emojis");
  picker.innerHTML = '<input type="search" placeholder="Buscar emoji" aria-label="Buscar emoji"><strong aria-live="polite"></strong><div class="emoji-grid"></div><div class="emoji-tabs"></div>';
  document.body.append(picker);
  const [search, heading, grid, tabs] = picker.children;
  let trigger, field;
  function draw(index) {
    const query = normalize(search.value.trim());
    const icons = query ? catalog.filter(item => item.keywords.includes(query)).map(item => item.icon)
      : index ? catalog.filter(item => item.category === index).map(item => item.icon) : recent;
    heading.textContent = query ? (icons.length ? "Resultados" : "Nenhum emoji encontrado") : groups[index][1];
    if (!query && !icons.length) heading.textContent = "Você ainda não usou emojis";
    Array.from(tabs.children).forEach((tab, i) => tab.setAttribute("aria-pressed", String(!query && i === index)));
    grid.replaceChildren(...icons.map(icon => {
      const button = document.createElement("button");
      button.type = "button";
      button.textContent = icon;
      return button;
    }));
    grid.scrollTop = 0;
  }
  groups.forEach(([icon, name], index) => {
    const tab = document.createElement("button");
    tab.type = "button";
    tab.title = name;
    tab.setAttribute("aria-label", name);
    tab.textContent = icon;
    tab.onclick = () => { search.value = ""; draw(index); };
    tabs.append(tab);
  });
  search.oninput = () => draw(1);
  grid.onclick = event => {
    const icon = event.target.closest("button")?.textContent;
    if (!icon || !field.isConnected || field.readOnly) return;
    const {selectionStart: start, selectionEnd: end, maxLength} = field;
    if (maxLength >= 0 && field.value.length - end + start + icon.length > maxLength) {
      heading.textContent = "Limite de caracteres atingido";
      return;
    }
    field.setRangeText(icon, start, end, "end");
    field.dispatchEvent(new Event("input", {bubbles: true}));
    recent = [icon, ...recent.filter(value => value !== icon)].slice(0, 24);
    try { localStorage.setItem(key, JSON.stringify(recent)); } catch {}
    picker.hidePopover();
    field.focus();
  };
  picker.addEventListener("toggle", () => trigger?.setAttribute("aria-expanded", String(picker.matches(":popover-open"))));
  document.addEventListener("click", event => {
    const button = event.target.closest("[data-emoji]");
    if (!button) return;
    trigger?.setAttribute("aria-expanded", "false");
    trigger = button;
    field = trigger.parentElement.nextElementSibling;
    if (field.readOnly) return;
    search.value = "";
    draw(recent.length ? 0 : 1);
    picker.showPopover({source: trigger});
    const rect = trigger.getBoundingClientRect();
    const top = rect.bottom + 6 + picker.offsetHeight <= innerHeight ? rect.bottom + 6 : rect.top - picker.offsetHeight - 6;
    picker.style.top = Math.max(8, top) + "px";
    picker.style.left = Math.max(8, Math.min(rect.left - 24, innerWidth - picker.offsetWidth - 8)) + "px";
    if (matchMedia("(pointer: fine)").matches) search.focus({preventScroll: true});
  });
})();
