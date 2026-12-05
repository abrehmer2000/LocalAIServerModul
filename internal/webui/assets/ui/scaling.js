"use strict";
// SCALING-BEGIN (pure helpers; also exercised by scripts/dashboard_scaling_test.cjs)
function scalingUpdate(streaks, nodes) {
  const byModel = new Map();
  for (const n of nodes || []) {
    const m = byModel.get(n.model) || {
      model: n.model,
      active: 0,
      capacity: 0,
      queued: 0,
      total: 0,
      ready: 0,
    };
    m.total++;
    if (n.state === "ready") {
      m.ready++;
      m.active += n.active || 0;
      m.capacity += n.capacity || 0;
    }
    m.queued = Math.max(m.queued, n.queued || 0); // per model, never summed
    byModel.set(n.model, m);
  }
  const next = {};
  const rows = [];
  for (const m of byModel.values()) {
    const old = streaks[m.model] || { q: 0, u: 0 };
    const util = m.capacity > 0 ? m.active / m.capacity : 0;
    const q = m.queued > 0 ? old.q + 1 : 0;
    const u = m.capacity > 0 && util >= 0.8 ? old.u + 1 : 0;
    next[m.model] = { q, u };
    let hint = "";
    if (m.total > 0 && m.ready === 0) {
      hint = "Kein Server für " + m.model + " bereit.";
    } else if (q >= 3 || u >= 3) {
      hint =
        "Anfragen warten – ein weiterer Server für " +
        m.model +
        " würde die Wartezeit senken.";
    }
    rows.push({ ...m, util, hint });
  }
  rows.sort((a, b) => a.model.localeCompare(b.model));
  return { streaks: next, rows };
}
const CLAUDE_CODE_MIN_CTX = 32768;
// Per model: ready when at least one ready node has ctx_per_slot >= 32768.
function claudeCodeReadiness(nodes) {
  const out = new Map();
  for (const n of nodes || []) {
    const cur = out.get(n.model) || false;
    out.set(
      n.model,
      cur || (n.state === "ready" && (n.ctx_per_slot || 0) >= CLAUDE_CODE_MIN_CTX),
    );
  }
  return out;
}
// Initial "Kontext pro Slot" value: the existing plan's value (0 stays Automatisch), else 0.
// The catalog recommendation is only shown as a hint, never preselected.
function plannedCtx(plan) {
  return plan ? plan.ctx_per_slot || 0 : 0;
}
// Hint for an agent whose release version differs from the Zentrale. An agent without a version is an older
// release and is flagged; dev builds (either side) are not, since they never match a release number.
function versionSkew(agent, central) {
  if (!central || central === "dev" || agent === "dev" || agent === central) return "";
  if (!agent) return "Agent-Version unbekannt (älter) – bitte aktualisieren";
  return "Agent-Version " + agent + " ≠ Zentrale " + central + " – bitte aktualisieren";
}
// SCALING-END
