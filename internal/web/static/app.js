(() => {
  const csrfToken = document.querySelector('meta[name="mywa-token"]')?.content || "";

  const state = {
    lists: [],
    activeListId: null,
    members: [],
    templates: [],
    settings: null,
    composeState: null,
    composeHydrated: false,
    directory: [],
    pickerSelected: new Map(), // jid -> DirectoryEntry
    failedAvatars: new Set(),
    attachedMedia: null, // { filename, mime_type, source }
    aiToday: null,
    previewItems: [],
    wa: { status: "disconnected" },
    queue: { state: "idle", items: [] },
    updateInfo: null,
    listDialogMode: { type: "create", id: null },
    listsSort: localStorage.getItem("mywa-lists-sort") || "name-asc",
    membersSort: localStorage.getItem("mywa-members-sort") || "name-asc",
  };

  // --- Fetch helper with CSRF token ---
  async function api(url, opts = {}) {
    const method = (opts.method || "GET").toUpperCase();
    const headers = new Headers(opts.headers || {});
    if (method !== "GET" && method !== "HEAD") {
      headers.set("X-MyWA-Token", csrfToken);
    }
    if (opts.json !== undefined) {
      headers.set("Content-Type", "application/json");
      opts.body = JSON.stringify(opts.json);
    }
    const res = await fetch(url, { ...opts, method, headers });
    const text = await res.text();
    let data = {};
    try { data = text ? JSON.parse(text) : {}; } catch (_) { data = { error: text }; }
    if (!res.ok) {
      throw new Error(data.error || `HTTP ${res.status}`);
    }
    return data;
  }

  let toastTimer = null;
  function showToast(msg) {
    const el = document.getElementById("toast");
    el.textContent = msg;
    el.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { el.hidden = true; }, 4000);
  }

  function escapeHTML(str) {
    return String(str ?? "")
      .replaceAll("&", "&amp;")
      .replaceAll("<", "&lt;")
      .replaceAll(">", "&gt;")
      .replaceAll('"', "&quot;");
  }

  function iconSVG(id) {
    return `<svg class="ic" aria-hidden="true"><use href="#${escapeHTML(id)}"/></svg>`;
  }

  function setButtonHint(btn, label) {
    if (!btn) return;
    btn.setAttribute("aria-label", label);
    if (btn.hasAttribute("interestfor")) {
      const tipId = btn.getAttribute("interestfor");
      const tip = tipId ? document.getElementById(tipId) : null;
      if (tip) tip.textContent = label;
    } else {
      btn.setAttribute("title", label);
    }
  }

  function avatarInitials(name, isGroup) {
    const clean = String(name || "").trim();
    if (!clean) return isGroup ? "G" : "?";
    const words = clean.split(/\s+/).filter(Boolean);
    if (words.length >= 2) {
      return (words[0][0] + words[1][0]).toUpperCase();
    }
    return clean.slice(0, 2).toUpperCase();
  }

  function avatarHue(seed) {
    let h = 0;
    const s = String(seed || "");
    for (let i = 0; i < s.length; i++) {
      h = (h * 31 + s.charCodeAt(i)) % 360;
    }
    return h;
  }

  document.addEventListener("load", (e) => {
    if (e.target instanceof HTMLImageElement && e.target.closest(".avatar")) {
      e.target.classList.add("loaded");
    }
  }, true);

  document.addEventListener("error", (e) => {
    if (e.target instanceof HTMLImageElement && e.target.closest(".avatar")) {
      const jid = e.target.dataset.avatarJid;
      if (jid) state.failedAvatars.add(jid);
      e.target.remove();
    }
  }, true);

  function renderAvatar(jid, displayName, isGroup = false, compact = false) {
    const initials = escapeHTML(avatarInitials(displayName, isGroup));
    const hue = avatarHue(jid || displayName);
    const cls = compact ? "avatar avatar-sm" : "avatar";
    const skipImg = !jid || state.failedAvatars.has(jid);
    const imgTag = skipImg
      ? ""
      : `<img src="/api/wa/avatar?jid=${encodeURIComponent(jid)}" data-avatar-jid="${escapeHTML(jid)}" alt="" loading="lazy" decoding="async">`;
    return `<span class="${cls}" style="--avatar-hue:${hue}" aria-hidden="true"><span>${initials}</span>${imgTag}</span>`;
  }

  // --- Light-dismiss fallback for browsers lacking <dialog closedby> ---
  if (!("closedBy" in HTMLDialogElement.prototype)) {
    const outside = (e, dialog) => {
      const r = dialog.getBoundingClientRect();
      return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom;
    };
    for (const dialog of document.querySelectorAll('dialog[closedby="any"]')) {
      let pressedOutside = false;
      dialog.addEventListener("pointerdown", (e) => { pressedOutside = dialog.open && outside(e, dialog); });
      dialog.addEventListener("pointercancel", () => { pressedOutside = false; });
      dialog.addEventListener("pointerup", (e) => {
        const shouldClose = pressedOutside && dialog.open && outside(e, dialog);
        pressedOutside = false;
        if (shouldClose) dialog.close();
      });
    }
  }

  // --- Confirmation Modal ---
  function confirmAction(title, message) {
    return new Promise((resolve) => {
      const dlg = document.getElementById("confirm-dialog");
      document.getElementById("confirm-dialog-title").textContent = title;
      document.getElementById("confirm-dialog-msg").textContent = message;
      dlg.returnValue = "";
      const onClose = () => {
        const confirmed = dlg.returnValue === "confirm";
        dlg.returnValue = "";
        dlg.removeEventListener("close", onClose);
        resolve(confirmed);
      };
      dlg.addEventListener("close", onClose);
      dlg.showModal();
    });
  }

  // --- Tabs (accessible selection + keyboard navigation) ---
  const tabs = [...document.querySelectorAll('[role="tab"]')];
  const panels = [...document.querySelectorAll('[role="tabpanel"]')];

  function activateTab(tabId) {
    for (const tab of tabs) {
      const selected = tab.id === tabId;
      tab.setAttribute("aria-selected", String(selected));
      tab.tabIndex = selected ? 0 : -1;
    }
    for (const panel of panels) {
      const active = panel.getAttribute("aria-labelledby") === tabId;
      panel.hidden = !active;
      if (active) {
        panel.tabIndex = 0;
      } else {
        panel.removeAttribute("tabindex");
      }
    }
    if (tabId === "tab-history") loadHistory();
    syncTracePolling();
  }

  for (const tab of tabs) {
    tab.addEventListener("click", () => activateTab(tab.id));
    tab.addEventListener("keydown", (e) => {
      const idx = tabs.indexOf(tab);
      let nextIdx = -1;
      if (e.key === "ArrowRight") nextIdx = (idx + 1) % tabs.length;
      else if (e.key === "ArrowLeft") nextIdx = (idx - 1 + tabs.length) % tabs.length;
      else if (e.key === "Home") nextIdx = 0;
      else if (e.key === "End") nextIdx = tabs.length - 1;
      if (nextIdx >= 0) {
        e.preventDefault();
        tabs[nextIdx].focus();
        activateTab(tabs[nextIdx].id);
      }
    });
  }

  document.querySelectorAll("[data-goto-tab]").forEach((btn) => {
    btn.addEventListener("click", () => activateTab(btn.dataset.gotoTab));
  });
  document.getElementById("wa-pill").addEventListener("click", () => activateTab("tab-settings"));

  // --- Three-state Color Scheme Control in Settings ---
  const colorMeta = document.querySelector('meta[name="color-scheme"]');
  const sysQuery = window.matchMedia("(prefers-color-scheme: dark)");

  function applyColorScheme(choice) {
    const normalized = choice === "light" || choice === "dark" ? choice : "system";
    if (normalized === "system") {
      document.documentElement.removeAttribute("data-theme");
      if (colorMeta) colorMeta.content = "light dark";
    } else {
      document.documentElement.setAttribute("data-theme", normalized);
      if (colorMeta) colorMeta.content = normalized;
    }
  }

  function updateThemeUI() {
    const sysLabel = sysQuery.matches ? "dark" : "light";
    setButtonHint(document.getElementById("btn-theme-system"), `System theme (currently ${sysLabel})`);
    let stored = "system";
    try { stored = localStorage.getItem("color-scheme") || "system"; } catch (_) {}
    applyColorScheme(stored);
    document.querySelectorAll("[data-theme-choice]").forEach((btn) => {
      btn.setAttribute("aria-pressed", String(btn.dataset.themeChoice === stored));
    });
  }

  document.querySelectorAll("[data-theme-choice]").forEach((btn) => {
    btn.addEventListener("click", () => {
      const choice = btn.dataset.themeChoice;
      try {
        if (choice === "system") localStorage.removeItem("color-scheme");
        else localStorage.setItem("color-scheme", choice);
      } catch (_) {}
      applyColorScheme(choice);
      updateThemeUI();
    });
  });

  window.addEventListener("storage", (e) => {
    if (e.key === "color-scheme") {
      applyColorScheme(e.newValue || "system");
      updateThemeUI();
    }
  });
  if (sysQuery.addEventListener) sysQuery.addEventListener("change", updateThemeUI);
  else if (sysQuery.addListener) sysQuery.addListener(updateThemeUI);
  updateThemeUI();

  // --- WhatsApp Connection State ---
  function renderWAState(wa) {
    state.wa = wa || { status: "disconnected" };
    const pill = document.getElementById("wa-pill");
    const pillAvatar = document.getElementById("wa-pill-avatar");
    const pillText = document.getElementById("wa-pill-text");
    const badge = document.getElementById("settings-wa-badge");
    const msg = document.getElementById("settings-wa-msg");
    const qrBox = document.getElementById("qr-box");
    const qrImg = document.getElementById("qr-img");
    const pairedBox = document.getElementById("paired-box");
    const banner = document.getElementById("unpaired-banner");

    pill.className = `status-pill status-${state.wa.status || "disconnected"}`;
    badge.textContent = state.wa.status || "disconnected";
    msg.textContent = state.wa.message || "";

    if (state.wa.status === "connected") {
      const name = (state.wa.push_name || "").trim();
      const jid = state.wa.account_jid || "";
      const avatarKey = `${jid}|${name}`;
      pillText.textContent = name || "Connected";
      pill.setAttribute("title", name ? `Connected as ${name} — click to open pairing` : "Connected to WhatsApp — click to open pairing");
      pill.setAttribute("aria-label", name ? `${name} — Connected to WhatsApp` : "Connected to WhatsApp");
      if (pillAvatar.dataset.avatarKey !== avatarKey) {
        if (jid) state.failedAvatars.delete(jid);
        pillAvatar.innerHTML = renderAvatar(jid, name || "WA", false, true);
        pillAvatar.dataset.avatarKey = avatarKey;
      }
      pillAvatar.hidden = false;
      qrBox.hidden = true;
      pairedBox.hidden = false;
      banner.hidden = true;
      document.getElementById("paired-jid").textContent = state.wa.account_jid || "";
      document.getElementById("paired-push").textContent = state.wa.push_name || "WhatsApp Account";
      document.getElementById("btn-wa-connect").hidden = true;
      document.getElementById("btn-wa-disconnect").hidden = false;
      document.getElementById("btn-wa-logout").hidden = false;
    } else {
      pillAvatar.hidden = true;
      pillAvatar.innerHTML = "";
      pillAvatar.dataset.avatarKey = "";
      pill.removeAttribute("aria-label");
      pill.setAttribute("title", "WhatsApp connection status — click to open pairing");
      if (state.wa.status === "qr" && state.wa.qr_base64) {
        pillText.textContent = "Scan QR to Pair";
        qrImg.src = state.wa.qr_base64;
        qrBox.hidden = false;
        pairedBox.hidden = true;
        banner.hidden = false;
        document.getElementById("btn-wa-connect").hidden = true;
        document.getElementById("btn-wa-disconnect").hidden = false;
        document.getElementById("btn-wa-logout").hidden = false;
      } else if (state.wa.status === "connecting") {
        pillText.textContent = "Connecting...";
        qrBox.hidden = true;
        pairedBox.hidden = true;
        banner.hidden = false;
        document.getElementById("btn-wa-connect").hidden = true;
        document.getElementById("btn-wa-disconnect").hidden = false;
        document.getElementById("btn-wa-logout").hidden = true;
      } else {
        pillText.textContent = "Disconnected";
        qrBox.hidden = true;
        pairedBox.hidden = true;
        banner.hidden = false;
        document.getElementById("btn-wa-connect").hidden = false;
        document.getElementById("btn-wa-disconnect").hidden = true;
        document.getElementById("btn-wa-logout").hidden = false;
      }
    }
  }

  document.getElementById("btn-wa-connect").addEventListener("click", async () => {
    try {
      const st = await api("/api/wa/connect", { method: "POST" });
      renderWAState(st);
    } catch (err) {
      showToast(err.message);
    }
  });

  document.getElementById("btn-wa-disconnect").addEventListener("click", async () => {
    try {
      await api("/api/wa/disconnect", { method: "POST" });
    } catch (err) {
      showToast(err.message);
    }
  });

  document.getElementById("btn-wa-logout").addEventListener("click", async () => {
    const ok = await confirmAction("Unlink WhatsApp Device?", "This logs out the linked device session. Your lists, templates, and history will be kept.");
    if (!ok) return;
    try {
      const st = await api("/api/wa/logout", { method: "POST" });
      renderWAState(st);
      showToast("WhatsApp device unlinked");
    } catch (err) {
      showToast(err.message);
    }
  });

  // --- Lists & Members ---
  async function loadLists() {
    const data = await api("/api/lists");
    state.lists = data.lists || [];
    renderComposeLists();
    renderListsSidebar();
    if (!state.activeListId && state.lists.length > 0) {
      await selectList(state.lists[0].id);
    } else if (state.activeListId) {
      const exists = state.lists.some((l) => l.id === state.activeListId);
      if (exists) await selectList(state.activeListId);
      else if (state.lists.length > 0) await selectList(state.lists[0].id);
      else {
        state.activeListId = null;
        renderActiveListHeader(null);
      }
    }
  }

  function updateCollapsibleSummaries() {
    const listsBadge = document.getElementById("summary-lists-meta");
    if (listsBadge) {
      const checked = [...document.querySelectorAll("#compose-lists input:checked")].map((i) => Number(i.value));
      if (checked.length === 0) {
        listsBadge.textContent = "None selected";
      } else {
        const contactsTotal = state.lists
          .filter((l) => checked.includes(l.id))
          .reduce((acc, l) => acc + (l.member_count || 0), 0);
        listsBadge.textContent = `${checked.length} list${checked.length === 1 ? "" : "s"} · ${contactsTotal}`;
      }
    }
    const imgBadge = document.getElementById("summary-image-meta");
    if (imgBadge) {
      imgBadge.textContent = state.attachedMedia ? "Attached" : "Optional";
    }
  }

  function compareLabels(a, b) {
    return String(a || "").localeCompare(String(b || ""), undefined, { sensitivity: "base", numeric: true });
  }

  function getSortedLists() {
    const arr = [...state.lists];
    switch (state.listsSort) {
      case "name-desc":
        return arr.sort((a, b) => compareLabels(b.name, a.name));
      case "count-desc":
        return arr.sort((a, b) => (b.member_count || 0) - (a.member_count || 0) || compareLabels(a.name, b.name));
      case "count-asc":
        return arr.sort((a, b) => (a.member_count || 0) - (b.member_count || 0) || compareLabels(a.name, b.name));
      case "newest":
        return arr.sort((a, b) => (b.id || 0) - (a.id || 0));
      default:
        return arr.sort((a, b) => compareLabels(a.name, b.name));
    }
  }

  function getSortedMembers() {
    const arr = [...state.members];
    switch (state.membersSort) {
      case "name-desc":
        return arr.sort((a, b) => compareLabels(b.display_name, a.display_name));
      case "salutation-asc":
        return arr.sort((a, b) => compareLabels(a.salutation || a.display_name, b.salutation || b.display_name));
      case "active-first":
        return arr.sort((a, b) => Number(!!b.active) - Number(!!a.active) || compareLabels(a.display_name, b.display_name));
      case "inactive-first":
        return arr.sort((a, b) => Number(!!a.active) - Number(!!b.active) || compareLabels(a.display_name, b.display_name));
      case "people-first":
        return arr.sort((a, b) => Number(!!a.is_group) - Number(!!b.is_group) || compareLabels(a.display_name, b.display_name));
      case "groups-first":
        return arr.sort((a, b) => Number(!!b.is_group) - Number(!!a.is_group) || compareLabels(a.display_name, b.display_name));
      default:
        return arr.sort((a, b) => compareLabels(a.display_name, b.display_name));
    }
  }

  const listsSortEl = document.getElementById("lists-sort");
  if (listsSortEl) {
    listsSortEl.value = state.listsSort;
    listsSortEl.addEventListener("change", () => {
      state.listsSort = listsSortEl.value;
      try { localStorage.setItem("mywa-lists-sort", state.listsSort); } catch (_) {}
      renderListsSidebar();
      renderComposeLists();
    });
  }

  const membersSortEl = document.getElementById("members-sort");
  if (membersSortEl) {
    membersSortEl.value = state.membersSort;
    membersSortEl.addEventListener("change", () => {
      state.membersSort = membersSortEl.value;
      try { localStorage.setItem("mywa-members-sort", state.membersSort); } catch (_) {}
      renderMembers();
    });
  }

  function renderComposeLists() {
    const box = document.getElementById("compose-lists");
    const existingInputs = [...box.querySelectorAll('input[type="checkbox"]')];
    let checkedIds;
    let useDefaultFirst = false;
    if (existingInputs.length > 0) {
      checkedIds = new Set(existingInputs.filter((i) => i.checked).map((i) => Number(i.value)));
    } else if (state.composeState && state.composeState.has_saved) {
      checkedIds = new Set(state.composeState.selected_list_ids || []);
    } else {
      checkedIds = new Set();
      useDefaultFirst = true;
    }

    const sortedLists = getSortedLists();
    if (sortedLists.length === 0) {
      box.innerHTML = `<span class="muted">No lists yet. Create one in Lists.</span>`;
      updateCollapsibleSummaries();
      return;
    }
    box.innerHTML = sortedLists.map((l, idx) => {
      const checked = useDefaultFirst ? idx === 0 : checkedIds.has(l.id);
      return `<label class="list-pill">
        <input type="checkbox" value="${l.id}" ${checked ? "checked" : ""}>
        <span>${escapeHTML(l.name)}</span>
        <span class="badge">${l.member_count}</span>
      </label>`;
    }).join("");
    box.querySelectorAll('input[type="checkbox"]').forEach((cb) => {
      cb.addEventListener("change", () => {
        updateCollapsibleSummaries();
        persistComposeState(true);
      });
    });
    updateCollapsibleSummaries();
  }

  function renderListsSidebar() {
    const box = document.getElementById("lists-sidebar");
    const sortedLists = getSortedLists();
    if (sortedLists.length === 0) {
      box.innerHTML = `<p class="muted">No lists yet.</p>`;
      return;
    }
    box.innerHTML = sortedLists.map((l) => `
      <button type="button" class="list-item-btn ${l.id === state.activeListId ? "active" : ""}" data-list-id="${l.id}">
        <span>${escapeHTML(l.name)}</span>
        <span class="badge">${l.member_count}</span>
      </button>
    `).join("");
    box.querySelectorAll("[data-list-id]").forEach((btn) => {
      btn.addEventListener("click", () => selectList(Number(btn.dataset.listId)));
    });
  }

  function renderActiveListHeader(list) {
    const title = document.getElementById("active-list-title");
    const desc = document.getElementById("active-list-desc");
    const bar = document.getElementById("list-actions-bar");
    const form = document.getElementById("manual-member-form");
    if (!list) {
      title.textContent = "Select a list";
      desc.textContent = "";
      bar.hidden = true;
      form.hidden = true;
      document.getElementById("members-tbody").innerHTML = `<tr><td colspan="4" class="muted center">Create or select a list.</td></tr>`;
      return;
    }
    title.textContent = list.name;
    desc.textContent = list.description || "Add WhatsApp contacts, groups, or phone numbers.";
    bar.hidden = false;
    form.hidden = false;
  }

  async function selectList(id) {
    state.activeListId = id;
    renderListsSidebar();
    const list = state.lists.find((l) => l.id === id);
    renderActiveListHeader(list);
    if (!list) return;
    const data = await api(`/api/lists/${id}/members`);
    state.members = data.members || [];
    renderMembers();
  }

  function renderMembers() {
    const tbody = document.getElementById("members-tbody");
    const sortedMembers = getSortedMembers();
    if (sortedMembers.length === 0) {
      tbody.innerHTML = `<tr><td colspan="4" class="muted center">No contacts in this list yet. Add from WhatsApp or enter a phone number above.</td></tr>`;
      return;
    }
    tbody.innerHTML = sortedMembers.map((m) => `
      <tr data-member-id="${m.id}">
        <td>
          <div class="contact-cell">
            ${renderAvatar(m.jid, m.display_name, m.is_group)}
            <div class="contact-meta">
              <strong>${escapeHTML(m.display_name)}</strong>
              ${m.is_group ? '<span class="badge">Group</span>' : ""}
              <div class="mono muted">${escapeHTML(m.jid)}</div>
            </div>
          </div>
        </td>
        <td>
          <input type="text" class="salutation-input" value="${escapeHTML(m.salutation)}" placeholder="Auto first name">
        </td>
        <td>
          <input type="checkbox" class="active-input" ${m.active ? "checked" : ""} aria-label="Active recipient">
        </td>
        <td>
          <button type="button" class="btn btn-icon btn-sm btn-danger btn-del-member" aria-label="Remove contact" title="Remove contact">${iconSVG("ic-trash")}</button>
        </td>
      </tr>
    `).join("");

    tbody.querySelectorAll("tr[data-member-id]").forEach((row) => {
      const mid = Number(row.dataset.memberId);
      const salInput = row.querySelector(".salutation-input");
      const actInput = row.querySelector(".active-input");
      const member = state.members.find((x) => x.id === mid);

      const saveMember = async () => {
        try {
          await api(`/api/lists/${state.activeListId}/members/${mid}`, {
            method: "PUT",
            json: {
              display_name: member.display_name,
              salutation: salInput.value,
              active: actInput.checked,
            },
          });
          await loadLists();
          showToast("Contact updated");
        } catch (err) {
          showToast(err.message);
        }
      };

      salInput.addEventListener("change", saveMember);
      actInput.addEventListener("change", saveMember);
      row.querySelector(".btn-del-member").addEventListener("click", async () => {
        try {
          await api(`/api/lists/${state.activeListId}/members/${mid}`, { method: "DELETE" });
          await loadLists();
          showToast("Contact removed");
        } catch (err) {
          showToast(err.message);
        }
      });
    });
  }

  document.getElementById("manual-member-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    if (!state.activeListId) return;
    const phone = document.getElementById("manual-phone").value.trim();
    const display = document.getElementById("manual-display").value.trim();
    const sal = document.getElementById("manual-salutation").value.trim();
    if (!phone || !display) return;
    try {
      await api(`/api/lists/${state.activeListId}/members`, {
        method: "POST",
        json: { members: [{ jid: phone, display_name: display, salutation: sal, active: true }] },
      });
      e.target.reset();
      await loadLists();
      showToast("Contact added");
    } catch (err) {
      showToast(err.message);
    }
  });

  // List Dialog (Create / Rename)
  const listDlg = document.getElementById("list-dialog");
  document.getElementById("btn-new-list").addEventListener("click", () => {
    state.listDialogMode = { type: "create", id: null };
    document.getElementById("list-dialog-title").textContent = "New Contact List";
    document.getElementById("list-dialog-name").value = "";
    document.getElementById("list-dialog-desc").value = "";
    listDlg.showModal();
  });

  document.getElementById("btn-rename-list").addEventListener("click", () => {
    const cur = state.lists.find((l) => l.id === state.activeListId);
    if (!cur) return;
    state.listDialogMode = { type: "rename", id: cur.id };
    document.getElementById("list-dialog-title").textContent = "Rename Contact List";
    document.getElementById("list-dialog-name").value = cur.name;
    document.getElementById("list-dialog-desc").value = cur.description || "";
    listDlg.showModal();
  });

  document.getElementById("btn-list-dialog-cancel").addEventListener("click", () => listDlg.close());

  document.getElementById("list-dialog-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const name = document.getElementById("list-dialog-name").value.trim();
    const description = document.getElementById("list-dialog-desc").value.trim();
    try {
      if (state.listDialogMode.type === "create") {
        const created = await api("/api/lists", { method: "POST", json: { name, description } });
        state.activeListId = created.id;
      } else {
        await api(`/api/lists/${state.listDialogMode.id}`, { method: "PUT", json: { name, description } });
      }
      listDlg.close();
      await loadLists();
      showToast("List saved");
    } catch (err) {
      showToast(err.message);
    }
  });

  document.getElementById("btn-delete-list").addEventListener("click", async () => {
    const cur = state.lists.find((l) => l.id === state.activeListId);
    if (!cur) return;
    const ok = await confirmAction(`Delete "${cur.name}"?`, "This removes the list and its contacts.");
    if (!ok) return;
    try {
      await api(`/api/lists/${cur.id}`, { method: "DELETE" });
      state.activeListId = null;
      await loadLists();
      showToast("List deleted");
    } catch (err) {
      showToast(err.message);
    }
  });

  // CSV Import / Export
  document.getElementById("btn-export-csv").addEventListener("click", () => {
    if (!state.activeListId) return;
    window.location.href = `/api/lists/${state.activeListId}/export-csv`;
  });

  const csvInput = document.getElementById("csv-file-input");
  document.getElementById("btn-import-csv").addEventListener("click", () => csvInput.click());
  csvInput.addEventListener("change", async () => {
    if (!state.activeListId || !csvInput.files[0]) return;
    const fd = new FormData();
    fd.append("file", csvInput.files[0]);
    try {
      const res = await api(`/api/lists/${state.activeListId}/import-csv`, { method: "POST", body: fd });
      await loadLists();
      showToast(`Imported ${res.imported} contacts`);
    } catch (err) {
      showToast(err.message);
    } finally {
      csvInput.value = "";
    }
  });

  // WhatsApp Directory Picker Modal (supports selecting across multiple searches)
  const pickerDlg = document.getElementById("wa-picker-dialog");
  async function syncDirectory() {
    const dirBox = document.getElementById("wa-dir-list");
    dirBox.innerHTML = `<p class="muted center" style="padding:1rem">Syncing WhatsApp contacts &amp; groups...</p>`;
    try {
      const data = await api("/api/wa/directory");
      state.directory = data.entries || [];
      renderDirectory();
    } catch (err) {
      dirBox.innerHTML = `<p class="muted center" style="padding:1rem">${escapeHTML(err.message)}</p>`;
    }
  }

  function renderPickerSelectedBar() {
    const bar = document.getElementById("wa-picker-selected");
    const chips = document.getElementById("wa-picker-chips");
    const countEl = document.getElementById("wa-picker-count");
    const addBtn = document.getElementById("btn-add-selected-dir");
    const count = state.pickerSelected.size;

    countEl.textContent = `Selected (${count})`;
    setButtonHint(addBtn, `Add selected contacts (${count})`);
    addBtn.disabled = count === 0;
    bar.hidden = count === 0;

    if (count === 0) {
      chips.innerHTML = "";
      return;
    }

    chips.innerHTML = [...state.pickerSelected.values()].map((e) => `
      <button type="button" class="selected-chip" data-remove-jid="${escapeHTML(e.jid)}" title="Remove from selection">
        <span>${escapeHTML(e.display_name)}</span>
        <span aria-hidden="true">&times;</span>
      </button>
    `).join("");

    chips.querySelectorAll("[data-remove-jid]").forEach((btn) => {
      btn.addEventListener("click", () => {
        state.pickerSelected.delete(btn.dataset.removeJid);
        renderPickerSelectedBar();
        renderDirectory();
      });
    });
  }

  function renderDirectory() {
    const q = document.getElementById("wa-dir-search").value.trim().toLowerCase();
    const dirBox = document.getElementById("wa-dir-list");
    const existing = new Set(state.members.map((m) => m.jid));
    const filtered = state.directory.filter((e) =>
      !q ||
      e.display_name.toLowerCase().includes(q) ||
      e.jid.toLowerCase().includes(q) ||
      (e.phone && e.phone.includes(q))
    );
    if (filtered.length === 0) {
      dirBox.innerHTML = `<p class="muted center" style="padding:1rem">No matching contacts or groups.</p>`;
      return;
    }
    dirBox.innerHTML = filtered.map((e, i) => `
      <label class="dir-row">
        <input type="checkbox" value="${i}" ${state.pickerSelected.has(e.jid) ? "checked" : ""}>
        ${renderAvatar(e.jid, e.display_name, e.is_group)}
        <div class="contact-meta">
          <strong>${escapeHTML(e.display_name)}</strong>
          ${e.is_group ? '<span class="badge">Group</span>' : ""}
          ${existing.has(e.jid) ? '<span class="badge">In list</span>' : ""}
          <div class="mono muted">${escapeHTML(e.phone || e.jid)} · default {{name}}: ${escapeHTML(e.suggested_name)}</div>
        </div>
      </label>
    `).join("");

    dirBox.querySelectorAll('input[type="checkbox"]').forEach((cb) => {
      cb.addEventListener("change", () => {
        const entry = filtered[Number(cb.value)];
        if (!entry) return;
        if (cb.checked) state.pickerSelected.set(entry.jid, entry);
        else state.pickerSelected.delete(entry.jid);
        renderPickerSelectedBar();
      });
    });
  }

  document.getElementById("btn-pick-wa-contacts").addEventListener("click", () => {
    state.pickerSelected.clear();
    document.getElementById("wa-dir-search").value = "";
    renderPickerSelectedBar();
    pickerDlg.showModal();
    syncDirectory();
  });
  document.getElementById("btn-clear-picker").addEventListener("click", () => {
    state.pickerSelected.clear();
    renderPickerSelectedBar();
    renderDirectory();
  });
  document.getElementById("btn-refresh-dir").addEventListener("click", syncDirectory);
  document.getElementById("wa-dir-search").addEventListener("input", renderDirectory);

  document.getElementById("btn-add-selected-dir").addEventListener("click", async () => {
    const chosen = [...state.pickerSelected.values()].map((e) => ({
      jid: e.jid,
      display_name: e.display_name,
      salutation: e.suggested_name,
      is_group: e.is_group,
      active: true,
    }));
    if (chosen.length === 0) {
      pickerDlg.close();
      return;
    }
    try {
      const res = await api(`/api/lists/${state.activeListId}/members`, { method: "POST", json: { members: chosen } });
      state.pickerSelected.clear();
      renderPickerSelectedBar();
      pickerDlg.close();
      await loadLists();
      showToast(`Added/updated ${res.added} recipients`);
    } catch (err) {
      showToast(err.message);
    }
  });

  // --- Image Attachment (Upload, Drag-Drop, Paste, Gemini AI Daily Mode) ---
  function setAttachedMedia(filename, mimeType, sourceLabel, skipSave = false) {
    if (!filename) {
      state.attachedMedia = null;
      document.getElementById("dropzone-empty").hidden = false;
      document.getElementById("dropzone-preview").hidden = true;
      document.getElementById("btn-clear-image").hidden = true;
      updateCollapsibleSummaries();
      if (!skipSave) persistComposeState(true);
      if (state.previewItems.length > 0) renderPreviewTable();
      return;
    }
    const label = sourceLabel || "saved";
    state.attachedMedia = { filename, mime_type: mimeType || "", source: label };
    document.getElementById("attached-img-preview").src = `/api/media/${encodeURIComponent(filename)}?t=${Date.now()}`;
    document.getElementById("attached-img-name").textContent = `${filename} (${label})`;
    document.getElementById("dropzone-empty").hidden = true;
    document.getElementById("dropzone-preview").hidden = false;
    document.getElementById("btn-clear-image").hidden = false;
    updateCollapsibleSummaries();
    if (!skipSave) persistComposeState(true);
    if (state.previewItems.length > 0) renderPreviewTable();
  }

  async function uploadImageBlob(file) {
    const fd = new FormData();
    fd.append("image", file, file.name || "pasted.png");
    try {
      const res = await api("/api/media/upload", { method: "POST", body: fd });
      setAttachedMedia(res.filename, res.mime_type, "uploaded");
      showToast("Image attached");
    } catch (err) {
      showToast(err.message);
    }
  }

  const dropzone = document.getElementById("dropzone");
  const imgInput = document.getElementById("image-file-input");
  dropzone.addEventListener("click", () => imgInput.click());
  dropzone.addEventListener("keydown", (e) => {
    if (e.key === "Enter" || e.key === " ") {
      e.preventDefault();
      imgInput.click();
    }
  });
  imgInput.addEventListener("change", () => {
    if (imgInput.files[0]) uploadImageBlob(imgInput.files[0]);
    imgInput.value = "";
  });

  dropzone.addEventListener("dragover", (e) => { e.preventDefault(); dropzone.classList.add("dragover"); });
  dropzone.addEventListener("dragleave", () => dropzone.classList.remove("dragover"));
  dropzone.addEventListener("drop", (e) => {
    e.preventDefault();
    dropzone.classList.remove("dragover");
    const file = e.dataTransfer?.files?.[0];
    if (file) uploadImageBlob(file);
  });

  window.addEventListener("paste", (e) => {
    const items = e.clipboardData?.items || [];
    for (const item of items) {
      if (item.type.startsWith("image/")) {
        const blob = item.getAsFile();
        if (blob) {
          e.preventDefault();
          uploadImageBlob(blob);
          break;
        }
      }
    }
  });

  document.getElementById("btn-clear-image").addEventListener("click", () => setAttachedMedia(null));

  async function refreshAIToday() {
    try {
      const data = await api("/api/ai/today");
      state.aiToday = data.image || null;
      const statusEl = document.getElementById("ai-daily-status");
      const btnUseOrGen = document.getElementById("btn-ai-use-or-gen");
      const btnRegen = document.getElementById("btn-ai-regen");
      if (state.aiToday) {
        statusEl.textContent = `Ready for ${state.aiToday.date_key} (${state.aiToday.model})`;
        setButtonHint(btnUseOrGen, "Attach today's cached Gemini AI image");
        btnRegen.hidden = false;
      } else {
        statusEl.textContent = "No AI image generated yet today";
        setButtonHint(btnUseOrGen, "Generate today's Gemini AI image");
        btnRegen.hidden = true;
      }
    } catch (_) {}
  }

  async function generateDailyAI(force) {
    const btn = force ? document.getElementById("btn-ai-regen") : document.getElementById("btn-ai-use-or-gen");
    btn.disabled = true;
    btn.classList.add("is-loading");
    setButtonHint(btn, "Generating Gemini AI image...");
    try {
      const prompt = document.getElementById("ai-prompt-override").value.trim();
      const res = await api("/api/ai/generate", { method: "POST", json: { prompt, force } });
      if (res.image) {
        state.aiToday = res.image;
        setAttachedMedia(res.image.filename, res.image.mime_type, res.image.cached ? "today's cached AI" : "Gemini AI");
        await refreshAIToday();
        showToast(res.image.cached ? "Attached today's cached Gemini image" : "Generated & attached today's Gemini image");
      }
    } catch (err) {
      showToast(err.message);
    } finally {
      btn.disabled = false;
      btn.classList.remove("is-loading");
      if (force) {
        setButtonHint(btn, "Regenerate today's Gemini AI image");
      } else {
        setButtonHint(btn, state.aiToday ? "Attach today's cached Gemini AI image" : "Generate today's Gemini AI image");
      }
    }
  }

  document.getElementById("btn-ai-use-or-gen").addEventListener("click", () => generateDailyAI(false));
  document.getElementById("btn-ai-regen").addEventListener("click", () => generateDailyAI(true));

  // --- Templates & Tokens ---
  async function loadTemplates() {
    const data = await api("/api/templates");
    state.templates = data.templates || [];
    const sel = document.getElementById("template-select");
    sel.innerHTML = `<option value="">Load saved template...</option>` +
      state.templates.map((t) => `<option value="${t.id}">${escapeHTML(t.title)}</option>`).join("");
  }

  document.getElementById("template-select").addEventListener("change", (e) => {
    const id = Number(e.target.value);
    const t = state.templates.find((x) => x.id === id);
    if (t) {
      document.getElementById("greeting-text").value = t.body;
      persistComposeState(true);
    }
  });

  document.getElementById("btn-save-template").addEventListener("click", async () => {
    const body = document.getElementById("greeting-text").value.trim();
    if (!body) {
      showToast("Write a greeting message first");
      return;
    }
    const title = window.prompt("Template name:", "Daily Greeting");
    if (!title) return;
    try {
      await api("/api/templates", { method: "POST", json: { title, body } });
      await loadTemplates();
      showToast("Template saved");
    } catch (err) {
      showToast(err.message);
    }
  });

  function insertIntoGreeting(snippet) {
    const ta = document.getElementById("greeting-text");
    const start = ta.selectionStart ?? ta.value.length;
    const end = ta.selectionEnd ?? ta.value.length;
    ta.value = ta.value.slice(0, start) + snippet + ta.value.slice(end);
    ta.focus();
    ta.setSelectionRange(start + snippet.length, start + snippet.length);
    persistComposeState(false);
  }

  function wrapGreetingSelection(marker, placeholder) {
    const ta = document.getElementById("greeting-text");
    const start = ta.selectionStart ?? ta.value.length;
    const end = ta.selectionEnd ?? ta.value.length;
    const selected = ta.value.slice(start, end);

    if (selected.length > 0) {
      const hasAround =
        start >= marker.length &&
        ta.value.slice(start - marker.length, start) === marker &&
        ta.value.slice(end, end + marker.length) === marker;
      if (hasAround) {
        ta.value = ta.value.slice(0, start - marker.length) + selected + ta.value.slice(end + marker.length);
        ta.focus();
        ta.setSelectionRange(start - marker.length, end - marker.length);
      } else if (selected.startsWith(marker) && selected.endsWith(marker) && selected.length >= marker.length * 2) {
        const inner = selected.slice(marker.length, selected.length - marker.length);
        ta.value = ta.value.slice(0, start) + inner + ta.value.slice(end);
        ta.focus();
        ta.setSelectionRange(start, start + inner.length);
      } else {
        ta.value = ta.value.slice(0, start) + marker + selected + marker + ta.value.slice(end);
        ta.focus();
        ta.setSelectionRange(start + marker.length, end + marker.length);
      }
    } else {
      ta.value = ta.value.slice(0, start) + marker + placeholder + marker + ta.value.slice(end);
      ta.focus();
      ta.setSelectionRange(start + marker.length, start + marker.length + placeholder.length);
    }
    persistComposeState(false);
  }

  function prefixGreetingLines(prefix) {
    const ta = document.getElementById("greeting-text");
    const val = ta.value;
    const start = ta.selectionStart ?? val.length;
    const end = ta.selectionEnd ?? val.length;
    const lineStart = val.lastIndexOf("\n", Math.max(0, start - 1)) + 1;
    let lineEnd = val.indexOf("\n", end);
    if (lineEnd === -1) lineEnd = val.length;

    const block = val.slice(lineStart, lineEnd);
    const lines = block.split("\n");
    const allPrefixed = lines.every((l) => l.startsWith(prefix));
    const nextLines = lines.map((l) => (allPrefixed ? l.slice(prefix.length) : prefix + l));
    const nextBlock = nextLines.join("\n");

    ta.value = val.slice(0, lineStart) + nextBlock + val.slice(lineEnd);
    ta.focus();
    ta.setSelectionRange(lineStart, lineStart + nextBlock.length);
    persistComposeState(false);
  }

  function renderWhatsAppMarkdown(raw) {
    if (!raw) return "";
    let out = escapeHTML(raw);
    const codeSlots = [];
    const stash = (content) => {
      const idx = codeSlots.length;
      codeSlots.push(`<code>${content}</code>`);
      return `\u0000CODE${idx}\u0000`;
    };
    out = out.replace(/```([\s\S]+?)```/g, (_, body) => stash(body.trim()));
    out = out.replace(/`([^`\n]+?)`/g, (_, body) => stash(body));
    out = out.replace(/(^|[\s(])\*([^\s*](?:[^*\n]*?[^\s*])?)\*(?=$|[\s).,!?:;])/g, "$1<strong>$2</strong>");
    out = out.replace(/(^|[\s(])_([^\s_](?:[^_\n]*?[^\s_])?)_(?=$|[\s).,!?:;])/g, "$1<em>$2</em>");
    out = out.replace(/(^|[\s(])~([^\s~](?:[^~\n]*?[^\s~])?)~(?=$|[\s).,!?:;])/g, "$1<del>$2</del>");
    out = out.replace(/^&gt; (.*)$/gm, '<span class="wa-quote">$1</span>');
    out = out.replace(/\u0000CODE(\d+)\u0000/g, (_, i) => codeSlots[Number(i)]);
    return out;
  }

  document.querySelectorAll("[data-md-wrap]").forEach((btn) => {
    btn.addEventListener("click", () => wrapGreetingSelection(btn.dataset.mdWrap, btn.dataset.mdPh || "text"));
  });

  document.querySelectorAll("[data-md-line]").forEach((btn) => {
    btn.addEventListener("click", () => prefixGreetingLines(btn.dataset.mdLine));
  });

  document.getElementById("greeting-text").addEventListener("keydown", (e) => {
    if (!(e.ctrlKey || e.metaKey) || e.altKey || e.shiftKey) return;
    const key = e.key.toLowerCase();
    if (key === "b") {
      e.preventDefault();
      wrapGreetingSelection("*", "bold");
    } else if (key === "i") {
      e.preventDefault();
      wrapGreetingSelection("_", "italic");
    }
  });

  document.querySelectorAll(".chip[data-insert]").forEach((chip) => {
    chip.addEventListener("click", () => insertIntoGreeting(chip.dataset.insert));
  });

  // --- Emoji / Emoticon Popover Picker ---
  const EMOJI_CATS = {
    Recent: [],
    Greetings: ["👋", "🙏", "☀️", "🌅", "🌄", "☕", "💐", "🌸", "🌺", "🌻", "🌷", "✨", "🌟", "💫", "🕊️", "🌈", "🌞", "💛", "🤝", "🏡", "🍀", "🎁", "🎉", "🪴"],
    Faces: ["😊", "😄", "😁", "🥰", "😍", "🤗", "🥳", "😎", "😇", "😉", "😌", "🤩", "🙌", "👏", "👍", "🫶"],
    Nature: ["🌞", "🌻", "🌼", "🌹", "🌿", "🌱", "🍁", "🍂", "❄️", "🔥", "⭐", "🌙", "🦋", "🐝", "🌊", "🏔️"],
    Celebrate: ["🎂", "🎈", "🎊", "🥂", "🍾", "🍰", "🧁", "🍫", "🕯️", "🪔", "🎇", "🎆", "🏆", "🎯", "📅", "⏰"],
    Hearts: ["❤️", "🧡", "💛", "💚", "💙", "💜", "🤎", "🤍", "💖", "💝", "💕", "💞", "💓", "💗", "❣️", "💯"],
  };

  function loadRecentEmojis() {
    try {
      const raw = JSON.parse(localStorage.getItem("mywa-recent-emojis") || "[]");
      return Array.isArray(raw) ? raw.slice(0, 16) : [];
    } catch (_) {
      return [];
    }
  }

  function recordRecentEmoji(em) {
    const next = [em, ...loadRecentEmojis().filter((x) => x !== em)].slice(0, 16);
    try { localStorage.setItem("mywa-recent-emojis", JSON.stringify(next)); } catch (_) {}
  }

  let activeEmojiCat = "Greetings";
  function renderEmojiPicker() {
    const catsEl = document.getElementById("emoji-cats");
    const gridEl = document.getElementById("emoji-grid");
    const recent = loadRecentEmojis();
    EMOJI_CATS.Recent = recent;
    if (activeEmojiCat === "Recent" && recent.length === 0) activeEmojiCat = "Greetings";

    const catNames = Object.keys(EMOJI_CATS).filter((k) => k !== "Recent" || recent.length > 0);
    catsEl.innerHTML = catNames.map((name) => `
      <button type="button" class="emoji-cat-btn" data-emoji-cat="${name}" aria-pressed="${name === activeEmojiCat}">${name}</button>
    `).join("");
    catsEl.querySelectorAll("[data-emoji-cat]").forEach((btn) => {
      btn.addEventListener("click", () => {
        activeEmojiCat = btn.dataset.emojiCat;
        renderEmojiPicker();
      });
    });

    const list = EMOJI_CATS[activeEmojiCat] || EMOJI_CATS.Greetings;
    gridEl.innerHTML = list.map((em) => `
      <button type="button" class="emoji-btn" data-emoji="${em}" title="Insert ${em}">${em}</button>
    `).join("");
    gridEl.querySelectorAll("[data-emoji]").forEach((btn) => {
      btn.addEventListener("click", () => {
        const em = btn.dataset.emoji;
        insertIntoGreeting(em);
        recordRecentEmoji(em);
      });
    });
  }

  const emojiPopover = document.getElementById("emoji-popover");
  const emojiBtn = document.getElementById("btn-emoji-picker");

  function positionEmojiPopover() {
    const r = emojiBtn.getBoundingClientRect();
    const popW = emojiPopover.offsetWidth || Math.min(320, window.innerWidth * 0.92);
    const popH = emojiPopover.offsetHeight || 260;
    const left = Math.max(8, Math.min(r.left, window.innerWidth - popW - 8));
    const spaceBelow = window.innerHeight - r.bottom - 12;
    emojiPopover.style.left = `${left}px`;
    emojiPopover.style.right = "auto";
    if (spaceBelow >= popH || spaceBelow >= r.top) {
      emojiPopover.style.top = `${Math.min(r.bottom + 6, Math.max(8, window.innerHeight - popH - 8))}px`;
      emojiPopover.style.bottom = "auto";
    } else {
      emojiPopover.style.top = "auto";
      emojiPopover.style.bottom = `${Math.max(8, window.innerHeight - r.top + 6)}px`;
    }
  }

  if ("popover" in HTMLElement.prototype) {
    const useAnchorFallback = !CSS.supports("position-area", "block-end");
    emojiPopover.addEventListener("toggle", (e) => {
      if (e.newState === "open") {
        renderEmojiPicker();
        if (useAnchorFallback) {
          positionEmojiPopover();
          window.addEventListener("resize", positionEmojiPopover);
          window.addEventListener("scroll", positionEmojiPopover, true);
        }
      } else if (useAnchorFallback) {
        window.removeEventListener("resize", positionEmojiPopover);
        window.removeEventListener("scroll", positionEmojiPopover, true);
      }
    });
  } else {
    const closeEmojiFallback = () => {
      if (!emojiPopover.classList.contains("is-popover-open")) return;
      emojiPopover.classList.remove("is-popover-open");
      emojiBtn.setAttribute("aria-expanded", "false");
      window.removeEventListener("resize", positionEmojiPopover);
      window.removeEventListener("scroll", positionEmojiPopover, true);
    };
    emojiBtn.setAttribute("aria-expanded", "false");
    emojiBtn.addEventListener("click", (e) => {
      e.stopPropagation();
      const willOpen = !emojiPopover.classList.contains("is-popover-open");
      if (willOpen) {
        renderEmojiPicker();
        emojiPopover.classList.add("is-popover-open");
        emojiBtn.setAttribute("aria-expanded", "true");
        positionEmojiPopover();
        window.addEventListener("resize", positionEmojiPopover);
        window.addEventListener("scroll", positionEmojiPopover, true);
      } else {
        closeEmojiFallback();
      }
    });
    document.addEventListener("pointerdown", (e) => {
      if (!emojiPopover.contains(e.target) && e.target !== emojiBtn && !emojiBtn.contains(e.target)) {
        closeEmojiFallback();
      }
    });
    document.addEventListener("keydown", (e) => {
      if (e.key === "Escape") closeEmojiFallback();
    });
  }

  // --- Preview & Start Campaign ---
  function isCampaignActive(qState = state.queue?.state) {
    return qState === "running" || qState === "paused" || qState === "scheduled";
  }

  function syncCampaignActionButtons() {
    const active = isCampaignActive();
    const selectedCount = state.previewItems.filter((i) => i.selected).length;
    const btnPreview = document.getElementById("btn-preview-campaign");
    const btnStart = document.getElementById("btn-start-campaign");
    if (btnPreview) btnPreview.disabled = active;
    if (btnStart) btnStart.disabled = active || selectedCount === 0;
  }

  function getSelectedListIDs() {
    return [...document.querySelectorAll("#compose-lists input:checked")].map((i) => Number(i.value));
  }

  function previewBubbleTime() {
    const rawStart = document.getElementById("cfg-start-at")?.value?.trim();
    const dt = rawStart ? new Date(rawStart) : new Date();
    const valid = Number.isNaN(dt.getTime()) ? new Date() : dt;
    return `${String(valid.getHours()).padStart(2, "0")}:${String(valid.getMinutes()).padStart(2, "0")}`;
  }

  function formatPreviewSummary(selectedCount, totalCount, sentTodayCount) {
    return `${selectedCount} of ${totalCount} selected` +
      (sentTodayCount > 0 ? ` (${sentTodayCount} already sent today — unchecked by default).` : ".");
  }

  function renderPreviewTable() {
    const listEl = document.getElementById("preview-list");
    const summary = document.getElementById("preview-summary");

    if (state.previewItems.length === 0) {
      listEl.innerHTML = `<p class="muted center wa-preview-empty">No active recipients found in selected lists.</p>`;
      summary.textContent = "0 recipients.";
      syncCampaignActionButtons();
      return;
    }

    const selectedCount = state.previewItems.filter((i) => i.selected).length;
    const sentTodayCount = state.previewItems.filter((i) => i.sent_today).length;
    summary.textContent = formatPreviewSummary(selectedCount, state.previewItems.length, sentTodayCount);
    syncCampaignActionButtons();

    const hasMedia = !!state.attachedMedia;
    const timeLabel = previewBubbleTime();

    listEl.innerHTML = state.previewItems.map((it, idx) => {
      const showSal = it.resolved_name && it.resolved_name !== it.display_name;
      return `
      <div class="wa-preview-item ${it.selected ? "" : "is-excluded"}" role="listitem">
        <div class="wa-preview-head">
          <input type="checkbox" data-preview-idx="${idx}" ${it.selected ? "checked" : ""} aria-label="Include ${escapeHTML(it.display_name)}">
          ${renderAvatar(it.jid, it.display_name, it.is_group, true)}
          <span class="wa-preview-name">${escapeHTML(it.display_name)}</span>
          ${showSal ? `<span class="wa-preview-sal muted">→ ${escapeHTML(it.resolved_name)}</span>` : ""}
          ${it.sent_today ? '<span class="badge badge-warn">Sent today</span>' : ""}
        </div>
        <div class="wa-bubble">
          ${hasMedia ? `<div class="wa-img-placeholder">${iconSVG("ic-image")}<span>Photo attached</span></div>` : ""}
          ${it.rendered_text ? `<div class="wa-rendered">${renderWhatsAppMarkdown(it.rendered_text)}</div>` : (!hasMedia ? '<span class="muted">(empty)</span>' : "")}
          <div class="wa-bubble-meta"><span>${escapeHTML(timeLabel)}</span>${iconSVG("ic-check-all")}</div>
        </div>
      </div>
    `;
    }).join("");

    listEl.querySelectorAll("input[data-preview-idx]").forEach((cb) => {
      cb.addEventListener("change", () => {
        const idx = Number(cb.dataset.previewIdx);
        state.previewItems[idx].selected = cb.checked;
        cb.closest(".wa-preview-item")?.classList.toggle("is-excluded", !cb.checked);
        const count = state.previewItems.filter((i) => i.selected).length;
        syncCampaignActionButtons();
        summary.textContent = formatPreviewSummary(count, state.previewItems.length, sentTodayCount);
      });
    });
  }

  document.getElementById("btn-preview-campaign").addEventListener("click", async () => {
    if (isCampaignActive()) return;
    const listIds = getSelectedListIDs();
    const text = document.getElementById("greeting-text").value;
    if (listIds.length === 0) {
      showToast("Select at least one list");
      return;
    }
    if (!text.trim() && !state.attachedMedia) {
      showToast("Add a greeting message or attach an image first");
      return;
    }
    try {
      const res = await api("/api/campaign/preview", { method: "POST", json: { list_ids: listIds, text } });
      state.previewItems = res.items || [];
      renderPreviewTable();
    } catch (err) {
      showToast(err.message);
    }
  });

  document.getElementById("btn-select-all-preview").addEventListener("click", () => {
    state.previewItems.forEach((i) => { i.selected = true; });
    renderPreviewTable();
  });

  document.getElementById("btn-select-unsent-preview").addEventListener("click", () => {
    state.previewItems.forEach((i) => { i.selected = !i.sent_today; });
    renderPreviewTable();
  });

  const startAtInput = document.getElementById("cfg-start-at");
  const clearStartAtBtn = document.getElementById("btn-clear-start-at");
  const syncStartAtBtn = () => {
    clearStartAtBtn.hidden = !startAtInput.value;
  };
  startAtInput.addEventListener("input", syncStartAtBtn);
  startAtInput.addEventListener("change", syncStartAtBtn);
  clearStartAtBtn.addEventListener("click", () => {
    startAtInput.value = "";
    syncStartAtBtn();
  });

  document.getElementById("btn-start-campaign").addEventListener("click", async () => {
    if (isCampaignActive()) return;
    const chosen = state.previewItems.filter((i) => i.selected).map((i) => ({
      jid: i.jid,
      display_name: i.display_name,
      list_id: i.list_id,
      rendered_text: i.rendered_text,
    }));
    if (chosen.length === 0) return;

    const config = {
      min_delay_sec: Number(document.getElementById("cfg-min-delay").value) || 18,
      max_delay_sec: Number(document.getElementById("cfg-max-delay").value) || 45,
      batch_size: Number(document.getElementById("cfg-batch-size").value) || 0,
      batch_pause_min_sec: Number(document.getElementById("cfg-batch-min").value) || 0,
      batch_pause_max_sec: Number(document.getElementById("cfg-batch-max").value) || 0,
      simulate_typing: document.getElementById("cfg-typing").checked,
      shuffle: document.getElementById("cfg-shuffle").checked,
    };

    const rawStartAt = startAtInput.value.trim();
    if (rawStartAt) {
      const dt = new Date(rawStartAt);
      if (Number.isNaN(dt.getTime())) {
        showToast("Invalid scheduled start time");
        return;
      }
      if (dt.getTime() < Date.now() - 60000) {
        showToast("Start time must be in the future (or clear it to start now)");
        return;
      }
      config.start_at_iso = dt.toISOString();
    }

    const btnPreview = document.getElementById("btn-preview-campaign");
    const btnStart = document.getElementById("btn-start-campaign");
    if (btnPreview) btnPreview.disabled = true;
    if (btnStart) btnStart.disabled = true;

    try {
      persistComposeState(true);
      const snap = await api("/api/campaign/start", {
        method: "POST",
        json: {
          items: chosen,
          media_filename: state.attachedMedia?.filename || "",
          config,
        },
      });
      startAtInput.value = "";
      syncStartAtBtn();
      renderQueue(snap);
      showToast(snap.state === "scheduled" ? "Campaign scheduled" : "Campaign started");
    } catch (err) {
      showToast(err.message);
    } finally {
      syncCampaignActionButtons();
    }
  });

  // --- Live Queue Rendering ---
  function formatCountdown(sec) {
    const s = Math.max(0, Math.floor(sec || 0));
    if (s < 60) return `${s}s`;
    const h = Math.floor(s / 3600);
    const m = Math.floor((s % 3600) / 60);
    const remS = s % 60;
    if (h > 0) return `${h}h ${String(m).padStart(2, "0")}m ${String(remS).padStart(2, "0")}s`;
    return `${m}m ${String(remS).padStart(2, "0")}s`;
  }

  function queueStatusBadgeClass(status) {
    if (status === "sent") return "badge q-status-badge badge-sent";
    if (status === "failed") return "badge q-status-badge badge-failed";
    return "badge q-status-badge";
  }

  function orderQueueIndices(items) {
    return items
      .map((it, idx) => ({ it, idx }))
      .sort((a, b) => {
        const rank = (s) => (s === "sending" ? 0 : (s === "sent" || s === "failed" ? 1 : 2));
        const ra = rank(a.it.status);
        const rb = rank(b.it.status);
        if (ra !== rb) return ra - rb;
        if (ra === 1) {
          const seqDiff = (b.it.processed_seq || 0) - (a.it.processed_seq || 0);
          if (seqDiff !== 0) return seqDiff;
        }
        return a.idx - b.idx;
      })
      .map((entry) => entry.idx);
  }

  function renderQueue(snap) {
    state.queue = snap || { state: "idle", items: [] };
    syncCampaignActionButtons();
    const card = document.getElementById("live-queue-card");
    const tbody = document.getElementById("queue-tbody");
    const lastSentEl = document.getElementById("queue-last-sent");
    if (!state.queue.state || state.queue.state === "idle") {
      card.hidden = true;
      tbody.dataset.queueKey = "";
      lastSentEl.hidden = true;
      return;
    }
    card.hidden = false;

    const total = state.queue.total || 0;
    const done = (state.queue.sent || 0) + (state.queue.failed || 0);
    const pct = total > 0 ? Math.round((done / total) * 100) : 0;

    const st = state.queue.state;
    const isScheduled = st === "scheduled";
    const isRunning = st === "running";
    const isPaused = st === "paused";
    const isFinished = st === "completed" || st === "aborted";

    const stateBadge = document.getElementById("queue-state-badge");
    stateBadge.textContent = st;
    stateBadge.className = isScheduled ? "badge badge-scheduled" : "badge";

    document.getElementById("queue-progress-bar").style.width = `${pct}%`;
    document.getElementById("queue-counts").textContent = `${state.queue.sent || 0} sent, ${state.queue.failed || 0} failed / ${total}`;
    const nextSec = state.queue.next_send_in_sec || 0;
    document.getElementById("queue-countdown").textContent = nextSec > 0
      ? `${isScheduled ? "Starts in" : "Next in"} ${formatCountdown(nextSec)}`
      : "";
    document.getElementById("queue-phase-note").textContent = state.queue.phase_note || "";

    if (state.queue.last_sent_name) {
      lastSentEl.hidden = false;
      const statusBadge = state.queue.last_sent_status === "failed"
        ? '<span class="badge badge-failed">failed</span>'
        : '<span class="badge badge-sent">sent</span>';
      lastSentEl.innerHTML = `
        <span>Last sent: <strong>${escapeHTML(state.queue.last_sent_name)}</strong></span>
        <span class="inline-actions">
          ${state.queue.last_sent_at ? `<span class="mono muted">${escapeHTML(state.queue.last_sent_at)}</span>` : ""}
          ${statusBadge}
        </span>
      `;
    } else {
      lastSentEl.hidden = true;
    }

    document.getElementById("btn-q-pause").hidden = !isRunning;
    const resumeBtn = document.getElementById("btn-q-resume");
    resumeBtn.hidden = !(isPaused || isScheduled);
    const resumeTitle = isScheduled ? "Start now (skip wait)" : "Resume campaign";
    resumeBtn.setAttribute("aria-label", resumeTitle);
    if (resumeBtn.hasAttribute("title")) resumeBtn.setAttribute("title", resumeTitle);
    document.getElementById("btn-q-abort").hidden = !(isRunning || isPaused || isScheduled);
    document.getElementById("btn-q-retry").hidden = !(isFinished && (state.queue.failed || 0) > 0);

    const items = state.queue.items || [];
    const queueKey = `${state.queue.campaign_id || ""}|${items.map((it) => it.jid).join(",")}`;
    const orderedIdx = orderQueueIndices(items);

    if (tbody.dataset.queueKey !== queueKey || tbody.children.length !== items.length) {
      tbody.dataset.queueKey = queueKey;
      tbody.innerHTML = orderedIdx.map((idx) => {
        const it = items[idx];
        return `
        <tr data-item-idx="${idx}">
          <td>
            <div class="contact-cell">
              ${renderAvatar(it.jid, it.display_name, it.jid?.endsWith("@g.us"), true)}
              <span>${escapeHTML(it.display_name)}</span>
            </div>
          </td>
          <td><span class="${queueStatusBadgeClass(it.status)}">${escapeHTML(it.status)}</span></td>
          <td class="muted q-detail-cell">${escapeHTML(it.error_msg || it.sent_at || "")}</td>
        </tr>
      `;
      }).join("");
    }

    const byIdx = new Map();
    for (const row of tbody.children) {
      byIdx.set(Number(row.dataset.itemIdx), row);
    }

    const recentIdx = orderedIdx.find((idx) => items[idx].status === "sent" || items[idx].status === "failed");

    orderedIdx.forEach((idx, pos) => {
      const it = items[idx];
      const row = byIdx.get(idx);
      if (!row) return;
      const curAtPos = tbody.children[pos];
      if (curAtPos !== row) {
        tbody.insertBefore(row, curAtPos || null);
      }
      row.classList.toggle("queue-row-recent", idx === recentIdx);
      const badgeEl = row.querySelector(".q-status-badge");
      const detailEl = row.querySelector(".q-detail-cell");
      const nextCls = queueStatusBadgeClass(it.status);
      if (badgeEl.className !== nextCls) badgeEl.className = nextCls;
      if (badgeEl.textContent !== it.status) badgeEl.textContent = it.status;
      const detail = it.error_msg || it.sent_at || "";
      if (detailEl.textContent !== detail) detailEl.textContent = detail;
    });
  }

  document.getElementById("btn-q-pause").addEventListener("click", () => api("/api/campaign/pause", { method: "POST" }).then(renderQueue).catch((e) => showToast(e.message)));
  document.getElementById("btn-q-resume").addEventListener("click", () => api("/api/campaign/resume", { method: "POST" }).then(renderQueue).catch((e) => showToast(e.message)));
  document.getElementById("btn-q-abort").addEventListener("click", () => api("/api/campaign/abort", { method: "POST" }).then(renderQueue).catch((e) => showToast(e.message)));
  document.getElementById("btn-q-retry").addEventListener("click", () => api("/api/campaign/retry-failed", { method: "POST" }).then(renderQueue).catch((e) => showToast(e.message)));

  // --- History ---
  function formatHistoryTimestamp(raw) {
    const text = String(raw ?? "").trim();
    if (!text) return "";
    const iso = /^\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2}:\d{2}(?:\.\d+)?$/.test(text)
      ? text.replace(" ", "T") + "Z"
      : text;
    const dt = new Date(iso);
    if (Number.isNaN(dt.getTime())) return text;
    const dd = String(dt.getDate()).padStart(2, "0");
    const mm = String(dt.getMonth() + 1).padStart(2, "0");
    const yyyy = String(dt.getFullYear()).padStart(4, "0");
    const hh = String(dt.getHours()).padStart(2, "0");
    const min = String(dt.getMinutes()).padStart(2, "0");
    const ss = String(dt.getSeconds()).padStart(2, "0");
    return `${dd}-${mm}-${yyyy} ${hh}:${min}:${ss}`;
  }

  async function loadHistory() {
    const date = document.getElementById("history-date").value;
    const status = document.getElementById("history-status").value;
    const qs = new URLSearchParams();
    if (date) qs.set("date", date);
    if (status) qs.set("status", status);
    const data = await api(`/api/history?${qs.toString()}`);
    const logs = data.logs || [];
    const tbody = document.getElementById("history-tbody");
    if (logs.length === 0) {
      tbody.innerHTML = `<tr><td colspan="5" class="muted center">No matching send logs.</td></tr>`;
      return;
    }
    tbody.innerHTML = logs.map((l) => `
      <tr>
        <td class="mono"><time datetime="${escapeHTML(l.created_at)}">${escapeHTML(formatHistoryTimestamp(l.created_at))}</time></td>
        <td><strong>${escapeHTML(l.display_name)}</strong><div class="mono muted">${escapeHTML(l.jid)}</div></td>
        <td>${l.rendered_text ? `<div class="wa-rendered">${renderWhatsAppMarkdown(l.rendered_text)}</div>` : ""}</td>
        <td><span class="badge" title="${l.has_image ? "Image attached" : "Text only"}">${iconSVG(l.has_image ? "ic-image" : "ic-message")}</span></td>
        <td>
          <span class="badge ${l.status === "sent" ? "badge-sent" : "badge-failed"}">${escapeHTML(l.status)}</span>
          ${l.error_msg ? `<div class="muted">${escapeHTML(l.error_msg)}</div>` : ""}
        </td>
      </tr>
    `).join("");
  }

  document.getElementById("btn-refresh-history").addEventListener("click", loadHistory);
  document.getElementById("history-date").addEventListener("change", loadHistory);
  document.getElementById("history-status").addEventListener("change", loadHistory);

  // --- Settings ---
  const modelPreset = document.getElementById("set-gemini-model-preset");
  const customModelWrap = document.getElementById("custom-model-wrap");
  modelPreset.addEventListener("change", () => {
    customModelWrap.hidden = modelPreset.value !== "custom";
  });

  function applySettingsToForms(cfg) {
    state.settings = cfg;
    // Compose pacing controls
    document.getElementById("cfg-min-delay").value = cfg.min_delay_sec;
    document.getElementById("cfg-max-delay").value = cfg.max_delay_sec;
    document.getElementById("cfg-batch-size").value = cfg.batch_size;
    document.getElementById("cfg-batch-min").value = cfg.batch_pause_min_sec;
    document.getElementById("cfg-batch-max").value = cfg.batch_pause_max_sec;
    document.getElementById("cfg-typing").checked = cfg.simulate_typing;
    document.getElementById("cfg-shuffle").checked = cfg.shuffle;

    // Settings form
    document.getElementById("set-min-delay").value = cfg.min_delay_sec;
    document.getElementById("set-max-delay").value = cfg.max_delay_sec;
    document.getElementById("set-batch-size").value = cfg.batch_size;
    document.getElementById("set-batch-min").value = cfg.batch_pause_min_sec;
    document.getElementById("set-batch-max").value = cfg.batch_pause_max_sec;
    document.getElementById("set-typing").checked = cfg.simulate_typing;
    document.getElementById("set-shuffle").checked = cfg.shuffle;

    document.getElementById("set-gemini-key").value = "";
    document.getElementById("api-key-status").textContent = cfg.has_gemini_api_key
      ? `Saved key: ${cfg.gemini_api_key_mask}`
      : "No API key saved yet";
    document.getElementById("btn-clear-api-key").hidden = !cfg.has_gemini_api_key;

    const presets = ["gemini-3.1-flash-image", "gemini-2.5-flash-image"];
    if (presets.includes(cfg.gemini_model)) {
      modelPreset.value = cfg.gemini_model;
      customModelWrap.hidden = true;
    } else {
      modelPreset.value = "custom";
      customModelWrap.hidden = false;
      document.getElementById("set-gemini-model-custom").value = cfg.gemini_model;
    }
    document.getElementById("set-gemini-aspect").value = cfg.gemini_aspect_ratio || "1:1";
    document.getElementById("set-gemini-prompt").value = cfg.gemini_daily_prompt || "";
  }

  async function saveSettings(clearKey = false) {
    const model = modelPreset.value === "custom"
      ? document.getElementById("set-gemini-model-custom").value.trim()
      : modelPreset.value;
    const payload = {
      min_delay_sec: Number(document.getElementById("set-min-delay").value),
      max_delay_sec: Number(document.getElementById("set-max-delay").value),
      batch_size: Number(document.getElementById("set-batch-size").value),
      batch_pause_min_sec: Number(document.getElementById("set-batch-min").value),
      batch_pause_max_sec: Number(document.getElementById("set-batch-max").value),
      simulate_typing: document.getElementById("set-typing").checked,
      shuffle: document.getElementById("set-shuffle").checked,
      gemini_api_key: document.getElementById("set-gemini-key").value.trim(),
      clear_gemini_api_key: clearKey,
      gemini_model: model,
      gemini_aspect_ratio: document.getElementById("set-gemini-aspect").value,
      gemini_daily_prompt: document.getElementById("set-gemini-prompt").value.trim(),
    };
    const updated = await api("/api/settings", { method: "PUT", json: payload });
    applySettingsToForms(updated);
  }

  document.getElementById("settings-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    try {
      await saveSettings(false);
      showToast("Settings saved");
    } catch (err) {
      showToast(err.message);
    }
  });

  document.getElementById("btn-clear-api-key").addEventListener("click", async () => {
    try {
      await saveSettings(true);
      showToast("Gemini API key cleared");
    } catch (err) {
      showToast(err.message);
    }
  });

  // --- SSE Live Updates & Tab-Close Lifecycle ---
  let sse = null;

  function connectSSE() {
    if (sse) sse.close();
    sse = new EventSource("/api/events");
    sse.addEventListener("wa", (e) => {
      try { renderWAState(JSON.parse(e.data)); } catch (_) {}
    });
    sse.addEventListener("queue", (e) => {
      try { renderQueue(JSON.parse(e.data)); } catch (_) {}
    });
  }

  window.addEventListener("pagehide", () => {
    if (sse) {
      sse.close();
      sse = null;
    }
  });

  window.addEventListener("beforeunload", (e) => {
    if (state.queue.state === "running" || state.queue.state === "scheduled") {
      e.preventDefault();
      e.returnValue = "";
    }
  });

  document.getElementById("btn-quit-app").addEventListener("click", async () => {
    if (state.queue.state === "running" || state.queue.state === "scheduled") {
      const ok = await confirmAction("Quit myWA?", "A greeting campaign is active or scheduled. Quitting will abort remaining messages.");
      if (!ok) return;
    }
    try {
      if (sse) {
        sse.close();
        sse = null;
      }
      await api("/api/shutdown", { method: "POST" });
      showToast("myWA has stopped. You can close this tab.");
      setTimeout(() => window.close(), 250);
    } catch (err) {
      showToast(err.message);
    }
  });

  document.getElementById("btn-open-help").addEventListener("click", () => {
    document.getElementById("help-dialog").showModal();
  });

  // --- Version Update Notification ---
  function renderUpdateInfo(info) {
    state.updateInfo = info || null;
    const btn = document.getElementById("btn-update-info");
    if (!btn) return;
    if (!info || !info.update_available || !info.latest_version) {
      btn.hidden = true;
      return;
    }
    btn.hidden = false;
    btn.setAttribute("aria-label", `Update available: v${info.latest_version}`);
    btn.setAttribute("title", `New version v${info.latest_version} available — click for details`);

    document.getElementById("update-current-ver").textContent = info.current_version || "";
    document.getElementById("update-latest-ver").textContent = info.latest_version;

    const pubEl = document.getElementById("update-published-at");
    const pubText = info.published_at ? formatHistoryTimestamp(info.published_at) : "";
    pubEl.textContent = pubText ? `Released ${pubText}` : "";
    pubEl.hidden = !pubText;

    const nameEl = document.getElementById("update-release-name");
    const relName = (info.release_name || "").trim();
    nameEl.textContent = relName;
    nameEl.hidden = !relName;

    const notesEl = document.getElementById("update-release-notes");
    const notes = (info.release_notes || "").trim();
    notesEl.textContent = notes;
    notesEl.hidden = !notes;

    const linkEl = document.getElementById("update-download-link");
    const url = typeof info.release_url === "string" && info.release_url.startsWith("https://")
      ? info.release_url
      : "https://github.com/crysanthus/myWA/releases/latest";
    linkEl.href = url;
  }

  document.getElementById("btn-update-info").addEventListener("click", () => {
    const btn = document.getElementById("btn-update-info");
    btn.classList.add("is-seen");
    if (!("commandForElement" in HTMLButtonElement.prototype)) {
      const dlg = document.getElementById("update-dialog");
      if (dlg && !dlg.open) dlg.showModal();
    }
  });

  async function checkForUpdates() {
    try {
      const info = await api("/api/update");
      renderUpdateInfo(info);
    } catch (_) {}
  }

  // --- WhatsApp Protocol Trace Viewer (Settings) ---
  const traceDetailsEl = document.getElementById("wa-trace-details");
  const traceLevelSelectEl = document.getElementById("trace-level-select");
  const traceLevelBadgeEl = document.getElementById("trace-level-badge");
  const traceOutputEl = document.getElementById("wa-trace-output");
  let tracePollTimer = null;

  function renderTrace(res) {
    const level = (res && res.level) || "INFO";
    traceLevelBadgeEl.textContent = level;
    if (traceLevelSelectEl.value !== level) {
      traceLevelSelectEl.value = level;
    }
    const entries = (res && res.entries) || [];
    if (entries.length === 0) {
      traceOutputEl.textContent = "No trace entries yet.";
      return;
    }
    const atBottom = traceOutputEl.scrollHeight - traceOutputEl.scrollTop - traceOutputEl.clientHeight < 28;
    traceOutputEl.textContent = entries
      .map((e) => `${e.time} [${e.module} ${e.level}] ${e.msg}`)
      .join("\n");
    if (atBottom) {
      traceOutputEl.scrollTop = traceOutputEl.scrollHeight;
    }
  }

  async function refreshTrace() {
    try {
      const res = await api("/api/wa/trace");
      renderTrace(res);
    } catch (_) {}
  }

  function isSettingsTabActive() {
    const tab = document.getElementById("tab-settings");
    return tab && tab.getAttribute("aria-selected") === "true";
  }

  function syncTracePolling() {
    if (tracePollTimer) {
      clearInterval(tracePollTimer);
      tracePollTimer = null;
    }
    if (traceDetailsEl && traceDetailsEl.open && isSettingsTabActive()) {
      refreshTrace();
      tracePollTimer = setInterval(refreshTrace, 3000);
    }
  }

  traceDetailsEl.addEventListener("toggle", syncTracePolling);
  traceLevelSelectEl.addEventListener("change", async () => {
    try {
      const res = await api("/api/wa/trace", {
        method: "POST",
        json: { level: traceLevelSelectEl.value },
      });
      renderTrace(res);
      showToast(`Protocol trace level set to ${res.level}`);
    } catch (err) {
      showToast(err.message);
    }
  });
  document.getElementById("btn-trace-refresh").addEventListener("click", refreshTrace);
  document.getElementById("btn-trace-clear").addEventListener("click", async () => {
    try {
      const res = await api("/api/wa/trace", {
        method: "POST",
        json: { action: "clear" },
      });
      renderTrace(res);
    } catch (err) {
      showToast(err.message);
    }
  });
  document.getElementById("btn-trace-copy").addEventListener("click", async () => {
    const text = traceOutputEl.textContent || "";
    try {
      await navigator.clipboard.writeText(text);
      showToast("Trace log copied");
    } catch (err) {
      showToast("Copy failed: " + err.message);
    }
  });

  // Progressive hint-popover tooltip upgrade where interest invokers, popover="hint", and anchor positioning all work.
  function upgradeTooltips() {
    const probe = document.createElement("div");
    let supportsHint = false;
    try {
      probe.popover = "hint";
      supportsHint = probe.popover === "hint";
    } catch (_) {}
    if (!("interestForElement" in HTMLButtonElement.prototype) || !supportsHint || !CSS.supports("position-area", "block-end")) {
      return;
    }
    document.querySelectorAll(".btn-icon[title]").forEach((btn, idx) => {
      const text = btn.getAttribute("title");
      if (!text) return;
      const tip = document.createElement("div");
      tip.id = `ui-tip-${idx}`;
      tip.className = "ui-tooltip";
      tip.popover = "hint";
      tip.setAttribute("role", "tooltip");
      tip.textContent = text;
      btn.setAttribute("interestfor", tip.id);
      if (btn.getAttribute("aria-label") !== text) {
        btn.setAttribute("aria-describedby", tip.id);
      }
      btn.removeAttribute("title");
      document.body.append(tip);
    });
  }

  // --- Compose Tab Persistence ---
  let composeSaveTimer = null;

  function collectComposeState() {
    return {
      has_saved: true,
      selected_list_ids: getSelectedListIDs(),
      media_filename: state.attachedMedia?.filename || "",
      media_mime: state.attachedMedia?.mime_type || "",
      media_source: state.attachedMedia?.source || "",
      greeting_text: document.getElementById("greeting-text").value,
      ai_prompt_override: document.getElementById("ai-prompt-override").value,
      target_lists_open: document.getElementById("card-target-lists").open,
      greeting_image_open: document.getElementById("card-greeting-image").open,
      pacing: {
        min_delay_sec: Number(document.getElementById("cfg-min-delay").value) || 18,
        max_delay_sec: Number(document.getElementById("cfg-max-delay").value) || 45,
        batch_size: Number(document.getElementById("cfg-batch-size").value) || 0,
        batch_pause_min_sec: Number(document.getElementById("cfg-batch-min").value) || 0,
        batch_pause_max_sec: Number(document.getElementById("cfg-batch-max").value) || 0,
        simulate_typing: document.getElementById("cfg-typing").checked,
        shuffle: document.getElementById("cfg-shuffle").checked,
      },
    };
  }

  function persistComposeState(immediate = false) {
    if (!state.composeHydrated) return;
    clearTimeout(composeSaveTimer);
    const flush = async () => {
      const payload = collectComposeState();
      state.composeState = payload;
      try {
        await api("/api/compose-state", { method: "PUT", json: payload });
      } catch (_) {}
    };
    if (immediate) {
      flush();
    } else {
      composeSaveTimer = setTimeout(flush, 350);
    }
  }

  function applyComposeState(cs) {
    if (!cs || !cs.has_saved) return;
    if (typeof cs.target_lists_open === "boolean") {
      document.getElementById("card-target-lists").open = cs.target_lists_open;
    }
    if (typeof cs.greeting_image_open === "boolean") {
      document.getElementById("card-greeting-image").open = cs.greeting_image_open;
    }
    if (cs.media_filename) {
      setAttachedMedia(cs.media_filename, cs.media_mime, cs.media_source || "saved", true);
    }
    if (typeof cs.greeting_text === "string") {
      document.getElementById("greeting-text").value = cs.greeting_text;
    }
    if (typeof cs.ai_prompt_override === "string") {
      document.getElementById("ai-prompt-override").value = cs.ai_prompt_override;
    }
    if (cs.pacing) {
      document.getElementById("cfg-min-delay").value = cs.pacing.min_delay_sec;
      document.getElementById("cfg-max-delay").value = cs.pacing.max_delay_sec;
      document.getElementById("cfg-batch-size").value = cs.pacing.batch_size;
      document.getElementById("cfg-batch-min").value = cs.pacing.batch_pause_min_sec;
      document.getElementById("cfg-batch-max").value = cs.pacing.batch_pause_max_sec;
      document.getElementById("cfg-typing").checked = !!cs.pacing.simulate_typing;
      document.getElementById("cfg-shuffle").checked = !!cs.pacing.shuffle;
    }
    updateCollapsibleSummaries();
  }

  document.getElementById("greeting-text").addEventListener("input", () => persistComposeState(false));
  document.getElementById("ai-prompt-override").addEventListener("input", () => persistComposeState(false));
  document.getElementById("card-target-lists").addEventListener("toggle", () => persistComposeState(true));
  document.getElementById("card-greeting-image").addEventListener("toggle", () => persistComposeState(true));
  ["cfg-min-delay", "cfg-max-delay", "cfg-batch-size", "cfg-batch-min", "cfg-batch-max", "cfg-typing", "cfg-shuffle"].forEach((id) => {
    document.getElementById(id).addEventListener("change", () => persistComposeState(true));
  });

  // --- Bootstrap ---
  async function init() {
    try {
      upgradeTooltips();
      const [status, settings, composeState] = await Promise.all([
        api("/api/status"),
        api("/api/settings"),
        api("/api/compose-state"),
        loadTemplates(),
        refreshAIToday(),
      ]);
      state.composeState = composeState;
      document.getElementById("data-dir-label").textContent = status.data_dir || "./data";
      renderWAState(status.wa);
      renderQueue(status.queue);
      applySettingsToForms(settings);
      await loadLists();
      applyComposeState(composeState);
      state.composeHydrated = true;
      connectSSE();
      checkForUpdates();
    } catch (err) {
      showToast("Failed to initialize: " + err.message);
    }
  }

  init();
})();
