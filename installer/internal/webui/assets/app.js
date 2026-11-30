// Shows the installer's progress. All text is set with textContent, never as
// HTML, and the access token stays in memory and in the URL fragment only.
"use strict";

const POLL_INTERVAL_MS = 1000;

const STATUS_LABELS = {
  pending: "wartet",
  running: "läuft …",
  succeeded: "fertig",
  failed: "fehlgeschlagen",
};

const PHASE_TEXT = {
  in_progress: {
    headline: "KI-Basis wird vorbereitet",
    summary:
      "Die Programme werden aus dem heruntergeladenen Quellcode gebaut. " +
      "Beim ersten Mal dauert das einige Minuten.",
  },
  completed: {
    headline: "Vorbereitung abgeschlossen",
    summary:
      "Alle Programme sind gebaut. Die Installation auf diesem Rechner " +
      "wird im nächsten Entwicklungsschritt ergänzt.",
  },
  aborted: {
    headline: "Vorbereitung fehlgeschlagen",
    summary:
      "Bitte die Internetverbindung prüfen und die Startdatei erneut öffnen. " +
      "Bleibt der Fehler, die technischen Details an den Support senden.",
  },
};

const token = new URLSearchParams(window.location.hash.slice(1)).get("token");
const elements = {
  headline: document.getElementById("headline"),
  summary: document.getElementById("summary"),
  steps: document.getElementById("steps"),
  keepOpen: document.getElementById("keep-open"),
  problem: document.getElementById("problem"),
  problemDetail: document.getElementById("problem-detail"),
  quit: document.getElementById("quit"),
  stepTemplate: document.getElementById("step-template"),
};

async function api(method, path) {
  const response = await fetch(path, {
    method,
    headers: { Authorization: `Bearer ${token}` },
    cache: "no-store",
  });
  if (!response.ok) {
    throw new Error(`${method} ${path}: ${response.status}`);
  }
  return response;
}

function renderSteps(steps) {
  const items = steps.map((step) => {
    const item = elements.stepTemplate.content.firstElementChild.cloneNode(true);
    item.dataset.status = step.status;
    item.querySelector(".title").textContent = step.title;
    item.querySelector(".state").textContent = STATUS_LABELS[step.status] ?? step.status;
    if (step.status === "running") {
      item.setAttribute("aria-current", "step");
    }
    return item;
  });
  elements.steps.replaceChildren(...items);
}

function render(state) {
  const text = PHASE_TEXT[state.phase] ?? PHASE_TEXT.in_progress;
  elements.headline.textContent = text.headline;
  elements.summary.textContent = text.summary;
  renderSteps(state.steps);

  const failed = state.steps.find((step) => step.status === "failed");
  elements.problem.hidden = !failed;
  elements.problemDetail.textContent = failed ? failed.detail : "";

  const finished = state.phase !== "in_progress";
  elements.keepOpen.hidden = finished;
  elements.quit.hidden = !finished;
  return finished;
}

function showEnded() {
  elements.headline.textContent = "Installer beendet";
  elements.summary.textContent = "Dieses Browserfenster kann jetzt geschlossen werden.";
  elements.keepOpen.hidden = true;
  elements.quit.hidden = true;
}

async function poll() {
  try {
    const state = await (await api("GET", "/api/state")).json();
    if (!render(state)) {
      window.setTimeout(poll, POLL_INTERVAL_MS);
    }
  } catch {
    showEnded();
  }
}

elements.quit.addEventListener("click", async () => {
  elements.quit.disabled = true;
  try {
    await api("POST", "/api/quit");
  } finally {
    showEnded();
  }
});

if (token) {
  poll();
} else {
  elements.summary.textContent =
    "Diese Seite wurde ohne Zugangscode geöffnet. Bitte die Startdatei erneut öffnen.";
}
