import { login } from "../auth.js";
import { escapeHTML } from "../components.js";
import { icons } from "../icons.js";

export function renderLoginPage(container, onSuccess) {
  container.innerHTML = `
    <div class="login-wrap">
      <div class="card login-card">
        <div class="login-header">
          <div class="brand-mark">${icons.hedwig()}</div>
          <div>
            <div class="brand-title">Hedwig Console</div>
            <div class="brand-sub">Operator sign in</div>
          </div>
        </div>
        <div id="login-error" class="alert alert-error" style="display:none;margin-bottom:14px;"></div>
        <form id="login-form" autocomplete="on">
          <div class="form-group">
            <label class="form-label" for="login-username">Username</label>
            <input class="input" id="login-username" name="username" type="text" autocomplete="username" required autofocus />
          </div>
          <div class="form-group">
            <label class="form-label" for="login-password">Password</label>
            <div class="input-wrap">
              <input class="input" id="login-password" name="password" type="password" autocomplete="current-password" required />
              <button type="button" class="input-icon-btn" id="toggle-password" aria-label="Show password">
                ${icons.eye()}
              </button>
            </div>
          </div>
          <button type="submit" class="btn btn-primary" id="login-submit" style="width:100%;margin-top:6px;">
            Sign in
          </button>
        </form>
      </div>
    </div>
  `;

  const form = container.querySelector("#login-form");
  const usernameInput = container.querySelector("#login-username");
  const passwordInput = container.querySelector("#login-password");
  const toggleBtn = container.querySelector("#toggle-password");
  const submitBtn = container.querySelector("#login-submit");
  const errBox = container.querySelector("#login-error");

  let visible = false;
  toggleBtn?.addEventListener("click", () => {
    visible = !visible;
    passwordInput.type = visible ? "text" : "password";
    toggleBtn.innerHTML = visible ? icons.eyeOff() : icons.eye();
    toggleBtn.setAttribute("aria-label", visible ? "Hide password" : "Show password");
  });

  form?.addEventListener("submit", async (e) => {
    e.preventDefault();
    errBox.style.display = "none";
    const username = usernameInput.value.trim();
    const password = passwordInput.value;
    if (!username || !password) {
      errBox.textContent = "Username and password are required.";
      errBox.style.display = "block";
      return;
    }

    submitBtn.disabled = true;
    submitBtn.textContent = "Signing in...";
    try {
      await login(username, password);
      passwordInput.value = "";
      if (typeof onSuccess === "function") {
        onSuccess();
      }
    } catch (err) {
      const retry = err?.data?.retry_after_seconds;
      const msg = retry
        ? `${err.message} (retry in ${escapeHTML(retry)}s)`
        : (err?.message || "Sign in failed");
      errBox.textContent = msg;
      errBox.style.display = "block";
      submitBtn.disabled = false;
      submitBtn.textContent = "Sign in";
    }
  });
}
