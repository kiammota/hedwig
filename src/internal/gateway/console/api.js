let unauthorizedHandler = null;
let adminUnauthorizedHandler = null;
let adminTokenProvider = null;

export function setUnauthorizedHandler(fn) {
  unauthorizedHandler = fn;
}

export function setAdminUnauthorizedHandler(fn) {
  adminUnauthorizedHandler = fn;
}

export function setAdminTokenProvider(fn) {
  adminTokenProvider = fn;
}

export class ApiError extends Error {
  constructor(status, message, data = null) {
    super(message);
    this.status = status;
    this.data = data;
  }
}

export async function apiRequest(method, path, body = undefined, { skipUnauthorized = false } = {}) {
  const headers = {};
  if (method !== "GET" && method !== "HEAD") {
    headers["X-Requested-With"] = "HedwigConsole";
  }
  const adminToken = typeof adminTokenProvider === "function" ? String(adminTokenProvider() || "").trim() : "";
  const sentAdminToken = Boolean(adminToken);
  if (sentAdminToken) {
    headers["Authorization"] = `Bearer ${adminToken}`;
  }
  const init = {
    method,
    credentials: "same-origin",
    headers,
  };
  if (body !== undefined) {
    headers["Content-Type"] = "application/json";
    init.body = JSON.stringify(body);
  }

  const res = await fetch(path, init);
  let data = null;
  const text = await res.text();
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = { error: text };
    }
  }

  if (res.status === 401 && !skipUnauthorized) {
    if (sentAdminToken) {
      if (typeof adminUnauthorizedHandler === "function") {
        adminUnauthorizedHandler();
      }
      throw new ApiError(401, "Invalid admin token", data);
    }
    if (typeof unauthorizedHandler === "function") {
      unauthorizedHandler();
    }
  }

  if (!res.ok) {
    const msg = (data && data.error) || `Request failed (${res.status})`;
    throw new ApiError(res.status, msg, data);
  }
  return data;
}

export const api = {
  session: () => apiRequest("GET", "/hedwig/console/api/session", undefined, { skipUnauthorized: true }),
  login: (username, password) => apiRequest("POST", "/hedwig/console/api/login", { username, password }, { skipUnauthorized: true }),
  logout: () => apiRequest("POST", "/hedwig/console/api/logout", undefined, { skipUnauthorized: true }),
  overview: () => apiRequest("GET", "/hedwig/console/api/overview"),
  listServices: () => apiRequest("GET", "/hedwig/admin/services"),
  createService: (service, description) => apiRequest("POST", "/hedwig/admin/services", { service, description }),
  rotateServiceKey: (service) => apiRequest("POST", `/hedwig/admin/services/${encodeURIComponent(service)}/rotate-key`),
  revokeService: (service) => apiRequest("DELETE", `/hedwig/admin/services/${encodeURIComponent(service)}`),
  templates: () => apiRequest("GET", "/hedwig/console/api/templates"),
  getTemplate: (service) => apiRequest("GET", `/hedwig/console/api/templates/${encodeURIComponent(service)}`),
  saveTemplate: (service, document) => apiRequest("PUT", `/hedwig/console/api/templates/${encodeURIComponent(service)}`, { document }),
  deleteTemplate: (service) => apiRequest("DELETE", `/hedwig/console/api/templates/${encodeURIComponent(service)}`),
  validateTemplate: (service, yaml) => apiRequest("POST", "/hedwig/console/api/templates/validate", { service, yaml }),
  listDeliveries: (params) => {
    const qs = new URLSearchParams();
    for (const [k, v] of Object.entries(params || {})) {
      if (v !== undefined && v !== null && String(v).trim() !== "") {
        qs.set(k, String(v).trim());
      }
    }
    const query = qs.toString();
    return apiRequest("GET", `/hedwig/console/api/deliveries${query ? `?${query}` : ""}`);
  },
  getDelivery: (id) => apiRequest("GET", `/hedwig/console/api/deliveries/${encodeURIComponent(id)}`),
  settings: () => apiRequest("GET", "/hedwig/console/api/settings"),
};
