(() => {
  const connPill = document.getElementById("conn-pill");
  const targetPill = document.getElementById("target-pill");
  const statePill = document.getElementById("state-pill");
  const timerText = document.getElementById("timer-text");
  const statAvail = document.getElementById("stat-avail");
  const statPods = document.getElementById("stat-pods");
  const statPlayers = document.getElementById("stat-players");

  const joinSection = document.getElementById("join-section");
  const attackSection = document.getElementById("attack-section");
  const joinForm = document.getElementById("join-form");
  const nicknameInput = document.getElementById("nickname-input");
  const playerName = document.getElementById("player-name");
  const playerScore = document.getElementById("player-score");
  const toastEl = document.getElementById("toast");

  const attackButtons = [
    { kind: "kill_pod", btn: document.getElementById("btn-kill-pod"), tag: document.getElementById("tag-kill-pod") },
    { kind: "traffic_rush", btn: document.getElementById("btn-traffic-rush"), tag: document.getElementById("tag-traffic-rush") },
    { kind: "slow_pod", btn: document.getElementById("btn-slow-pod"), tag: document.getElementById("tag-slow-pod") },
  ];
  const btnBadRelease = document.getElementById("btn-bad-release");
  const tagBadRelease = document.getElementById("tag-bad-release");

  let session = loadSession();
  let lastSnap = null;
  let localCooldownUntil = 0;
  let reconnectDelay = 1000;

  function loadSession() {
    try {
      const raw = sessionStorage.getItem("bmc_player");
      return raw ? JSON.parse(raw) : null;
    } catch {
      return null;
    }
  }

  function saveSession(s) {
    session = s;
    try {
      if (s) sessionStorage.setItem("bmc_player", JSON.stringify(s));
      else sessionStorage.removeItem("bmc_player");
    } catch {}
    renderSession();
  }

  function renderSession() {
    if (session && session.token) {
      joinSection.classList.add("hidden");
      attackSection.classList.remove("hidden");
      playerName.textContent = session.nickname;
    } else {
      joinSection.classList.remove("hidden");
      attackSection.classList.add("hidden");
    }
    updateAttackButtons();
  }

  function showToast(msg, kind) {
    toastEl.textContent = msg;
    toastEl.className = "toast " + (kind === "err" ? "err" : "ok");
  }

  function formatTime(secs) {
    const s = Math.max(0, Number(secs) || 0);
    const m = Math.floor(s / 60);
    const r = s % 60;
    return String(m).padStart(2, "0") + ":" + String(r).padStart(2, "0");
  }

  function updateAttackButtons() {
    const running = lastSnap && lastSnap.state === "running";
    const enabledList = (lastSnap && Array.isArray(lastSnap.enabled_attacks)) ? lastSnap.enabled_attacks : [];
    const waitSec = Math.ceil((localCooldownUntil - Date.now()) / 1000);

    for (const item of attackButtons) {
      if (!running) {
        item.btn.disabled = true;
        item.tag.textContent = lastSnap ? lastSnap.state.toUpperCase() : "WAIT";
        continue;
      }
      if (!enabledList.includes(item.kind)) {
        item.btn.disabled = true;
        item.tag.textContent = "Disabled";
        continue;
      }
      if (waitSec > 0) {
        item.btn.disabled = true;
        item.tag.textContent = waitSec + "s";
      } else {
        item.btn.disabled = false;
        item.tag.textContent = "Launch";
      }
    }

    const vote = (lastSnap && lastSnap.vote) ? lastSnap.vote : { votes: 0, required: 1, triggered: false };
    if (!running || !enabledList.includes("bad_release")) {
      btnBadRelease.disabled = true;
      tagBadRelease.textContent = lastSnap ? lastSnap.state.toUpperCase() : "WAIT";
    } else if (vote.triggered) {
      btnBadRelease.disabled = true;
      tagBadRelease.textContent = "Shipped";
    } else {
      btnBadRelease.disabled = false;
      tagBadRelease.textContent = vote.votes + "/" + vote.required + " votes";
    }
  }

  function applySnapshot(snap) {
    lastSnap = snap;
    const target = snap.target || "fragile";
    targetPill.textContent = target.toUpperCase();
    targetPill.className = "pill " + (target === "resilient" ? "resilient" : "fragile");

    statePill.textContent = (snap.state || "lobby").toUpperCase();
    statePill.className = "pill " + (snap.state || "");
    timerText.textContent = formatTime(snap.remaining_seconds);

    const avail = Number(snap.stats ? snap.stats.availability_pct : 100);
    statAvail.textContent = avail.toFixed(1) + "%";
    statAvail.className = "value " + (avail >= 95 ? "avail-good" : avail >= 85 ? "avail-warn" : "avail-bad");
    statPods.textContent = String(snap.ready_pods ?? 0);
    statPlayers.textContent = String(snap.player_count ?? 0);

    if (session && Array.isArray(snap.leaderboard)) {
      const me = snap.leaderboard.find((p) => p.id === session.player_id);
      playerScore.textContent = (me ? me.points : 0) + " pts";
    }
    updateAttackButtons();
  }

  joinForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    const nickname = nicknameInput.value.trim();
    if (!nickname) return;

    try {
      const res = await fetch("/api/join", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ nickname }),
      });
      const data = await res.json();
      if (!res.ok) {
        showToast(data.error || "Could not join", "err");
        return;
      }
      saveSession(data);
      showToast("Joined as " + data.nickname, "ok");
    } catch {
      showToast("Network error while joining", "err");
    }
  });

  async function launchAttack(kind) {
    if (!session || !session.token) return;
    for (const item of attackButtons) item.btn.disabled = true;

    try {
      const res = await fetch("/api/attacks", {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          Authorization: "Bearer " + session.token,
        },
        body: JSON.stringify({ attack: kind }),
      });
      const data = await res.json();
      if (res.status === 401) {
        saveSession(null);
        showToast("Session expired. Please join again.", "err");
        return;
      }
      if (!res.ok) {
        if (data.retry_after_sec && res.status === 429 && data.error && data.error.startsWith("Wait ")) {
          localCooldownUntil = Date.now() + data.retry_after_sec * 1000;
        }
        showToast(data.error || "Attack rejected", "err");
        updateAttackButtons();
        return;
      }
      localCooldownUntil = Date.now() + 5000;
      showToast("Hit! " + (data.summary || "Attack launched") + " (+10 pts)", "ok");
      updateAttackButtons();
    } catch {
      showToast("Network error sending attack", "err");
      updateAttackButtons();
    }
  }

  for (const item of attackButtons) {
    item.btn.addEventListener("click", () => launchAttack(item.kind));
  }

  btnBadRelease.addEventListener("click", async () => {
    if (!session || !session.token) return;
    btnBadRelease.disabled = true;
    try {
      const res = await fetch("/api/vote", {
        method: "POST",
        headers: { Authorization: "Bearer " + session.token },
      });
      const data = await res.json();
      if (res.status === 401) {
        saveSession(null);
        showToast("Session expired. Please join again.", "err");
        return;
      }
      if (!res.ok) {
        showToast(data.error || "Vote rejected", "err");
        updateAttackButtons();
        return;
      }
      if (data.triggered) {
        showToast("Class vote passed! Bad release shipped!", "ok");
      } else {
        showToast("Voted for Bad Release (" + data.votes + "/" + data.required + ")", "ok");
      }
      updateAttackButtons();
    } catch {
      showToast("Network error sending vote", "err");
      updateAttackButtons();
    }
  });

  function connectWS() {
    const proto = location.protocol === "https:" ? "wss://" : "ws://";
    const ws = new WebSocket(proto + location.host + "/ws");

    ws.onopen = () => {
      reconnectDelay = 1000;
      connPill.textContent = "Live";
      connPill.className = "pill online";
    };

    ws.onmessage = (ev) => {
      try {
        applySnapshot(JSON.parse(ev.data));
      } catch {}
    };

    ws.onclose = () => {
      connPill.textContent = "Reconnecting";
      connPill.className = "pill offline";
      setTimeout(connectWS, reconnectDelay);
      reconnectDelay = Math.min(reconnectDelay * 2, 8000);
    };
  }

  setInterval(updateAttackButtons, 250);
  renderSession();
  connectWS();
})();
