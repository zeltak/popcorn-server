package server

import "net/http"

// linkPage approves a TV sign-in code from any phone browser. The TV shows a
// QR code for /link?code=…; the page signs the phone in if needed (sharing the
// web client's popcornToken in localStorage) and calls /api/auth/qr/complete.
// The code itself never appears in the HTML the server sends; the script reads
// it from the URL and only ever writes it with textContent.
func (a *App) linkPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")
	_, _ = w.Write([]byte(linkPageHTML))
}

const linkPageHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<meta name="color-scheme" content="dark">
<link rel="icon" type="image/png" sizes="64x64" href="/favicon.png" />
<title>Sign in your TV</title>
<style>
  :root { --deep:#0f1d27; --slate:#1d3240; --pool:#5ed6dc; --ice:#9fc4ff; --text:#eef5f8; --error:#ff8a80; }
  * { box-sizing:border-box; }
  body { margin:0; min-height:100vh; background:linear-gradient(160deg,#1b3140,#0f1d27 70%); color:var(--text);
         font:17px/1.45 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;
         display:flex; align-items:center; justify-content:center; padding:24px 16px; }
  main { width:100%; max-width:400px; }
  .brand { display:flex; align-items:center; gap:10px; font-weight:700; font-size:22px; margin-bottom:28px; }
  .brand svg { width:34px; height:34px; }
  h1 { font-size:26px; margin:0 0 8px; }
  p { margin:0 0 18px; color:var(--ice); }
  .code { display:inline-block; font:600 20px/1 ui-monospace,Menlo,monospace; letter-spacing:3px; color:var(--text);
          background:var(--slate); padding:10px 14px; border-radius:10px; margin:0 0 20px; }
  label { display:block; font-size:14px; color:var(--ice); margin:14px 0 6px; }
  input { width:100%; font:inherit; color:var(--text); background:var(--slate); border:2px solid transparent;
          border-radius:12px; padding:13px 14px; outline:none; }
  input:focus { border-color:var(--pool); }
  button { width:100%; margin-top:22px; font-family:inherit; font-size:18px; font-weight:600; line-height:1; color:var(--deep); background:var(--pool);
           border:0; border-radius:14px; padding:16px; cursor:pointer; }
  button.secondary { background:transparent; color:var(--ice); border:2px solid var(--slate); margin-top:12px; }
  button:disabled { opacity:.55; cursor:default; }
  .msg { margin-top:16px; min-height:1.4em; }
  .msg.error { color:var(--error); }
  .done { font-size:54px; margin-bottom:8px; }
  [hidden] { display:none !important; }
</style>
</head>
<body>
<main>
  <div class="brand">
    <svg viewBox="0 0 40 40" fill="none" stroke-width="3.4" stroke-linecap="round" aria-hidden="true">
      <path d="M33 11.5A15.5 15.5 0 1 0 33 28.5" stroke="#5ed6dc"/>
      <path d="M28 15A9.5 9.5 0 1 0 28 25" stroke="#9fc4ff"/>
    </svg>
    Cinnamon
  </div>

  <section id="approve" hidden>
    <h1>Sign in your TV?</h1>
    <p>Check that your TV shows this code, then approve it to sign the TV in as <strong id="who"></strong>.</p>
    <div class="code" id="code"></div>
    <button id="approveBtn" type="button">Approve TV sign-in</button>
    <button id="switchBtn" class="secondary" type="button">Use a different account</button>
  </section>

  <section id="login" hidden>
    <h1>Sign in to approve your TV</h1>
    <p>Use your Cinnamon account. Your TV will be signed in to the same account.</p>
    <form id="loginForm">
      <label for="username">Username</label>
      <input id="username" autocomplete="username" autocapitalize="none" autocorrect="off" required>
      <label for="password">Password</label>
      <input id="password" type="password" autocomplete="current-password" required>
      <button id="loginBtn" type="submit">Sign in</button>
    </form>
  </section>

  <section id="success" hidden>
    <div class="done">✓</div>
    <h1>Your TV is signing in</h1>
    <p>It will open Cinnamon in a few seconds. You can close this page.</p>
  </section>

  <section id="problem" hidden>
    <h1>Can't approve this code</h1>
    <p id="problemText"></p>
  </section>

  <div class="msg" id="msg" role="status" aria-live="polite"></div>
</main>
<script>
(() => {
  const TOKEN_KEY = "popcornToken";
  const code = (new URLSearchParams(location.search).get("code") || "").trim();
  const $ = (id) => document.getElementById(id);
  const sections = ["approve", "login", "success", "problem"];
  const show = (id) => { sections.forEach((s) => { $(s).hidden = s !== id; }); setMsg(""); };
  const setMsg = (text, error) => { $("msg").textContent = text; $("msg").className = "msg" + (error ? " error" : ""); };
  const getToken = () => { try { return localStorage.getItem(TOKEN_KEY) || ""; } catch { return ""; } };
  const setToken = (t) => { try { t ? localStorage.setItem(TOKEN_KEY, t) : localStorage.removeItem(TOKEN_KEY); } catch {} };
  const fail = (text) => { $("problemText").textContent = text; show("problem"); };

  async function call(path, options = {}) {
    const headers = { "Content-Type": "application/json" };
    const token = getToken();
    if (token) headers.Authorization = "Bearer " + token;
    const res = await fetch(path, { method: options.method || "GET", headers, body: options.body ? JSON.stringify(options.body) : undefined, credentials: "same-origin" });
    let data = null;
    try { data = await res.json(); } catch {}
    return { status: res.status, data };
  }

  function describe(status) {
    if (status === 410) return "This code has expired. Your TV shows a new one automatically; scan that instead.";
    if (status === 409) return "This code has already been used. If your TV is still not signed in, scan the new code it shows.";
    if (status === 404) return "This code isn't valid on this server. Scan the code on your TV again.";
    return "Something went wrong (HTTP " + status + "). Try scanning the code again.";
  }

  async function showApprove() {
    const me = await call("/api/auth/me");
    if (me.status !== 200 || !me.data) { setToken(""); show("login"); $("username").focus(); return; }
    $("who").textContent = me.data.displayName || me.data.username || "you";
    show("approve");
  }

  $("approveBtn").addEventListener("click", async () => {
    $("approveBtn").disabled = true;
    setMsg("Approving…");
    try {
      const res = await call("/api/auth/qr/complete", { method: "POST", body: { code } });
      if (res.status === 200) { show("success"); return; }
      if (res.status === 401) { setToken(""); show("login"); return; }
      fail(describe(res.status));
    } catch { setMsg("Can't reach the server. Check that your phone is on the home network.", true); }
    finally { $("approveBtn").disabled = false; }
  });

  $("switchBtn").addEventListener("click", () => { setToken(""); show("login"); $("username").focus(); });

  $("loginForm").addEventListener("submit", async (event) => {
    event.preventDefault();
    $("loginBtn").disabled = true;
    setMsg("Signing in…");
    try {
      const res = await call("/api/auth/login", { method: "POST", body: { username: $("username").value.trim(), password: $("password").value } });
      $("password").value = "";
      if (res.status === 200 && res.data && res.data.token) { setToken(res.data.token); await showApprove(); return; }
      setMsg(res.status === 401 ? "Wrong username or password." : "Sign-in failed (HTTP " + res.status + ").", true);
    } catch { setMsg("Can't reach the server. Check that your phone is on the home network.", true); }
    finally { $("loginBtn").disabled = false; }
  });

  if (!/^[0-9a-f]{16,64}$/i.test(code)) { fail("This link has no valid sign-in code. Scan the QR code on your TV again."); return; }
  $("code").textContent = code.slice(0, 6).toUpperCase();
  // Expired or used codes are reported when approving; /api/auth/qr/poll is not
  // used here because it returns the TV's session token once approved.
  (async () => {
    if (getToken()) await showApprove(); else { show("login"); $("username").focus(); }
  })().catch(() => setMsg("Can't reach the server. Check that your phone is on the home network.", true));
})();
</script>
</body>
</html>
`
