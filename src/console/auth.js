import { api } from "./api.js";

let adminToken = "";

const state = {
  checked: false,
  authenticated: false,
  username: "",
  adminAuthorized: false,
};

const listeners = new Set();

export function getAuthState() {
  return { ...state };
}

export function getAdminToken() {
  return adminToken;
}

export function setAdminToken(token) {
  adminToken = String(token || "").trim();
  state.adminAuthorized = Boolean(adminToken);
  notify();
}

export function clearAdminToken() {
  if (!adminToken && !state.adminAuthorized) return;
  adminToken = "";
  state.adminAuthorized = false;
  notify();
}

export function subscribeAuth(fn) {
  listeners.add(fn);
  return () => listeners.delete(fn);
}

function notify() {
  const snap = getAuthState();
  for (const fn of listeners) {
    fn(snap);
  }
}

export async function refreshSession() {
  try {
    const res = await api.session();
    state.checked = true;
    state.authenticated = Boolean(res && res.authenticated);
    state.username = (res && res.username) || "";
    state.adminAuthorized = Boolean((res && res.admin_authorized) || adminToken);
  } catch {
    state.checked = true;
    state.authenticated = false;
    state.username = "";
    state.adminAuthorized = false;
  }
  notify();
  return getAuthState();
}

export async function login(username, password) {
  const res = await api.login(username, password);
  state.checked = true;
  state.authenticated = Boolean(res && res.authenticated);
  state.username = (res && res.username) || username;
  state.adminAuthorized = Boolean(adminToken);
  notify();
  return res;
}

export async function logout() {
  try {
    await api.logout();
  } finally {
    adminToken = "";
    state.checked = true;
    state.authenticated = false;
    state.username = "";
    state.adminAuthorized = false;
    notify();
  }
}

export function clearSessionState() {
  adminToken = "";
  state.checked = true;
  state.authenticated = false;
  state.username = "";
  state.adminAuthorized = false;
  notify();
}
