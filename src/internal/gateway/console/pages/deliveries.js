import { api } from "../api.js";
import {
  escapeHTML,
  formatDate,
  openModal,
  renderEmpty,
  renderError,
  renderLoading,
  statusBadge,
} from "../components.js";

export async function renderDeliveriesPage(container, initialQuery = {}) {
  const filters = {
    service: initialQuery.service || "",
    channel: initialQuery.channel || "",
    status: initialQuery.status || "",
    q: initialQuery.q || "",
    page: Number(initialQuery.page) || 1,
    page_size: 20,
  };

  let services = [];
  try {
    const svcRes = await api.listServices();
    services = Array.isArray(svcRes?.services) ? svcRes.services : [];
  } catch {
    services = [];
  }

  async function loadAndRender() {
    container.innerHTML = `
      <div class="card">
        <div class="card-header">
          <h2 class="card-title">Deliveries</h2>
        </div>
        <form id="deliv-filter-form" class="toolbar">
          <input class="input mono" id="f-query" placeholder="Search delivery_id..." value="${escapeHTML(filters.q)}" style="min-width:210px;" />
          <select class="select" id="f-service">
            <option value="">All services</option>
            ${services.map((s) => `<option value="${escapeHTML(s.service)}" ${filters.service === s.service ? "selected" : ""}>${escapeHTML(s.service)}</option>`).join("")}
          </select>
          <select class="select" id="f-channel">
            <option value="">All channels</option>
            <option value="whatsapp" ${filters.channel === "whatsapp" ? "selected" : ""}>whatsapp</option>
            <option value="email" ${filters.channel === "email" ? "selected" : ""}>email</option>
          </select>
          <select class="select" id="f-status">
            <option value="">All statuses</option>
            ${["pending", "accepted", "sent", "delivered", "read", "failed", "reported"]
              .map((st) => `<option value="${st}" ${filters.status === st ? "selected" : ""}>${st}</option>`)
              .join("")}
          </select>
          <button type="submit" class="btn btn-primary">Filter</button>
          <button type="button" class="btn" id="f-reset">Reset</button>
        </form>
        <div id="deliv-table-area">${renderLoading("Loading deliveries...")}</div>
      </div>
    `;

    const form = container.querySelector("#deliv-filter-form");
    const qInput = container.querySelector("#f-query");
    const svcSelect = container.querySelector("#f-service");
    const chSelect = container.querySelector("#f-channel");
    const stSelect = container.querySelector("#f-status");
    const area = container.querySelector("#deliv-table-area");

    form?.addEventListener("submit", (e) => {
      e.preventDefault();
      filters.q = qInput.value.trim();
      filters.service = svcSelect.value;
      filters.channel = chSelect.value;
      filters.status = stSelect.value;
      filters.page = 1;
      loadAndRender();
    });

    container.querySelector("#f-reset")?.addEventListener("click", () => {
      filters.q = "";
      filters.service = "";
      filters.channel = "";
      filters.status = "";
      filters.page = 1;
      loadAndRender();
    });

    let res;
    try {
      res = await api.listDeliveries(filters);
    } catch (err) {
      area.innerHTML = renderError(err.message || "Failed to load deliveries");
      return;
    }

    const items = Array.isArray(res?.items) ? res.items : [];
    if (items.length === 0) {
      area.innerHTML = renderEmpty("No deliveries match these filters", "Try clearing filters or sending a verification code.");
      return;
    }

    area.innerHTML = `
      <div class="table-wrap">
        <table class="table">
          <thead>
            <tr>
              <th>Delivery ID</th>
              <th>Service</th>
              <th>Channel</th>
              <th>Provider</th>
              <th>Template</th>
              <th>Locale</th>
              <th>Recipient</th>
              <th>Status</th>
              <th>Created</th>
              <th style="text-align:right;">Detail</th>
            </tr>
          </thead>
          <tbody>
            ${items.map((d) => `
              <tr>
                <td class="mono">${escapeHTML(d.delivery_id)}</td>
                <td>${escapeHTML(d.service)}</td>
                <td>${escapeHTML(d.channel)}</td>
                <td class="mono">${escapeHTML(d.provider || "—")}</td>
                <td>${escapeHTML(d.template)}</td>
                <td class="mono">${escapeHTML(d.locale)}</td>
                <td class="mono">${escapeHTML(d.recipient_masked || "—")}</td>
                <td>${statusBadge(d.status)}</td>
                <td>${formatDate(d.created_at)}</td>
                <td style="text-align:right;">
                  <button type="button" class="btn btn-sm" data-delivery-id="${escapeHTML(d.delivery_id)}">Inspect</button>
                </td>
              </tr>
            `).join("")}
          </tbody>
        </table>
      </div>
      <div class="pagination">
        <span>Showing page ${escapeHTML(res.page)} of ${escapeHTML(res.total_pages)} (${escapeHTML(res.total)} total)</span>
        <div style="display:flex;gap:8px;">
          <button type="button" class="btn btn-sm" id="page-prev" ${res.page <= 1 ? "disabled" : ""}>Previous</button>
          <button type="button" class="btn btn-sm" id="page-next" ${res.page >= res.total_pages ? "disabled" : ""}>Next</button>
        </div>
      </div>
    `;

    area.querySelector("#page-prev")?.addEventListener("click", () => {
      if (filters.page > 1) {
        filters.page -= 1;
        loadAndRender();
      }
    });
    area.querySelector("#page-next")?.addEventListener("click", () => {
      if (filters.page < res.total_pages) {
        filters.page += 1;
        loadAndRender();
      }
    });

    area.querySelectorAll("[data-delivery-id]").forEach((btn) => {
      btn.addEventListener("click", async () => {
        const id = btn.dataset.deliveryId;
        openModal({
          title: `Delivery ${id}`,
          bodyHTML: renderLoading("Fetching delivery details..."),
          onMount: async (root) => {
            try {
              const d = await api.getDelivery(id);
              const body = root.querySelector(".modal-body");
              if (!body) return;
              body.innerHTML = `
                <div class="kv-list">
                  <div class="kv-key">Delivery ID</div>
                  <div class="kv-val mono">${escapeHTML(d.delivery_id)}</div>
                  <div class="kv-key">Service</div>
                  <div class="kv-val">${escapeHTML(d.service)}</div>
                  <div class="kv-key">Owner</div>
                  <div class="kv-val mono">${escapeHTML(d.owner)}</div>
                  <div class="kv-key">Channel</div>
                  <div class="kv-val">${escapeHTML(d.channel)}</div>
                  <div class="kv-key">Provider</div>
                  <div class="kv-val mono">${escapeHTML(d.provider || "—")}</div>
                  <div class="kv-key">Template / Locale</div>
                  <div class="kv-val mono">${escapeHTML(d.template)} / ${escapeHTML(d.locale)}</div>
                  <div class="kv-key">Recipient (masked)</div>
                  <div class="kv-val mono">${escapeHTML(d.recipient_masked || "—")}</div>
                  <div class="kv-key">Status</div>
                  <div class="kv-val">${statusBadge(d.status)}</div>
                  <div class="kv-key">Error Code</div>
                  <div class="kv-val mono">${d.error_code != null ? escapeHTML(d.error_code) : "—"}</div>
                  <div class="kv-key">Created At</div>
                  <div class="kv-val">${formatDate(d.created_at)}</div>
                  <div class="kv-key">Updated At</div>
                  <div class="kv-val">${formatDate(d.updated_at)}</div>
                  <div class="kv-key">Expires At</div>
                  <div class="kv-val">${formatDate(d.expires_at)}</div>
                </div>
              `;
            } catch (err) {
              const body = root.querySelector(".modal-body");
              if (body) body.innerHTML = renderError(err.message || "Failed to load delivery");
            }
          },
        });
      });
    });
  }

  await loadAndRender();
}
