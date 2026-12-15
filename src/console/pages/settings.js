import { ApiError, api } from "../api.js";
import { setAdminToken } from "../auth.js";
import { copyToClipboard, escapeHTML, renderAdminTokenPrompt, renderError, renderLoading, statusBadge } from "../components.js";
import { icons } from "../icons.js";

export async function renderSettingsPage(container) {
  container.innerHTML = renderLoading("Loading installation diagnostics...");

  let data;
  try {
    data = await api.settings();
  } catch (err) {
    if (err instanceof ApiError && (err.status === 403 || err.status === 401)) {
      renderAdminTokenPrompt(container, {
        title: "Admin Token Required",
        description: "Viewing installation paths, operational limits, and diagnostics requires HEDWIG_ADMIN_TOKEN.",
        errorMessage: err.status === 401 ? err.message : "",
        onSubmit: (tok) => {
          setAdminToken(tok);
          renderSettingsPage(container);
        },
      });
      return;
    }
    container.innerHTML = renderError(err.message || "Failed to load settings");
    return;
  }

  const limits = data.limits || {};
  const wa = data.whatsapp || {};
  const meta = wa.meta || {
    enabled: wa.sending_enabled,
    webhooks_enabled: wa.webhooks_enabled,
    phone_number_id: wa.phone_number_id,
  };
  const evo = wa.evolution || {};
  const email = data.email || {};
  const notes = data.management_notes || {};
  const mutable = Array.isArray(notes.mutable_via_console) ? notes.mutable_via_console : [];
  const envOnly = Array.isArray(notes.requires_env_or_restart) ? notes.requires_env_or_restart : [];
  const testSendCmd = "hedwig test-send --to +5511999999999";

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
          <div class="kv-key">Default WhatsApp Provider</div>
          <div class="kv-val mono">${escapeHTML(wa.default_provider || "none")}${wa.provider_source ? ` (${escapeHTML(wa.provider_source)})` : ""}</div>
          <div class="kv-key">Meta Cloud API</div>
          <div class="kv-val">${statusBadge(meta.enabled ? "enabled" : "disabled")} ${meta.phone_number_id ? `<span class="mono" style="margin-left:6px;">${escapeHTML(meta.phone_number_id)}</span>` : ""}</div>
          <div class="kv-key">Evolution API v2</div>
          <div class="kv-val">${statusBadge(evo.enabled ? "enabled" : "disabled")} ${evo.enabled ? `<span class="badge badge-warning" style="margin-left:6px;">Unofficial</span>` : ""}</div>
          <div class="kv-key">Email (SMTP)</div>
          <div class="kv-val">${statusBadge(email.enabled ? "enabled" : "disabled")} ${email.host ? `<span class="mono" style="margin-left:6px;">${escapeHTML(email.host)}:${escapeHTML(email.port)} (${escapeHTML(email.security || "—")})</span>` : ""}</div>
        </div>
      </div>
    </div>

    <div class="grid grid-2" style="margin-bottom:16px;">
      <div class="card">
        <div class="card-header">
          <h2 class="card-title">Operational Limits</h2>
        </div>
        <div class="kv-list">
          <div class="kv-key">Code Length (characters)</div>
          <div class="kv-val mono">${escapeHTML(data.code_generation?.min_characters ?? 1)}–${escapeHTML(data.code_generation?.max_characters ?? 256)}</div>
          <div class="kv-key">Maximum Regex Size</div>
          <div class="kv-val mono">${escapeHTML(data.code_generation?.max_regex_bytes ?? 1024)} bytes</div>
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
          <div class="kv-key">Evolution Max Sends / Minute</div>
          <div class="kv-val mono">${escapeHTML(limits.evolution_max_per_minute ?? 30)}</div>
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

    <div class="card">
      <div class="card-header">
        <h2 class="card-title">Provider Setup Checklist &amp; Test Send</h2>
      </div>
      <div class="grid grid-2" style="margin-bottom:14px;">
        <div>
          <div style="font-size:12.5px;font-weight:600;margin-bottom:6px;">Meta Cloud API (Production)</div>
          <ul style="margin:0;padding-left:18px;color:var(--text-muted);font-size:13px;">
            <li>Set <span class="mono">HEDWIG_WHATSAPP_ACCESS_TOKEN</span> and <span class="mono">HEDWIG_WHATSAPP_PHONE_NUMBER_ID</span></li>
            <li>Optional defaults: <span class="mono">HEDWIG_WHATSAPP_META_DEFAULT_TEMPLATE</span> &amp; <span class="mono">HEDWIG_WHATSAPP_META_DEFAULT_LANGUAGE</span></li>
            <li>Webhooks: set <span class="mono">HEDWIG_WHATSAPP_APP_SECRET</span> &amp; <span class="mono">HEDWIG_WHATSAPP_VERIFY_TOKEN</span></li>
          </ul>
        </div>
        <div>
          <div style="font-size:12.5px;font-weight:600;margin-bottom:6px;">Evolution API v2 (Dev / Internal)</div>
          <ul style="margin:0;padding-left:18px;color:var(--text-muted);font-size:13px;">
            <li>Set <span class="mono">HEDWIG_EVOLUTION_URL</span>, <span class="mono">HEDWIG_EVOLUTION_API_KEY</span> (instance key), and <span class="mono">HEDWIG_EVOLUTION_INSTANCE</span></li>
            <li>Optional webhooks: <span class="mono">HEDWIG_EVOLUTION_WEBHOOK_SECRET</span> (<span class="mono">POST /hedwig/webhooks/evolution</span>)</li>
            <li>Built-in verification message works without per-service template files</li>
          </ul>
        </div>
      </div>
      <div style="font-size:12px;color:var(--text-muted);margin-bottom:6px;">Verify delivery from the terminal before calling the HTTP API:</div>
      <div class="secret-box">
        <div class="secret-row">
          <span class="mono" style="font-size:12.5px;">${escapeHTML(testSendCmd)}</span>
          <button type="button" class="btn btn-sm" id="copy-test-send">${icons.copy()} Copy</button>
        </div>
      </div>
    </div>
  `;

  container.querySelector("#copy-test-send")?.addEventListener("click", () => copyToClipboard(testSendCmd));
}
