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
    applyPlanet(st.planet);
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

  function pad2(n) { return (n < 10 ? "0" : "") + n; }

  function tzLabel(d) {
    // getTimezoneOffset returns minutes behind UTC (UTC+8 -> -480).
    var off = -d.getTimezoneOffset();
    if (off === 0) return "UTC";
    var sign = off > 0 ? "+" : "-";
    var abs = Math.abs(off);
    var h = Math.floor(abs / 60);
    var m = abs % 60;
    return "UTC" + sign + h + (m ? ":" + pad2(m) : "");
  }

  function formatMs(ms) {
    if (!ms) return "";
    var d = new Date(Number(ms));
    if (isNaN(d.getTime())) return "";
    return d.getFullYear() + "-" + pad2(d.getMonth() + 1) + "-" + pad2(d.getDate()) + " " +
      pad2(d.getHours()) + ":" + pad2(d.getMinutes()) + ":" + pad2(d.getSeconds());
  }

  function formatTs(ms) {
    if (!ms) return "—";
    var d = new Date(Number(ms));
    var t = formatMs(ms);
    return t ? (String(ms) + "（" + t + " " + tzLabel(d) + "）") : String(ms);
  }

  function planetModeText(p) {
    if (!p) return "—";
    if (p.error && p.configured) return "私有 Planet（配置错误）";
    if (p.configured) {
      if (p.active) return "私有 Planet（已生效）";
      if (p.kernel_world_id) return "私有 Planet（未生效，内核仍为官方 Earth）";
      return "私有 Planet（等待内核重启）";
    }
    if (p.error) return "私有 Planet（配置错误）";
    if (p.kernel_world_id) return "官方 Earth";
    return "—（等待内核就绪）";
  }

  function applyPlanet(p) {
    $("planetMode").textContent = planetModeText(p);
    $("planetKernelId").textContent = (p && p.kernel_world_id) ? p.kernel_world_id : "—";
    $("planetKernelTs").textContent = (p && p.kernel_timestamp) ? formatTs(p.kernel_timestamp) : "—";
    var info = (p && p.info) ? p.info : null;
    $("planetWorldId").textContent = info ? info.world_id : "—";
    $("planetTs").textContent = info ? formatTs(info.timestamp) : "—";
    var src = "";
    if (p && p.configured && p.source === "upload") src = "已上传（面板）";
    else if (p && p.configured && p.source === "manual") src = "手工放置（数据目录）";
    $("planetSource").textContent = src || "—";
    showBanner($("planetErr"), (p && p.error) ? ("私有 planet 错误：" + p.error) : "");

    var box = $("planetRoots");
    box.textContent = "";
    if (info && info.roots && info.roots.length) {
      info.roots.forEach(function (r) {
        var wrap = document.createElement("div");
        wrap.className = "net";
        var head = document.createElement("div");
        head.className = "net-head";
        var name = document.createElement("span");
        name.className = "net-name";
        name.textContent = "Root " + text(r.address);
        head.appendChild(name);
        wrap.appendChild(head);
        var meta = document.createElement("div");
        meta.className = "net-meta";
        meta.textContent = (r.endpoints && r.endpoints.length) ? r.endpoints.join("  ·  ") : "（无稳定端点）";
        wrap.appendChild(meta);
        box.appendChild(wrap);
      });
      box.hidden = false;
    } else {
      box.hidden = true;
    }
  }

  function uploadPlanet() {
    var input = $("planetFile");
    var f = input.files && input.files[0];
    if (!f) {
      $("planetMsg").textContent = "请先选择 planet 文件";
      return;
    }
    var btn = $("planetUpload");
    btn.disabled = true;
    $("planetMsg").textContent = "上传中…";
    api("api/planet", {
      method: "POST",
      headers: { "Content-Type": "application/octet-stream" },
      body: f
    }).then(function (res) {
      input.value = "";
      var info = res && res.planet;
      $("planetMsg").textContent = info
        ? ("已保存（world=" + info.world_id + "），内核正在同步并重启…")
        : "已保存，内核正在同步并重启…";
      refresh();
    }).catch(function (e) {
      $("planetMsg").textContent = "上传失败：" + e.message;
    }).then(function () {
      btn.disabled = false;
    });
  }

  function restorePlanet() {
    var btn = $("planetRestore");
    btn.disabled = true;
    $("planetMsg").textContent = "恢复中…";
    api("api/planet", { method: "DELETE" }).then(function () {
      $("planetFile").value = "";
      $("planetMsg").textContent = "已恢复官方 Earth，内核正在重启…";
      refresh();
    }).catch(function (e) {
      $("planetMsg").textContent = "恢复失败：" + e.message;
    }).then(function () {
      btn.disabled = false;
    });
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

    $("planetUpload").addEventListener("click", function (ev) {
      ev.preventDefault();
      uploadPlanet();
    });
    $("planetRestore").addEventListener("click", function (ev) {
      ev.preventDefault();
      restorePlanet();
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
