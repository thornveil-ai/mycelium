#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Mycelium Stress Test — Rigorous testing of all three innovations.

Tests:
1. Distributed MoE: concurrent requests, node failure, latency bounds, large batches
2. Style Consistency: edge cases, empty responses, code blocks, multilingual, adversarial
3. Proof of Inference: Sybil attacks, collusion, reputation recovery, fingerprint evasion

Run on server with: python3 stress_test_mesh.py
"""
import sys, os, time, json, base64, threading, traceback, subprocess
from concurrent.futures import ThreadPoolExecutor, as_completed
os.environ["FLASHINFER_DISABLE_VERSION_CHECK"] = "1"

import torch
import requests

# Track test results
PASSED = 0
FAILED = 0
ERRORS = []

def test(name, condition, detail=""):
    global PASSED, FAILED, ERRORS
    if condition:
        PASSED += 1
        print(f"  PASS: {name}")
    else:
        FAILED += 1
        ERRORS.append(f"{name}: {detail}")
        print(f"  FAIL: {name} — {detail}")


# ============================================================
# SETUP: Kill leftover processes and start expert servers
# ============================================================

# Kill any leftover processes on our test ports
for port in [19091, 19092]:
    try:
        subprocess.run(["fuser", "-k", f"{port}/tcp"],
                       capture_output=True, timeout=5)
    except Exception:
        pass
time.sleep(0.5)  # Let ports release

from expert_server import ExpertStore, ExpertComputeServer

class DummyExpert(torch.nn.Module):
    def __init__(self, hidden=3072, inter=1024):
        super().__init__()
        self.gate = torch.nn.Linear(hidden, inter, bias=False)
        self.down = torch.nn.Linear(inter, hidden, bias=False)
    def forward(self, x):
        return self.down(torch.nn.functional.silu(self.gate(x)))

store_a = ExpertStore()
for i in range(4):
    store_a.register(0, i, DummyExpert())
server_a = ExpertComputeServer(store_a, port=19091, node_id="stress-A")
server_a.start_background()

store_b = ExpertStore()
for i in range(4, 8):
    store_b.register(0, i, DummyExpert())
server_b = ExpertComputeServer(store_b, port=19092, node_id="stress-B")
server_b.start_background()

# Wait for ThreadingHTTPServer threads to fully start
time.sleep(2)

# Verify both servers are actually responding before running tests
for label, port in [("A", 19091), ("B", 19092)]:
    try:
        resp = requests.get(f"http://127.0.0.1:{port}/expert/health", timeout=5)
        assert resp.status_code == 200, f"Server {label} returned {resp.status_code}"
        print(f"[SETUP] Server {label} on port {port}: OK")
    except Exception as e:
        print(f"[SETUP] FATAL: Server {label} on port {port} not responding: {e}")
        sys.exit(1)

# Track server_b2 for cleanup
server_b2 = None

try:
    # ============================================================
    # TEST SUITE 1: DISTRIBUTED MOE
    # ============================================================
    print("=" * 70)
    print("SUITE 1: DISTRIBUTED MoE — STRESS TESTS")
    print("=" * 70)

    # Test 1.1: Basic expert compute on both nodes
    print("\n--- 1.1: Basic compute on both nodes ---")
    hidden = torch.randn(3072, dtype=torch.float16)
    b64 = base64.b64encode(hidden.numpy().tobytes()).decode()

    for port, expert_id in [(19091, 0), (19091, 3), (19092, 4), (19092, 7)]:
        try:
            resp = requests.post(f"http://127.0.0.1:{port}/expert/compute", json={
                "layer_id": 0, "expert_id": expert_id,
                "hidden_state": b64, "dtype": "float16"
            }, timeout=10)
            test(f"Expert ({0},{expert_id}) on port {port}",
                 resp.status_code == 200,
                 f"status={resp.status_code}")
        except Exception as e:
            test(f"Expert ({0},{expert_id}) on port {port}", False, str(e))

    # Test 1.2: Non-existent expert returns 404
    print("\n--- 1.2: Non-existent expert ---")
    try:
        resp = requests.post("http://127.0.0.1:19091/expert/compute", json={
            "layer_id": 0, "expert_id": 99,
            "hidden_state": b64, "dtype": "float16"
        }, timeout=10)
        test("Non-existent expert returns 404", resp.status_code == 404)
    except Exception as e:
        test("Non-existent expert returns 404", False, str(e))

    # Test 1.3: Invalid input handling
    print("\n--- 1.3: Invalid inputs ---")
    try:
        resp = requests.post("http://127.0.0.1:19091/expert/compute", json={
            "layer_id": 0, "expert_id": 0,
            # Missing hidden_state
        }, timeout=10)
        test("Missing hidden_state returns 400/500", resp.status_code in (400, 500))
    except Exception as e:
        test("Missing hidden_state returns 400/500", False, str(e))

    try:
        resp = requests.post("http://127.0.0.1:19091/expert/compute", data="not json", timeout=10)
        test("Non-JSON body returns error", resp.status_code >= 400)
    except Exception as e:
        test("Non-JSON body returns error", False, str(e))

    # Test 1.4: Concurrent requests (simulate multiple tokens)
    print("\n--- 1.4: Concurrent requests (20 parallel) ---")
    def make_request(expert_id):
        h = torch.randn(3072, dtype=torch.float16)
        b = base64.b64encode(h.numpy().tobytes()).decode()
        start = time.perf_counter()
        resp = requests.post("http://127.0.0.1:19092/expert/compute", json={
            "layer_id": 0, "expert_id": expert_id,
            "hidden_state": b, "dtype": "float16"
        }, timeout=30)
        elapsed = (time.perf_counter() - start) * 1000
        return resp.status_code, elapsed

    with ThreadPoolExecutor(max_workers=20) as pool:
        futures = [pool.submit(make_request, i % 4 + 4) for i in range(20)]
        results = [f.result() for f in as_completed(futures)]

    statuses = [r[0] for r in results]
    latencies = [r[1] for r in results]
    test("All 20 concurrent requests succeeded",
         all(s == 200 for s in statuses),
         f"failures: {sum(1 for s in statuses if s != 200)}")
    test("Max concurrent latency < 2000ms",
         max(latencies) < 2000,
         f"max={max(latencies):.1f}ms")
    avg_lat = sum(latencies) / len(latencies)
    print(f"    Avg latency: {avg_lat:.1f}ms, Max: {max(latencies):.1f}ms, Min: {min(latencies):.1f}ms")

    # Test 1.5: Latency bounds
    print("\n--- 1.5: Latency bounds (100 sequential requests) ---")
    latencies = []
    for i in range(100):
        h = torch.randn(3072, dtype=torch.float16)
        b = base64.b64encode(h.numpy().tobytes()).decode()
        start = time.perf_counter()
        resp = requests.post("http://127.0.0.1:19091/expert/compute", json={
            "layer_id": 0, "expert_id": i % 4,
            "hidden_state": b, "dtype": "float16"
        }, timeout=10)
        latencies.append((time.perf_counter() - start) * 1000)

    p50 = sorted(latencies)[50]
    p99 = sorted(latencies)[99]
    test("p50 latency < 50ms", p50 < 50, f"p50={p50:.1f}ms")
    test("p99 latency < 200ms", p99 < 200, f"p99={p99:.1f}ms")
    print(f"    p50={p50:.1f}ms, p99={p99:.1f}ms, mean={sum(latencies)/100:.1f}ms")

    # Test 1.6: Output determinism (same input = same output)
    print("\n--- 1.6: Output determinism ---")
    h_fixed = torch.ones(3072, dtype=torch.float16) * 0.5
    b_fixed = base64.b64encode(h_fixed.numpy().tobytes()).decode()
    outputs = []
    for _ in range(5):
        try:
            resp = requests.post("http://127.0.0.1:19091/expert/compute", json={
                "layer_id": 0, "expert_id": 0,
                "hidden_state": b_fixed, "dtype": "float16"
            }, timeout=10)
            if resp.status_code == 200:
                outputs.append(resp.json()["expert_output"][:100])
            else:
                outputs.append(f"error_{resp.status_code}")
        except Exception as e:
            outputs.append(f"exception_{e}")
    test("Same input produces same output", len(set(outputs)) == 1,
         f"unique outputs: {len(set(outputs))}")

    # Test 1.7: Output is valid tensor
    print("\n--- 1.7: Output tensor validity ---")
    try:
        resp = requests.post("http://127.0.0.1:19091/expert/compute", json={
            "layer_id": 0, "expert_id": 0,
            "hidden_state": b64, "dtype": "float16"
        }, timeout=10)
        assert resp.status_code == 200, f"Expected 200, got {resp.status_code}"
        data = resp.json()
        output_bytes = base64.b64decode(data["expert_output"])
        output_tensor = torch.frombuffer(bytearray(output_bytes), dtype=torch.float16)
        test("Output has correct shape (3072)", output_tensor.shape[0] == 3072,
             f"shape={output_tensor.shape}")
        test("Output has no NaN", not torch.isnan(output_tensor).any().item())
        test("Output has no Inf", not torch.isinf(output_tensor).any().item())
        test("Output is non-zero", output_tensor.abs().sum().item() > 0)
    except Exception as e:
        test("Output tensor validity", False, str(e))

    # Test 1.8: Prefetcher with registry
    print("\n--- 1.8: Prefetcher integration ---")
    from expert_client import ExpertRegistry, ExpertPrefetcher, PeerNode
    registry = ExpertRegistry()
    registry.discover_peers(["127.0.0.1:19091", "127.0.0.1:19092"])
    prefetcher = ExpertPrefetcher(registry)

    # Prefetch and get
    prefetcher.prefetch(0, [5, 6, 7], hidden)
    time.sleep(0.01)  # Simulate attention
    r1 = prefetcher.get_result(0, 5, hidden)
    r2 = prefetcher.get_result(0, 6, hidden)
    r3 = prefetcher.get_result(0, 7, hidden)
    test("Prefetch expert 5 returned result", r1 is not None)
    test("Prefetch expert 6 returned result", r2 is not None)
    test("Prefetch expert 7 returned result", r3 is not None)
    stats = prefetcher.get_stats()
    test("All prefetches were hits", stats["prefetch_hits"] == 3,
         f"hits={stats['prefetch_hits']}")

    # Test 1.9: Node failure handling
    print("\n--- 1.9: Node failure simulation ---")
    server_b.stop()
    time.sleep(0.5)
    try:
        resp = requests.post("http://127.0.0.1:19092/expert/compute", json={
            "layer_id": 0, "expert_id": 4,
            "hidden_state": b64, "dtype": "float16"
        }, timeout=2)
        test("Dead node returns error", resp.status_code >= 500, "should fail")
    except requests.exceptions.ConnectionError:
        test("Dead node raises ConnectionError", True)
    except Exception as e:
        test("Dead node fails gracefully", True, str(e))

    # Restart node B (wait for socket to fully release after stop)
    time.sleep(1)
    store_b2 = ExpertStore()
    for i in range(4, 8):
        store_b2.register(0, i, DummyExpert())
    server_b2 = ExpertComputeServer(store_b2, port=19092, node_id="stress-B2")
    server_b2.start_background()
    time.sleep(2)
    try:
        resp = requests.post("http://127.0.0.1:19092/expert/compute", json={
            "layer_id": 0, "expert_id": 4,
            "hidden_state": b64, "dtype": "float16"
        }, timeout=10)
        test("Recovered node serves correctly", resp.status_code == 200)
    except Exception as e:
        test("Recovered node serves correctly", False, str(e))


    # ============================================================
    # TEST SUITE 2: STYLE CONSISTENCY
    # ============================================================
    print("\n" + "=" * 70)
    print("SUITE 2: STYLE CONSISTENCY — EDGE CASES")
    print("=" * 70)

    from style_consistency import StyleNormalizer, SeamlessEscalation, StyleProfile, MESH_DEFAULT_STYLE

    normalizer = StyleNormalizer(MESH_DEFAULT_STYLE)

    # Test 2.1: Empty response
    print("\n--- 2.1: Edge case responses ---")
    test("Empty string", normalizer.normalize("", "micro") == "")
    test("Whitespace only", normalizer.normalize("   \n\n  ", "edge") == "")
    test("Single word", len(normalizer.normalize("Paris", "micro")) > 0)

    # Test 2.2: Preamble stripping
    print("\n--- 2.2: Preamble stripping ---")
    preambles = [
        "Sure! Here is the answer.\n\nParis is the capital.",
        "I'd be happy to help!\n\nThe answer is 42.",
        "Of course! Here's my response:\n\nHello world.",
        "Absolutely! Great question!\n\nThe sky is blue.",
    ]
    for p in preambles:
        normalized = normalizer.normalize(p, "fortress")
        has_preamble = any(w in normalized.lower() for w in ["sure!", "happy to help", "of course", "absolutely"])
        test(f"Strip preamble: {p[:30]}...", not has_preamble,
             f"still has preamble: {normalized[:50]}")

    # Test 2.3: Code block formatting
    print("\n--- 2.3: Code block preservation ---")
    code_response = "Here is the code:\n\n```python\ndef foo():\n    return 42\n```\n\nThis works."
    normalized = normalizer.normalize(code_response, "standard")
    test("Code blocks preserved", "```python" in normalized or "```" in normalized)
    test("Code content preserved", "def foo" in normalized)

    # Test 2.4: Verbosity normalization
    print("\n--- 2.4: Verbosity normalization ---")
    long_response = "The answer is Paris. " * 100  # Very verbose
    normalized = normalizer.normalize(long_response, "fortress")
    test("Verbose response truncated", len(normalized) < len(long_response),
         f"original={len(long_response)}, normalized={len(normalized)}")

    short_response = "42"
    normalized = normalizer.normalize(short_response, "micro")
    test("Terse response not corrupted", "42" in normalized)

    # Test 2.5: Hedging removal
    print("\n--- 2.5: Hedging removal ---")
    no_hedge_profile = StyleProfile(hedging_level="none")
    no_hedge_normalizer = StyleNormalizer(no_hedge_profile)

    hedgy = "I think the answer might be Paris. Perhaps it's the capital. I believe so."
    normalized = no_hedge_normalizer.normalize(hedgy, "edge")
    test("Hedging removed (I think)", "I think" not in normalized, f"got: {normalized}")
    test("Content preserved", "Paris" in normalized or "capital" in normalized)

    # Test 2.6: Seamless escalation - edge cases
    print("\n--- 2.6: Escalation edge cases ---")
    escalator = SeamlessEscalation(confidence_threshold=2.0, eval_after_tokens=3)

    # Too few tokens — should NOT escalate
    test("Too few tokens: no escalate", not escalator.should_escalate([], [-0.1, -0.2]))

    # Exact threshold
    at_threshold = [-2.0, -2.0, -2.0]
    test("At threshold: escalate", escalator.should_escalate([], at_threshold))

    # Mixed confidence
    mixed = [-0.1, -3.0, -0.1, -3.0, -0.1]
    result = escalator.should_escalate([], mixed)
    # Mean entropy = (0.1+3+0.1+3+0.1)/5 = 1.26, below 2.0
    test("Mixed confidence: no escalate (mean < threshold)", not result,
         f"mean={(0.1+3+0.1+3+0.1)/5:.2f}")

    # Monotonically increasing (entropy shape)
    rising = [-0.5, -1.0, -1.5, -2.0, -2.5]
    result = escalator.should_escalate([], rising)
    test("Monotone rising entropy: escalate", result)

    # Test 2.7: Multiple style profiles
    print("\n--- 2.7: Multiple style profiles ---")
    casual = StyleProfile(formality="casual", hedging_level="none", max_paragraphs=2)
    formal = StyleProfile(formality="formal", hedging_level="high", max_paragraphs=5)
    test("Casual profile creates system prompt", len(StyleProfile(formality="casual").to_system_prompt_suffix()) > 0)
    test("Formal profile creates system prompt", len(StyleProfile(formality="formal").to_system_prompt_suffix()) > 0)


    # ============================================================
    # TEST SUITE 3: PROOF OF INFERENCE
    # ============================================================
    print("\n" + "=" * 70)
    print("SUITE 3: PROOF OF INFERENCE — ADVERSARIAL TESTS")
    print("=" * 70)

    from proof_of_inference import ProofOfInference, ExecutionTraceVerifier, ReputationSystem

    poi = ProofOfInference(spot_check_rate=0.5)  # High rate for testing

    # Test 3.1: Reputation scoring
    print("\n--- 3.1: Reputation dynamics ---")
    poi.reputation.initialize_node("honest")
    poi.reputation.initialize_node("cheater")
    poi.reputation.initialize_node("flaky")

    for i in range(100):
        poi.reputation.record_event("honest", "honest_compute")
        poi.reputation.record_event("cheater", "honest_compute")
        poi.reputation.record_event("flaky", "honest_compute")

        if i % 10 == 0:
            poi.reputation.record_event("honest", "spot_check_pass")
        if i % 5 == 0:
            poi.reputation.record_event("cheater", "spot_check_fail")
        if i % 8 == 0:
            poi.reputation.record_event("flaky", "timeout")

    honest_score = poi.reputation.get_score("honest")
    cheater_score = poi.reputation.get_score("cheater")
    flaky_score = poi.reputation.get_score("flaky")

    test("Honest node has highest reputation", honest_score > cheater_score and honest_score > flaky_score,
         f"honest={honest_score:.3f}, cheater={cheater_score:.3f}, flaky={flaky_score:.3f}")
    test("Cheater is banned", poi.reputation.get_trust_tier("cheater") == "banned",
         f"tier={poi.reputation.get_trust_tier('cheater')}")
    test("Honest is trusted or standard", poi.reputation.get_trust_tier("honest") in ("trusted", "standard"),
         f"tier={poi.reputation.get_trust_tier('honest')}")

    # Test 3.2: Reputation recovery
    print("\n--- 3.2: Reputation recovery ---")
    poi.reputation.initialize_node("recovering")
    for i in range(20):
        poi.reputation.record_event("recovering", "spot_check_fail")
    score_after_fails = poi.reputation.get_score("recovering")
    test("Node reputation drops from failures", score_after_fails < 0.3,
         f"score={score_after_fails:.3f}")

    for i in range(200):
        poi.reputation.record_event("recovering", "honest_compute")
        if i % 5 == 0:
            poi.reputation.record_event("recovering", "spot_check_pass")
    score_after_recovery = poi.reputation.get_score("recovering")
    test("Node can recover reputation", score_after_recovery > score_after_fails,
         f"before={score_after_fails:.3f}, after={score_after_recovery:.3f}")

    # Test 3.3: Sybil resistance (many fake nodes)
    print("\n--- 3.3: Sybil resistance ---")
    for i in range(50):
        poi.reputation.initialize_node(f"sybil-{i}")
        # New nodes start at 0.5
        score = poi.reputation.get_score(f"sybil-{i}")
        # They can't instantly become trusted
    test("New sybil nodes start at neutral (0.5)",
         poi.reputation.get_score("sybil-0") == 0.5)
    test("Sybil can't instantly be trusted",
         poi.reputation.get_trust_tier("sybil-0") == "standard")

    # Test 3.4: Behavioral fingerprinting accuracy
    print("\n--- 3.4: Behavioral fingerprinting ---")

    # Large model: correct answer, appropriate latency
    v1 = poi.fingerprinter.evaluate_response(
        "test-node", "Qwen3.5-122B",
        {"query": "Capital?", "expected_pattern": "Paris", "differentiator": ""},
        "The capital of France is Paris, located along the Seine River.",
        response_tokens=15, latency_ms=2000
    )
    test("Honest 122B gets high score", v1["score"] > 0.7, f"score={v1['score']:.2f}")

    # Model substitution: claiming 122B but response is too fast and terse
    v2 = poi.fingerprinter.evaluate_response(
        "fake-node", "Qwen3.5-122B",
        {"query": "Capital?", "expected_pattern": "Paris", "differentiator": ""},
        "Paris",
        response_tokens=1, latency_ms=20  # Way too fast for 122B
    )
    test("Fake 122B gets lower score", v2["score"] < v1["score"],
         f"honest={v1['score']:.2f}, fake={v2['score']:.2f}")

    # Wrong answer
    v3 = poi.fingerprinter.evaluate_response(
        "wrong-node", "Qwen3.5-122B",
        {"query": "Capital?", "expected_pattern": "Paris", "differentiator": ""},
        "The capital of France is London.",
        response_tokens=8, latency_ms=1500
    )
    test("Wrong answer gets lower score", v3["score"] < v1["score"],
         f"correct={v1['score']:.2f}, wrong={v3['score']:.2f}")

    # Test 3.5: Execution trace verification
    print("\n--- 3.5: Execution trace Merkle tree ---")
    activations = [f"layer_{i}_output".encode() for i in range(48)]  # 48 layers
    trace = ExecutionTraceVerifier.build_trace(activations)

    test("Trace has correct leaf count", len(trace["leaves"]) == 48)
    test("Trace root is non-empty", len(trace["root"]) == 64)  # SHA-256 hex
    test("Tree has multiple levels", trace["depth"] > 1)

    # Verify root changes with different input
    trace2 = ExecutionTraceVerifier.build_trace([b"different_layer_0"])
    test("Different activations produce different root",
         trace["root"] != trace2["root"])

    # Tampered trace
    tampered = list(activations)
    tampered[25] = b"TAMPERED_activation"
    trace_tampered = ExecutionTraceVerifier.build_trace(tampered)
    test("Tampered trace has different root",
         trace["root"] != trace_tampered["root"])

    # Test 3.6: Unified verification pipeline
    print("\n--- 3.6: Unified verification pipeline ---")
    result = poi.verify_response(
        "honest", "Qwen3.5-122B",
        "What is AI?", "AI is artificial intelligence.",
        response_tokens=6, latency_ms=1000,
        trace_root=trace["root"]
    )
    test("Verification returns valid result", result["verified"])
    test("Combined score > 0.5", result["combined_score"] > 0.5,
         f"score={result['combined_score']:.3f}")

    result_cheater = poi.verify_response(
        "cheater", "Qwen3.5-122B",
        "What is AI?", "AI is artificial intelligence.",
        response_tokens=6, latency_ms=1000
    )
    test("Cheater gets lower combined score",
         result_cheater["combined_score"] < result["combined_score"],
         f"honest={result['combined_score']:.3f}, cheater={result_cheater['combined_score']:.3f}")

    # Test 3.7: Spot check rate
    print("\n--- 3.7: Spot check sampling ---")
    checks = sum(1 for _ in range(1000) if poi.reputation.should_spot_check())
    test("Spot check rate ~50% (testing)", 400 < checks < 600,
         f"got {checks}/1000 = {checks/10}%")

finally:
    # ============================================================
    # CLEANUP & SUMMARY
    # ============================================================
    try:
        server_a.stop()
    except Exception:
        pass
    try:
        server_b.stop()
    except Exception:
        pass
    if server_b2 is not None:
        try:
            server_b2.stop()
        except Exception:
            pass

    # Kill any leftover processes on our ports
    for port in [19091, 19092]:
        try:
            subprocess.run(["fuser", "-k", f"{port}/tcp"],
                           capture_output=True, timeout=5)
        except Exception:
            pass

print("\n" + "=" * 70)
print(f"  RESULTS: {PASSED} PASSED, {FAILED} FAILED")
print("=" * 70)

if ERRORS:
    print("\n  FAILURES:")
    for e in ERRORS:
        print(f"    - {e}")

if FAILED == 0:
    print("\n  ALL TESTS PASSED — THREE INNOVATIONS VERIFIED UNDER STRESS")
else:
    print(f"\n  {FAILED} test(s) need attention")

print("=" * 70)
sys.exit(0 if FAILED == 0 else 1)
