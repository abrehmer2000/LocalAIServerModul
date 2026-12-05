"""Drives the real OpenAI Python SDK against the gateway; prints one JSON line per case (name, ok, detail)."""
import json
import os
import sys

import openai

base, key, model, ca = sys.argv[1:5]
client = openai.OpenAI(base_url=base, api_key=key, max_retries=0)


def case(name, fn):
    try:
        print(json.dumps({"name": name, "ok": True, "detail": fn()}), flush=True)
    except openai.APIStatusError as e:
        print(json.dumps({"name": name, "ok": False, "detail": f"HTTP {e.status_code}: {e.message}"}), flush=True)
    except Exception as e:  # noqa: BLE001 - report any client failure as a case result
        print(json.dumps({"name": name, "ok": False, "detail": f"{type(e).__name__}: {e}"}), flush=True)


def chat():
    r = client.chat.completions.create(model=model, max_tokens=8, messages=[{"role": "user", "content": "Once upon a time"}])
    assert r.choices[0].message.content, "empty content"
    return r.choices[0].finish_reason


def completions():
    r = client.completions.create(model=model, max_tokens=8, prompt="Once upon a time")
    assert r.choices[0].text, "empty text"
    return r.choices[0].finish_reason


def embeddings():
    emb = os.environ.get("E2E_EMBEDDING_MODEL")
    if emb:
        r = client.embeddings.create(model=emb, input="hello")  # no encoding_format: the SDK sends base64
        assert len(r.data[0].embedding) > 0, "empty embedding"
        return f"{len(r.data[0].embedding)} dimensions"
    # no embedding model in this stack: the request the SDK builds must fail for the model, never for encoding_format
    try:
        client.embeddings.create(model=model, input="hello")
    except openai.APIStatusError as e:
        assert "encoding_format" not in json.dumps(e.body or {}), f"encoding_format rejected: {e.message}"
        return f"HTTP {e.status_code} for a chat model, not for encoding_format"
    return "accepted"


case("chat.completions.create", chat)
case("completions.create", completions)
case("embeddings.create without encoding_format", embeddings)
