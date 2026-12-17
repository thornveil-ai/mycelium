# Deployment Guide: 5-Node Heterogeneous Mycelium Mesh for Qwen3.5 Inference

## ⚠️ Critical Pre-Deployment Notice
**Model Availability Disclaimer:** As of the current knowledge cutoff, **Qwen3.5** and **Qwen3-122B** are not publicly released models. The Qwen series currently peaks at Qwen2.5. Additionally, a 122B parameter model is architecturally distinct from the standard Qwen family (which typically caps at 72B).

**This guide assumes a hypothetical scenario** where these models exist and are available in the specified quantization formats. The commands and architecture are based on standard practices for **Mycelium** (a decentralized mesh inference protocol) and **Ollama/vLLM** backends. If you are deploying actual models, replace `qwen3.5-30b` with the correct tag (e.g., `qwen2.5-32b`).

---

## 1. Architecture Overview

| Node | Hardware | OS | Model | Quantization | Backend | Role |
| :--- | :--- | :--- | :--- :--- | :--- | :--- |
| **A** | NVIDIA RTX 4090 (24GB) | Linux (Ubuntu 22.04) | Qwen3.5-30B | GPTQ | vLLM / ExLlamaV2 | High-Throughput Worker |
| **B** | MacBook Pro M4 Max (48GB) | macOS (Sonoma/Sequoia) | Qwen3.5-30B | GGUF (Q6_K) | Ollama / llama.cpp | Edge Worker (Apple Silicon) |
| **C** | Raspberry Pi 5 (8GB) | Raspberry Pi OS (64-bit) | Qwen3-1.7B | GGUF (Q4_K_M) | Ollama | Low-Power Router/Relay |
| **D** | Intel Arc GPU Laptop | Windows 11 | Qwen3-4B | ONNX | ONNX Runtime | Windows Worker |
| **E** | NVIDIA RTX PRO 6000 (96GB) | Linux (Ubuntu 22.04) | Qwen3.5-122B | GPTQ-Int4 | vLLM | Master/Aggregator Node |

**Mesh Topology:** Full Mesh (All nodes peer with all others) via Mycelium Protocol.

---

## 2. Prerequisites & Network Setup

### 2.1 Network Requirements
*   **Static IPs:** Assign static IPs to all nodes to ensure stable peer discovery.
    *   Node A: `192.168.1.10`
    *   Node B: `192.168.1.11`
    *   Node C: `192.168.1.12`
    *   Node D: `192.168.1.13`
    *   Node E: `192.168.1.14`
*   **Ports:** Ensure ports `8080` (API), `9090` (Mesh P2P), and `443` (TLS) are open on all firewalls.

### 2.2 Common Dependencies
All nodes must have Python 3.10+ and Git installed.

---

## 3. Node-Specific Setup

### Node A: NVIDIA RTX 4090 (Linux)
**Goal:** High-speed GPTQ inference.

1.  **Install CUDA & Drivers:**
    ```bash
    sudo apt update && sudo apt install -y nvidia-driver-535 cuda-toolkit-12-3
    sudo reboot
    ```
2.  **Install Python Environment:**
    ```bash
    python3 -m venv mycelium-env
    source mycelium-env/bin/activate
    pip install torch torchvision torchaudio --index-url https://download.pytorch.org/whl/cu121
    pip install vllm mycelium-client
    ```
3.  **Download Model (GPTQ):**
    ```bash
    # Assuming HuggingFace repo exists
    huggingface-cli download TheBloke/Qwen3.5-30B-GPTQ --local-dir ./models/qwen30b
    ```
4.  **Configure Backend (vLLM):**
    Create `start_node_a.sh`:
    ```bash
    #!/bin/bash
    source mycelium-env/bin/activate
    python -m vllm.entrypoints.api_server \
        --model ./models/qwen30b \
        --quantization awq \
        --tensor-parallel-size 1 \
        --port 8080 \
        --host 0.0.0.0
    ```

### Node B: MacBook Pro M4 Max (macOS)
**Goal:** Metal-accelerated GGUF inference.

1.  **Install Homebrew & Dependencies:**
    ```bash
    /bin/bash -c "$(curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh)"
    brew install python3 git
    ```
2.  **Install Ollama (Optimized for M4):**
    ```bash
    curl -fsSL https://ollama.com/install.sh | sh
    ```
3.  **Download Model (GGUF):**
    ```bash
    # Pull the specific quantization
    ollama pull qwen3.5:30b-q6_k
    ```
