import { icons } from "./icons.js";

export function escapeHTML(str) {
  return String(str ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

export function formatDate(iso) {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return escapeHTML(iso);
  return d.toLocaleString(undefined, {
    year: "numeric",
    month: "short",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

export function statusBadge(status) {
  const map = {
    pending: "badge-neutral",
    accepted: "badge-info",
    sent: "badge-info",
    delivered: "badge-success",
    read: "badge-success",
    failed: "badge-danger",
    reported: "badge-warning",
    active: "badge-success",
    revoked: "badge-danger",
    enabled: "badge-success",
    disabled: "badge-neutral",
  };
  const cls = map[status] || "badge-neutral";
  return `<span class="badge ${cls}">${escapeHTML(status)}</span>`;
}

export function showToast(message, type = "success") {
  const root = document.getElementById("toast-root");
  if (!root) return;
  const el = document.createElement("div");
  el.className = `toast toast-${type}`;
  el.textContent = message;
  root.appendChild(el);
  setTimeout(() => el.remove(), 3500);
}

export async function copyToClipboard(text) {
  try {
    await navigator.clipboard.writeText(text);
    showToast("Copied to clipboard");
  } catch {
    showToast("Copy failed; select and copy manually", "error");
  }
}

export function closeModal() {
  const root = document.getElementById("modal-root");
  if (root) root.innerHTML = "";
}

export function openModal({ title, bodyHTML, footerHTML = "", onMount = null }) {
  const root = document.getElementById("modal-root");
  if (!root) return;
  root.innerHTML = `
    <div class="modal-backdrop" role="dialog" aria-modal="true" aria-label="${escapeHTML(title)}">
      <div class="modal">
        <div class="modal-header">
          <h3 class="modal-title">${escapeHTML(title)}</h3>
          <button type="button" class="btn btn-sm" data-modal-close aria-label="Close">${icons.x()}</button>
        </div>
        <div class="modal-body">${bodyHTML}</div>
        ${footerHTML ? `<div class="modal-footer">${footerHTML}</div>` : ""}
      </div>
    </div>
  `;
  root.querySelector("[data-modal-close]")?.addEventListener("click", closeModal);
  root.querySelector(".modal-backdrop")?.addEventListener("click", (e) => {
    if (e.target.classList.contains("modal-backdrop")) closeModal();
  });
  if (typeof onMount === "function") {
    onMount(root);
  }
}

export function openConfirmDialog({ title, message, confirmLabel = "Confirm", danger = false, onConfirm }) {
  openModal({
    title,
    bodyHTML: `<p style="margin:0;color:var(--text-muted);">${escapeHTML(message)}</p>`,
    footerHTML: `
      <button type="button" class="btn" data-modal-cancel>Cancel</button>
      <button type="button" class="btn ${danger ? "btn-danger" : "btn-primary"}" data-modal-confirm>${escapeHTML(confirmLabel)}</button>
    `,
    onMount: (root) => {
      root.querySelector("[data-modal-cancel]")?.addEventListener("click", closeModal);
      const btn = root.querySelector("[data-modal-confirm]");
      btn?.addEventListener("click", async () => {
        btn.disabled = true;
        try {
          await onConfirm();
          closeModal();
        } catch (err) {
          btn.disabled = false;
          showToast(err.message || "Action failed", "error");
        }
      });
    },
  });
}

export function renderLoading(label = "Loading...") {
  return `<div class="card empty-state">${escapeHTML(label)}</div>`;
}

export function renderError(message) {
  return `<div class="alert alert-error">${escapeHTML(message)}</div>`;
}

export function renderEmpty(title, subtitle = "") {
  return `
    <div class="empty-state">
      <div style="font-weight:500;color:var(--text);margin-bottom:4px;">${escapeHTML(title)}</div>
      ${subtitle ? `<div style="font-size:12.5px;">${escapeHTML(subtitle)}</div>` : ""}
    </div>
  `;
}

export function renderAdminTokenPrompt(container, { title, description, errorMessage = "", onSubmit }) {
  container.innerHTML = `
    <div class="card" style="max-width:520px;">
      <div class="card-header">
        <div>
          <h2 class="card-title">${escapeHTML(title || "Admin Token Required")}</h2>
          <div style="font-size:12.5px;color:var(--text-muted);margin-top:4px;">
            ${escapeHTML(description || "Enter HEDWIG_ADMIN_TOKEN to unlock administrative controls for this session.")}
          </div>
        </div>
      </div>
      ${errorMessage ? `<div class="alert alert-danger" style="margin-bottom:12px;">${escapeHTML(errorMessage)}</div>` : ""}
      <form id="admin-token-form">
        <div class="form-group">
          <label class="form-label" for="admin-token-input">Admin Token</label>
          <input class="input mono" id="admin-token-input" type="password" autocomplete="off" placeholder="HEDWIG_ADMIN_TOKEN" required />
        </div>
        <button type="submit" class="btn btn-primary">Unlock Admin Access</button>
      </form>
    </div>
  `;
  container.querySelector("#admin-token-form")?.addEventListener("submit", (e) => {
    e.preventDefault();
    const val = container.querySelector("#admin-token-input")?.value?.trim() || "";
    if (!val) return;
    if (typeof onSubmit === "function") {
      onSubmit(val);
    }
  });
}
