import { ApiError, api } from "../api.js";
import { setAdminToken } from "../auth.js";
import {
  copyToClipboard,
  escapeHTML,
  formatDate,
  openConfirmDialog,
  openModal,
  renderAdminTokenPrompt,
  renderEmpty,
  renderError,
  renderLoading,
  showToast,
  statusBadge,
} from "../components.js";
import { icons } from "../icons.js";

function showOneTimeKeyModal(title, serviceName, apiKey) {
  openModal({
    title,
    bodyHTML: `
      <div class="alert alert-info" style="margin-bottom:12px;">
        Copy this API key now. For security, Hedwig stores only a hash and will not show this key again.
      </div>
      <div class="form-group">
        <label class="form-label">Service</label>
        <div class="mono">${escapeHTML(serviceName)}</div>
      </div>
      <div class="secret-box">
        <div class="secret-row">
          <span class="mono" style="word-break:break-all;font-size:12.5px;">${escapeHTML(apiKey)}</span>
          <button type="button" class="btn btn-sm" id="copy-api-key">${icons.copy()} Copy</button>
        </div>
      </div>
    `,
    footerHTML: `<button type="button" class="btn btn-primary" data-modal-done>Done</button>`,
    onMount: (root) => {
      root.querySelector("#copy-api-key")?.addEventListener("click", () => copyToClipboard(apiKey));
      root.querySelector("[data-modal-done]")?.addEventListener("click", () => {
        root.innerHTML = "";
      });
    },
  });
}

function getServiceChannels(templateSummary, waDiag) {
  const badges = [];
  let hasEmail = false;
  let hasWhatsApp = false;
  if (templateSummary && Array.isArray(templateSummary.templates)) {
    for (const t of templateSummary.templates) {
      if (Array.isArray(t.email) && t.email.length > 0) hasEmail = true;
      if (Array.isArray(t.whatsapp) && t.whatsapp.length > 0) hasWhatsApp = true;
    }
  }
  if (hasEmail) {
    badges.push({ label: "email (smtp)", usingDefault: false });
  }
  const provider = templateSummary?.whatsapp_provider || waDiag?.default_provider || "";
  if (hasWhatsApp) {
    badges.push({
      label: provider ? `whatsapp (${provider})` : "whatsapp",
      usingDefault: false,
    });
  } else if (waDiag?.allow_defaults && waDiag?.sending_enabled) {
    badges.push({
      label: provider ? `whatsapp (${provider})` : "whatsapp",
      usingDefault: true,
    });
  }
  return badges;
}

