/* ErrorLens crash-report form. SDKs load this script after an error; it asks the user what happened and
   sends the answer with the error's id. Options come from the script's query string: dsn, eventId, and
   optionally name, email, title, subtitle, subtitle2, labelName, labelEmail, labelComments, labelSubmit,
   labelClose, successMessage. Builds its DOM without HTML strings. */
(function () {
  "use strict";
  var script = document.currentScript;
  if (!script || !script.src) return;
  var src = new URL(script.src);
  var q = src.searchParams;
  var opt = function (k, d) { var v = q.get(k); return v === null || v === "" ? d : v; };
  var post = src.origin + src.pathname + "?dsn=" + encodeURIComponent(q.get("dsn") || "") + "&eventId=" + encodeURIComponent(q.get("eventId") || "");

  function el(tag, attrs, children) {
    var n = document.createElement(tag);
    for (var k in attrs || {}) {
      if (k === "text") n.textContent = attrs[k];
      else n.setAttribute(k, attrs[k]);
    }
    (children || []).forEach(function (c) { n.appendChild(c); });
    return n;
  }

  var css = ".el-rd-backdrop{position:fixed;inset:0;background:rgba(0,0,0,.55);z-index:2147483646;display:flex;align-items:center;justify-content:center;padding:16px;font:14px/1.45 system-ui,-apple-system,Segoe UI,Roboto,sans-serif}" +
    ".el-rd{background:#fff;color:#1d1d26;border-radius:10px;max-width:480px;width:100%;padding:24px;box-shadow:0 12px 48px rgba(0,0,0,.3)}" +
    ".el-rd h2{margin:0 0 4px;font-size:20px}.el-rd p{margin:0 0 12px;color:#5b5b6b}" +
    ".el-rd label{display:block;margin:10px 0 4px;font-weight:600}" +
    ".el-rd input,.el-rd textarea{width:100%;box-sizing:border-box;border:1px solid #c9c9d6;border-radius:6px;padding:8px;font:inherit;color:inherit;background:#fff}" +
    ".el-rd textarea{min-height:96px;resize:vertical}" +
    ".el-rd .el-rd-row{display:flex;gap:8px;justify-content:flex-end;margin-top:16px}" +
    ".el-rd button{border:0;border-radius:6px;padding:9px 16px;font:inherit;font-weight:600;cursor:pointer}" +
    ".el-rd .el-rd-submit{background:#6d5bd0;color:#fff}.el-rd .el-rd-close{background:#ececf3;color:#1d1d26}" +
    ".el-rd .el-rd-error{color:#c0392b;margin-top:8px}" +
    "@media (prefers-color-scheme:dark){.el-rd{background:#1f1f29;color:#ececf3}.el-rd p{color:#a5a5b8}.el-rd input,.el-rd textarea{background:#15151d;border-color:#3a3a4a}.el-rd .el-rd-close{background:#2e2e3b;color:#ececf3}}";

  var style = el("style", { text: css });
  var name = el("input", { type: "text", name: "name", autocomplete: "name", maxlength: "128" });
  name.value = opt("name", "");
  var email = el("input", { type: "email", name: "email", autocomplete: "email", maxlength: "254" });
  email.value = opt("email", "");
  var comments = el("textarea", { name: "comments", required: "required", maxlength: "4096", placeholder: opt("commentsPlaceholder", "I clicked on 'Pay' and…") });
  var error = el("div", { class: "el-rd-error", role: "alert" });
  var submit = el("button", { type: "submit", class: "el-rd-submit", text: opt("labelSubmit", "Send report") });
  var close = el("button", { type: "button", class: "el-rd-close", text: opt("labelClose", "Close") });
  var form = el("form", { class: "el-rd", role: "dialog", "aria-modal": "true", "aria-labelledby": "el-rd-title" }, [
    el("h2", { id: "el-rd-title", text: opt("title", "It looks like we're having issues.") }),
    el("p", { text: opt("subtitle", "Our team has been notified.") + " " + opt("subtitle2", "If you'd like to help, tell us what happened below.") }),
    el("label", { text: opt("labelName", "Name") }), name,
    el("label", { text: opt("labelEmail", "Email") }), email,
    el("label", { text: opt("labelComments", "What happened?") }), comments,
    error,
    el("div", { class: "el-rd-row" }, [close, submit]),
  ]);
  var backdrop = el("div", { class: "el-rd-backdrop" }, [form]);

  function done() {
    if (backdrop.parentNode) backdrop.parentNode.removeChild(backdrop);
    if (style.parentNode) style.parentNode.removeChild(style);
    document.removeEventListener("keydown", onKey);
    try { window.postMessage("__sentry_reportdialog_closed__", "*"); window.postMessage("__errorlens_reportdialog_closed__", "*"); } catch (e) { /* ignore */ }
  }
  function onKey(e) { if (e.key === "Escape") done(); }

  close.addEventListener("click", done);
  backdrop.addEventListener("click", function (e) { if (e.target === backdrop) done(); });
  document.addEventListener("keydown", onKey);
  form.addEventListener("submit", function (e) {
    e.preventDefault();
    error.textContent = "";
    if (!comments.value.trim()) { error.textContent = opt("errorComments", "Please tell us what happened."); return; }
    submit.disabled = true;
    var body = new URLSearchParams({ name: name.value, email: email.value, comments: comments.value });
    fetch(post, { method: "POST", body: body, credentials: "omit" }).then(function (r) {
      if (!r.ok) throw new Error(String(r.status));
      while (form.firstChild) form.removeChild(form.firstChild);
      form.appendChild(el("h2", { text: opt("successMessage", "Thank you! Your feedback has been sent.") }));
      var row = el("div", { class: "el-rd-row" }, [close]);
      form.appendChild(row);
      close.focus();
    }).catch(function () {
      submit.disabled = false;
      error.textContent = opt("errorGeneric", "Sorry, that didn't work. Please try again.");
    });
  });

  document.head.appendChild(style);
  document.body.appendChild(backdrop);
  (name.value ? comments : name).focus();
})();
