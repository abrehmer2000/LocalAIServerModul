"use strict";
// Open model library: look up a Hugging Face GGUF, show what would be installed, and add it only after the
// administrator confirms. ctx.hubForm(onApproved) returns the form; onApproved(alias) runs after the approval.
KB.register("hub", (ctx) => {
  const { adminRequest } = ctx;
  const size = (b) => (b >= 1 << 30 ? (b / 2 ** 30).toFixed(2) + " GiB" : (b / 2 ** 20).toFixed(1) + " MiB");
  const el = (tag, text, attrs = {}) => {
    const e = document.createElement(tag);
    if (text) e.textContent = text;
    return Object.assign(e, attrs);
  };
  // Removes an approved library model after confirmation; onRemoved runs afterwards, errors go to onError.
  ctx.hubRemoveButton = (profile, onRemoved, onError) => {
    const b = el("button", "Aus Bibliothek entfernen", { type: "button", className: "secondary" });
    b.addEventListener("click", async () => {
      if (!confirm(profile.name + " aus der Bibliothek entfernen? Heruntergeladene Dateien auf den Servern bleiben bis zur Aufräumung liegen.")) return;
      b.disabled = true;
      try {
        await adminRequest("/admin/hub/" + encodeURIComponent(profile.alias), undefined, "DELETE");
        onRemoved();
      } catch (e) {
        const users = e.data?.used_by;
        onError(users ? e.message + " (" + users.join(", ") + ")" : e.message);
        b.disabled = false;
      }
    });
    return b;
  };
  // "Jetzt bereitstellen": the deploy call is repeatable, so it is repeated until the model runs; errors stay readable.
  function deployButton(alias) {
    const b = el("button", "Jetzt auf diesem Rechner bereitstellen", { type: "button" });
    const note = el("small");
    note.setAttribute("aria-live", "polite");
    const wrap = el("div");
    wrap.append(b, note);
    const states = {
      pending: "wartet auf den Server",
      downloading: "wird heruntergeladen",
      verifying: "wird geprüft",
      starting: "startet",
    };
    b.addEventListener("click", async () => {
      b.disabled = true;
      try {
        for (let i = 0; i < 400; i++) {
          const d = await adminRequest("/admin/models/" + encodeURIComponent(alias) + "/deploy", {});
          const s = (await adminRequest("/admin/models/" + encodeURIComponent(alias) + "/status")).servers[0] || {};
          if (s.state === "error") throw new Error("Fehler: " + (s.error || "unbekannt"));
          if (d.status === "ready" && (s.state === "running" || s.state === "standby")) {
            note.textContent = " Das Modell ist bereit.";
            return;
          }
          const done = s.total ? " (" + Math.round((100 * s.downloaded) / s.total) + " %)" : "";
          note.textContent = " " + (states[s.state] || "wird eingerichtet") + done;
          await new Promise((r) => setTimeout(r, 3000));
        }
        throw new Error("Das dauert ungewöhnlich lange; der Fortschritt steht im Dashboard.");
      } catch (e) {
        note.textContent = " " + (e.data?.error === "device_required" ? "Mehrere Server: bitte im Dashboard einen wählen." : e.message);
        b.disabled = false;
      }
    });
    return wrap;
  }
  ctx.hubForm = (onApproved) => {
    const box = el("details", "", { className: "hub-form" });
    box.append(el("summary", "Modell von Hugging Face"));
    box.append(
      el(
        "p",
        "Beliebige GGUF-Modelle aus Hugging Face. Die Zentrale prüft Repository, Datei und Prüfsumme; erst nach Ihrer Freigabe " +
          "wird das Modell wie ein Katalogmodell nutzbar. Bilder (Vision) werden bei diesen Modellen nicht unterstützt.",
      ),
    );
    const ref = el("input", "", { placeholder: "hf.co/<Konto>/<Repository>:Q4_K_M" });
    ref.setAttribute("aria-label", "Hugging-Face-Referenz");
    const file = el("input", "", { placeholder: "Dateiname (nur wenn nötig)", hidden: true });
    file.setAttribute("aria-label", "Dateiname der GGUF-Datei");
    const look = el("button", "Prüfen", { type: "button", className: "secondary" });
    const out = el("div");
    out.setAttribute("aria-live", "polite");
    const say = (text) => out.replaceChildren(el("small", text));
    async function lookup() {
      look.disabled = true;
      say("Wird bei Hugging Face geprüft …");
      try {
        const c = await adminRequest("/admin/hub/resolve", { ref: ref.value, file: file.value });
        review(c);
      } catch (e) {
        const files = e.data?.files;
        if (!files) return say(e.message);
        // Several files fit: let the administrator name one.
        file.hidden = false;
        out.replaceChildren(el("small", e.message));
        for (const f of files) {
          const b = el("button", f, { type: "button", className: "secondary" });
          b.addEventListener("click", () => {
            file.value = f;
            void lookup();
          });
          out.append(b);
        }
      } finally {
        look.disabled = false;
      }
    }
    function review(c) {
      const { model: m, profile: p } = c;
      const rows = [
        ["Repository", m.repository],
        ["Datei", m.filename],
        ["Größe", size(m.size)],
        ["Commit", m.commit],
        ["SHA-256", m.sha256],
        ["Lizenz", p.license],
        ["Modellname", m.id],
      ];
      const dl = el("dl");
      for (const [k, v] of rows) dl.append(el("dt", k), el("dd", v));
      const warn = el("p", "Ungeprüft – nicht von KI-Basis getestet. Lizenz und Eignung bitte selbst prüfen.", { className: "error" });
      const ok = el("input", "", { type: "checkbox" });
      const label = el("label", " Ich habe Repository, Datei und Prüfsumme geprüft und gebe dieses Modell frei.");
      label.prepend(ok);
      const approve = el("button", "Freigeben", { type: "button", disabled: true });
      // An unknown licence needs its own confirmation, so it is not approved by the checkbox above by accident.
      const unknown = p.license === "unbekannt";
      const licenseOk = el("input", "", { type: "checkbox" });
      const licenseLabel = el("label", " Die Lizenz ist unbekannt. Ich habe sie selbst geprüft und übernehme die Verantwortung.");
      licenseLabel.prepend(licenseOk);
      const ready = () => (approve.disabled = !ok.checked || (unknown && !licenseOk.checked));
      ok.addEventListener("change", ready);
      licenseOk.addEventListener("change", ready);
      approve.addEventListener("click", async () => {
        approve.disabled = true;
        try {
          await adminRequest("/admin/hub/approve", {
            ref: ref.value,
            file: m.filename,
            commit: m.commit,
            approve_sha256: m.sha256,
            accept_unknown_license: unknown && licenseOk.checked,
          });
          say("Freigegeben: " + m.id);
          out.append(deployButton(m.id));
          onApproved(m.id);
        } catch (e) {
          say(e.message);
        }
      });
      out.replaceChildren(dl, warn, label, ...(unknown ? [licenseLabel] : []), approve);
    }
    look.addEventListener("click", () => void lookup());
    box.append(ref, file, look, out);
    return box;
  };
});
