import { setAdminTokenProvider, setAdminUnauthorizedHandler, setUnauthorizedHandler } from "./api.js";
import { clearAdminToken, clearSessionState, getAdminToken, getAuthState, logout, refreshSession, subscribeAuth } from "./auth.js";
import { escapeHTML } from "./components.js";
import { icons } from "./icons.js";
import { renderDashboardPage } from "./pages/dashboard.js";
import { renderDeliveriesPage } from "./pages/deliveries.js";
import { renderLoginPage } from "./pages/login.js";
import { renderLogsPage } from "./pages/logs.js";
import { renderServicesPage } from "./pages/services.js";
import { renderSettingsPage } from "./pages/settings.js";
import { renderTemplatesPage } from "./pages/templates.js";
import { renderWhatsAppPage } from "./pages/whatsapp.js";

const ROUTES = [
  { key: "dashboard", label: "Dashboard", path: "#/dashboard", icon: icons.dashboard },
  { key: "services", label: "Services", path: "#/services", icon: icons.services },
  { key: "whatsapp", label: "WhatsApp", path: "#/whatsapp", icon: icons.whatsapp },
  { key: "templates", label: "Templates", path: "#/templates", icon: icons.templates },
  { key: "deliveries", label: "Deliveries", path: "#/deliveries", icon: icons.deliveries },
  { key: "logs", label: "Logs", path: "#/logs", icon: icons.logs },
  { key: "settings", label: "Settings", path: "#/settings", icon: icons.settings },
];

