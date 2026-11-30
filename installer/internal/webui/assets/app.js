// Renders the View the installer sends (see webui/view.go) and posts the
// chosen action back. All wording comes from the server; text is only ever
// set with textContent. The access token stays in the URL fragment.
"use strict";

const POLL_INTERVAL_MS = 1000;

const STATUS_LABELS = {
  pending: "wartet",
  running: "läuft …",
  succeeded: "fertig",
  failed: "fehlgeschlagen",
  skipped: "entfällt",
};

const token = new URLSearchParams(window.location.hash.slice(1)).get("token");
const byId = (id) => document.getElementById(id);
const elements = {
  title: byId("title"),
  summary: byId("summary"),
  findings: byId("findings"),
  steps: byId("steps"),
  keepOpen: byId("keep-open"),
  problem: byId("problem"),
  problemDetail: byId("problem-detail"),
  choices: byId("choices"),
  options: byId("options"),
  actions: byId("actions"),
};

// Checkbox and radio states survive re-renders while polling.
const optionState = new Map();
const choiceState = new Map();

function fromTemplate(id) {
  return byId(id).content.firstElementChild.cloneNode(true);
}

async function api(method, path, body) {
  const response = await fetch(path, {
    method,
    headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
    cache: "no-store",
  });
  if (!response.ok) {
    throw new Error(`${method} ${path}: ${response.status}`);
  }
  return response;
}

function renderSteps(steps) {
  elements.steps.replaceChildren(
    ...steps.map((step) => {
      const item = fromTemplate("step-template");
      item.dataset.status = step.status;
      item.querySelector(".title").textContent = step.title;
      item.querySelector(".note").textContent = step.note ?? "";
      item.querySelector(".state").textContent = STATUS_LABELS[step.status] ?? step.status;
      if (step.status === "running") {
        item.setAttribute("aria-current", "step");
      }
      return item;
    }),
  );
  const failed = steps.find((step) => step.status === "failed");
  elements.problem.hidden = !failed?.detail;
  elements.problemDetail.textContent = failed?.detail ?? "";
}

function renderFindings(findings) {
  elements.findings.hidden = findings.length === 0;
  elements.findings.replaceChildren(
    ...findings.map((finding) => {
      const item = fromTemplate("finding-template");
      item.dataset.level = finding.level;
      item.querySelector(".topic").textContent = finding.topic;
      item.querySelector(".text").textContent = finding.text;
      return item;
    }),
  );
}

function renderChoices(choices) {
  elements.choices.replaceChildren(
    ...choices.map((choice) => {
      if (!choiceState.has(choice.id)) {
        choiceState.set(choice.id, choice.selected);
      }
      const fieldset = fromTemplate("choice-template");
      fieldset.querySelector("legend").textContent = choice.label;
      for (const alternative of choice.alternatives) {
        const label = fromTemplate("alternative-template");
        const input = label.querySelector("input");
        input.name = choice.id;
        input.value = alternative.value;
        input.checked = choiceState.get(choice.id) === alternative.value;
        input.addEventListener("change", () => choiceState.set(choice.id, alternative.value));
        label.querySelector("strong").textContent = alternative.label;
        label.querySelector("small").textContent = alternative.description ?? "";
        fieldset.append(label);
      }
      return fieldset;
    }),
  );
}

function renderOptions(options) {
  elements.options.hidden = options.length === 0;
  elements.options.replaceChildren(
    ...options.map((option) => {
      if (!optionState.has(option.id)) {
        optionState.set(option.id, option.checked);
      }
      const label = fromTemplate("option-template");
      const input = label.querySelector("input");
      input.checked = optionState.get(option.id);
      input.addEventListener("change", () => optionState.set(option.id, input.checked));
      label.querySelector("span").textContent = option.label;
      return label;
    }),
  );
}

function renderActions(actions) {
  elements.actions.replaceChildren(
    ...actions.map((action) => {
      const button = document.createElement("button");
      button.type = "button";
      button.textContent = action.label;
      button.className = action.primary ? "primary" : "secondary";
      button.addEventListener("click", () => act(action.id));
      return button;
    }),
  );
}

// Sections are rebuilt only when their data changed, so that polling does
// not take the keyboard focus away from a button or checkbox.
const rendered = new Map();
function renderIfChanged(section, data, renderSection) {
  const serialized = JSON.stringify(data);
  if (rendered.get(section) !== serialized) {
    rendered.set(section, serialized);
    renderSection(data);
  }
}

function render(view) {
  document.title = view.title;
  elements.title.textContent = view.title;
  elements.summary.textContent = view.summary;
  elements.keepOpen.hidden = !view.busy;
  renderIfChanged("findings", view.findings ?? [], renderFindings);
  renderIfChanged("steps", view.steps ?? [], renderSteps);
  renderIfChanged("choices", view.choices ?? [], renderChoices);
  renderIfChanged("options", view.options ?? [], renderOptions);
  renderIfChanged("actions", view.actions ?? [], renderActions);
}

function showDisconnected() {
  elements.title.textContent = "Beendet";
  elements.summary.textContent = "Dieses Browserfenster kann jetzt geschlossen werden.";
  for (const element of [elements.keepOpen, elements.options, elements.findings]) {
    element.hidden = true;
  }
  elements.choices.replaceChildren();
  elements.actions.replaceChildren();
}

async function act(action) {
  for (const button of elements.actions.querySelectorAll("button")) {
    button.disabled = true;
  }
  rendered.delete("actions"); // re-enable the buttons on the next poll
  try {
    await api("POST", "/api/action", {
      action,
      options: Object.fromEntries(optionState),
      choices: Object.fromEntries(choiceState),
    });
  } catch {
    // The next poll shows the current state, or that the program has ended.
  }
  poll();
}

let pollTimer;
async function poll() {
  window.clearTimeout(pollTimer);
  try {
    const view = await (await api("GET", "/api/view")).json();
    render(view);
    if (!view.ended) {
      pollTimer = window.setTimeout(poll, POLL_INTERVAL_MS);
    }
  } catch {
    showDisconnected();
  }
}

if (token) {
  poll();
} else {
  elements.title.textContent = "Kein Zugangscode";
  elements.summary.textContent = "Diese Seite wurde ohne Zugangscode geöffnet. Bitte die Startdatei erneut öffnen.";
}
