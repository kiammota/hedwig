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
  const meta = wa.meta || {
    enabled: wa.sending_enabled,
    webhooks_enabled: wa.webhooks_enabled,
    phone_number_id: wa.phone_number_id,
    waba_id: wa.waba_id,
    api_version: wa.api_version,
  };
  const evo = wa.evolution || {};
  const byStatus = overview.deliveries?.by_status || {};
  const items = Array.isArray(delivRes?.items) ? delivRes.items : [];

  container.innerHTML = `
    <div class="grid grid-2" style="margin-bottom:16px;">
      <div class="card">
        <div class="card-header">
          <h2 class="card-title">Meta Cloud API (Official)</h2>
          ${wa.default_provider === "meta" ? `<span class="badge badge-info">Default</span>` : ""}
        </div>
        <div class="kv-list">
          <div class="kv-key">Sending Status</div>
          <div class="kv-val">${statusBadge(meta.enabled ? "enabled" : "disabled")}</div>
          <div class="kv-key">Webhook Receiver</div>
          <div class="kv-val">${statusBadge(meta.webhooks_enabled ? "enabled" : "disabled")}</div>
          <div class="kv-key">Phone Number ID</div>
          <div class="kv-val mono">${escapeHTML(meta.phone_number_id || "Not configured")}</div>
          <div class="kv-key">WABA ID</div>
          <div class="kv-val mono">${escapeHTML(meta.waba_id || "Not configured")}</div>
          <div class="kv-key">Graph API Version</div>
          <div class="kv-val mono">${escapeHTML(meta.api_version || "—")}</div>
          <div class="kv-key">Default Template</div>
          <div class="kv-val mono">${escapeHTML(meta.default_template ? `${meta.default_template} (${meta.default_language || "en_US"})` : "Not set")}</div>
        </div>
      </div>

      <div class="card">
        <div class="card-header">
          <h2 class="card-title">Evolution API v2</h2>
          <div style="display:flex;gap:6px;align-items:center;">
            ${wa.default_provider === "evolution" ? `<span class="badge badge-info">Default</span>` : ""}
            <span class="badge badge-warning">Unofficial connection</span>
          </div>
        </div>
        <div class="kv-list">
          <div class="kv-key">Sending Status</div>
          <div class="kv-val">${statusBadge(evo.enabled ? "enabled" : "disabled")}</div>
          <div class="kv-key">Connection State</div>
          <div class="kv-val">
            ${
              evo.enabled
                ? `${statusBadge(evo.connection_open ? "active" : evo.connection_known ? "failed" : "pending")} <span class="mono" style="margin-left:6px;">${escapeHTML(evo.connection_state || "unknown")}</span>`
                : `<span style="color:var(--text-dim);">Not configured</span>`
            }
          </div>
          <div class="kv-key">Last Check</div>
          <div class="kv-val">${evo.last_check ? formatDate(evo.last_check) : "—"}</div>
          <div class="kv-key">Webhook Receiver</div>
          <div class="kv-val">${statusBadge(evo.webhooks_enabled ? "enabled" : "disabled")}</div>
          <div class="kv-key">Installation Defaults</div>
          <div class="kv-val">${wa.allow_defaults ? "Enabled (built-in message)" : "Disabled"}</div>
        </div>
        <div style="margin-top:12px;font-size:12px;color:var(--text-muted);line-height:1.45;">
          Unofficial connection: Evolution API uses the WhatsApp Web protocol, which is not supported by Meta and may lead to number restriction. Recommended for development, internal tools, and low volume.
        </div>
      </div>
    </div>

    <div class="card" style="margin-bottom:16px;">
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
                    <th>Provider</th>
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
                      <td class="mono">${escapeHTML(d.provider || "—")}</td>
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