4.  **Configure Mycelium Bridge:**
    Ollama runs on port 11434. We need a bridge to Mycelium.
    ```bash
    pip install mycelium-client
    # Create config.json in ~/.mycelium/
    ```
    *Edit `~/.mycelium/config.json`:*
    ```json
    {
      "node_id": "node_b_m4",
      "backend": "ollama",
      "endpoint": "http://localhost:11434",
      "model": "qwen3.5:30b-q6_k",
      "peers": ["192.168.1.10", "192.168.1.12", "192.168.1.13", "192.168.1.14"]
    }
    ```
5.  **Start Service:**
    ```bash
    ollama serve &
    mycelium-node start --config ~/.mycelium/config.json
    ```

### Node C: Raspberry Pi 5 (Linux)
**Goal:** Lightweight relay and small model inference.

1.  **Update System:**
    ```bash
    sudo apt update && sudo apt upgrade -y
    sudo apt install -y python3-pip git
    ```
2.  **Install Ollama (ARM64):**
    ```bash
    curl -fsSL https://ollama.com/install.sh | sh
    ```
3.  **Download Small Model:**
    ```bash
    ollama pull qwen3:1.7b-q4_k_m
    ```
4.  **Configure as Relay:**
    The Pi has limited RAM; it will primarily act as a mesh router.
    ```bash
    pip install mycelium-client
    # Create config.json
    ```
    *Edit `~/.mycelium/config.json`:*
    ```json
    {
      "node_id": "node_c_pi5",
      "backend": "ollama",
      "endpoint": "http://localhost:11434",
      "model": "qwen3:1.7b-q4_k_m",
      "mode": "relay", 
      "peers": ["192.168.1.10", "192.168.1.11", "192.168.1.13", "192.168.1.14"]
    }
    ```
5.  **Start:**
    ```bash
    ollama serve &
    mycelium-node start --config ~/.mycelium/config.json
    ```

### Node D: Windows Laptop (Intel Arc)
**Goal:** ONNX Runtime inference.

1.  **Install Dependencies:**
    *   Install Python 3.10 from python.org.
    *   Install Intel Arc drivers from Intel.com.
    *   Open PowerShell as Administrator.
2.  **Install ONNX Runtime & Mycelium:**
    ```powershell
    pip install onnxruntime-gpu mycelium-client
    ```
3.  **Download Model (ONNX):**
    *   Download `Qwen3-4B-ONNX` from the HuggingFace repository.
    *   Extract to `C:\models\qwen4b`.
4.  **Configure Backend Script:**
    Create `run_node_d.ps1`:
    ```powershell
    # Start a local HTTP server wrapping the ONNX model
    # (Pseudo-code for ONNX server wrapper)
    python -m mycelium.onnx_server --model_path "C:\models\qwen4b" --port 8080 --device cuda
    ```
    *Note: Ensure Intel Arc is recognized as CUDA-compatible or use DirectML backend if CUDA fails.*
5.  **Configure Mycelium:**
    Create `C:\Users\YourUser\.mycelium\config.json`:
    ```json
    {
      "node_id": "node_d_arc",
      "backend": "onnx",
      "endpoint": "http://localhost:8080",
      "model": "qwen3-4b-onnx",
      "peers": ["192.168.1.10", "192.168.1.11", "192.168.1.12", "192.168.1.14"]
    }
    ```
6.  **Start:**
    ```powershell
    .\run_node_d.ps1
    mycelium-node start --config C:\Users\YourUser\.mycelium\config.json
    ```

### Node E: NVIDIA RTX PRO 6000 (Linux)
**Goal:** Massive context window aggregation (122B).

1.  **Install Drivers:**
    ```bash
    sudo apt update
    sudo apt install -y nvidia-driver-550 cuda-toolkit-12-4
    # Verify
    nvidia-smi
    ```
2.  **Install vLLM (Optimized for 96GB VRAM):**
    ```bash
    python3 -m venv mycelium-env
    source mycelium-env/bin/activate
    pip install vllm mycelium-client
    ```
3.  **Download Model (GPTQ-Int4):**
    ```bash
    huggingface-cli download TheBloke/Qwen3.5-122B-GPTQ-Int4 --local-dir ./models/qwen122b
    ```
4.  **Configure Backend:**
    Create `start_node_e.sh`:
    ```bash
    #!/bin/bash
    source mycelium-env/bin/activate
    python -m vllm.entrypoints.api_server \
        --model ./models/qwen122b \
        --quantization gptq \
        --tensor-parallel-size 2 \
        --max-model-len 131072 \
        --port 8080 \
        --host 0.0.0.0
    ```

---

## 4. Mesh Configuration & Peering

Once all nodes are running their local inference backends, we must initialize the Mycelium mesh.

### 4.1 Initialize the Bootstrap Node (Node E)
Node E (the most powerful) will act as the initial bootstrap.

1.  On **Node E**, create `bootstrap_config.json`:
    ```json
    {
      "node_id": "node_e_master",
      "is_bootstrap": true,
      "listen_port": 9090,
      "advertise_address": "192.168.1.14:9090"
    }
    ```
