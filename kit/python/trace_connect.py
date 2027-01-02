"""Connect an app to Trace Engine. Copy this one file into your app.

    from trace_connect import connect
    base_url, key = connect("My App", on_code=lambda code: print("Code:", code))

The user sees a window from Trace Engine asking to approve "My App", with the
same code your app shows. On Approve you get an OpenAI-compatible base URL
and a key; hand both to any OpenAI client. Store the key (the Keychain is
best). If a request later answers 401, the user removed your app: clear the
key and show your Connect button again.

No dependencies. Apache-2.0.
"""

import json
import os
import socket
import subprocess
import sys
import time
import urllib.error
import urllib.request

def _state_dir():
    """Where Trace Engine keeps gateway.json: the system's app-data folder."""
    if sys.platform == "darwin":
        return os.path.expanduser("~/Library/Application Support/TraceEngine")
    if sys.platform.startswith("win"):
        return os.path.join(os.environ.get("APPDATA", os.path.expanduser("~")), "TraceEngine")
    return os.path.join(os.environ.get("XDG_CONFIG_HOME") or os.path.expanduser("~/.config"), "TraceEngine")


STATE_DIR = _state_dir()
URL_SCHEME = "traceengine://connect"
DOWNLOAD_PAGE = "https://www.yourtraceapp.com/engine/"
INSTALL_WAIT = 15 * 60  # how long to wait for someone to install Trace Engine
DEVICE_GRANT = "urn:ietf:params:oauth:grant-type:device_code"


class ConnectError(Exception):
    """Connecting failed. The message is fit to show the user."""


def _port():
    """The port, if Trace Engine answers there. A crash can leave the file behind."""
    try:
        with open(os.path.join(STATE_DIR, "gateway.json")) as f:
            port = int(json.load(f)["port"])
        with socket.create_connection(("127.0.0.1", port), timeout=1):
            return port
    except (OSError, OverflowError, ValueError, KeyError, TypeError):
        return None


def _scheme_registered():
    """True if something on this computer opens traceengine:// links."""
    if sys.platform == "darwin":
        return True  # "open" reports failure itself below
    if sys.platform.startswith("win"):
        try:
            import winreg
            winreg.CloseKey(winreg.OpenKey(winreg.HKEY_CURRENT_USER, r"Software\Classes\traceengine"))
            return True
        except OSError:
            return False
    try:
        out = subprocess.run(["xdg-mime", "query", "default", "x-scheme-handler/traceengine"],
                             capture_output=True, text=True)
        return bool(out.stdout.strip())
    except OSError:
        return False


def _open(url):
    """Open a link with the system. Returns False if nothing could open it."""
    try:
        if sys.platform == "darwin":
            return subprocess.run(["open", url], capture_output=True).returncode == 0
        if sys.platform.startswith("win"):
            os.startfile(url)  # noqa: S606
            return True
        return subprocess.run(["xdg-open", url], capture_output=True).returncode == 0
    except OSError:
        return False


def _wait_for_port(seconds):
    deadline = time.time() + seconds
    while time.time() < deadline:
        port = _port()
        if port:
            return port
        time.sleep(1)
    return None


def _find_gateway(on_status):
    port = _port()
    if port:
        return port
    # Installed but not running: open it through its link.
    if _scheme_registered() and _open(URL_SCHEME):
        on_status("Opening Trace Engine…")
        port = _wait_for_port(20)
        if port:
            return port
    # Not installed: open the download page and wait while they install it.
    _open(DOWNLOAD_PAGE)
    on_status("Install Trace Engine from the page that just opened. This will connect when it's ready.")
    port = _wait_for_port(INSTALL_WAIT)
    if port:
        return port
    raise ConnectError("Trace Engine isn't installed yet. Install it from yourtraceapp.com/engine, then try again.")


def _post(port, path, body, timeout=30):
    req = urllib.request.Request(
        "http://127.0.0.1:%d%s" % (port, path),
        data=json.dumps(body).encode(),
        headers={"Content-Type": "application/json"},
    )
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return resp.status, json.load(resp)
    except urllib.error.HTTPError as e:
        try:
            return e.code, json.load(e)
        except ValueError:
            return e.code, {}
    except (urllib.error.URLError, OSError):
        raise ConnectError("Could not reach Trace Engine. Check it is running.")


def connect(app_name, on_code=None, on_status=None):
    """Run the whole flow. Returns (base_url, key) once the user approves.

    on_code(code) is called once with the code to show the user, for
    example "TULIP-42". on_status(text), if given, gets a line to show while
    Trace Engine opens, or while the person installs it (the download page
    opens by itself and this keeps waiting). Raises ConnectError if the user
    denies, the request expires, or Trace Engine never becomes available.
    """
    port = _find_gateway(on_status or (lambda _text: None))
    status, start = _post(port, "/oauth/device_authorization", {"client_name": app_name})
    if status != 200:
        raise ConnectError(start.get("error_description") or "Trace Engine refused the request.")
    if on_code:
        on_code(start["user_code"])

    interval = max(1, int(start.get("interval", 1)))
    deadline = time.time() + int(start.get("expires_in", 300))
    while time.time() < deadline:
        # The gateway holds this open until the user decides (up to 10 s).
        status, tok = _post(port, "/oauth/token",
                            {"grant_type": DEVICE_GRANT, "device_code": start["device_code"]})
        if status == 200:
            return tok["base_url"], tok["access_token"]
        error = tok.get("error")
        if error == "authorization_pending":
            continue
        if error == "slow_down":
            interval += 1
            time.sleep(interval)
            continue
        if error == "access_denied":
            raise ConnectError("The request was denied in Trace Engine.")
        if error == "expired_token":
            break
        raise ConnectError(tok.get("error_description") or "Connecting failed.")
    raise ConnectError("Nobody approved the request in time. Try again.")
