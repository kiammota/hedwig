let unauthorizedHandler = null;

export function setUnauthorizedHandler(fn) {
  unauthorizedHandler = fn;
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

  if (res.status === 401 && !skipUnauthorized && typeof unauthorizedHandler === "function") {
    unauthorizedHandler();
  }

  if (!res.ok) {
    const msg = (data && data.error) || `Request failed (${res.status})`;
    throw new ApiError(res.status, msg, data);
  }
  return data;
}

export const api = {
  session: () => apiRequest("GET", "/console/api/session", undefined, { skipUnauthorized: true }),
  login: (username, password) => apiRequest("POST", "/console/api/login", { username, password }, { skipUnauthorized: true }),
  logout: () => apiRequest("POST", "/console/api/logout", undefined, { skipUnauthorized: true }),
  overview: () => apiRequest("GET", "/console/api/overview"),
  listServices: () => apiRequest("GET", "/admin/services"),
  createService: (service, description) => apiRequest("POST", "/admin/services", { service, description }),
  rotateServiceKey: (service) => apiRequest("POST", `/admin/services/${encodeURIComponent(service)}/rotate-key`),
  revokeService: (service) => apiRequest("DELETE", `/admin/services/${encodeURIComponent(service)}`),
  templates: () => apiRequest("GET", "/console/api/templates"),
  validateTemplate: (service, yaml) => apiRequest("POST", "/console/api/templates/validate", { service, yaml }),
  listDeliveries: (params) => {
    const qs = new URLSearchParams();
    for (const [k, v] of Object.entries(params || {})) {
      if (v !== undefined && v !== null && String(v).trim() !== "") {
        qs.set(k, String(v).trim());
      }
    }
    const query = qs.toString();
    return apiRequest("GET", `/console/api/deliveries${query ? `?${query}` : ""}`);
  },
  getDelivery: (id) => apiRequest("GET", `/console/api/deliveries/${encodeURIComponent(id)}`),
  settings: () => apiRequest("GET", "/console/api/settings"),
};
