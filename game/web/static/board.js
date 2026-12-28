(() => {
  const targetEl = document.getElementById("board-target");
  const stateEl = document.getElementById("board-state");
  const modeEl = document.getElementById("board-mode");
  const connEl = document.getElementById("board-conn");
  const clockEl = document.getElementById("board-clock");

  const kpiHealth = document.getElementById("kpi-health");
  const kpiProbes = document.getElementById("kpi-probes");
  const kpiAvail = document.getElementById("kpi-avail");
  const kpiMttr = document.getElementById("kpi-mttr");
  const kpiRecoveries = document.getElementById("kpi-recoveries");
  const kpiP95 = document.getElementById("kpi-p95");
  const kpiPods = document.getElementById("kpi-pods");
  const podBlocks = document.getElementById("pod-blocks");

  const qrBox = document.getElementById("qr-box");
  const joinUrlEl = document.getElementById("join-url");
  const playerCountEl = document.getElementById("player-count");
  const attackCountEl = document.getElementById("attack-count");
  const feedList = document.getElementById("feed-list");
  const lbBody = document.getElementById("lb-body");
  const kickCol = document.getElementById("kick-col");

  const compareSection = document.getElementById("compare-section");
  const compareGrid = document.getElementById("compare-grid");

  const toggleHostBtn = document.getElementById("toggle-host");
  const hostPanel = document.getElementById("host-panel");
  const hostTokenInput = document.getElementById("host-token-input");
  const hostRevertBtn = document.getElementById("host-revert");
  const hostStopBtn = document.getElementById("host-stop-all");
  const hostMsg = document.getElementById("host-msg");

  let renderedJoinUrl = "";
  let reconnectDelay = 1000;

  try {
    const saved = sessionStorage.getItem("bmc_host_token");
    if (saved) hostTokenInput.value = saved;
  } catch {}

  hostTokenInput.addEventListener("change", () => {
    try {
      sessionStorage.setItem("bmc_host_token", hostTokenInput.value.trim());
    } catch {}
  });

  toggleHostBtn.addEventListener("click", () => {
    const opening = hostPanel.classList.toggle("hidden") === false;
    kickCol.classList.toggle("hidden", !opening);
  });

  function hostToken() {
    return hostTokenInput.value.trim();
  }

  async function sendHostRound(action, target) {
    hostMsg.textContent = "";
    try {
      const res = await fetch("/api/host/round", {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          "X-Host-Token": hostToken(),
        },
        body: JSON.stringify({ action, target: target || "" }),
      });
      const data = await res.json();
      if (!res.ok) {
        hostMsg.textContent = data.error || "Host command rejected";
        return;
      }
      hostMsg.textContent = "OK: " + action;
    } catch {
      hostMsg.textContent = "Network error";
    }
  }

  document.querySelectorAll("[data-action]").forEach((btn) => {
    btn.addEventListener("click", () => {
      sendHostRound(btn.dataset.action, btn.dataset.target);
    });
  });

  hostRevertBtn.addEventListener("click", async () => {
    hostMsg.textContent = "";
    try {
      const res = await fetch("/api/host/revert", {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          "X-Host-Token": hostToken(),
        },
        body: JSON.stringify({}),
      });
      const data = await res.json();
      hostMsg.textContent = res.ok ? (data.summary || "Reverted") : (data.error || "Revert failed");
    } catch {
      hostMsg.textContent = "Network error";
    }
  });

  hostStopBtn.addEventListener("click", async () => {
    hostMsg.textContent = "";
    try {
      const res = await fetch("/api/host/stop", {
        method: "POST",
        headers: { "X-Host-Token": hostToken() },
      });
      const data = await res.json();
      hostMsg.textContent = res.ok ? "Stopped all active attacks" : (data.error || "Failed");
    } catch {
      hostMsg.textContent = "Network error";
    }
  });

  async function kickPlayer(id) {
    try {
      const res = await fetch("/api/host/players/" + encodeURIComponent(id), {
        method: "DELETE",
        headers: { "X-Host-Token": hostToken() },
      });
      const data = await res.json();
      hostMsg.textContent = res.ok ? "Player removed" : (data.error || "Failed");
    } catch {
      hostMsg.textContent = "Network error";
    }
  }

  function formatTime(secs) {
    const s = Math.max(0, Number(secs) || 0);
    const m = Math.floor(s / 60);
    const r = s % 60;
    return String(m).padStart(2, "0") + ":" + String(r).padStart(2, "0");
  }

  function renderQR(url) {
    if (!url || url === renderedJoinUrl) return;
    renderedJoinUrl = url;
    joinUrlEl.textContent = url;
    qrBox.innerHTML = window.renderQRSvg(url);
  }

  function renderPods(target, ready) {
    podBlocks.innerHTML = "";
    const baseline = target === "resilient" ? Math.max(5, ready) : Math.max(1, ready);
    for (let i = 0; i < baseline; i++) {
      const div = document.createElement("div");
      div.className = "pod-block" + (i >= ready ? " dead" : "");
      podBlocks.appendChild(div);
    }
  }

  function renderFeed(events) {
    feedList.innerHTML = "";
    if (!Array.isArray(events) || events.length === 0) {
      const li = document.createElement("li");
      li.className = "feed-item";
      li.textContent = "Waiting for players and host to start the round...";
      feedList.appendChild(li);
      return;
    }
    for (const ev of events) {
      const li = document.createElement("li");
      li.className = "feed-item " + (ev.type || "");
      const msg = document.createElement("span");
      msg.textContent = ev.message || "";
      const tm = document.createElement("span");
      tm.className = "time";
      tm.textContent = ev.at ? new Date(ev.at).toLocaleTimeString([], { hour12: false }) : "";
      li.appendChild(msg);
      li.appendChild(tm);
      feedList.appendChild(li);
    }
  }

  function renderLeaderboard(entries) {
    lbBody.innerHTML = "";
    const showKick = !hostPanel.classList.contains("hidden");
    if (!Array.isArray(entries) || entries.length === 0) {
      const tr = document.createElement("tr");
      const td = document.createElement("td");
      td.colSpan = showKick ? 6 : 5;
      td.style.color = "var(--muted)";
      td.textContent = "No players yet";
      tr.appendChild(td);
      lbBody.appendChild(tr);
      return;
    }

    entries.forEach((p, idx) => {
      const tr = document.createElement("tr");

      const rank = document.createElement("td");
      rank.textContent = String(idx + 1);
      tr.appendChild(rank);

      const nick = document.createElement("td");
      nick.textContent = p.nickname || "";
      tr.appendChild(nick);

      const att = document.createElement("td");
      att.className = "num";
      att.textContent = String(p.attacks ?? 0);
      tr.appendChild(att);

      const out = document.createElement("td");
      out.className = "num";
      out.textContent = String(p.outages ?? 0);
      tr.appendChild(out);

      const pts = document.createElement("td");
      pts.className = "num";
      pts.style.fontWeight = "800";
      pts.textContent = String(p.points ?? 0);
      tr.appendChild(pts);

      if (showKick) {
        const kickTd = document.createElement("td");
        kickTd.className = "num";
        const btn = document.createElement("button");
        btn.className = "kick-btn";
        btn.textContent = "×";
        btn.title = "Remove player";
        btn.addEventListener("click", () => kickPlayer(p.id));
        kickTd.appendChild(btn);
        tr.appendChild(kickTd);
      }

      lbBody.appendChild(tr);
    });
  }

  function renderComparisons(comparisons) {
    const keys = comparisons ? Object.keys(comparisons) : [];
    if (keys.length === 0) {
      compareSection.classList.add("hidden");
      return;
    }
    compareSection.classList.remove("hidden");
    compareGrid.innerHTML = "";

    for (const target of ["fragile", "resilient"]) {
      const s = comparisons[target];
      if (!s) continue;
      const card = document.createElement("div");
      card.className = "compare-card";

      const title = document.createElement("h3");
      title.textContent = target === "resilient" ? "Resilient Version" : "Fragile Version";
      card.appendChild(title);

      const metrics = document.createElement("div");
      metrics.className = "compare-metrics";
      const items = [
        ["Availability", Number(s.availability_pct).toFixed(1) + "%"],
        ["MTTR", Number(s.mttr_seconds).toFixed(1) + "s"],
        ["p95 Latency", Math.round(Number(s.p95_latency_ms)) + " ms"],
        ["Attacks", String(s.total_attacks ?? 0)],
      ];
      for (const [label, val] of items) {
        const box = document.createElement("div");
        const l = document.createElement("div");
        l.className = "m-label";
        l.textContent = label;
        const v = document.createElement("div");
        v.className = "m-val";
        v.textContent = val;
        box.appendChild(l);
        box.appendChild(v);
        metrics.appendChild(box);
      }
      card.appendChild(metrics);
      compareGrid.appendChild(card);
    }
  }

  function applySnapshot(snap) {
    const target = snap.target || "fragile";
    targetEl.textContent = target.toUpperCase();
    targetEl.className = "pill " + (target === "resilient" ? "resilient" : "fragile");

    stateEl.textContent = (snap.state || "lobby").toUpperCase();
    stateEl.className = "pill " + (snap.state || "");
    modeEl.classList.toggle("hidden", !snap.fake_mode);
    clockEl.textContent = formatTime(snap.remaining_seconds);

    const stats = snap.stats || {};
    const inOutage = Boolean(stats.in_outage) || stats.last_healthy === false;
    kpiHealth.textContent = inOutage ? "OUTAGE" : "ONLINE";
    kpiHealth.className = "value " + (inOutage ? "status-outage" : "status-online");
    kpiProbes.textContent = (stats.total_requests || 0) + " probes (" + (stats.failed_requests || 0) + " failed)";

    const avail = Number(stats.availability_pct ?? 100);
    kpiAvail.textContent = avail.toFixed(1) + "%";
    kpiAvail.className = "value " + (avail >= 95 ? "avail-good" : avail >= 85 ? "avail-warn" : "avail-bad");

    kpiMttr.textContent = Number(stats.mttr_seconds || 0).toFixed(1) + "s";
    kpiRecoveries.textContent = (stats.recoveries || 0) + " recoveries";
    kpiP95.textContent = Math.round(Number(stats.p95_latency_ms || 0)) + " ms";

    const readyPods = Number(snap.ready_pods ?? 0);
    kpiPods.textContent = String(readyPods);
    renderPods(target, readyPods);

    playerCountEl.textContent = String(snap.player_count ?? 0);
    attackCountEl.textContent = String(snap.total_attacks ?? 0);

    const joinUrl = snap.public_join_url || (location.origin + "/");
    renderQR(joinUrl);
    renderFeed(snap.events);
    renderLeaderboard(snap.leaderboard);
    renderComparisons(snap.comparisons);
  }

  function connectWS() {
    const proto = location.protocol === "https:" ? "wss://" : "ws://";
    const ws = new WebSocket(proto + location.host + "/ws");

    ws.onopen = () => {
      reconnectDelay = 1000;
      connEl.textContent = "Live";
      connEl.className = "pill online";
    };

    ws.onmessage = (ev) => {
      try {
        applySnapshot(JSON.parse(ev.data));
      } catch {}
    };

    ws.onclose = () => {
      connEl.textContent = "Reconnecting";
      connEl.className = "pill offline";
      setTimeout(connectWS, reconnectDelay);
      reconnectDelay = Math.min(reconnectDelay * 2, 8000);
    };
  }

  connectWS();
})();
