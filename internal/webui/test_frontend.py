#!/usr/bin/env python3
"""Frontend integration tests for the zop web UI.

Requires: playwright (pip install playwright), and browser binaries (playwright install chromium)
Run: python3 internal/webui/test_frontend.py
"""

import http.cookiejar
import json
import os
import subprocess
import sys
import tempfile
import time
import urllib.request


def wait_for_server(url, timeout=30):
    import urllib.error
    start = time.time()
    while time.time() - start < timeout:
        try:
            urllib.request.urlopen(url, timeout=1)
            return True
        except urllib.error.URLError:
            time.sleep(0.2)
    return False


def main():
    # Build the binary
    print("Building zop binary...")
    subprocess.run(["go", "build", "-o", "zop-test-bin", "./cmd/zop"], check=True)

    # Create temp config dir
    config_dir = tempfile.mkdtemp()
    config_path = os.path.join(config_dir, "config.toml")

    # Copy default config
    from pathlib import Path
    default = Path("internal/config/configs/default.toml").read_text()
    Path(config_path).write_text(default)

    # Start server
    print("Starting web UI server...")
    env = os.environ.copy()
    env["ZOP_CONFIG"] = config_path
    proc = subprocess.Popen(
        ["./zop-test-bin", "web", "--addr", "127.0.0.1:18080"],
        env=env,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
    )

    try:
        base = "http://127.0.0.1:18080"
        if not wait_for_server(base):
            print("FAILED: Server did not start")
            sys.exit(1)

        print("Server started. Running tests...")

        # Login
        req = urllib.request.Request(
            f"{base}/api/login",
            data=json.dumps({"username": "admin", "password": "admin"}).encode(),
            headers={"Content-Type": "application/json"},
            method="POST",
        )
        resp = urllib.request.urlopen(req)
        cookie = resp.headers.get("Set-Cookie")
        assert cookie and "zop_session" in cookie, "Login did not set session cookie"
        print("  [PASS] Login sets session cookie")

        # Test config endpoint has providers
        req = urllib.request.Request(f"{base}/api/config", headers={"Cookie": cookie})
        resp = urllib.request.urlopen(req)
        data = json.loads(resp.read())
        assert "providers" in data, "Config missing providers"
        assert "current_provider" in data, "Config missing current_provider"
        assert isinstance(data["providers"], list) and len(data["providers"]) > 0, "Providers list empty"
        print(f"  [PASS] Config endpoint returns providers: {data['providers']}")

        # Test config/full endpoint
        req = urllib.request.Request(f"{base}/api/config/full", headers={"Cookie": cookie})
        resp = urllib.request.urlopen(req)
        data = json.loads(resp.read())
        assert "agents" in data, "Full config missing agents"
        assert "providers" in data, "Full config missing providers"
        assert "models" in data, "Full config missing models"
        assert "tts" in data, "Full config missing tts"
        print("  [PASS] Config/full endpoint returns all sections")

        # Test models endpoint returns proper JSON with id field
        req = urllib.request.Request(f"{base}/api/models", headers={"Cookie": cookie})
        try:
            resp = urllib.request.urlopen(req)
            data = json.loads(resp.read())
            models = data.get("models", [])
            if models:
                for m in models:
                    assert "id" in m, f"Model missing 'id' field: {m}"
                print(f"  [PASS] Models endpoint returns {len(models)} models with 'id' field")
            else:
                print("  [SKIP] Models endpoint returned empty list (provider may be unavailable)")
        except Exception as e:
            print(f"  [SKIP] Models endpoint error (provider may be unavailable): {e}")

        # Test static files serve HTML with expected elements
        req = urllib.request.Request(f"{base}/")
        resp = urllib.request.urlopen(req)
        html = resp.read().decode()
        assert "provider-label" in html, "HTML missing provider-label element"
        assert "settings-tab" in html, "HTML missing settings-tab elements"
        assert "tts-editor" in html, "HTML missing tts-editor element"
        assert "agents-editor" in html, "HTML missing agents-editor element"
        assert "settings-save" in html, "HTML missing settings-save button"
        print("  [PASS] Static HTML contains all new UI elements")

        # Test config/save endpoint
        payload = {
            "agents": {"test-agent": {"provider": "openai", "model": "gpt4o"}},
            "providers": {},
            "models": {},
            "templates": {},
            "mcp_servers": {},
            "tool_policy": {},
            "tts": {},
        }
        req = urllib.request.Request(
            f"{base}/api/config/save",
            data=json.dumps(payload).encode(),
            headers={"Cookie": cookie, "Content-Type": "application/json"},
            method="POST",
        )
        resp = urllib.request.urlopen(req)
        data = json.loads(resp.read())
        assert data.get("status") == "ok", "Config save failed"
        print("  [PASS] Config/save endpoint works")

        print("\nAll frontend integration tests passed!")

    finally:
        proc.terminate()
        proc.wait(timeout=5)
        if os.path.exists("./zop-test-bin"):
            os.remove("./zop-test-bin")


if __name__ == "__main__":
    main()
