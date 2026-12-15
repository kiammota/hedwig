import { api } from "../api.js";
import { escapeHTML, formatDate, renderError, renderLoading, statusBadge } from "../components.js";

const STATUS_ORDER = ["pending", "accepted", "sent", "delivered", "read", "failed", "reported"];

function providerName(provider) {
  const key = String(provider || "").trim().toLowerCase();
  const names = {
    meta: "Meta Cloud API",
    evolution: "Evolution API",
    none: "None",
  };
  return names[key] || (key ? escapeHTML(provider) : "None");
}

function channelState(enabled, detail = "") {
  const state = enabled ? "Enabled" : "Disabled";
  return `
    <span class="dashboard-state ${enabled ? "is-enabled" : "is-disabled"}">
      <span class="dashboard-dot" aria-hidden="true"></span>${state}
    </span>
    ${detail ? `<span class="dashboard-detail">${escapeHTML(detail)}</span>` : ""}
  `;
}

export async function renderDashboardPage(container) {
  container.innerHTML = renderLoading("Loading overview...");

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
  const recentIssues = Array.isArray(deliv.recent_failures) ? deliv.recent_failures : [];

  const failedCount = Number(byStatus.failed ?? 0);
  const reportedCount = Number(byStatus.reported ?? 0);
  const issueCount = failedCount + reportedCount;
  const storageAvailable = Boolean(st.storage_ok);
  const defaultProvider = String(wa.default_provider || "none").trim().toLowerCase();
  const metaEnabled = Boolean(meta.enabled);
  const evoEnabled = Boolean(evo.enabled);
  const emailEnabled = Boolean(email.enabled);

  const attention = [];
  if (evoEnabled && evo.connection_known && !evo.connection_open) {
    attention.push(`Evolution API is disconnected (${evo.connection_state || "unknown"}).`);
  }
  if (metaEnabled && !meta.webhooks_enabled) {
    attention.push("Meta webhooks are disabled; delivery status updates may be unavailable.");
  }
  if (!wa.sending_enabled && !emailEnabled) {
    attention.push("No outbound delivery channel is enabled.");
  }

  const evoConnection = !evoEnabled
    ? "Not configured"
    : evo.connection_open
      ? "Connected"
      : evo.connection_known
        ? (evo.connection_state || "Disconnected")
        : "Connection status unknown";

  container.innerHTML = `
    <div class="dashboard">
      <section class="dashboard-overview" aria-label="Installation overview">
        <div class="dashboard-stat">
          <span class="dashboard-label">Storage</span>
          <strong class="dashboard-value">${storageAvailable ? "Available" : "Unavailable"}</strong>
          <span class="dashboard-meta">${escapeHTML(st.app_version ? `v${st.app_version}` : "Version unknown")}</span>
        </div>
        <div class="dashboard-stat">
          <span class="dashboard-label">Services</span>
          <strong class="dashboard-value">${escapeHTML(svcs.active ?? 0)} <span>/ ${escapeHTML(svcs.total ?? 0)}</span></strong>
          <span class="dashboard-meta">Active / registered</span>
        </div>
        <div class="dashboard-stat">
          <span class="dashboard-label">Templates</span>
          <strong class="dashboard-value">${escapeHTML(tmpl.templates ?? 0)}</strong>
          <span class="dashboard-meta">${escapeHTML(tmpl.locales ?? 0)} locales · ${escapeHTML(tmpl.services ?? 0)} template services</span>
        </div>
        <div class="dashboard-stat">
          <span class="dashboard-label">Deliveries</span>
          <strong class="dashboard-value">${escapeHTML(deliv.total ?? 0)}</strong>
          <span class="dashboard-meta">${escapeHTML(issueCount)} failed or reported</span>
        </div>
      </section>

      ${attention.length ? `
        <section class="dashboard-notices" aria-label="Configuration notices">
          ${attention.map((item) => `<p>${escapeHTML(item)}</p>`).join("")}
        </section>
      ` : ""}

      <div class="dashboard-columns">
        <section class="dashboard-section">
          <header class="dashboard-section-header">
            <h2>Delivery channels</h2>
            <a href="#/whatsapp">Configuration</a>
          </header>
          <div class="dashboard-channel-list">
            <div class="dashboard-channel">
              <div>
                <strong>WhatsApp · Meta</strong>
                ${defaultProvider === "meta" ? '<span class="dashboard-default">Default</span>' : ""}
              </div>
              <div>${channelState(metaEnabled, metaEnabled ? "Official API" : "Not configured")}</div>
            </div>
            <div class="dashboard-channel">
              <div>
                <strong>WhatsApp · Evolution</strong>
                ${defaultProvider === "evolution" ? '<span class="dashboard-default">Default</span>' : ""}
              </div>
              <div>${channelState(evoEnabled, evoConnection)}</div>
            </div>
            <div class="dashboard-channel">
              <div><strong>Email · SMTP</strong></div>
              <div>${channelState(emailEnabled, emailEnabled ? "Configured" : "Not configured")}</div>
            </div>
          </div>
          <p class="dashboard-provider">Default WhatsApp provider: <strong>${providerName(defaultProvider)}</strong></p>
        </section>

        <section class="dashboard-section">
          <header class="dashboard-section-header">
            <h2>Delivery status</h2>
            <a href="#/deliveries">All deliveries</a>
          </header>
          <div class="dashboard-status-grid">
            ${STATUS_ORDER.map((status) => `
              <div class="dashboard-status-item">
                <span>${escapeHTML(status)}</span>
                <strong>${escapeHTML(byStatus[status] ?? 0)}</strong>
              </div>
            `).join("")}
          </div>
        </section>
      </div>

      <section class="dashboard-section dashboard-issues">
        <header class="dashboard-section-header">
          <h2>Recent delivery issues</h2>
          <a href="#/deliveries">View all</a>
        </header>
        ${recentIssues.length === 0
          ? '<p class="dashboard-empty">No failed or reported deliveries.</p>'
          : `
            <div class="table-wrap">
              <table class="table">
                <thead>
                  <tr>
                    <th>Delivery</th>
                    <th>Service</th>
                    <th>Channel</th>
                    <th>Recipient</th>
                    <th>Status</th>
                    <th>Updated</th>
                  </tr>
                </thead>
                <tbody>
                  ${recentIssues.map((delivery) => `
                    <tr>
                      <td class="mono"><a href="#/deliveries?q=${encodeURIComponent(delivery.delivery_id)}">${escapeHTML(delivery.delivery_id)}</a></td>
                      <td>${escapeHTML(delivery.service)}</td>
                      <td>${escapeHTML(delivery.channel)}</td>
                      <td class="mono">${escapeHTML(delivery.recipient_masked || "—")}</td>
                      <td>${statusBadge(delivery.status)}</td>
                      <td>${formatDate(delivery.updated_at)}</td>
                    </tr>
                  `).join("")}
                </tbody>
              </table>
            </div>
          `
        }
      </section>
    </div>
  `;
}
