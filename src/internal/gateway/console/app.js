import { setAdminTokenProvider, setAdminUnauthorizedHandler, setUnauthorizedHandler } from "./api.js";
import { clearAdminToken, clearSessionState, getAdminToken, getAuthState, logout, refreshSession, subscribeAuth } from "./auth.js";
import { escapeHTML } from "./components.js";
import { icons } from "./icons.js";
import { renderDashboardPage } from "./pages/dashboard.js";
import { renderDeliveriesPage } from "./pages/deliveries.js";
import { renderLoginPage } from "./pages/login.js";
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

function renderShell(appRoot, activeRoute, username, adminAuthorized) {
  const routeObj = ROUTES.find((r) => r.key === activeRoute) || ROUTES[0];
  appRoot.innerHTML = `
    <div class="shell">
      <div class="sidebar-backdrop ${sidebarOpen ? "open" : ""}" id="sidebar-backdrop"></div>
      <aside class="sidebar ${sidebarOpen ? "open" : ""}" id="sidebar">
        <div class="sidebar-brand">
          <div class="brand-mark">${icons.hedwig()}</div>
          <div>
            <div class="brand-title">Hedwig</div>
            <div class="brand-sub">Web Console</div>
          </div>
        </div>
        <nav class="sidebar-nav" aria-label="Primary">
          ${ROUTES.map((r) => `
            <a class="nav-item ${r.key === activeRoute ? "active" : ""}" href="${r.path}" data-nav="${r.key}">
              ${r.icon()}
              <span>${escapeHTML(r.label)}</span>
            </a>
          `).join("")}
        </nav>
        <div class="sidebar-footer">
          <div class="user-chip" style="margin-bottom:6px;">Signed in as <strong>${escapeHTML(username)}</strong></div>
          <div style="display:flex;align-items:center;justify-content:space-between;gap:6px;margin-bottom:8px;font-size:11.5px;color:var(--text-muted);">
            <span>Admin: <strong>${adminAuthorized ? "Unlocked" : "Read-only"}</strong></span>
            ${adminAuthorized ? `<button type="button" class="btn btn-sm" id="btn-lock-admin" style="padding:2px 8px;font-size:11px;">Lock</button>` : ""}
          </div>
          <button type="button" class="btn btn-sm" id="btn-logout" style="width:100%;">
            ${icons.logout()} Sign out
          </button>
        </div>
      </aside>
      <div class="main-area">
        <header class="topbar">
          <div class="topbar-left">
            <button type="button" class="btn btn-sm mobile-menu-btn" id="btn-menu" aria-label="Toggle menu">
              ${icons.menu()}
            </button>
            <h1 class="page-title">${escapeHTML(routeObj.label)}</h1>
          </div>
          <button type="button" class="btn btn-sm" id="btn-refresh">${icons.refresh()} Refresh</button>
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
