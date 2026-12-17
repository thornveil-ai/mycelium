#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Model Provenance Verification (ArXiv 2510.07192 + ArXiv 2505.22778)

Verifies integrity of downloaded model weights by computing SHA-256 hashes
and comparing against known-good manifests. Only ~250 poisoned documents
can compromise any model — provenance checking is critical.

Usage:
  python3 verify_model_provenance.py --generate    # Create hash manifest
  python3 verify_model_provenance.py --verify      # Verify against manifest
  python3 verify_model_provenance.py --cron         # Verify, log, alert on mismatch
"""
import os
import sys
import json
import hashlib
import time
from pathlib import Path

MODELS_DIR = Path('/models')
MANIFEST_FILE = Path('/opt/rigrun/config/model-hashes.json')
LOG_FILE = Path('/opt/rigrun/logs/provenance.jsonl')
os.makedirs(LOG_FILE.parent, exist_ok=True)

KNOWN_EXTENSIONS = {'.safetensors', '.gguf', '.bin', '.pt', '.pth', '.model'}


def compute_sha256(filepath: Path, chunk_size: int = 8192) -> str:
    """Compute SHA-256 hash of a file."""
    hasher = hashlib.sha256()
    with open(filepath, 'rb') as f:
        while chunk := f.read(chunk_size):
            hasher.update(chunk)
    return hasher.hexdigest()


def find_model_files(base_dir: Path) -> list[Path]:
    """Find all model weight files recursively."""
    files = []
    for root, _, filenames in os.walk(base_dir):
        for fn in filenames:
            p = Path(root) / fn
            if p.suffix.lower() in KNOWN_EXTENSIONS:
                files.append(p)
    return sorted(files)


def generate_manifest(base_dir: Path) -> dict:
    """Generate SHA-256 manifest for all model files."""
    files = find_model_files(base_dir)
    manifest = {
        'generated_at': time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime()),
        'base_dir': str(base_dir),
        'file_count': len(files),
        'files': {},
    }
    
    for f in files:
        rel = str(f.relative_to(base_dir))
        print(f'  Hashing {rel} ({f.stat().st_size / 1e6:.1f} MB)...')
        sha256 = compute_sha256(f)
        manifest['files'][rel] = {
            'sha256': sha256,
            'size': f.stat().st_size,
            'modified': time.strftime('%Y-%m-%dT%H:%M:%SZ',
                                      time.gmtime(f.stat().st_mtime)),
        }
    
    return manifest


def verify_manifest(base_dir: Path, manifest: dict) -> list[dict]:
    """Verify model files against manifest. Returns list of mismatches."""
    mismatches = []
    
    for rel_path, expected in manifest.get('files', {}).items():
        full_path = base_dir / rel_path
        
        if not full_path.exists():
            mismatches.append({
                'type': 'missing',
                'file': rel_path,
                'expected_sha256': expected['sha256'],
            })
            continue
        
        actual_size = full_path.stat().st_size
        if actual_size != expected['size']:
            mismatches.append({
                'type': 'size_mismatch',
                'file': rel_path,
                'expected_size': expected['size'],
                'actual_size': actual_size,
            })
            continue
        
        print(f'  Verifying {rel_path}...')
        actual_sha256 = compute_sha256(full_path)
        if actual_sha256 != expected['sha256']:
            mismatches.append({
                'type': 'hash_mismatch',
                'file': rel_path,
                'expected_sha256': expected['sha256'],
                'actual_sha256': actual_sha256,
            })
    
    # Check for new files not in manifest
    current_files = find_model_files(base_dir)
    manifest_files = set(manifest.get('files', {}).keys())
    for f in current_files:
        rel = str(f.relative_to(base_dir))
        if rel not in manifest_files:
            mismatches.append({
                'type': 'unexpected_file',
                'file': rel,
                'size': f.stat().st_size,
            })
    
    return mismatches


def log_result(action: str, mismatches: list[dict]):
    """Log verification result to JSONL."""
    entry = {
        'timestamp': time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime()),
        'action': action,
        'mismatch_count': len(mismatches),
        'mismatches': mismatches[:10],  # Cap logged mismatches
        'status': 'PASS' if not mismatches else 'FAIL',
    }
    with open(LOG_FILE, 'a') as f:
        f.write(json.dumps(entry) + '\n')


def main():
    if len(sys.argv) < 2 or sys.argv[1] not in ('--generate', '--verify', '--cron'):
        print(__doc__)
        sys.exit(1)
    
    action = sys.argv[1]
    
    if not MODELS_DIR.exists():
        print(f'Models directory not found: {MODELS_DIR}')
        sys.exit(1)
    
    if action == '--generate':
        print(f'Generating SHA-256 manifest for {MODELS_DIR}')
        manifest = generate_manifest(MODELS_DIR)
        MANIFEST_FILE.parent.mkdir(parents=True, exist_ok=True)
        with open(MANIFEST_FILE, 'w') as f:
            json.dump(manifest, f, indent=2)
        print(f'Manifest saved to {MANIFEST_FILE} ({manifest["file_count"]} files)')
    
    elif action in ('--verify', '--cron'):
        if not MANIFEST_FILE.exists():
            print(f'No manifest found at {MANIFEST_FILE}. Run --generate first.')
            if action == '--cron':
                log_result('verify', [{'type': 'no_manifest'}])
            sys.exit(1)
        
        with open(MANIFEST_FILE) as f:
            manifest = json.load(f)
        
        print(f'Verifying {len(manifest.get("files", {}))} files against manifest')
        mismatches = verify_manifest(MODELS_DIR, manifest)
        
        log_result('verify', mismatches)
        
        if mismatches:
            print(f'\n!!! {len(mismatches)} MISMATCHES DETECTED !!!')
            for m in mismatches:
                print(f'  [{m["type"]}] {m["file"]}')
            sys.exit(2)
        else:
            print('All model files verified OK')


if __name__ == '__main__':
    main()
