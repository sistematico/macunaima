document.addEventListener("change", (event) => {
  if (event.target.matches('#captcha-mode') && event.target.value === "custom") {
    event.target.closest(".captcha-fields").querySelector(".captcha-editor").open = true;
  }
});

document.addEventListener("click", (event) => {
  const button = event.target.closest("[data-add-question], [data-remove-question]");
  if (!button) return;

  const editor = button.closest(".captcha-editor");
  const list = editor.querySelector(".captcha-questions");
  const addButton = editor.querySelector("[data-add-question]");
  const limit = Number(editor.dataset.maxQuestions);
  if (button === addButton && list.childElementCount < limit) {
    const template = editor.querySelector(".captcha-question-template");
    list.append(template.content.cloneNode(true));
    list.lastElementChild.querySelector("input").focus();
  } else if (button.hasAttribute("data-remove-question")) {
    button.closest(".captcha-question").remove();
    addButton.disabled = false;
    addButton.focus();
  }
  addButton.disabled = list.childElementCount >= limit;
});
