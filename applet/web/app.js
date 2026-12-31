/* ZTEPlus ZeroTier plugin front-end. Relative URLs only (panel reverse proxy). */
(function () {
  "use strict";

  var $ = function (id) { return document.getElementById(id); };
  var pollTimer = null;
  var dirty = false;

  function api(path, opts) {
    return fetch(path, opts || {}).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (body) {
        if (!r.ok) {
          throw new Error((body && body.error) || ("HTTP " + r.status));
        }
        return body;
      });
    });
  }

  function setBadge(text, cls) {
    var b = $("badge");
    b.textContent = text;
    b.className = "badge" + (cls ? " " + cls : "");
  }

  function showBanner(el, text) {
    if (text) { el.textContent = text; el.hidden = false; }
    else { el.textContent = ""; el.hidden = true; }
  }

  function text(v) {
    return (v === undefined || v === null || v === "") ? "—" : String(v);
  }

  function applyStatus(st) {
    if (st.running) {
      if (st.ready) setBadge(st.online ? "运行中 · 在线" : "运行中", st.online ? "ok" : "warn");
      else setBadge("启动中…", "warn");
    } else {
      setBadge("未运行", "err");
    }
    $("address").textContent = text(st.address);
    $("version").textContent = text(st.version);
    $("online").textContent = st.ready ? (st.online ? "是" : "否") : "—";
    $("iface").textContent = text(st.interface);
    $("policy").textContent = st.policy_active ? "已启用" : "未启用";
    $("peers").textContent = typeof st.peer_count === "number" ? String(st.peer_count) : "—";
    showBanner($("err"), st.last_error || "");
    showBanner($("hint"), st.hint || "");

    var box = $("networks");
    box.textContent = "";
    var nets = st.networks || [];
    if (!nets.length) {
      var p = document.createElement("p");
      p.className = "muted";
      p.textContent = "暂无网络（在下方填入 Network ID 并保存）";
      box.appendChild(p);
    } else {
      nets.forEach(function (n) {
        box.appendChild(renderNetwork(n));
      });
    }
  }

  function renderNetwork(n) {
    var wrap = document.createElement("div");
    wrap.className = "net";

    var head = document.createElement("div");
    head.className = "net-head";
    var name = document.createElement("span");
    name.className = "net-name";
    name.textContent = text(n.name || "（未命名网络）");
    head.appendChild(name);

    var id = document.createElement("span");
    id.className = "net-id";
    id.textContent = text(n.id || n.nwid);
    head.appendChild(id);

    var status = document.createElement("span");
    var ok = n.status === "OK";
    status.className = "pill " + (ok ? "ok" : "warn");
    status.textContent = text(n.status || "未知");
    head.appendChild(status);

    if (n.type) {
      var type = document.createElement("span");
      type.className = "pill";
      type.textContent = n.type;
      head.appendChild(type);
    }
    wrap.appendChild(head);

    var meta = document.createElement("div");
    meta.className = "net-meta";
    var ips = (n.assignedAddresses && n.assignedAddresses.length) ? n.assignedAddresses.join(", ") : "未分配 IP";
    var dev = n.portDeviceName ? (" · 接口 " + n.portDeviceName) : "";
    meta.textContent = ips + dev;
    wrap.appendChild(meta);
    return wrap;
  }

  function fillForm(s) {
    if (dirty) return;
    $("networksInput").value = (s.networks || []).join("\n");
    $("allowManaged").checked = !!s.allow_managed;
    $("allowGlobal").checked = !!s.allow_global;
    $("allowDefault").checked = !!s.allow_default;
    $("allowDns").checked = !!s.allow_dns;
    $("policyRouting").checked = !!s.policy_routing;
    $("lanMasquerade").checked = !!s.lan_masquerade;
    $("lanAccessMasq").checked = !!s.lan_access_masq;
    $("port").value = s.primary_port || 9993;
  }

  function readForm() {
    var nets = $("networksInput").value.split(/[\s,;]+/).map(function (x) {
      return x.trim().toLowerCase();
    }).filter(function (x) { return x.length > 0; });
    return {
      networks: nets,
      primary_port: parseInt($("port").value, 10) || 9993,
      allow_managed: $("allowManaged").checked,
      allow_global: $("allowGlobal").checked,
      allow_default: $("allowDefault").checked,
      allow_dns: $("allowDns").checked,
      policy_routing: $("policyRouting").checked,
      lan_masquerade: $("lanMasquerade").checked,
      lan_access_masq: $("lanAccessMasq").checked
    };
  }

  function refresh() {
    api("api/status").then(function (st) {
      applyStatus(st);
      fillForm(st.settings || {});
    }).catch(function (e) {
      setBadge("连接失败", "err");
      showBanner($("err"), "读取状态失败：" + e.message);
    });
  }

  function schedule() {
    if (pollTimer) clearInterval(pollTimer);
    pollTimer = setInterval(function () {
      if (!document.hidden) refresh();
    }, 3000);
  }

  function init() {
    ["networksInput", "allowManaged", "allowGlobal", "allowDefault", "allowDns", "policyRouting", "lanMasquerade", "lanAccessMasq", "port"].forEach(function (id) {
      var el = $(id);
      el.addEventListener("input", function () { dirty = true; $("saved").textContent = ""; });
      el.addEventListener("change", function () { dirty = true; $("saved").textContent = ""; });
    });

    $("form").addEventListener("submit", function (ev) {
      ev.preventDefault();
      var btn = ev.target.querySelector("button[type=submit]");
      btn.disabled = true;
      $("saved").textContent = "保存中…";
      api("api/settings", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(readForm())
      }).then(function (res) {
        dirty = false;
        $("saved").textContent = "已保存，正在应用";
        fillForm(res.settings || {});
        refresh();
      }).catch(function (e) {
        $("saved").textContent = "";
        showBanner($("err"), "保存失败：" + e.message);
      }).then(function () {
        btn.disabled = false;
      });
    });

    document.addEventListener("visibilitychange", function () {
      if (!document.hidden) refresh();
    });

    refresh();
    schedule();
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", init);
  } else {
    init();
  }
})();
