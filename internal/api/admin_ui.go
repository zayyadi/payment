package api

import (
	"net/http"
)

const adminUIHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<title>Payments Admin</title>
<style>
  :root { --bg: #f8fafc; --card: #ffffff; --border: #dbe3ee; --text: #0f172a; --muted: #5b6b82; --accent: #1463ff; --ok: #0b7a3b; --err: #b42318; }
  * { box-sizing: border-box; }
  body { font-family: system-ui, -apple-system, "Segoe UI", sans-serif; margin: 0; background: var(--bg); color: var(--text); }
  header { background: var(--card); border-bottom: 1px solid var(--border); padding: 16px 24px; display: flex; flex-wrap: wrap; gap: 12px; align-items: center; justify-content: space-between; }
  header h1 { margin: 0; font-size: 20px; }
  .pill { display: inline-flex; align-items: center; gap: 6px; padding: 4px 10px; border-radius: 999px; font-size: 13px; background: #eef2f7; color: var(--muted); }
  .pill::before { content: ""; width: 8px; height: 8px; border-radius: 50%; background: var(--muted); }
  .pill.ok::before { background: var(--ok); }
  .pill.bad::before { background: var(--err); }
  main { max-width: 1180px; margin: 0 auto; padding: 20px 16px 40px; }
  .grid { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 16px; }
  @media (max-width: 860px) { .grid { grid-template-columns: 1fr; } }
  fieldset { background: var(--card); border: 1px solid var(--border); border-radius: 10px; margin: 0 0 16px; padding: 14px 16px; }
  legend { font-weight: 650; padding: 0 4px; }
  label { display: block; font-size: 13px; color: var(--muted); margin: 10px 0 4px; }
  input { width: 100%; padding: 9px 10px; border: 1px solid var(--border); border-radius: 7px; font: inherit; }
  input:focus { outline: 2px solid rgba(20, 99, 255, .25); border-color: var(--accent); }
  .row { display: flex; flex-wrap: wrap; gap: 8px; align-items: flex-end; margin-top: 10px; }
  .row > div { flex: 1 1 150px; }
  button { padding: 9px 13px; border-radius: 7px; border: 1px solid var(--border); background: var(--card); cursor: pointer; font: inherit; }
  button:hover { border-color: var(--accent); color: var(--accent); }
  button.primary { background: var(--accent); border-color: var(--accent); color: #fff; }
  button.primary:hover { filter: brightness(0.95); color: #fff; }
  button.danger { border-color: #f1b8b2; color: var(--err); }
  button.danger:hover { border-color: var(--err); }
  #out { background: #0b1220; color: #dbe7ff; padding: 14px; border-radius: 10px; white-space: pre-wrap; word-break: break-word; min-height: 160px; margin: 0; font-size: 13px; line-height: 1.45; }
  #out.ok { border-left: 4px solid #22c55e; }
  #out.err { border-left: 4px solid #ef4444; }
  .hint { font-size: 13px; color: var(--muted); margin: 6px 0 0; }
  .status { font-size: 14px; }
  .spacer { flex: 1; }
</style>
</head>
<body>
<header>
  <h1>Payments Admin</h1>
  <div class="status">
    <span id="apiStatus" class="pill">checking API…</span>
    <span id="who" class="pill">not logged in</span>
    <button id="logoutBtn" onclick="logout()" style="display:none">Log out</button>
  </div>
</header>
<main>
  <p class="hint">Log in as an admin (a user whose id is in ADMIN_USER_IDS). If 2FA is enabled, enter the current TOTP code below before using an action.</p>

  <fieldset>
    <legend>1. Login and 2FA</legend>
    <div class="row">
      <div>
        <label for="email">Admin email or @handle</label>
        <input id="email" autocomplete="username" value="boss@example.com" />
      </div>
      <div>
        <label for="pass">Password</label>
        <input id="pass" type="password" autocomplete="current-password" />
      </div>
      <div>
        <label for="totp">TOTP code (when 2FA is on)</label>
        <input id="totp" inputmode="numeric" maxlength="6" placeholder="123456" autocomplete="one-time-code" />
      </div>
      <div style="flex:0 0 auto">
        <button class="primary" onclick="login()">Log in</button>
      </div>
    </div>
    <div class="row">
      <div style="flex:0 0 auto"><button onclick="enrollTOTP()">Enroll TOTP</button></div>
      <div style="flex:0 0 auto"><button onclick="confirmTOTP()">Confirm TOTP with code above</button></div>
    </div>
  </fieldset>

  <div class="grid">
    <div>
      <fieldset>
        <legend>2. Wallets</legend>
        <div class="row">
          <div><label for="walletUser">User id</label><input id="walletUser" placeholder="usr_…" /></div>
          <div><label for="walletReason">Reason</label><input id="walletReason" placeholder="fraud review" /></div>
        </div>
        <div class="row">
          <div style="flex:0 0 auto"><button class="danger" onclick="freeze(true)">Freeze wallet</button></div>
          <div style="flex:0 0 auto"><button onclick="freeze(false)">Unfreeze wallet</button></div>
        </div>
      </fieldset>

      <fieldset>
        <legend>3. Payments</legend>
        <div class="row">
          <div><label for="payID">Payment id</label><input id="payID" placeholder="pay_…" /></div>
          <div><label for="payReason">Reason</label><input id="payReason" placeholder="customer dispute" /></div>
        </div>
        <div class="row">
          <div style="flex:0 0 auto"><button class="danger" onclick="reverse()">Reverse payment</button></div>
        </div>
      </fieldset>

      <fieldset>
        <legend>4. KYC tier</legend>
        <div class="row">
          <div><label for="kycUser">User id</label><input id="kycUser" placeholder="usr_…" /></div>
          <div><label for="kycTier">Tier</label><input id="kycTier" type="number" min="1" max="3" value="3" /></div>
          <div><label for="kycReason">Reason</label><input id="kycReason" placeholder="manual upgrade" /></div>
        </div>
        <div class="row">
          <div style="flex:0 0 auto"><button onclick="grantTier()">Set tier</button></div>
        </div>
      </fieldset>
    </div>

    <div>
      <fieldset>
        <legend>5. Audit log</legend>
        <div class="row">
          <div style="flex:0 0 auto"><button onclick="listAudit()">List audit</button></div>
          <div style="flex:0 0 auto"><button onclick="verifyAudit()">Verify chain</button></div>
        </div>
      </fieldset>

      <fieldset>
        <legend>6. Reconciliation</legend>
        <div class="row">
          <div style="flex:0 0 auto"><button onclick="listRecon()">List open exceptions</button></div>
        </div>
        <div class="row">
          <div><label for="reconID">Exception id</label><input id="reconID" placeholder="rex_…" /></div>
          <div><label for="reconReason">Reason</label><input id="reconReason" placeholder="checked settlement" /></div>
        </div>
        <div class="row">
          <div style="flex:0 0 auto"><button onclick="resolveRecon()">Resolve exception</button></div>
        </div>
        <div class="row">
          <div><label for="reconDate">Single date (blank = yesterday)</label><input id="reconDate" placeholder="YYYY-MM-DD" /></div>
          <div><label for="reconFrom">Backfill from</label><input id="reconFrom" placeholder="YYYY-MM-DD" /></div>
          <div><label for="reconTo">Backfill to</label><input id="reconTo" placeholder="YYYY-MM-DD" /></div>
        </div>
        <div class="row">
          <div style="flex:0 0 auto"><button onclick="runRecon()">Run reconciliation</button></div>
        </div>
      </fieldset>

      <fieldset>
        <legend>Result</legend>
        <pre id="out">Ready.</pre>
      </fieldset>
    </div>
  </div>
</main>

<script>
let token = "";

function show(x, ok) {
  const el = document.getElementById("out");
  el.className = ok === true ? "ok" : ok === false ? "err" : "";
  el.textContent = typeof x === "string" ? x : JSON.stringify(x, null, 2);
}

function setWho(text, loggedIn) {
  const el = document.getElementById("who");
  el.textContent = text;
  el.className = "pill" + (loggedIn ? " ok" : "");
  document.getElementById("logoutBtn").style.display = loggedIn ? "" : "none";
}

async function checkHealth() {
  const el = document.getElementById("apiStatus");
  try {
    const res = await fetch("/readyz");
    if (res.ok) {
      el.textContent = "API healthy";
      el.className = "pill ok";
    } else {
      const data = await res.json().catch(() => ({}));
      el.textContent = "API degraded" + (data.error ? ": " + data.error : "");
      el.className = "pill bad";
    }
  } catch (e) {
    el.textContent = "API unreachable";
    el.className = "pill bad";
  }
}

async function api(method, path, body) {
  const headers = { "Content-Type": "application/json" };
  if (token) headers["Authorization"] = "Bearer " + token;
  const code = document.getElementById("totp").value.trim();
  if (code) headers["X-TOTP-Code"] = code;
  try {
    const res = await fetch(path, {
      method: method,
      headers: headers,
      body: body ? JSON.stringify(body) : undefined,
    });
    let data;
    try { data = await res.json(); } catch (e) { data = {}; }
    show({ status: res.status, body: data }, res.ok);
    return { ok: res.ok, status: res.status, data: data };
  } catch (e) {
    show({ error: String(e) }, false);
    return { ok: false, data: {} };
  }
}

async function login() {
  const res = await api("POST", "/v1/auth/login", {
    identifier: document.getElementById("email").value,
    password: document.getElementById("pass").value,
  });
  if (res.ok && res.data.token) {
    token = res.data.token;
    const handle = res.data.user && res.data.user.handle ? res.data.user.handle : "admin";
    setWho("logged in as @" + handle, true);
  }
}

function logout() {
  api("POST", "/v1/auth/logout", {});
  token = "";
  setWho("not logged in", false);
}

async function enrollTOTP() {
  const res = await api("POST", "/v1/admin/totp/enroll");
  if (res.ok) {
    show(res.data);
    alert("Add this secret to your authenticator:\n\n" + res.data.secret +
          "\n\nURI:\n" + res.data.otpauth_uri +
          "\n\nThen enter a code above and click Confirm TOTP.");
  }
}

function confirmTOTP() {
  api("POST", "/v1/admin/totp/confirm", { code: document.getElementById("totp").value.trim() });
}

function freeze(on) {
  const id = document.getElementById("walletUser").value.trim();
  if (!id) return show("Enter a user id.", false);
  const reason = document.getElementById("walletReason").value;
  if (on && !confirm("Freeze wallet " + id + "? This blocks all debits.")) return;
  const action = on ? "freeze" : "unfreeze";
  api("POST", "/v1/admin/wallets/" + encodeURIComponent(id) + "/" + action, { reason: reason });
}

function reverse() {
  const id = document.getElementById("payID").value.trim();
  if (!id) return show("Enter a payment id.", false);
  if (!confirm("Reverse payment " + id + "? This posts a compensating ledger transaction.")) return;
  api("POST", "/v1/admin/payments/" + encodeURIComponent(id) + "/reverse",
      { reason: document.getElementById("payReason").value });
}

function grantTier() {
  const id = document.getElementById("kycUser").value.trim();
  if (!id) return show("Enter a user id.", false);
  const tier = parseInt(document.getElementById("kycTier").value, 10);
  if (!confirm("Set KYC tier for " + id + " to " + tier + "?")) return;
  api("POST", "/v1/admin/users/" + encodeURIComponent(id) + "/kyc", {
    tier: tier,
    reason: document.getElementById("kycReason").value,
  });
}

function listAudit() { api("GET", "/v1/admin/audit?limit=50"); }
function verifyAudit() { api("POST", "/v1/admin/audit/verify"); }
function listRecon() { api("GET", "/v1/admin/recon/exceptions?limit=50"); }

function resolveRecon() {
  const id = document.getElementById("reconID").value.trim();
  if (!id) return show("Enter an exception id.", false);
  api("POST", "/v1/admin/recon/exceptions/" + encodeURIComponent(id) + "/resolve",
      { reason: document.getElementById("reconReason").value });
}

function runRecon() {
  const body = {};
  const date = document.getElementById("reconDate").value.trim();
  const from = document.getElementById("reconFrom").value.trim();
  const to = document.getElementById("reconTo").value.trim();
  if (date) body.date = date;
  if (from) body.from = from;
  if (to) body.to = to;
  api("POST", "/v1/admin/recon/run", body);
}

document.getElementById("pass").addEventListener("keydown", function (e) {
  if (e.key === "Enter") login();
});
checkHealth();
setInterval(checkHealth, 15000);
</script>
</body>
</html>`

// handleAdminUI serves the admin web page. It is unauthenticated; the page calls
// the authenticated /v1/admin API itself.
func (d Deps) handleAdminUI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(adminUIHTML))
}