export async function renderServicesPage(container) {
  container.innerHTML = renderLoading("Loading services...");

  let svcRes;
  let tmplRes = { services: [] };
  let overviewRes = null;
  try {
    [svcRes, tmplRes, overviewRes] = await Promise.all([
      api.listServices(),
      api.templates().catch(() => ({ services: [] })),
      api.overview().catch(() => null),
    ]);
  } catch (err) {
    if (err instanceof ApiError && (err.status === 403 || err.status === 401)) {
      renderAdminTokenPrompt(container, {
        title: "Admin Token Required",
        description: "Viewing and managing services requires HEDWIG_ADMIN_TOKEN. Dashboard, WhatsApp, Templates, and Deliveries remain available with your console login.",
        errorMessage: err.status === 401 ? err.message : "",
        onSubmit: (tok) => {
          setAdminToken(tok);
          renderServicesPage(container);
        },
      });
      return;
    }
    container.innerHTML = renderError(err.message || "Failed to load services");
    return;
  }

  const services = Array.isArray(svcRes?.services) ? svcRes.services : [];
  const waDiag = overviewRes?.whatsapp || {};
  const tmplMap = new Map();
  for (const s of tmplRes?.services || []) {
    tmplMap.set(s.service, s);
  }

  container.innerHTML = `
    <div class="card">
      <div class="card-header">
        <div>
          <h2 class="card-title">Registered Services</h2>
          <div style="font-size:12px;color:var(--text-muted);margin-top:2px;">
            Manage API clients, rotate credentials, and inspect configured delivery channels.
          </div>
        </div>
        <button type="button" class="btn btn-primary" id="btn-create-service">${icons.plus()} Create service</button>
      </div>
      ${
        services.length === 0
          ? renderEmpty("No services registered yet", "Create a service to issue a hw_live_ API key.")
          : `
            <div class="table-wrap">
              <table class="table">
                <thead>
                  <tr>
                    <th>Service</th>
                    <th>Description</th>
                    <th>Status</th>
                    <th>Channels &amp; Providers</th>
                    <th>Updated</th>
                    <th style="text-align:right;">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  ${services.map((svc) => {
                    const channels = getServiceChannels(tmplMap.get(svc.service), waDiag);
                    return `
                      <tr>
                        <td class="mono" style="font-weight:500;">${escapeHTML(svc.service)}</td>
                        <td style="color:var(--text-muted);">${escapeHTML(svc.description || "—")}</td>
                        <td>${statusBadge(svc.active ? "active" : "revoked")}</td>
                        <td>
                          ${
                            channels.length > 0
                              ? channels.map((c) => `
                                  <span class="badge badge-info" style="margin-right:4px;">${escapeHTML(c.label)}</span>
                                  ${c.usingDefault ? `<span style="color:var(--text-dim);font-size:11.5px;">using installation default message</span>` : ""}
                                `).join("")
                              : `<span style="color:var(--text-dim);font-size:12px;">None</span>`
                          }
                        </td>
                        <td>${formatDate(svc.updated_at)}</td>
                        <td style="text-align:right;white-space:nowrap;">
                          <button type="button" class="btn btn-sm" data-action="details" data-service="${escapeHTML(svc.service)}">Details</button>
                          ${
                            svc.active
                              ? `
                                <button type="button" class="btn btn-sm" data-action="rotate" data-service="${escapeHTML(svc.service)}">Rotate key</button>
                                <button type="button" class="btn btn-sm btn-danger" data-action="revoke" data-service="${escapeHTML(svc.service)}">Revoke</button>
                              `
                              : ""
                          }
                        </td>
                      </tr>
                    `;
                  }).join("")}
                </tbody>
              </table>
            </div>
          `
      }
    </div>
  `;

  container.querySelector("#btn-create-service")?.addEventListener("click", () => {
    openModal({
      title: "Create Service",
      bodyHTML: `
        <div id="create-svc-error" class="alert alert-error" style="display:none;margin-bottom:12px;"></div>
        <form id="create-svc-form">
          <div class="form-group">
            <label class="form-label" for="svc-slug">Service slug</label>
            <input class="input mono" id="svc-slug" placeholder="e.g. acme-auth" required pattern="[a-z0-9][a-z0-9_-]{0,63}" />
            <div style="font-size:11.5px;color:var(--text-dim);margin-top:4px;">Lowercase letters, digits, hyphens, or underscores.</div>
          </div>
          <div class="form-group">
            <label class="form-label" for="svc-desc">Description (optional)</label>
            <input class="input" id="svc-desc" placeholder="e.g. Production authentication service" maxlength="200" />
          </div>
        </form>
      `,
      footerHTML: `
        <button type="button" class="btn" data-modal-cancel>Cancel</button>
        <button type="button" class="btn btn-primary" data-modal-submit>Create</button>
      `,
      onMount: (root) => {
        root.querySelector("[data-modal-cancel]")?.addEventListener("click", () => (root.innerHTML = ""));
        const submitBtn = root.querySelector("[data-modal-submit]");
        const errBox = root.querySelector("#create-svc-error");
        const slugInput = root.querySelector("#svc-slug");
        const descInput = root.querySelector("#svc-desc");
        const submit = async () => {
          errBox.style.display = "none";
          submitBtn.disabled = true;
          try {
            const res = await api.createService(slugInput.value.trim(), descInput.value.trim());
            await renderServicesPage(container);
            showOneTimeKeyModal("Service Created", res.service?.service || slugInput.value.trim(), res.api_key);
          } catch (err) {
            errBox.textContent = err.message || "Failed to create service";
            errBox.style.display = "block";
            submitBtn.disabled = false;
          }
        };
        submitBtn?.addEventListener("click", submit);
        root.querySelector("#create-svc-form")?.addEventListener("submit", (e) => {
          e.preventDefault();
          submit();
        });
      },
    });
  });

  container.querySelectorAll("[data-action]").forEach((btn) => {
    const action = btn.dataset.action;
    const name = btn.dataset.service;
    const svc = services.find((s) => s.service === name);

    btn.addEventListener("click", () => {
      if (action === "details" && svc) {
        const tmplInfo = tmplMap.get(name);
        const channels = getServiceChannels(tmplInfo, waDiag);
        openModal({
          title: `Service: ${name}`,
          bodyHTML: `
            <div class="kv-list">
              <div class="kv-key">Service Slug</div>
              <div class="kv-val mono">${escapeHTML(svc.service)}</div>
              <div class="kv-key">Status</div>
              <div class="kv-val">${statusBadge(svc.active ? "active" : "revoked")}</div>
              <div class="kv-key">Description</div>
              <div class="kv-val">${escapeHTML(svc.description || "—")}</div>
              <div class="kv-key">Channels &amp; Providers</div>
              <div class="kv-val">${channels.length ? channels.map((c) => `${escapeHTML(c.label)}${c.usingDefault ? " (using installation default message)" : ""}`).join(", ") : "None"}</div>
              <div class="kv-key">Template Count</div>
              <div class="kv-val">${escapeHTML(tmplInfo?.templates?.length ?? 0)}</div>
              <div class="kv-key">Created At</div>
              <div class="kv-val">${formatDate(svc.created_at)}</div>
              <div class="kv-key">Updated At</div>
              <div class="kv-val">${formatDate(svc.updated_at)}</div>
            </div>
          `,
          footerHTML: `<a class="btn btn-sm" href="#/deliveries?service=${encodeURIComponent(name)}" data-goto-deliveries>View deliveries</a>`,
          onMount: (root) => {
            root.querySelector("[data-goto-deliveries]")?.addEventListener("click", () => {
              root.innerHTML = "";
            });
          },
        });
      } else if (action === "rotate") {
        openConfirmDialog({
          title: "Rotate API Key",
          message: `Rotate the API key for "${name}"? The existing key will stop working immediately.`,
          confirmLabel: "Rotate key",
          onConfirm: async () => {
            const res = await api.rotateServiceKey(name);
            await renderServicesPage(container);
            showOneTimeKeyModal("API Key Rotated", name, res.api_key);
          },
        });
      } else if (action === "revoke") {
        openConfirmDialog({
          title: "Revoke Service",
          message: `Revoke "${name}"? All requests using this service's API key will be rejected.`,
          confirmLabel: "Revoke service",
          danger: true,
          onConfirm: async () => {
            await api.revokeService(name);
            showToast(`Service "${name}" revoked`);
            await renderServicesPage(container);
          },
        });
      }
    });
  });
}