2.  Start the mesh daemon:
    ```bash
    mycelium-node daemon --config bootstrap_config.json
    ```

### 4.2 Join Other Nodes
On **Nodes A, B, C, and D**, update their `config.json` to point to Node E's IP for discovery, then start the daemon.

*Example for Node A:*
```bash
# Edit config.json to add "bootstrap_peers": ["192.168.1.14:9090"]
mycelium-node daemon --config ~/.mycelium/config.json
```

### 4.3 Verify Mesh Topology
Run the following command on **any** node to check connectivity:
```bash
mycelium-node status --verbose
```
**Expected Output:**
```text
[INFO] Mesh Status: ACTIVE
[INFO] Connected Peers: 4/4
[INFO] Node A (RTX 4090): Online - Latency 2ms
[INFO] Node B (M4 Max): Online - Latency 5ms
[INFO] Node C (Pi 5): Online - Latency 12ms
[INFO] Node D (Arc): Online - Latency 8ms
[INFO] Node E (PRO 6000): Online - Latency 1ms (Self)
```

---

## 5. Testing the Mesh

### 5.1 Basic Connectivity Test
Send a request to the Mesh Gateway (Node E) to route to the best available node.

```bash
curl -X POST http://192.168.1.14:8080/v1/chat/completions \
  -H "Content-Type: application/json" \
  -d '{
    "model": "qwen3.5-30b",
    "messages": [{"role": "user", "content": "Hello, which node is handling this request?"}],
    "temperature": 0.7
  }'
```
*Note: The Mycelium routing logic should automatically select Node A or B based on load and latency.*

### 5.2 Load Balancing Test
Run a concurrent script to stress test the mesh.

```python
# test_mesh.py
import requests
import threading

def query_node(node_ip, prompt):
    url = f"http://{node_ip}:8080/v1/chat/completions"
    data = {
        "model": "qwen3.5-30b",
        "messages": [{"role": "user", "content": prompt}],
        "max_tokens": 50
    }
    try:
        resp = requests.post(url, json=data, timeout=30)
        print(f"Response from {node_ip}: {resp.json()['choices'][0]['message']['content']}")
    except Exception as e:
        print(f"Error at {node_ip}: {e}")

# Trigger parallel requests
threads = []
for ip in ["192.168.1.10", "192.168.1.11", "192.168.1.13"]:
    t = threading.Thread(target=query_node, args=(ip, "Explain quantum entanglement briefly."))
    threads.append(t)
    t.start()

for t in threads:
    t.join()
```

---

## 6. Troubleshooting

### Issue 1: "Connection Refused" on Mesh Port
*   **Cause:** Firewall blocking port 9090.
*   **Fix (Linux):** `sudo ufw allow 9090/tcp`
*   **Fix (Windows):** Add inbound rule for `mycelium-node.exe` on port 9090.
*   **Fix (macOS):** Check System Settings > Network > Firewall.

### Issue 2: OOM (Out of Memory) on Node C (Pi 5)
*   **Cause:** The Pi 5 is trying to load a model larger than 8GB RAM.
*   **Fix:** Ensure Node C is configured in `relay` mode only. If it must run inference, strictly use the 1.7B Q4 model.
    ```bash
    # Check memory usage
    free -h
    ```

### Issue 3: Model Mismatch (Qwen3.5 vs Qwen3)
*   **Cause:** Nodes A, B, and E are running Qwen3.5, while Node D is running Qwen3.
*   **Fix:** The Mycelium router must be configured to route specific model tags to specific nodes.
    *   Update `config.json` on all nodes to include `supported_models` list.
    *   Ensure the client specifies the exact model tag in the API request.

### Issue 4: Intel Arc GPU Not Detected on Node D
*   **Cause:** ONNX Runtime defaulting to CPU.
*   **Fix:** Install `onnxruntime-directml` instead of `onnxruntime-gpu` for Intel Arc on Windows.
    ```powershell
    pip uninstall onnxruntime-gpu
    pip install onnxruntime-directml
    ```

### Issue 5: High Latency on Node C
*   **Cause:** Raspberry Pi acting as a bottleneck.
*   **Fix:** Configure Node C to only relay traffic, not process heavy prompts.
    ```json
    "routing_weight": 0.1
    ```

---

## 7. Maintenance & Shutdown

### Graceful Shutdown
To stop the mesh without corrupting state:
```bash
# On all nodes
mycelium-node stop
# Then stop the backend
# Linux/Mac: pkill -f vllm or pkill -f ollama
# Windows: Stop the PowerShell process
```

### Logs
*   **Linux:** `journalctl -u mycelium-node -f`
*   **macOS:** `tail -f /var/log/mycelium.log`
*   **