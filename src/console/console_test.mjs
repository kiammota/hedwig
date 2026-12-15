import test from "node:test";
import assert from "node:assert/strict";

import { ApiError, apiRequest, setAdminTokenProvider, setAdminUnauthorizedHandler, setUnauthorizedHandler } from "./api.js";
import { clearSessionState, getAuthState, login, logout, refreshSession } from "./auth.js";
import { escapeHTML, statusBadge } from "./components.js";
import { parseHashRoute } from "./app.js";
import { renderDashboardPage } from "./pages/dashboard.js";

test("escapeHTML escapes all HTML metacharacters", () => {
  assert.equal(
    escapeHTML(`<script>alert("x" & 'y')</script>`),
    "&lt;script&gt;alert(&quot;x&quot; &amp; &#39;y&#39;)&lt;/script&gt;"
  );
  assert.equal(escapeHTML(null), "");
  assert.equal(escapeHTML(42), "42");
});

test("statusBadge maps known statuses and escapes unknown values", () => {
  assert.match(statusBadge("delivered"), /badge-success/);
  assert.match(statusBadge("failed"), /badge-danger/);
  assert.match(statusBadge("reported"), /badge-warning/);
  assert.match(statusBadge("<xss>"), /&lt;xss&gt;/);
});

test("parseHashRoute parses route and query params safely", () => {
  assert.deepEqual(parseHashRoute("#/deliveries?status=failed&q=del_1"), {
    route: "deliveries",
    query: { status: "failed", q: "del_1" },
  });
  assert.deepEqual(parseHashRoute("#/unknown-route"), {
    route: "dashboard",
    query: {},
  });
  assert.deepEqual(parseHashRoute(""), {
    route: "dashboard",
    query: {},
  });
});

test("apiRequest sets CSRF header on mutations and handles 401/errors", async () => {
  const calls = [];
  const originalFetch = globalThis.fetch;
  let unauthorizedCount = 0;
  setUnauthorizedHandler(() => {
    unauthorizedCount += 1;
  });

  globalThis.fetch = async (url, init) => {
    calls.push({ url, init });
    if (url === "/hedwig/console/api/overview") {
      return new Response(JSON.stringify({ status: { api: "ok" } }), { status: 200 });
    }
    if (url === "/hedwig/admin/services") {
      return new Response(JSON.stringify({ error: "unauthorized" }), { status: 401 });
    }
    return new Response(JSON.stringify({ valid: true }), { status: 200 });
  };

  try {
    const okRes = await apiRequest("GET", "/hedwig/console/api/overview");
    assert.deepEqual(okRes, { status: { api: "ok" } });
    assert.equal(calls[0].init.credentials, "same-origin");
    assert.equal(calls[0].init.headers["X-Requested-With"], undefined);

    const postRes = await apiRequest("POST", "/hedwig/console/api/templates/validate", { service: "alpha", yaml: "x" });
    assert.deepEqual(postRes, { valid: true });
    assert.equal(calls[1].init.headers["X-Requested-With"], "HedwigConsole");
    assert.equal(calls[1].init.headers["Content-Type"], "application/json");

    await assert.rejects(
      () => apiRequest("GET", "/hedwig/admin/services"),
      (err) => err instanceof ApiError && err.status === 401 && err.message === "unauthorized"
    );
    assert.equal(unauthorizedCount, 1);
  } finally {
    globalThis.fetch = originalFetch;
    setUnauthorizedHandler(null);
  }
});

test("auth state updates in-memory without localStorage/sessionStorage", async () => {
  const originalFetch = globalThis.fetch;
  globalThis.fetch = async (url) => {
    if (url === "/hedwig/console/api/login") {
      return new Response(JSON.stringify({ authenticated: true, username: "admin" }), { status: 200 });
    }
    if (url === "/hedwig/console/api/session") {
      return new Response(JSON.stringify({ authenticated: true, username: "admin" }), { status: 200 });
    }
    if (url === "/hedwig/console/api/logout") {
      return new Response(JSON.stringify({ authenticated: false }), { status: 200 });
    }
    return new Response("{}", { status: 404 });
  };

  try {
    clearSessionState();
    assert.equal(getAuthState().authenticated, false);

    await login("admin", "secret");
    assert.equal(getAuthState().authenticated, true);
    assert.equal(getAuthState().username, "admin");

    await refreshSession();
    assert.equal(getAuthState().authenticated, true);

    await logout();
    assert.equal(getAuthState().authenticated, false);
    assert.equal(getAuthState().username, "");
  } finally {
    globalThis.fetch = originalFetch;
  }
});

test("dashboard presents concise, consistent installation status", async () => {
  const originalFetch = globalThis.fetch;
  globalThis.fetch = async () => new Response(JSON.stringify({
    status: { storage_ok: true, app_version: "2.2.0" },
    services: { active: 1, total: 1 },
    templates: { templates: 0, locales: 0, services: 0 },
    whatsapp: {
      sending_enabled: false,
      default_provider: "none",
      meta: { enabled: false, webhooks_enabled: false },
      evolution: { enabled: false },
    },
    email: { enabled: false },
    deliveries: {
      total: 2,
      by_status: { failed: 1, reported: 1 },
      recent_failures: [{
        delivery_id: "delivery_1",
        service: "alpha",
        channel: "email",
        recipient_masked: "k***@example.com",
        status: "reported",
        updated_at: "2026-12-14T12:00:00Z",
      }],
    },
  }), { status: 200 });

  try {
    const container = { innerHTML: "" };
    await renderDashboardPage(container);

    assert.match(container.innerHTML, /<div class="dashboard">/);
    assert.doesNotMatch(container.innerHTML, /<main/);
    assert.match(container.innerHTML, /<span class="dashboard-label">Storage<\/span>/);
    assert.match(container.innerHTML, /Available/);
    assert.doesNotMatch(container.innerHTML, /API &amp; Storage/);
    assert.match(container.innerHTML, /0 locales · 0 template services/);
    assert.match(container.innerHTML, /2 failed or reported/);
    assert.match(container.innerHTML, /Recent delivery issues/);
    assert.match(container.innerHTML, /View all/);
    assert.doesNotMatch(container.innerHTML, /Filter failed/);
    assert.match(container.innerHTML, /Default WhatsApp provider:/);
    assert.match(container.innerHTML, /<strong>None<\/strong>/);
  } finally {
    globalThis.fetch = originalFetch;
  }
});

test("apiRequest sends admin Bearer token when provided and handles 401 without logging out session", async () => {
  const originalFetch = globalThis.fetch;
  let sessionCleared = 0;
  let adminCleared = 0;
  setUnauthorizedHandler(() => { sessionCleared += 1; });
  setAdminUnauthorizedHandler(() => { adminCleared += 1; });
  setAdminTokenProvider(() => "bad-admin-token");

  globalThis.fetch = async () => new Response(JSON.stringify({ error: "unauthorized" }), { status: 401 });

  try {
    await assert.rejects(
      () => apiRequest("GET", "/hedwig/admin/services"),
      (err) => err instanceof ApiError && err.status === 401 && err.message === "Invalid admin token"
    );
    assert.equal(adminCleared, 1);
    assert.equal(sessionCleared, 0);
  } finally {
    globalThis.fetch = originalFetch;
    setAdminTokenProvider(null);
    setAdminUnauthorizedHandler(null);
    setUnauthorizedHandler(null);
  }
});
