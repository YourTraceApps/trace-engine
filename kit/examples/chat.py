"""The smallest app that uses Trace Engine: connect, then ask one question.

    python3 examples/chat.py "What is the capital of Portugal?"

It shows the button working in a small app of its own, and is
reference code for anyone adding the button to their own app. It keeps the
key only in memory, so it asks to connect every time it runs.
"""

import json
import os
import sys
import urllib.request

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "python"))
from trace_connect import ConnectError, connect  # noqa: E402


def main():
    question = " ".join(sys.argv[1:]) or "Say hello in one short sentence."
    try:
        base_url, key = connect(
            "Example chat",
            on_code=lambda code: print("Approve this app in Trace Engine. Code: %s" % code, flush=True),
        )
    except ConnectError as e:
        print(e)
        return 1
    print("Connected.\n")

    with urllib.request.urlopen(urllib.request.Request(
            base_url + "/models", headers={"Authorization": "Bearer " + key}), timeout=10) as r:
        model = json.load(r)["data"][0]["id"]

    req = urllib.request.Request(
        base_url + "/chat/completions",
        data=json.dumps({"model": model, "stream": True,
                         "messages": [{"role": "user", "content": question}]}).encode(),
        headers={"Content-Type": "application/json", "Authorization": "Bearer " + key},
    )
    print("%s says: " % model, end="", flush=True)
    with urllib.request.urlopen(req, timeout=300) as r:
        for raw in r:
            line = raw.decode().strip()
            if not line.startswith("data:") or line == "data: [DONE]":
                continue
            chunk = json.loads(line[5:])
            for choice in chunk.get("choices", []):
                print(choice.get("delta", {}).get("content") or "", end="", flush=True)
    print()
    return 0


if __name__ == "__main__":
    sys.exit(main())
