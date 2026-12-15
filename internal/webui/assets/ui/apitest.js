"use strict";
KB.register("apitest", (ctx) => {
  const { byId, state: S } = ctx;
  byId("test-cancel").addEventListener("click", () =>
    S.inferenceController?.abort(),
  );
  byId("test-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    if (S.inferenceController) return;
    const current = S.session;
    const controller = new AbortController();
    S.inferenceController = controller;
    byId("test-send").disabled = true;
    byId("test-cancel").disabled = false;
    byId("test-answer").textContent = "";
    byId("test-answer").hidden = false;
    byId("test-empty").hidden = true;
    byId("test-output").classList.add("streaming");
    byId("test-message").classList.remove("error");
    byId("test-message").textContent = "Anfrage läuft …";
    let timer = setTimeout(() => controller.abort(), 180000);
    let done = false;
    let finishReason = null;
    try {
      const response = await fetch("/v1/chat/completions", {
        method: "POST",
        headers: {
          Authorization: "Bearer " + S.apiKey,
          "X-User-ID": S.userId,
          "Content-Type": "application/json",
        },
        body: JSON.stringify({
          model: byId("test-model").value,
          messages: [{ role: "user", content: byId("test-prompt").value }],
          stream: true,
          max_tokens: 1024,
          ...(byId("test-model").value === "gemma-4-26b-a4b"
            ? { chat_template_kwargs: { enable_thinking: false } }
            : {}),
        }),
        signal: controller.signal,
      });
      if (!response.ok)
        throw Error("API-Anfrage abgelehnt (HTTP " + response.status + ").");
      const reader = response.body.getReader();
      const decoder = new TextDecoder();
      let buffer = "";
      for (;;) {
        const chunk = await reader.read();
        if (chunk.done) break;
        buffer += decoder.decode(chunk.value, { stream: true });
        let boundary;
        while ((boundary = /\r\n\r\n|\n\n|\r\r/.exec(buffer))) {
          const item = buffer.slice(0, boundary.index);
          buffer = buffer.slice(boundary.index + boundary[0].length);
          for (const line of item.split(/\r\n|\n|\r/)) {
            if (!line.startsWith("data:")) continue;
            const value = line.slice(5).trim();
            if (value === "[DONE]") {
              done = true;
              continue;
            }
            const data = JSON.parse(value);
            if (data.error)
              throw Error(data.error.message || "Stream unterbrochen");
            for (const choice of data.choices || []) {
              if (choice.finish_reason) finishReason = choice.finish_reason;
              if (current === S.session && choice.delta?.content)
                byId("test-answer").textContent += choice.delta.content;
            }
          }
        }
        if (current !== S.session) {
          controller.abort();
          break;
        }
      }
      if (current === S.session) {
        const hasText = byId("test-answer").textContent.trim().length > 0;
        byId("test-message").textContent = !done
          ? "Stream ohne Abschluss beendet."
          : finishReason === "length"
            ? "Ausgabelimit erreicht. Die Antwort kann fehlen oder unvollständig sein."
            : !hasText
              ? "Stream beendet, aber keine Textantwort empfangen."
              : "Antwort vollständig empfangen.";
      }
    } catch (error) {
      if (current === S.session) byId("test-message").classList.add("error");
      if (current === S.session)
        byId("test-message").textContent =
          error.name === "AbortError"
            ? "Anfrage abgebrochen oder Zeitlimit erreicht."
            : error.message;
    } finally {
      clearTimeout(timer);
      byId("test-output").classList.remove("streaming");
      S.inferenceController = null;
      byId("test-send").disabled = false;
      byId("test-cancel").disabled = true;
    }
  });
  ctx.on("status", (data) => {
    byId("test-panel").hidden = false;
    const chosen = byId("test-model").value;
    byId("test-model").replaceChildren();
    for (const model of data.models) {
      const option = document.createElement("option");
      option.value = model;
      option.textContent = model;
      byId("test-model").append(option);
    }
    if (data.models.includes(chosen)) byId("test-model").value = chosen;
  });
  ctx.on("clear", () => {
    if (S.inferenceController) S.inferenceController.abort();
    byId("test-panel").hidden = true;
    byId("test-answer").textContent = "";
    byId("test-answer").hidden = true;
    byId("test-empty").hidden = false;
    byId("test-message").textContent = "";
    byId("test-prompt").value = "";
    byId("test-model").replaceChildren();
  });
});