export function parseHashRoute(hashStr = window.location.hash) {
  const clean = (hashStr || "").replace(/^#/, "");
  const [rawPath, rawQuery] = clean.split("?");
  const seg = (rawPath || "/dashboard").replace(/^\/+/, "").split("/")[0] || "dashboard";
  const query = {};
  if (rawQuery) {
    const params = new URLSearchParams(rawQuery);
    for (const [k, v] of params.entries()) {
      query[k] = v;
    }
  }
  const route = ROUTES.find((r) => r.key === seg) ? seg : "dashboard";
  return { route, query };
}

let sidebarOpen = false;

const NAV_GROUPS = [
  { label: "Workspace", keys: ["dashboard", "services", "whatsapp", "templates"] },
  { label: "Operations", keys: ["deliveries", "logs"] },
  { label: "System", keys: ["settings"] },
];

function renderShell(appRoot, activeRoute, username, adminAuthorized) {
  const routeObj = ROUTES.find((r) => r.key === activeRoute) || ROUTES[0];
  appRoot.innerHTML = `
    <div class="shell">
      <div class="sidebar-backdrop ${sidebarOpen ? "open" : ""}" id="sidebar-backdrop"></div>
      <aside class="sidebar ${sidebarOpen ? "open" : ""}" id="sidebar">
        <div class="sidebar-brand">
          <div class="brand-mark">${icons.hedwig()}</div>
          <div class="brand-copy">
            <div class="brand-title">Hedwig</div>
            <div class="brand-sub">API Console</div>
          </div>
        </div>
        <div class="sidebar-instance">
          <span class="instance-dot" aria-hidden="true"></span>
          <span>SERVICE INSTANCE</span>
        </div>
        <nav class="sidebar-nav" aria-label="Primary">
          ${NAV_GROUPS.map((group) => {
            const items = group.keys.map((key) => ROUTES.find((route) => route.key === key)).filter(Boolean);
            return `
              <section class="nav-group">
                <div class="nav-group-label">${escapeHTML(group.label)}</div>
                ${items.map((r) => `
                  <a class="nav-item ${r.key === activeRoute ? "active" : ""}" href="${r.path}" data-nav="${r.key}" ${r.key === activeRoute ? 'aria-current="page"' : ""}>
                    ${r.icon()}
                    <span>${escapeHTML(r.label)}</span>
                  </a>
                `).join("")}
              </section>
            `;
          }).join("")}
        </nav>
        <div class="sidebar-footer">
          <div class="account-row">
            <div class="account-avatar">${escapeHTML((username || "A").slice(0, 1).toUpperCase())}</div>
            <div class="account-copy">
              <strong>${escapeHTML(username)}</strong>
              <span>${adminAuthorized ? "Administrator" : "Console session"}</span>
            </div>
          </div>
          <div class="account-actions">
            ${adminAuthorized ? `<button type="button" class="btn btn-quiet btn-sm" id="btn-lock-admin">Lock admin</button>` : `<span class="access-state">Read only</span>`}
            <button type="button" class="btn btn-quiet btn-sm" id="btn-logout">${icons.logout()} Sign out</button>
          </div>
        </div>
      </aside>
      <div class="main-area">
        <header class="topbar">
          <div class="topbar-left">
            <button type="button" class="btn btn-secondary btn-sm mobile-menu-btn" id="btn-menu" aria-label="Toggle menu">
              ${icons.menu()}
            </button>
            <div class="topbar-heading">
              <span class="topbar-kicker">HEDWIG / CONSOLE</span>
              <h1 class="page-title">${escapeHTML(routeObj.label)}</h1>
            </div>
          </div>
          <div class="topbar-actions">
            <span class="topbar-access ${adminAuthorized ? "is-admin" : ""}">${adminAuthorized ? "ADMIN ACCESS" : "READ ONLY"}</span>
            <button type="button" class="btn btn-secondary btn-sm" id="btn-refresh">${icons.refresh()} Refresh</button>
          </div>
        </header>
        <main class="content" id="page-content"></main>
      </div>
    </div>
  `;

  appRoot.querySelector("#btn-menu")?.addEventListener("click", () => {
    sidebarOpen = !sidebarOpen;
    appRoot.querySelector("#sidebar")?.classList.toggle("open", sidebarOpen);
    appRoot.querySelector("#sidebar-backdrop")?.classList.toggle("open", sidebarOpen);
  });

  appRoot.querySelector("#sidebar-backdrop")?.addEventListener("click", () => {
    sidebarOpen = false;
    appRoot.querySelector("#sidebar")?.classList.remove("open");
    appRoot.querySelector("#sidebar-backdrop")?.classList.remove("open");
  });

  appRoot.querySelectorAll("[data-nav]").forEach((link) => {
    link.addEventListener("click", () => {
      sidebarOpen = false;
    });
  });

  appRoot.querySelector("#btn-lock-admin")?.addEventListener("click", () => {
    clearAdminToken();
  });

  appRoot.querySelector("#btn-logout")?.addEventListener("click", async () => {
    await logout();
  });

  appRoot.querySelector("#btn-refresh")?.addEventListener("click", () => {
    renderCurrentView();
  });

  return appRoot.querySelector("#page-content");
}

async function renderCurrentView() {
  const appRoot = document.getElementById("app");
  if (!appRoot) return;

  const auth = getAuthState();
  if (!auth.authenticated) {
    renderLoginPage(appRoot, () => {
      if (!window.location.hash || window.location.hash === "#/login") {
        window.location.hash = "#/dashboard";
      } else {
        renderCurrentView();
      }
    });
    return;
  }

  const { route, query } = parseHashRoute(window.location.hash);
  const content = renderShell(appRoot, route, auth.username, auth.adminAuthorized);
  if (!content) return;

  switch (route) {
    case "services":
      await renderServicesPage(content);
      break;
    case "whatsapp":
      await renderWhatsAppPage(content);
      break;
    case "templates":
      await renderTemplatesPage(content);
      break;
    case "deliveries":
      await renderDeliveriesPage(content, query);
      break;
    case "logs":
      await renderLogsPage(content);
      break;
    case "settings":
      await renderSettingsPage(content);
      break;
    default:
      await renderDashboardPage(content);
      break;
  }
}

export async function boot() {
  setAdminTokenProvider(getAdminToken);
  setAdminUnauthorizedHandler(() => {
    clearAdminToken();
  });
  setUnauthorizedHandler(() => {
    clearSessionState();
  });
  subscribeAuth(() => {
    renderCurrentView();
  });
  window.addEventListener("hashchange", () => {
    renderCurrentView();
  });
  await refreshSession();
}

if (typeof document !== "undefined" && typeof window !== "undefined") {
  boot();
}
