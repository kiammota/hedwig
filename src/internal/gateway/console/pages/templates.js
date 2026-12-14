import { ApiError, api } from "../api.js";
import { setAdminToken } from "../auth.js";
import {
  closeModal,
  escapeHTML,
  openConfirmDialog,
  openModal,
  renderAdminTokenPrompt,
  renderEmpty,
  renderError,
  renderLoading,
  showToast,
} from "../components.js";

const SAMPLE_EMAIL = "Olá {{.service}}, seu código é {{.code}}. Ele expira em {{.expires_in_minutes}} minutos.";
const SAMPLE_WHATSAPP = "Seu código de verificação é {{.code}}. Não compartilhe este código.";

function emptyDocument(service) {
  return {
    service,
    display_name: "",
    default_locale: "pt-BR",
    whatsapp_provider: "",
    templates: {},
  };
}

function normalizeDocument(document, service) {
  const value = document && typeof document === "object" ? document : emptyDocument(service);
  value.service = service;
  value.default_locale ||= "pt-BR";
  value.templates ||= {};
  for (const [name, message] of Object.entries(value.templates)) {
    message.variables ||= [];
    message.email ||= {};
    message.whatsapp ||= {};
    if (!Object.keys(message.email).length) delete message.email;
    if (!Object.keys(message.whatsapp).length) delete message.whatsapp;
    value.templates[name] = message;
  }
  return value;
}

function currentMessage(document, selectedName) {
  return selectedName && document?.templates?.[selectedName] ? document.templates[selectedName] : null;
}

function localeCard(channel, locale, entry) {
  const isEmail = channel === "email";
  return `
    <div class="template-locale-card" data-locale-card="${channel}" data-locale-key="${escapeHTML(locale)}">
      <div class="template-locale-head">
        <label class="template-field template-locale-name">
          <span>Locale</span>
          <input class="input mono" data-template-field="locale" data-channel="${channel}" data-locale-key="${escapeHTML(locale)}" value="${escapeHTML(locale)}" placeholder="pt-BR" />
        </label>
        <button type="button" class="btn btn-quiet btn-sm" data-action="remove-locale" data-channel="${channel}" data-locale-key="${escapeHTML(locale)}">Remove locale</button>
      </div>
      ${isEmail ? `
        <div class="template-form-grid">
          <label class="template-field"><span>From name</span><input class="input" data-template-field="from_name" data-channel="email" data-locale-key="${escapeHTML(locale)}" value="${escapeHTML(entry.from_name || "")}" placeholder="Acme Authentication" /></label>
          <label class="template-field"><span>Subject</span><input class="input" data-template-field="subject" data-channel="email" data-locale-key="${escapeHTML(locale)}" value="${escapeHTML(entry.subject || "")}" placeholder="Your verification code" /></label>
        </div>
        <label class="template-field"><span>Email body</span><textarea class="textarea template-message-text" data-template-field="text" data-channel="email" data-locale-key="${escapeHTML(locale)}" placeholder="Use {{.code}} in your message">${escapeHTML(entry.text || "")}</textarea></label>
      ` : `
        <div class="template-form-grid template-form-grid-three">
          <label class="template-field"><span>Meta approved template name <small>Must match the template approved in WhatsApp Manager. Replace the example value.</small></span><input class="input mono" data-template-field="template_name" data-channel="whatsapp" data-locale-key="${escapeHTML(locale)}" value="${escapeHTML(entry.template_name || "")}" placeholder="approved_template_name" /></label>
          <label class="template-field"><span>Meta language code <small>For example, pt_BR</small></span><input class="input mono" data-template-field="language" data-channel="whatsapp" data-locale-key="${escapeHTML(locale)}" value="${escapeHTML(entry.language || "")}" placeholder="pt_BR" /></label>
          <label class="template-field"><span>Code expiration (minutes) <small>Optional · Meta only · 1–90</small></span><input class="input" type="number" min="1" max="90" data-template-field="code_expiration_minutes" data-channel="whatsapp" data-locale-key="${escapeHTML(locale)}" value="${entry.code_expiration_minutes ?? ""}" /></label>
        </div>
        <label class="template-field"><span>Message text <small>Used by Evolution API; Meta sends its approved template</small></span><textarea class="textarea template-message-text" data-template-field="text" data-channel="whatsapp" data-locale-key="${escapeHTML(locale)}" placeholder="Use {{.code}} in your message">${escapeHTML(entry.text || "")}</textarea></label>
      `}
      <div class="template-variable-hint">${isEmail ? 'Email variables: <code>{{.code}}</code>, <code>{{.expires_in_minutes}}</code>, <code>{{.expires_at}}</code>, <code>{{.service}}</code>, plus the additional variables declared above.' : 'WhatsApp variables: <code>{{.code}}</code>, <code>{{.expires_in_minutes}}</code>, <code>{{.expires_in_text}}</code>, <code>{{.expires_at}}</code>, <code>{{.service}}</code>, <code>{{.service_label}}</code>.'}</div>
    </div>
  `;
}

