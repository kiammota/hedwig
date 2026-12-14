import { api } from "../api.js";
import { escapeHTML, formatDate, renderEmpty, renderError, renderLoading, statusBadge } from "../components.js";

const STATUS_ORDER = ["pending", "accepted", "sent", "delivered", "read", "failed", "reported"];

export async function renderDashboardPage(container) {
  container.innerHTML = renderLoading("Loading installation overview...");

  let data;
  try {
    data = await api.overview();
  } catch (err) {
    container.innerHTML = renderError(err.message || "Failed to load overview");
    return;
  }

  const st = data.status || {};
  const svcs = data.services || {};
  const tmpl = data.templates || {};
  const wa = data.whatsapp || {};
  const meta = wa.meta || {
    enabled: wa.sending_enabled,
    webhooks_enabled: wa.webhooks_enabled,
    phone_number_id: wa.phone_number_id,
    api_version: wa.api_version,
  };
  const evo = wa.evolution || {};
  const email = data.email || {};
  const deliv = data.deliveries || {};
  const byStatus = deliv.by_status || {};
  const recentFails = Array.isArray(deliv.recent_failures) ? deliv.recent_failures : [];

  const attention = [];
  if (evo.enabled && evo.connection_known && !evo.connection_open) {
    attention.push(`Evolution connection is ${evo.connection_state || "down"} — scan QR / reconnect in Evolution API.`);
  }
  if (meta.enabled && !meta.webhooks_enabled) {
    attention.push("Meta Cloud API is enabled without webhooks (delivery tracking off).");
  }
  if (!wa.sending_enabled && !email.enabled) {
    attention.push("No outbound delivery channels are configured.");
  }

  container.innerHTML = `
    <div class="grid grid-4" style="margin-bottom:16px;">
      <div class="card stat-card">
        <span class="stat-label">API &amp; Storage</span>
        <div class="stat-value" style="display:flex;align-items:center;gap:8px;font-size:18px;">
          ${statusBadge(st.storage_ok ? "active" : "failed")}
          <span>${st.storage_ok ? "Healthy" : "Degraded"}</span>
        </div>
        <span class="stat-sub">Version ${escapeHTML(st.app_version || "dev")}</span>
      </div>
      <div class="card stat-card">
        <span class="stat-label">Services</span>
        <div class="stat-value">${escapeHTML(svcs.active ?? 0)} / ${escapeHTML(svcs.total ?? 0)}</div>
        <span class="stat-sub">Active / Total registered</span>
      </div>
      <div class="card stat-card">
        <span class="stat-label">Templates</span>
        <div class="stat-value">${escapeHTML(tmpl.templates ?? 0)}</div>
        <span class="stat-sub">${escapeHTML(tmpl.locales ?? 0)} locales across ${escapeHTML(tmpl.services ?? 0)} services</span>
      </div>
      <div class="card stat-card">
        <span class="stat-label">Total Deliveries</span>
        <div class="stat-value">${escapeHTML(deliv.total ?? 0)}</div>
        <span class="stat-sub">${escapeHTML((byStatus.failed || 0) + (byStatus.reported || 0))} failed or reported</span>
      </div>
    </div>

    ${
      attention.length > 0
        ? `<div class="alert alert-error" style="margin-bottom:16px;">
            <strong>Needs attention:</strong> ${attention.map((item) => escapeHTML(item)).join(" • ")}
          </div>`
        : ""
    }

    <div class="grid grid-2" style="margin-bottom:16px;">
      <div class="card">
        <div class="card-header">
          <h2 class="card-title">Channel &amp; Provider Integrations</h2>
          <a class="btn btn-sm" href="#/whatsapp">WhatsApp details</a>
        </div>
        <div class="kv-list">
          <div class="kv-key">Default WhatsApp Provider</div>
          <div class="kv-val mono">${escapeHTML(wa.default_provider || "none")}${wa.provider_source ? ` <span style="color:var(--text-dim);">(${escapeHTML(wa.provider_source)})</span>` : ""}</div>
          <div class="kv-key">WhatsApp (Meta Official)</div>
          <div class="kv-val">${statusBadge(meta.enabled ? "enabled" : "disabled")} ${meta.phone_number_id ? `<span class="mono" style="margin-left:6px;">${escapeHTML(meta.phone_number_id)}</span>` : ""}</div>
          <div class="kv-key">WhatsApp (Evolution API)</div>
          <div class="kv-val">
            ${statusBadge(evo.enabled ? "enabled" : "disabled")}
            ${evo.enabled ? `<span class="badge badge-warning" style="margin-left:6px;">Unofficial connection</span>` : ""}
            ${
              evo.enabled && evo.connection_known
                ? `<span class="mono" style="margin-left:6px;">state: ${escapeHTML(evo.connection_state || "unknown")}</span>`
                : ""
            }
          </div>
          ${
            evo.enabled && evo.last_check
              ? `<div class="kv-key">Evolution Last Check</div><div class="kv-val">${formatDate(evo.last_check)}</div>`
              : ""
          }
          <div class="kv-key">Email (SMTP)</div>
          <div class="kv-val">${statusBadge(email.enabled ? "enabled" : "disabled")} ${email.host ? `<span class="mono" style="margin-left:6px;">${escapeHTML(email.host)}:${escapeHTML(email.port)}</span>` : ""}</div>
        </div>
      </div>

      <div class="card">
        <div class="card-header">
          <h2 class="card-title">Delivery Status Breakdown</h2>
          <a class="btn btn-sm" href="#/deliveries">View all</a>
        </div>
        <div class="grid grid-4" style="gap:8px;">
          ${STATUS_ORDER.map((s) => `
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
        <h2 class="card-title">Recent Failures &amp; Reported Deliveries</h2>
        <a class="btn btn-sm" href="#/deliveries?status=failed">Filter failed</a>
      </div>
      ${
        recentFails.length === 0
          ? renderEmpty("No recent delivery failures", "Failed or reported deliveries will appear here.")
          : `
            <div class="table-wrap">
              <table class="table">
                <thead>
                  <tr>
                    <th>Delivery ID</th>
                    <th>Service</th>
                    <th>Channel</th>
                    <th>Provider</th>
                    <th>Recipient</th>
                    <th>Status</th>
                    <th>Error Code</th>
                    <th>Updated</th>
                  </tr>
                </thead>
                <tbody>
                  ${recentFails.map((d) => `
                    <tr>
                      <td class="mono"><a href="#/deliveries?q=${encodeURIComponent(d.delivery_id)}">${escapeHTML(d.delivery_id)}</a></td>
                      <td>${escapeHTML(d.service)}</td>
                      <td>${escapeHTML(d.channel)}</td>
                      <td class="mono">${escapeHTML(d.provider || "—")}</td>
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
