(() => {
  const article = document.querySelector(".prose");
  if (!article) return;

  const walker = document.createTreeWalker(article, NodeFilter.SHOW_COMMENT);
  const markers = [];
  while (walker.nextNode()) {
    if (/^client:(terraform|opentofu|end)$/.test(walker.currentNode.data.trim())) markers.push(walker.currentNode);
  }

  const groups = [];
  for (let i = 0; i + 2 < markers.length; i += 3) {
    const [terraform, opentofu, end] = markers.slice(i, i + 3);
    if (terraform.data.trim() !== "client:terraform" || opentofu.data.trim() !== "client:opentofu" ||
        end.data.trim() !== "client:end" || terraform.parentNode !== opentofu.parentNode ||
        terraform.parentNode !== end.parentNode) continue;

    const panels = [terraform, opentofu].map((start, index) => {
      const stop = index === 0 ? opentofu : end;
      const panel = document.createElement("section");
      panel.id = `client-panel-${groups.length}-${index}`;
      panel.setAttribute("role", "tabpanel");
      start.parentNode.insertBefore(panel, start);
      while (start.nextSibling && start.nextSibling !== stop) panel.append(start.nextSibling);
      return panel;
    });
    groups.push(panels);
  }
  if (!groups.length) return;

  const toolbar = document.createElement("div");
  toolbar.className = "client-switch";
  toolbar.setAttribute("role", "tablist");
  toolbar.setAttribute("aria-label", "Documentation client");
  const tabs = ["Terraform", "OpenTofu"].map((label, index) => {
    const button = document.createElement("button");
    button.type = "button";
    button.id = `client-tab-${index}`;
    button.setAttribute("role", "tab");
    button.setAttribute("aria-controls", groups.map((panels) => panels[index].id).join(" "));
    button.textContent = label;
    toolbar.append(button);
    return button;
  });
  groups.forEach((panels) => panels.forEach((panel, index) => panel.setAttribute("aria-labelledby", tabs[index].id)));

  function select(index, focus = false) {
    tabs.forEach((tab, i) => {
      tab.setAttribute("aria-selected", String(i === index));
      tab.tabIndex = i === index ? 0 : -1;
    });
    groups.forEach((panels) => panels.forEach((panel, i) => { panel.hidden = i !== index; }));
    if (focus) tabs[index].focus();
  }
  tabs.forEach((tab, index) => {
    tab.addEventListener("click", () => select(index));
    tab.addEventListener("keydown", (event) => {
      if (["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) {
        event.preventDefault();
        select(event.key === "Home" ? 0 : event.key === "End" ? 1 : 1 - index, true);
      }
    });
  });
  article.querySelector("h1")?.after(toolbar);
  select(0);
})();
