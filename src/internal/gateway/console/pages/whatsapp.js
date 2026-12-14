import { api } from "../api.js";
import { escapeHTML, formatDate, renderEmpty, renderError, renderLoading, statusBadge } from "../components.js";

const WA_STATUSES = ["pending", "accepted", "sent", "delivered", "read", "failed", "reported"];

export async function renderWhatsAppPage(container) {
  container.innerHTML = renderLoading("Loading WhatsApp status...");

  let overview;
  let delivRes;
  try {
    [overview, delivRes] = await Promise.all([
      api.overview(),
      api.listDeliveries({ channel: "whatsapp", page: 1, page_size: 15 }),
    ]);
  } catch (err) {
    container.innerHTML = renderError(err.message || "Failed to load WhatsApp overview");
    return;
  }

  const wa = overview.whatsapp || {};
  const byStatus = overview.deliveries?.by_status || {};
  const items = Array.isArray(delivRes?.items) ? delivRes.items : [];

  container.innerHTML = `
    <div class="grid grid-2" style="margin-bottom:16px;">
      <div class="card">
        <div class="card-header">
          <h2 class="card-title">Cloud API Configuration</h2>
        </div>
        <div class="kv-list">
          <div class="kv-key">Sending Status</div>
          <div class="kv-val">${statusBadge(wa.sending_enabled ? "enabled" : "disabled")}</div>
          <div class="kv-key">Webhook Receiver</div>
          <div class="kv-val">${statusBadge(wa.webhooks_enabled ? "enabled" : "disabled")}</div>
          <div class="kv-key">Phone Number ID</div>
          <div class="kv-val mono">${escapeHTML(wa.phone_number_id || "Not configured")}</div>
          <div class="kv-key">WABA ID</div>
          <div class="kv-val mono">${escapeHTML(wa.waba_id || "Not configured")}</div>
          <div class="kv-key">Graph API Version</div>
          <div class="kv-val mono">${escapeHTML(wa.api_version || "—")}</div>
        </div>
      </div>

      <div class="card">
        <div class="card-header">
          <h2 class="card-title">Delivery Status Distribution (All Channels)</h2>
        </div>
        <div class="grid grid-4" style="gap:8px;">
          ${WA_STATUSES.map((s) => `
            <div style="background:var(--bg);border:1px solid var(--border);border-radius:var(--radius-sm);padding:8px 10px;">
              <div style="margin-bottom:4px;">${statusBadge(s)}</div>
              <div style="font-size:16px;font-weight:600;">${escapeHTML(byStatus[s] ?? 0)}</div>
            </div>
          `).join("")}
        </div>
      </div>
    </div>

    <div class="card">
      <div class="card-header">
        <h2 class="card-title">Recent WhatsApp Deliveries</h2>
        <a class="btn btn-sm" href="#/deliveries?channel=whatsapp">Open in Deliveries</a>
      </div>
      ${
        items.length === 0
          ? renderEmpty("No WhatsApp deliveries recorded", "WhatsApp deliveries will appear here once sent.")
          : `
            <div class="table-wrap">
              <table class="table">
                <thead>
                  <tr>
                    <th>Delivery ID</th>
                    <th>Service</th>
                    <th>Template</th>
                    <th>Locale</th>
                    <th>Recipient</th>
                    <th>Status</th>
                    <th>Error</th>
                    <th>Updated</th>
                  </tr>
                </thead>
                <tbody>
                  ${items.map((d) => `
                    <tr>
                      <td class="mono"><a href="#/deliveries?q=${encodeURIComponent(d.delivery_id)}">${escapeHTML(d.delivery_id)}</a></td>
                      <td>${escapeHTML(d.service)}</td>
                      <td>${escapeHTML(d.template)}</td>
                      <td class="mono">${escapeHTML(d.locale)}</td>
                      <td class="mono">${escapeHTML(d.recipient_masked || "—")}</td>
                      <td>${statusBadge(d.status)}</td>
                      <td class="mono">${d.error_code != null ? escapeHTML(d.error_code) : "—"}</td>
                      <td>${formatDate(d.updated_at)}</td>
                    </tr>
                  `).join("")}
                </tbody>
              </table>
            </div>
          `
      }
    </div>
  `;
}
