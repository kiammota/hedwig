import { api } from "../api.js";
import { escapeHTML, renderEmpty, renderError, renderLoading } from "../components.js";

const SAMPLE_YAML = `service: alpha
default_locale: en
templates:
  login:
    variables:
      - app_name
    email:
      en:
        from_name: "Alpha"
        subject: "Your {{.app_name}} verification code"
        text: "Use code {{.code}} within {{.expires_in_minutes}} minutes."
    whatsapp:
      en:
        template_name: "auth_code_en"
        language: "en_US"
        code_expiration_minutes: 10
`;

export async function renderTemplatesPage(container) {
  container.innerHTML = renderLoading("Loading template catalog...");

  let data;
  try {
    data = await api.templates();
  } catch (err) {
    container.innerHTML = renderError(err.message || "Failed to load templates");
    return;
  }

  const services = Array.isArray(data?.services) ? data.services : [];

  container.innerHTML = `
    <div class="card" style="margin-bottom:16px;">
      <div class="card-header">
        <div>
          <h2 class="card-title">Configured Template Catalog</h2>
          <div style="font-size:12px;color:var(--text-muted);margin-top:2px;">
            Directory: <span class="mono">${escapeHTML(data?.templates_dir || "—")}</span>
            (${data?.templates_dir_exists ? "mounted" : "not found"}) — read-only inspection
          </div>
        </div>
      </div>
      ${
        services.length === 0
          ? renderEmpty("No service template files loaded", "Place <service>.yaml files in the templates directory and restart Hedwig.")
          : services.map((svc) => `
              <div style="border:1px solid var(--border);border-radius:var(--radius-sm);padding:12px;margin-bottom:12px;">
                <div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:10px;">
                  <div>
                    <strong class="mono">${escapeHTML(svc.service)}</strong>
                    <span style="font-size:12px;color:var(--text-muted);margin-left:8px;">
                      default locale: <span class="mono">${escapeHTML(svc.default_locale)}</span>
                    </span>
                  </div>
                  <span class="badge badge-neutral">${escapeHTML((svc.templates || []).length)} templates</span>
                </div>
                <div class="table-wrap">
                  <table class="table">
                    <thead>
                      <tr>
                        <th>Purpose</th>
                        <th>Email Locales</th>
                        <th>WhatsApp Templates</th>
                        <th>Variables</th>
                      </tr>
                    </thead>
                    <tbody>
                      ${(svc.templates || []).map((t) => {
                        const emailLocs = (t.email || []).map((e) => e.locale);
                        const waLocs = t.whatsapp || [];
                        const vars = t.variables || [];
                        return `
                          <tr>
                            <td class="mono" style="font-weight:500;">${escapeHTML(t.name)}</td>
                            <td>
                              ${
                                emailLocs.length
                                  ? emailLocs.map((l) => `<span class="badge badge-info" style="margin-right:4px;">${escapeHTML(l)}</span>`).join("")
                                  : `<span style="color:var(--text-dim);">—</span>`
                              }
                            </td>
                            <td>
                              ${
                                waLocs.length
                                  ? waLocs.map((w) => `
                                      <div style="font-size:12px;margin-bottom:2px;">
                                        <span class="badge badge-success">${escapeHTML(w.locale)}</span>
                                        <span class="mono">${escapeHTML(w.template_name)}</span>
                                        <span style="color:var(--text-muted);">(${escapeHTML(w.language)}${w.code_expiration_minutes ? `, ${escapeHTML(w.code_expiration_minutes)}m` : ""})</span>
                                      </div>
                                    `).join("")
                                  : `<span style="color:var(--text-dim);">—</span>`
                              }
                            </td>
                            <td class="mono" style="font-size:12px;color:var(--text-muted);">
                              ${vars.length ? vars.map((v) => escapeHTML(v)).join(", ") : "—"}
                            </td>
                          </tr>
                        `;
                      }).join("")}
                    </tbody>
                  </table>
                </div>
              </div>
            `).join("")
      }
    </div>

    <div class="card">
      <div class="card-header">
        <div>
          <h2 class="card-title">Template YAML Dry-Run Validator</h2>
          <div style="font-size:12px;color:var(--text-muted);margin-top:2px;">
            Validate a service YAML file against Hedwig's parser without modifying files on disk.
          </div>
        </div>
        <button type="button" class="btn btn-sm" id="btn-load-sample">Load example YAML</button>
      </div>
      <div id="validate-result" style="display:none;margin-bottom:12px;"></div>
      <form id="validate-form">
        <div class="form-group">
          <label class="form-label" for="val-service">Service slug</label>
          <input class="input mono" id="val-service" placeholder="e.g. alpha" required style="max-width:300px;" />
        </div>
        <div class="form-group">
          <label class="form-label" for="val-yaml">YAML content</label>
          <textarea class="textarea" id="val-yaml" placeholder="Paste service template YAML here..." required></textarea>
        </div>
        <button type="submit" class="btn btn-primary" id="btn-validate">Validate YAML</button>
      </form>
    </div>
  `;

  const form = container.querySelector("#validate-form");
  const svcInput = container.querySelector("#val-service");
  const yamlInput = container.querySelector("#val-yaml");
  const resultBox = container.querySelector("#validate-result");
  const submitBtn = container.querySelector("#btn-validate");

  container.querySelector("#btn-load-sample")?.addEventListener("click", () => {
    if (!svcInput.value.trim()) svcInput.value = "alpha";
    yamlInput.value = SAMPLE_YAML;
  });

  form?.addEventListener("submit", async (e) => {
    e.preventDefault();
    resultBox.style.display = "none";
    submitBtn.disabled = true;
    submitBtn.textContent = "Validating...";
    try {
      const res = await api.validateTemplate(svcInput.value.trim(), yamlInput.value);
      if (res.valid) {
        resultBox.className = "alert alert-success";
        resultBox.textContent = "Valid template YAML: all locales, variables, and WhatsApp fields passed validation.";
      } else {
        resultBox.className = "alert alert-error";
        resultBox.textContent = `Validation error: ${res.error || "invalid YAML"}`;
      }
      resultBox.style.display = "block";
    } catch (err) {
      resultBox.className = "alert alert-error";
      resultBox.textContent = err.message || "Validation request failed";
      resultBox.style.display = "block";
    } finally {
      submitBtn.disabled = false;
      submitBtn.textContent = "Validate YAML";
    }
  });
}
