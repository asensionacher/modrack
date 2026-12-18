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

    const wrapper = document.createElement("div");
    wrapper.className = "client-example";
    terraform.before(wrapper);
    const tablist = document.createElement("div");
    tablist.className = "client-tabs";
    tablist.setAttribute("role", "tablist");
    tablist.setAttribute("aria-label", "Client for this example");
    wrapper.append(tablist);
    const tabs = [];
    const panels = [terraform, opentofu].map((start, index) => {
      const stop = index === 0 ? opentofu : end;
      const panel = document.createElement("section");
      panel.className = "client-panel";
      panel.id = `client-panel-${groups.length}-${index}`;
      panel.setAttribute("role", "tabpanel");
      panel.setAttribute("aria-labelledby", `client-tab-${groups.length}-${index}`);
      panel.tabIndex = 0;
      while (start.nextSibling && start.nextSibling !== stop) panel.append(start.nextSibling);
      if (panel.firstElementChild?.matches("h3")) panel.firstElementChild.hidden = true;
      const tab = document.createElement("button");
      tab.type = "button";
      tab.id = `client-tab-${groups.length}-${index}`;
      tab.setAttribute("role", "tab");
      tab.setAttribute("aria-controls", panel.id);
      tab.textContent = index === 0 ? "Terraform" : "OpenTofu";
      tabs.push(tab);
      tablist.append(tab);
      wrapper.append(panel);
      return panel;
    });
    groups.push({ tabs, panels });
    terraform.remove();
    opentofu.remove();
    end.remove();
  }
  if (!groups.length) return;

  function select(index, focusTab) {
    groups.forEach(({ tabs, panels }) => {
      tabs.forEach((tab, i) => {
        tab.setAttribute("aria-selected", String(i === index));
        tab.tabIndex = i === index ? 0 : -1;
      });
      panels.forEach((panel, i) => { panel.hidden = i !== index; });
    });
    try { sessionStorage.setItem("modrack-client", String(index)); } catch {}
    if (focusTab) focusTab.focus();
  }
  groups.forEach(({ tabs }) => tabs.forEach((tab, index) => {
    tab.addEventListener("click", () => select(index));
    tab.addEventListener("keydown", (event) => {
      if (["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) {
        event.preventDefault();
        const next = event.key === "Home" ? 0 : event.key === "End" ? 1 : 1 - index;
        select(next, tabs[next]);
      }
    });
  }));
  let initial = 0;
  try { initial = sessionStorage.getItem("modrack-client") === "1" ? 1 : 0; } catch {}
  select(initial);
})();
