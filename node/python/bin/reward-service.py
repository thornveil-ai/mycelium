#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Skywork Reward Model Service (CPU) — lightweight stdlib HTTP server.

Loads Skywork-Reward-V2-Qwen3-0.6B on CPU and serves scoring requests.
Replaces the previous FastAPI/uvicorn version with zero external deps
beyond transformers + torch.
"""

import json
import logging
import sys
import time
import threading
from http.server import HTTPServer, BaseHTTPRequestHandler
from socketserver import ThreadingMixIn

import torch
from transformers import AutoModelForSequenceClassification, AutoTokenizer

# --- Config ---
MODEL_PATH = "/models/Skywork-Reward-V2-Qwen3-0.6B"
LISTEN_PORT = 8085
LISTEN_HOST = "127.0.0.1"

logging.basicConfig(
    level=logging.INFO,
    format="%(asctime)s [%(name)s] %(levelname)s %(message)s",
    stream=sys.stdout,
)
logger = logging.getLogger("reward-service")

# --- Globals (loaded at startup) ---
model = None
tokenizer = None


def load_model():
    global model, tokenizer
    logger.info("Loading reward model from %s ...", MODEL_PATH)
    start = time.time()
    tokenizer = AutoTokenizer.from_pretrained(MODEL_PATH, trust_remote_code=True)
    model = AutoModelForSequenceClassification.from_pretrained(
        MODEL_PATH,
        torch_dtype=torch.float32,
        device_map="cpu",
        num_labels=1,
    )
    model.eval()
    elapsed = time.time() - start
    logger.info("Reward model loaded in %.1fs (CPU, float32)", elapsed)


def score_conversation(messages, max_length=4096):
    """Score a single conversation using the reward model."""
    text = tokenizer.apply_chat_template(
        messages, tokenize=False, add_generation_prompt=False
    )
    inputs = tokenizer(text, return_tensors="pt", max_length=max_length, truncation=True)
    with torch.no_grad():
        outputs = model(**inputs)
    return outputs.logits[0][0].item()


class RewardHandler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def _send_json(self, status, obj):
        body = json.dumps(obj).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path == "/health":
            self._send_json(200, {
                "status": "ok",
                "model": "skywork-reward-v2-0.6b",
                "device": "cpu",
            })
        else:
            self._send_json(404, {"error": "not found"})

    def do_POST(self):
        if self.path == "/score":
            self._handle_score()
        elif self.path == "/batch_score":
            self._handle_batch_score()
        else:
            self._send_json(404, {"error": "not found"})

    def _handle_score(self):
        if model is None:
            self._send_json(503, {"error": "model not loaded"})
            return
        try:
            content_length = int(self.headers.get("Content-Length", 0))
            raw = self.rfile.read(content_length)
            req = json.loads(raw)
        except (json.JSONDecodeError, ValueError) as e:
            self._send_json(400, {"error": f"bad request: {e}"})
            return

        messages = req.get("messages")
        if not messages or not isinstance(messages, list):
            self._send_json(400, {"error": "messages must be a non-empty list"})
            return

        max_length = req.get("max_length", 4096)
        start = time.time()
        try:
            reward = score_conversation(messages, max_length)
        except Exception as e:
            logger.error("Scoring failed: %s", e, exc_info=True)
            self._send_json(500, {"error": str(e)})
            return

        latency_ms = (time.time() - start) * 1000
        self._send_json(200, {
            "score": reward,
            "model": "skywork-reward-v2-0.6b",
            "latency_ms": round(latency_ms, 1),
        })

    def _handle_batch_score(self):
        if model is None:
            self._send_json(503, {"error": "model not loaded"})
            return
        try:
            content_length = int(self.headers.get("Content-Length", 0))
            raw = self.rfile.read(content_length)
            req = json.loads(raw)
        except (json.JSONDecodeError, ValueError) as e:
            self._send_json(400, {"error": f"bad request: {e}"})
            return

        conversations = req.get("conversations")
        if not conversations or not isinstance(conversations, list):
            self._send_json(400, {"error": "conversations must be a non-empty list"})
            return

        max_length = req.get("max_length", 4096)
        start = time.time()
        scores = []
        for conv in conversations:
            try:
                scores.append(score_conversation(conv, max_length))
            except Exception as e:
                logger.warning("Scoring failed for conversation: %s", e)
                scores.append(0.0)

        latency_ms = (time.time() - start) * 1000
        self._send_json(200, {
            "scores": scores,
            "model": "skywork-reward-v2-0.6b",
            "latency_ms": round(latency_ms, 1),
        })

    def log_message(self, format, *args):
        # Suppress default access logs; we log via logger
        pass


class ThreadingHTTPServer(ThreadingMixIn, HTTPServer):
    allow_reuse_address = True
    daemon_threads = True


def main():
    load_model()
    server = ThreadingHTTPServer((LISTEN_HOST, LISTEN_PORT), RewardHandler)
    logger.info("Reward service listening on %s:%d", LISTEN_HOST, LISTEN_PORT)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        logger.info("Shutting down")
        server.shutdown()


if __name__ == "__main__":
    main()
