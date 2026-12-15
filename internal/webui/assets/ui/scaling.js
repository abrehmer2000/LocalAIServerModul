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
// Agent errors that only go away after a settings change (memory, disk, engine, model source). Everything else is
// transient and is fixed by starting again. Returns the tab (with sub-section) where the fix lives.
const SETTINGS_ERRORS = [
  "engine_out_of_memory", "insufficient_memory_slot", "engine_too_old", "disk_full", "local_copy_disk_full",
  "hash_mismatch", "external_engine_running", "engine_missing", "hub_models_disabled",
];
const needsSettings = (code) => SETTINGS_ERRORS.includes(code);
const errorTab = (code) => (needsSettings(code) ? "betrieb/erweitert" : "betrieb");
// Model slots 2..3 run on the machine of their main device (device_id); everything else stays its own card.
function groupDevices(devices) {
  const isSlot = (d) => d.device_id && d.slot >= 2 && (devices || []).some((p) => p.id === d.device_id);
  const slots = (devices || []).filter(isSlot);
  return (devices || [])
    .filter((d) => !isSlot(d))
    .map((d) => ({ device: d, slots: slots.filter((s) => s.device_id === d.id && !s.revoked).sort((a, b) => a.slot - b.slot) }));
}
// Memory bars of the machine ledger (bytes); VRAM only when the machine has any. Empty without a ledger.
function ledgerRows(ledger) {
  if (!ledger) return [];
  const gb = (b) => (b / 1e9).toFixed(1).replace(".", ",") + " GB";
  const row = (label, used, free) => ({
    label,
    used,
    free,
    pct: used + free > 0 ? Math.round((100 * used) / (used + free)) : 0,
    text: gb(free) + " frei · " + gb(used) + " belegt",
  });
  const rows = [row("RAM", ledger.ram_used || 0, ledger.ram_free || 0)];
  if (ledger.vram_used + ledger.vram_free > 0) rows.push(row("VRAM", ledger.vram_used, ledger.vram_free));
  return rows;
}
// Size hint for a catalog model against the free RAM: the catalog only knows the minimum memory, so this is a hint.
function modelSizeHint(profile, ledger) {
  if (!profile?.min_ram_bytes) return "";
  const need = (profile.min_ram_bytes / 1e9).toFixed(1).replace(".", ",") + " GB";
  if (!ledger || ledger.ram_free <= 0) return "Geschätzter Speicherbedarf: ca. " + need + ".";
  return "Geschätzter Speicherbedarf: ca. " + need + (ledger.ram_free < profile.min_ram_bytes ? " – wahrscheinlich zu groß." : " – passt voraussichtlich.");
}
// SCALING-END