export async function renderTemplatesPage(container) {
  container.innerHTML = renderLoading("Loading template workspace…");

  let servicesResponse;
  try {
    servicesResponse = await api.listServices();
  } catch (err) {
    if (err instanceof ApiError && (err.status === 401 || err.status === 403)) {
      renderAdminTokenPrompt(container, {
        title: "Admin key required",
        description: "Template creation, editing and deletion write files to the configured templates directory. Enter HEDWIG_ADMIN_TOKEN to continue.",
        errorMessage: err.status === 401 ? err.message : "",
        onSubmit: (token) => {
          setAdminToken(token);
          renderTemplatesPage(container);
        },
      });
      return;
    }
    container.innerHTML = renderError(err.message || "Failed to load template workspace");
    return;
  }

  const services = (Array.isArray(servicesResponse?.services) ? servicesResponse.services : []).filter((item) => item.active);
  if (!services.length) {
    container.innerHTML = `
      <section class="template-workspace">
        <header class="template-page-heading"><div><h2>Message templates</h2><p>Create channel-specific messages for each registered service.</p></div></header>
        ${renderEmpty("No active services found", "Create an active service in Services before assigning message templates.")}
      </section>`;
    return;
  }

  let selectedService = services[0].service;
  let document = emptyDocument(selectedService);
  let selectedName = "";
  let dirty = false;
  let documentExists = false;

  async function loadService(service) {
    selectedService = service;
    selectedName = "";
    container.innerHTML = renderLoading(`Loading templates for ${service}…`);
    try {
      const response = await api.getTemplate(service);
      document = normalizeDocument(response?.document || emptyDocument(service), service);
      documentExists = Boolean(response?.exists);
      const names = Object.keys(document.templates).sort();
      selectedName = names[0] || "";
      dirty = false;
    } catch (err) {
      container.innerHTML = renderError(err.message || `Failed to load templates for ${service}`);
      return;
    }
    renderWorkspace();
  }

  function markDirty() {
    dirty = true;
    const state = container.querySelector("#template-storage-label");
    if (state) state.textContent = "Unsaved changes";
    const dot = container.querySelector(".template-storage-state");
    dot?.classList.add("is-dirty");
  }

  function confirmDiscard(title, message, onConfirm) {
    openConfirmDialog({
      title,
      message,
      confirmLabel: "Discard changes",
      danger: true,
      onConfirm,
    });
  }

  function renderWorkspace() {
    const message = currentMessage(document, selectedName);
    const messageNames = Object.keys(document.templates || {}).sort();
    const summary = dirty ? "Unsaved changes" : documentExists ? "Saved on disk" : "No template file yet";
    container.innerHTML = `
      <section class="template-workspace">
        <header class="template-page-heading">
          <div><h2>Message templates</h2><p>Manage one file per service and separate Email / WhatsApp content per message. Use the message key as the <code>template</code> value in send requests.</p></div>
          <div class="template-page-actions"><span class="template-storage-state ${dirty ? "is-dirty" : ""}"><i></i><span id="template-storage-label">${escapeHTML(summary)}</span></span><button type="button" class="btn btn-secondary" id="template-reload">Reload</button></div>
        </header>

        <section class="template-service-bar">
          <label class="template-field template-service-select"><span>Service</span><select class="select" id="template-service">${services.map((service) => `<option value="${escapeHTML(service.service)}" ${service.service === selectedService ? "selected" : ""}>${escapeHTML(service.service)}${service.description ? ` — ${escapeHTML(service.description)}` : ""}</option>`).join("")}</select></label>
          <label class="template-field"><span>Display name</span><input class="input" id="template-display-name" value="${escapeHTML(document.display_name || "")}" placeholder="Customer authentication" /></label>
          <label class="template-field"><span>Default locale</span><input class="input mono" id="template-default-locale" value="${escapeHTML(document.default_locale || "pt-BR")}" placeholder="pt-BR" /></label>
          <label class="template-field"><span>WhatsApp provider</span><select class="select" id="template-provider"><option value="" ${!document.whatsapp_provider ? "selected" : ""}>Installation default</option><option value="meta" ${document.whatsapp_provider === "meta" ? "selected" : ""}>Meta</option><option value="evolution" ${document.whatsapp_provider === "evolution" ? "selected" : ""}>Evolution</option></select></label>
          <div class="template-service-actions"><button type="button" class="btn btn-secondary" id="template-delete-service" ${documentExists ? "" : "disabled"}>Delete service file</button><button type="button" class="btn btn-primary" id="template-save">Save changes</button></div>
        </section>

        <div class="template-workspace-grid">
          <aside class="template-message-sidebar">
            <div class="template-panel-heading"><div><h3>Messages</h3><span>${messageNames.length} configured</span></div><button type="button" class="btn btn-primary btn-sm" id="template-add-message">+ New message</button></div>
            ${messageNames.length ? `<nav class="template-message-list" aria-label="Service messages">${messageNames.map((name) => {
              const item = document.templates[name] || {};
              const channels = [item.email && Object.keys(item.email).length ? "Email" : "", item.whatsapp && Object.keys(item.whatsapp).length ? "WhatsApp" : ""].filter(Boolean).join(" · ") || "No channel";
              return `<button type="button" class="template-message-item ${name === selectedName ? "active" : ""}" data-message-name="${escapeHTML(name)}"><span class="template-message-name">${escapeHTML(name)}</span><span class="template-message-channels">${escapeHTML(channels)}</span></button>`;
            }).join("")}</nav>` : `<div class="template-sidebar-empty">No messages yet. Create the first message for this service.</div>`}
          </aside>

          <section class="template-editor">
            ${message ? `
              <div class="template-editor-heading"><div><span class="template-overline">MESSAGE DEFINITION</span><h3>${escapeHTML(selectedName)}</h3><p>One purpose, with one or both delivery channels and localized variants.</p></div><button type="button" class="btn btn-danger btn-sm" id="template-remove-message">Remove message</button></div>
              <div class="template-message-meta">
                <label class="template-field"><span>Message key</span><input class="input mono" id="message-name" value="${escapeHTML(selectedName)}" pattern="[a-z][a-z0-9_-]{0,63}" /></label>
                <label class="template-field"><span>Email variables <small>Additional email placeholders, comma-separated</small></span><input class="input mono" id="message-variables" value="${escapeHTML((message.variables || []).join(", "))}" placeholder="app_name, support_email" /></label>
              </div>
              <div class="template-channel-grid">
                <section class="template-channel-panel">
                  <header class="template-channel-header"><div><span class="template-channel-icon email">✉</span><div><h4>Email</h4><p>SMTP message content</p></div></div><div class="template-channel-actions">${message.email && Object.keys(message.email).length ? `<button type="button" class="btn btn-quiet btn-sm" data-action="remove-channel" data-channel="email">Remove</button><button type="button" class="btn btn-secondary btn-sm" data-action="add-locale" data-channel="email">+ Locale</button>` : `<button type="button" class="btn btn-secondary btn-sm" data-action="enable-channel" data-channel="email">Enable email</button>`}</div></header>
                  ${message.email && Object.keys(message.email).length ? Object.entries(message.email).sort(([a], [b]) => a.localeCompare(b)).map(([locale, entry]) => localeCard("email", locale, entry)).join("") : `<div class="template-channel-empty">Email is not configured for this message.</div>`}
                </section>
                <section class="template-channel-panel">
                  <header class="template-channel-header"><div><span class="template-channel-icon whatsapp">◉</span><div><h4>WhatsApp</h4><p>Meta template and Evolution text</p></div></div><div class="template-channel-actions">${message.whatsapp && Object.keys(message.whatsapp).length ? `<button type="button" class="btn btn-quiet btn-sm" data-action="remove-channel" data-channel="whatsapp">Remove</button><button type="button" class="btn btn-secondary btn-sm" data-action="add-locale" data-channel="whatsapp">+ Locale</button>` : `<button type="button" class="btn btn-secondary btn-sm" data-action="enable-channel" data-channel="whatsapp">Enable WhatsApp</button>`}</div></header>
                  ${message.whatsapp && Object.keys(message.whatsapp).length ? Object.entries(message.whatsapp).sort(([a], [b]) => a.localeCompare(b)).map(([locale, entry]) => localeCard("whatsapp", locale, entry)).join("") : `<div class="template-channel-empty">WhatsApp is not configured for this message.</div>`}
                </section>
              </div>
              <footer class="template-editor-footer"><span>Use <code>{{.code}}</code> in every message body. Validation runs before the file is written.</span><button type="button" class="btn btn-primary" id="template-save-bottom">Save template</button></footer>
            ` : `<div class="template-editor-empty">${renderEmpty("Select or create a message", "Each message can have an email version, a WhatsApp version, or both.")}</div>`}
          </section>
        </div>
        <div class="template-save-feedback" id="template-feedback" role="status" aria-live="polite"></div>
      </section>
    `;

    container.querySelector("#template-service")?.addEventListener("change", (event) => {
      const nextService = event.target.value;
      if (!dirty) {
        loadService(nextService);
        return;
      }
      event.target.value = selectedService;
      confirmDiscard("Discard unsaved template changes?", `Changes to ${selectedService} have not been saved. Switching services will discard them.`, () => loadService(nextService));
    });
    container.querySelector("#template-reload")?.addEventListener("click", () => {
      if (!dirty) {
        loadService(selectedService);
        return;
      }
      confirmDiscard("Reload template file?", `Unsaved changes to ${selectedService} will be discarded.`, () => loadService(selectedService));
    });
    container.querySelectorAll("[data-message-name]").forEach((button) => button.addEventListener("click", () => {
      syncEditorFields();
      selectedName = button.dataset.messageName;
      renderWorkspace();
    }));
    container.querySelector("#template-add-message")?.addEventListener("click", addMessage);
    container.querySelector("#template-save")?.addEventListener("click", saveDocument);
    container.querySelector("#template-save-bottom")?.addEventListener("click", saveDocument);
    container.querySelector("#template-delete-service")?.addEventListener("click", deleteServiceDocument);
    container.querySelector("#template-remove-message")?.addEventListener("click", removeMessage);

    container.querySelector("#template-display-name")?.addEventListener("input", (event) => { document.display_name = event.target.value; markDirty(); });
    container.querySelector("#template-default-locale")?.addEventListener("input", (event) => { document.default_locale = event.target.value; markDirty(); });
    container.querySelector("#template-provider")?.addEventListener("change", (event) => { document.whatsapp_provider = event.target.value; markDirty(); });
    container.querySelector("#message-name")?.addEventListener("change", renameMessage);
    container.querySelector("#message-variables")?.addEventListener("input", (event) => {
      const item = currentMessage(document, selectedName);
      if (item) item.variables = event.target.value.split(",").map((part) => part.trim()).filter(Boolean);
      markDirty();
    });
    container.querySelectorAll("[data-template-field]").forEach((field) => {
      const eventName = field.dataset.templateField === "locale" ? "change" : "input";
      field.addEventListener(eventName, () => updateLocaleField(field));
    });
    container.querySelectorAll("[data-action]").forEach((button) => button.addEventListener("click", () => handleChannelAction(button)));
  }

  function syncEditorFields() {
    const variables = container.querySelector("#message-variables");
    const item = currentMessage(document, selectedName);
    if (variables && item) item.variables = variables.value.split(",").map((part) => part.trim()).filter(Boolean);
  }

  function addMessage() {
    const suggested = "new_message";
    askForValue({
      title: "Create message",
      label: "Message key",
      placeholder: suggested,
      help: "Use lowercase letters, numbers, underscores or hyphens.",
      onSubmit: (name) => {
        const key = name.trim();
        if (!/^[a-z][a-z0-9_-]{0,63}$/.test(key)) throw new Error("Invalid message key.");
        if (document.templates[key]) throw new Error("A message with this key already exists.");
        document.templates[key] = { variables: [], email: {}, whatsapp: {} };
        selectedName = key;
        markDirty();
        renderWorkspace();
      },
    });
  }

  function renameMessage(event) {
    const next = event.target.value.trim();
    if (!/^[a-z][a-z0-9_-]{0,63}$/.test(next)) {
      showToast("Invalid message key.", "error");
      event.target.value = selectedName;
      return;
    }
    if (next !== selectedName && document.templates[next]) {
      showToast("A message with this key already exists.", "error");
      event.target.value = selectedName;
      return;
    }
    if (next !== selectedName) {
      document.templates[next] = document.templates[selectedName];
      delete document.templates[selectedName];
      selectedName = next;
      markDirty();
      renderWorkspace();
    }
  }

  function updateLocaleField(field) {
    const message = currentMessage(document, selectedName);
    if (!message) return;
    const channel = field.dataset.channel;
    const oldLocale = field.dataset.localeKey;
    const fieldName = field.dataset.templateField;
    const entries = message[channel] || {};
    if (fieldName === "locale") {
      const nextLocale = field.value.trim();
      if (!/^[a-z]{2,3}(?:-[A-Za-z0-9]{2,8})*$/.test(nextLocale)) {
        showToast("Invalid locale tag.", "error");
        field.value = oldLocale;
        return;
      }
      if (nextLocale !== oldLocale && entries[nextLocale]) {
        showToast("This locale already exists.", "error");
        field.value = oldLocale;
        return;
      }
      if (nextLocale !== oldLocale) {
        entries[nextLocale] = entries[oldLocale];
        delete entries[oldLocale];
        markDirty();
        renderWorkspace();
      }
      return;
    }
    if (!entries[oldLocale]) return;
    if (fieldName === "code_expiration_minutes") {
      if (field.value.trim() === "") {
        delete entries[oldLocale].code_expiration_minutes;
      } else {
        const minutes = Number(field.value);
        if (!Number.isInteger(minutes) || minutes < 1 || minutes > 90) {
          showToast("Code expiration must be a whole number between 1 and 90.", "error");
          field.value = entries[oldLocale].code_expiration_minutes ?? "";
          return;
        }
        entries[oldLocale].code_expiration_minutes = minutes;
      }
    } else {
      entries[oldLocale][fieldName] = field.value;
    }
    markDirty();
  }

  function handleChannelAction(button) {
    const message = currentMessage(document, selectedName);
    if (!message) return;
    const channel = button.dataset.channel;
    const action = button.dataset.action;
    if (action === "enable-channel") {
      const locale = document.default_locale || "pt-BR";
      if (channel === "email") {
        message.email = { [locale]: { from_name: document.display_name || document.service, subject: "Seu código de verificação", text: SAMPLE_EMAIL } };
      } else {
        message.whatsapp = { [locale]: { template_name: "auth_code_pt", language: locale.replace("-", "_"), code_expiration_minutes: 10, text: SAMPLE_WHATSAPP } };
      }
    } else if (action === "remove-channel") {
      delete message[channel];
    } else if (action === "add-locale") {
      askForValue({
        title: `Add ${channel} locale`,
        label: "Locale tag",
        placeholder: "en",
        help: "Example: pt-BR or en.",
        onSubmit: (value) => {
          const locale = value.trim();
          if (!/^[a-z]{2,3}(?:-[A-Za-z0-9]{2,8})*$/.test(locale)) throw new Error("Invalid locale tag. Use a lowercase language prefix, e.g. pt-BR.");
          if (message[channel]?.[locale]) throw new Error("This locale already exists.");
          if (channel === "email") {
            message.email[locale] = { from_name: document.display_name || document.service, subject: "Your verification code", text: "Your verification code is {{.code}}." };
          } else {
            message.whatsapp[locale] = { template_name: "auth_code_en", language: locale.replace("-", "_"), code_expiration_minutes: 10, text: "Your verification code is {{.code}}." };
          }
          markDirty();
          renderWorkspace();
        },
      });
      return;
    } else if (action === "remove-locale") {
      const locale = button.dataset.localeKey;
      delete message[channel]?.[locale];
      if (!Object.keys(message[channel] || {}).length) delete message[channel];
    }
    markDirty();
    renderWorkspace();
  }

  function removeMessage() {
    if (Object.keys(document.templates).length <= 1) {
      showToast("A service file must contain at least one message. Delete the service file instead.", "error");
      return;
    }
    openConfirmDialog({
      title: "Remove message",
      message: `Remove '${selectedName}' from ${selectedService}? This change is applied when you save.`,
      confirmLabel: "Remove message",
      danger: true,
      onConfirm: async () => {
        delete document.templates[selectedName];
        selectedName = Object.keys(document.templates).sort()[0] || "";
        markDirty();
        renderWorkspace();
      },
    });
  }

  async function saveDocument() {
    syncEditorFields();
    const feedback = container.querySelector("#template-feedback");
    const buttons = [...container.querySelectorAll("#template-save, #template-save-bottom")];
    if (!/^[a-z]{2,3}(?:-[A-Za-z0-9]{2,8})*$/.test(document.default_locale || "")) {
      showToast("Default locale is invalid. Use a lowercase language prefix, e.g. pt-BR.", "error");
      return;
    }
    if (!Object.keys(document.templates || {}).length) {
      showToast("Add at least one message before saving.", "error");
      return;
    }
    buttons.forEach((button) => { button.disabled = true; button.textContent = "Saving…"; });
    if (feedback) feedback.textContent = "Validating and writing template file…";
    try {
      await api.saveTemplate(selectedService, document);
      documentExists = true;
      dirty = false;
      if (feedback) feedback.textContent = `Saved ${selectedService}.yaml and reloaded the active catalog.`;
      showToast(`Templates for ${selectedService} saved.`);
      renderWorkspace();
    } catch (err) {
      if (feedback) feedback.textContent = err.message || "Failed to save template.";
      showToast(err.message || "Failed to save template.", "error");
      buttons.forEach((button) => { button.disabled = false; button.textContent = "Save changes"; });
    }
  }

  function deleteServiceDocument() {
    openConfirmDialog({
      title: "Delete service templates",
      message: `Delete the template file for '${selectedService}'? Messages for this service will stop resolving after the catalog reloads. ${dirty ? "Unsaved changes will also be discarded. " : ""}This does not delete the service or its API key.`,
      confirmLabel: "Delete file",
      danger: true,
      onConfirm: async () => {
        await api.deleteTemplate(selectedService);
        document = emptyDocument(selectedService);
        documentExists = false;
        selectedName = "";
        dirty = false;
        renderWorkspace();
        showToast(`Template file for ${selectedService} deleted.`);
      },
    });
  }

  function askForValue({ title, label, placeholder, help, onSubmit }) {
    openModal({
      title,
      bodyHTML: `
        <form id="template-value-form">
          <label class="template-field"><span>${escapeHTML(label)}</span><input class="input mono" id="template-value-input" placeholder="${escapeHTML(placeholder || "")}" required autofocus /></label>
          ${help ? `<p class="template-modal-help">${escapeHTML(help)}</p>` : ""}
          <div class="template-modal-actions"><button type="button" class="btn btn-secondary" data-template-cancel>Cancel</button><button type="submit" class="btn btn-primary">Continue</button></div>
          <div class="template-modal-error" id="template-modal-error" role="alert"></div>
        </form>
      `,
      onMount: (root) => {
        root.querySelector("[data-template-cancel]")?.addEventListener("click", closeModal);
        root.querySelector("#template-value-form")?.addEventListener("submit", (event) => {
          event.preventDefault();
          try {
            onSubmit(root.querySelector("#template-value-input")?.value || "");
            closeModal();
          } catch (error) {
            root.querySelector("#template-modal-error").textContent = error.message || "Invalid value.";
          }
        });
      },
    });
  }

  await loadService(selectedService);
}
