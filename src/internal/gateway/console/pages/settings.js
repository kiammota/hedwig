import { api } from "../api.js";
import { escapeHTML, renderError, renderLoading, statusBadge } from "../components.js";

export async function renderSettingsPage(container) {
  container.innerHTML = renderLoading("Loading installation diagnostics...");

  let data;
  try {
    data = await api.settings();
  } catch (err) {
    container.innerHTML = renderError(err.message || "Failed to load settings");
    return;
  }

  const limits = data.limits || {};
  const wa = data.whatsapp || {};
  const email = data.email || {};
  const notes = data.management_notes || {};
  const mutable = Array.isArray(notes.mutable_via_console) ? notes.mutable_via_console : [];
  const envOnly = Array.isArray(notes.requires_env_or_restart) ? notes.requires_env_or_restart : [];

  container.innerHTML = `
    <div class="grid grid-2" style="margin-bottom:16px;">
      <div class="card">
        <div class="card-header">
          <h2 class="card-title">Installation &amp; Paths</h2>
        </div>
        <div class="kv-list">
          <div class="kv-key">App Version</div>
          <div class="kv-val mono">${escapeHTML(data.app_version || "dev")}</div>
          <div class="kv-key">Console Auth</div>
          <div class="kv-val">${statusBadge(data.console_auth_enabled ? "enabled" : "disabled")}</div>
          <div class="kv-key">Config Source</div>
          <div class="kv-val">${escapeHTML(data.config_source || "—")}</div>
          <div class="kv-key">Config Path</div>
          <div class="kv-val mono">${escapeHTML(data.config_path || "—")}</div>
          <div class="kv-key">Templates Dir</div>
          <div class="kv-val mono">${escapeHTML(data.templates_dir || "—")} (${data.templates_dir_exists ? "exists" : "missing"})</div>
        </div>
      </div>

      <div class="card">
        <div class="card-header">
          <h2 class="card-title">Channel Environment Status</h2>
        </div>
        <div class="kv-list">
          <div class="kv-key">WhatsApp Sending</div>
          <div class="kv-val">${statusBadge(wa.sending_enabled ? "enabled" : "disabled")}</div>
          <div class="kv-key">WhatsApp Webhooks</div>
          <div class="kv-val">${statusBadge(wa.webhooks_enabled ? "enabled" : "disabled")}</div>
          <div class="kv-key">Phone Number ID</div>
          <div class="kv-val mono">${escapeHTML(wa.phone_number_id || "—")}</div>
          <div class="kv-key">Email (SMTP)</div>
          <div class="kv-val">${statusBadge(email.enabled ? "enabled" : "disabled")} ${email.host ? `<span class="mono" style="margin-left:6px;">${escapeHTML(email.host)}:${escapeHTML(email.port)} (${escapeHTML(email.security || "—")})</span>` : ""}</div>
        </div>
      </div>
    </div>

    <div class="grid grid-2">
      <div class="card">
        <div class="card-header">
          <h2 class="card-title">Operational Limits</h2>
        </div>
        <div class="kv-list">
          <div class="kv-key">Code Digits (min / max)</div>
          <div class="kv-val mono">${escapeHTML(limits.min_digits)} / ${escapeHTML(limits.max_digits)}</div>
          <div class="kv-key">Max Owner Length</div>
          <div class="kv-val mono">${escapeHTML(limits.max_owner_length)}</div>
          <div class="kv-key">Max Validation Attempts</div>
          <div class="kv-val mono">${escapeHTML(limits.max_attempts)}</div>
          <div class="kv-key">Default / Max Expiration (s)</div>
          <div class="kv-val mono">${escapeHTML(limits.default_expiration_seconds)} / ${escapeHTML(limits.max_expiration_seconds)}</div>
          <div class="kv-key">Max Body Bytes</div>
          <div class="kv-val mono">${escapeHTML(limits.max_body_bytes)}</div>
          <div class="kv-key">Send Cooldown (s)</div>
          <div class="kv-val mono">${escapeHTML(limits.send_cooldown_seconds)}</div>
          <div class="kv-key">Max Sends / Recipient / Hour</div>
          <div class="kv-val mono">${escapeHTML(limits.send_max_per_recipient_per_hour)}</div>
        </div>
      </div>

      <div class="card">
        <div class="card-header">
          <h2 class="card-title">Configuration Scope</h2>
        </div>
        <div style="margin-bottom:14px;">
          <div style="font-size:12px;font-weight:600;color:var(--text);margin-bottom:6px;">Mutable via Web Console</div>
          <ul style="margin:0;padding-left:18px;color:var(--text-muted);font-size:13px;">
            ${mutable.map((m) => `<li style="margin-bottom:4px;">${escapeHTML(m)}</li>`).join("")}
          </ul>
        </div>
        <div>
          <div style="font-size:12px;font-weight:600;color:var(--text);margin-bottom:6px;">Managed via Environment / Restart</div>
          <ul style="margin:0;padding-left:18px;color:var(--text-muted);font-size:13px;">
            ${envOnly.map((e) => `<li style="margin-bottom:4px;">${escapeHTML(e)}</li>`).join("")}
          </ul>
        </div>
      </div>
    </div>
  `;
}
