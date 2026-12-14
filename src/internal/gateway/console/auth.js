import { api } from "./api.js";

const state = {
  checked: false,
  authenticated: false,
  username: "",
};

const listeners = new Set();

export function getAuthState() {
  return { ...state };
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
  } catch {
    state.checked = true;
    state.authenticated = false;
    state.username = "";
  }
  notify();
  return getAuthState();
}

export async function login(username, password) {
  const res = await api.login(username, password);
  state.checked = true;
  state.authenticated = Boolean(res && res.authenticated);
  state.username = (res && res.username) || username;
  notify();
  return res;
}

export async function logout() {
  try {
    await api.logout();
  } finally {
    state.checked = true;
    state.authenticated = false;
    state.username = "";
    notify();
  }
}

export function clearSessionState() {
  state.checked = true;
  state.authenticated = false;
  state.username = "";
  notify();
}
