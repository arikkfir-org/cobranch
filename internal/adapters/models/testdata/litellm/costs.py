#!/usr/bin/env python3
"""Writes costs.json: sample answers of each model provider Cobranch has an adapter for, each with what LiteLLM's
calculator, completion_cost, says the call cost, and the prices of the model it priced it at.

Cobranch prices a call in Go (internal/services/agents/pricing.go); TestLiteLLMCosts checks it against these. Run it
again, with the LiteLLM it names, to check against another version:

    python3 -m venv /tmp/litellm && /tmp/litellm/bin/pip install litellm==1.113.5
    LITELLM_LOCAL_MODEL_COST_MAP=True /tmp/litellm/bin/python costs.py costs.json

Each sample's answer is served from a local address, as its provider would, so LiteLLM reads it as it reads theirs.
"""

import http.server
import importlib.metadata
import json
import os
import sys
import threading
from datetime import datetime, timezone

if os.environ.get("LITELLM_LOCAL_MODEL_COST_MAP") != "True":
    sys.exit("Set LITELLM_LOCAL_MODEL_COST_MAP=True, so LiteLLM prices at the catalog it ships with.")

import litellm  # noqa: E402
from litellm._internal_context import pinned_billing_time  # noqa: E402

TUESDAY_PEAK = "2026-12-15T09:00:00Z"
TUESDAY_OFF_PEAK = "2026-12-15T12:00:00Z"


def anthropic(model, usage):
    return {"id": "msg_1", "type": "message", "role": "assistant", "model": model, "stop_reason": "end_turn",
            "content": [{"type": "text", "text": "Done."}], "usage": usage}


def openai(model, usage):
    return {"id": "chatcmpl-1", "object": "chat.completion", "created": 1765789200, "model": model,
            "choices": [{"index": 0, "finish_reason": "stop", "message": {"role": "assistant", "content": "Done."}}],
            "usage": usage}


def gemini(model, usage):
    return {"modelVersion": model, "candidates": [{"content": {"role": "model", "parts": [{"text": "Done."}]},
                                                   "finishReason": "STOP"}], "usageMetadata": usage}


