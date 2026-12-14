import { apiRequest } from "../api.js";
import { escapeHTML, formatDate, renderEmpty, renderError, renderLoading } from "../components.js";

const LEVELS = ["debug", "info", "warn", "error"];

function levelBadge(level) {
  const normalized = String(level || "info").toLowerCase();
  const known = LEVELS.includes(normalized) ? normalized : "info";
  return `<span class="log-level log-level-${known}">${escapeHTML(known.toUpperCase())}</span>`;
}

function renderLogEntry(entry) {
  const fields = entry.fields && typeof entry.fields === "object" ? Object.entries(entry.fields) : [];
  return `
    <article class="log-entry">
      <time class="log-time">${escapeHTML(formatDate(entry.time))}</time>
      ${levelBadge(entry.level)}
      <div class="log-content">
        <div class="log-message">${escapeHTML(entry.message || "(no message)")}</div>
        ${fields.length ? `
          <dl class="log-fields">
            ${fields.map(([key, value]) => `
              <div class="log-field"><dt>${escapeHTML(key)}</dt><dd>${escapeHTML(value)}</dd></div>
            `).join("")}
          </dl>
        ` : ""}
      </div>
    </article>
  `;
}

export async function renderLogsPage(container) {
  const filters = { q: "", level: "all" };

  async function loadAndRender() {
    container.innerHTML = `
      <section class="logs-page">
        <div class="page-intro">
          <div>
            <h2 class="section-heading">Application logs</h2>
            <p>Structured events emitted by the running Hedwig process.</p>
          </div>
          <span class="retention-note">In-memory · latest 500 events</span>
        </div>
        <form class="logs-toolbar" id="logs-filter-form">
          <label class="logs-search-label" for="logs-query">Search logs</label>
          <input class="input logs-search" id="logs-query" type="search" placeholder="Search message or fields…" value="${escapeHTML(filters.q)}" />
          <select class="select logs-level-filter" id="logs-level" aria-label="Filter by log level">
            <option value="all" ${filters.level === "all" ? "selected" : ""}>All levels</option>
            ${LEVELS.map((level) => `<option value="${level}" ${filters.level === level ? "selected" : ""}>${level.toUpperCase()}</option>`).join("")}
          </select>
          <button type="submit" class="btn btn-primary">Apply</button>
          <button type="button" class="btn btn-secondary" id="logs-refresh">${"Refresh"}</button>
        </form>
        <div id="logs-results">${renderLoading("Loading application logs…")}</div>
        <div class="logs-footnote">Sensitive attributes are omitted from this view. Full process output remains available through the service/container runtime.</div>
      </section>
    `;

    const form = container.querySelector("#logs-filter-form");
    const results = container.querySelector("#logs-results");
    form?.addEventListener("submit", (event) => {
      event.preventDefault();
      filters.q = container.querySelector("#logs-query")?.value?.trim() || "";
      filters.level = container.querySelector("#logs-level")?.value || "all";
      loadAndRender();
    });
    container.querySelector("#logs-refresh")?.addEventListener("click", loadAndRender);

    let response;
    try {
      const params = new URLSearchParams({ limit: "150", level: filters.level, q: filters.q });
      response = await apiRequest("GET", `/hedwig/console/api/logs?${params.toString()}`);
    } catch (error) {
      results.innerHTML = renderError(error.message || "Failed to load application logs");
      return;
    }

    const entries = Array.isArray(response?.items) ? response.items : [];
    const total = Number(response?.total || 0);
    const retained = Number(response?.retained || 0);
    if (!entries.length) {
      results.innerHTML = `
        <div class="logs-summary"><span>0 matching events</span><span>${retained} retained</span></div>
        ${renderEmpty("No log entries found", "Events appear here as the Hedwig process handles requests and deliveries.")}
      `;
      return;
    }

    results.innerHTML = `
      <div class="logs-summary"><span>Showing ${entries.length} of ${total} matching events</span><span>${retained} retained in memory</span></div>
      <div class="logs-panel" role="list" aria-label="Application log entries">
        ${entries.map(renderLogEntry).join("")}
      </div>
    `;
  }

  await loadAndRender();
}