SAMPLES = [
    ("anthropic", "claude-haiku-5-5", "fresh input alone", anthropic, {"input_tokens": 1200, "output_tokens": 350}),
    ("anthropic", "claude-haiku-5-5", "read from the cache, written to it for minutes and an hour", anthropic,
     {"input_tokens": 50, "cache_read_input_tokens": 30000, "cache_creation_input_tokens": 8000, "output_tokens": 900,
      "cache_creation": {"ephemeral_5m_input_tokens": 6000, "ephemeral_1h_input_tokens": 2000}}),
    ("anthropic", "claude-haiku-5-5", "a long call, past 100000 tokens", anthropic,
     {"input_tokens": 2000, "cache_read_input_tokens": 120000, "cache_creation_input_tokens": 10000, "output_tokens": 3000,
      "cache_creation": {"ephemeral_5m_input_tokens": 0, "ephemeral_1h_input_tokens": 10000}}),
    ("anthropic", "claude-sonnet-4-5", "a long call, past 200000 tokens", anthropic,
     {"input_tokens": 15000, "cache_read_input_tokens": 190000, "cache_creation_input_tokens": 5000, "output_tokens": 4000}),
    ("anthropic", "claude-sonnet-5-5", "read from the cache and written to it", anthropic,
     {"input_tokens": 400, "cache_read_input_tokens": 52000, "cache_creation_input_tokens": 3100, "output_tokens": 1800}),
    ("openai", "gpt-6-sol", "fresh input, and thinking", openai,
     {"prompt_tokens": 5000, "completion_tokens": 800, "total_tokens": 5800,
      "completion_tokens_details": {"reasoning_tokens": 300}}),
    ("openai", "gpt-6-sol", "read from the cache and written to it", openai,
     {"prompt_tokens": 40000, "completion_tokens": 1200, "total_tokens": 41200,
      "prompt_tokens_details": {"cached_tokens": 20000, "cache_write_tokens": 15000},
      "completion_tokens_details": {"reasoning_tokens": 700}}),
    ("openai", "gpt-6-sol", "a long call, past 272000 tokens", openai,
     {"prompt_tokens": 300000, "completion_tokens": 2000, "total_tokens": 302000,
      "prompt_tokens_details": {"cached_tokens": 250000, "cache_write_tokens": 20000},
      "completion_tokens_details": {"reasoning_tokens": 1500}}),
    ("openai", "gpt-5.6", "read from the cache", openai,
     {"prompt_tokens": 12000, "completion_tokens": 640, "total_tokens": 12640,
      "prompt_tokens_details": {"cached_tokens": 9000}, "completion_tokens_details": {"reasoning_tokens": 0}}),
    ("google", "gemini-3.5-flash", "read from the cache, and thinking apart from the output", gemini,
     {"promptTokenCount": 9000, "cachedContentTokenCount": 4000, "candidatesTokenCount": 700, "thoughtsTokenCount": 1500,
      "totalTokenCount": 11200}),
    ("google", "gemini-2.5-pro", "a long call, past 200000 tokens", gemini,
     {"promptTokenCount": 250000, "cachedContentTokenCount": 100000, "candidatesTokenCount": 2000,
      "thoughtsTokenCount": 3000, "totalTokenCount": 255000}),
    ("google", "gemini-2.5-pro", "thinking within the output", gemini,
     {"promptTokenCount": 3000, "candidatesTokenCount": 900, "thoughtsTokenCount": 400, "totalTokenCount": 3900}),
    ("xai", "grok-4.3", "read from the cache, and thinking apart from the output", openai,
     {"prompt_tokens": 20000, "completion_tokens": 900, "total_tokens": 22000,
      "prompt_tokens_details": {"cached_tokens": 15000}, "completion_tokens_details": {"reasoning_tokens": 1100}}),
    ("xai", "grok-4.3", "a long call, from 200000 tokens", openai,
     {"prompt_tokens": 200000, "completion_tokens": 1000, "total_tokens": 201000,
      "prompt_tokens_details": {"cached_tokens": 150000}, "completion_tokens_details": {"reasoning_tokens": 0}}),
    ("xai", "grok-4.3", "the cost the answer says", openai,
     {"prompt_tokens": 20000, "completion_tokens": 900, "total_tokens": 22000, "cost_in_usd_ticks": 123456789,
      "prompt_tokens_details": {"cached_tokens": 15000}, "completion_tokens_details": {"reasoning_tokens": 1100}}),
    ("deepseek", "deepseek-v4-pro", "at peak", openai,
     {"prompt_tokens": 30000, "completion_tokens": 2000, "total_tokens": 32000, "prompt_cache_hit_tokens": 25000,
      "prompt_cache_miss_tokens": 5000, "prompt_tokens_details": {"cached_tokens": 25000},
      "completion_tokens_details": {"reasoning_tokens": 1500}}),
    ("deepseek", "deepseek-v4-pro", "off-peak", openai,
     {"prompt_tokens": 30000, "completion_tokens": 2000, "total_tokens": 32000, "prompt_cache_hit_tokens": 25000,
      "prompt_cache_miss_tokens": 5000, "prompt_tokens_details": {"cached_tokens": 25000},
      "completion_tokens_details": {"reasoning_tokens": 1500}}),
    ("deepseek", "deepseek-chat", "read from the cache", openai,
     {"prompt_tokens": 8000, "completion_tokens": 500, "total_tokens": 8500, "prompt_cache_hit_tokens": 6000,
      "prompt_cache_miss_tokens": 2000}),
]

LITELLM_PROVIDERS = {"google": "gemini"}


class Answer(http.server.BaseHTTPRequestHandler):
    body = b"{}"

    def do_POST(self):
        self.rfile.read(int(self.headers.get("Content-Length", 0)))
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(Answer.body)))
        self.end_headers()
        self.wfile.write(Answer.body)

    def log_message(self, *args):
        pass


def prices(model, provider):
    info = litellm.get_model_info(model=model, custom_llm_provider=provider)
    return {k: v for k, v in sorted(info.items())
            if v is not None and (("cost" in k and "token" in k) or k == "off_peak_pricing")}


def main():
    if len(sys.argv) != 2:
        sys.exit("Usage: costs.py costs.json")
    server = http.server.HTTPServer(("127.0.0.1", 0), Answer)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    base = f"http://127.0.0.1:{server.server_port}"
    out = []
    for provider, model, name, shape, usage in SAMPLES:
        litellm_provider = LITELLM_PROVIDERS.get(provider, provider)
        answer = shape(model, usage)
        Answer.body = json.dumps(answer).encode()
        at = TUESDAY_OFF_PEAK if name == "off-peak" else TUESDAY_PEAK
        with pinned_billing_time(datetime.fromisoformat(at.replace("Z", "+00:00")).astimezone(timezone.utc)):
            response = litellm.completion(model=f"{litellm_provider}/{model}", api_base=base, api_key="test",
                                          messages=[{"role": "user", "content": "Do it."}])
            cost = litellm.completion_cost(completion_response=response)
        out.append({"name": f"{provider} {model}: {name}", "provider": provider, "model": model, "at": at,
                    "answer": answer, "prices": prices(model, litellm_provider), "cost": repr(cost)})
    server.shutdown()
    with open(sys.argv[1], "w") as f:
        json.dump({"litellm": importlib.metadata.version("litellm"), "samples": out}, f, indent=1)
        f.write("\n")


if __name__ == "__main__":
    main()
