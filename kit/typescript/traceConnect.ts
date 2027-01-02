// Connect an app to Trace Engine. Copy this one file into your app.
// For desktop apps on Node 18 or later, including Electron's main process,
// on macOS, Windows and Linux.
//
//   import { connect } from "./traceConnect";
//   const { baseURL, key } = await connect("My App", (code) => showCode(code));
//
// The user sees a window from Trace Engine asking to approve "My App" with
// the same code. baseURL and key work with any OpenAI client. Store the key
// securely (Electron: safeStorage). If a request later answers 401, the user
// removed your app: clear the key and show your Connect button again.
//
// No dependencies. Apache-2.0.

import { execFile } from "node:child_process";
import { readFile } from "node:fs/promises";
import { connect as dial } from "node:net";
import { homedir } from "node:os";
import { join } from "node:path";

/** Where Trace Engine keeps gateway.json: the system's app-data folder. */
function stateDir(): string {
  if (process.platform === "darwin") return join(homedir(), "Library", "Application Support", "TraceEngine");
  if (process.platform === "win32") return join(process.env.APPDATA ?? homedir(), "TraceEngine");
  return join(process.env.XDG_CONFIG_HOME || join(homedir(), ".config"), "TraceEngine");
}

const STATE_DIR = stateDir();
const DEVICE_GRANT = "urn:ietf:params:oauth:grant-type:device_code";

/** Connecting failed. The message is fit to show the user. */
export class ConnectError extends Error {}

export interface Connection {
  baseURL: string;
  key: string;
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

/** True if something answers on this port. */
const answers = (p: number) =>
  new Promise<boolean>((resolve) => {
    const s = dial({ host: "127.0.0.1", port: p });
    const done = (ok: boolean) => {
      s.destroy();
      resolve(ok);
    };
    s.setTimeout(1000, () => done(false));
    s.once("connect", () => done(true));
    s.once("error", () => done(false));
  });

/** The port, if Trace Engine answers there. A crash can leave the file behind. */
async function port(): Promise<number | null> {
  try {
    const raw = await readFile(join(STATE_DIR, "gateway.json"), "utf8");
    const p = Number(JSON.parse(raw).port);
    return Number.isInteger(p) && p > 0 && p < 65536 && (await answers(p)) ? p : null;
  } catch {
    return null;
  }
}

const DOWNLOAD_PAGE = "https://www.yourtraceapp.com/engine/";
/** How long to wait while someone installs Trace Engine. */
const INSTALL_WAIT_MS = 15 * 60 * 1000;

const run = (cmd: string, args: string[]) =>
  new Promise<{ ok: boolean; out: string }>((resolve) =>
    execFile(cmd, args, { windowsHide: true }, (err, stdout) => resolve({ ok: !err, out: String(stdout ?? "") })),
  );

/** True if something on this computer opens traceengine:// links. */
async function schemeRegistered(): Promise<boolean> {
  if (process.platform === "darwin") return true; // "open" reports failure itself
  if (process.platform === "win32") return (await run("reg", ["query", "HKCU\\Software\\Classes\\traceengine"])).ok;
  const r = await run("xdg-mime", ["query", "default", "x-scheme-handler/traceengine"]);
  return r.ok && r.out.trim() !== "";
}

/** Opens a link with the system. False if nothing could open it. */
async function openLink(url: string): Promise<boolean> {
  if (process.platform === "darwin") return (await run("open", [url])).ok;
  if (process.platform === "win32") return (await run("rundll32", ["url.dll,FileProtocolHandler", url])).ok;
  return (await run("xdg-open", [url])).ok;
}

async function waitForPort(ms: number): Promise<number | null> {
  const deadline = Date.now() + ms;
  while (Date.now() < deadline) {
    const p = await port();
    if (p) return p;
    await sleep(1000);
  }
  return null;
}

async function findGateway(onStatus: (text: string) => void): Promise<number> {
  const found = await port();
  if (found) return found;
  // Installed but not running: open it through its link.
  if ((await schemeRegistered()) && (await openLink("traceengine://connect"))) {
    onStatus("Opening Trace Engine…");
    const p = await waitForPort(20_000);
    if (p) return p;
  }
  // Not installed: open the download page and wait while they install it.
  await openLink(DOWNLOAD_PAGE);
  onStatus("Install Trace Engine from the page that just opened. This will connect when it's ready.");
  const p = await waitForPort(INSTALL_WAIT_MS);
  if (p) return p;
  throw new ConnectError("Trace Engine isn't installed yet. Install it from yourtraceapp.com/engine, then try again.");
}

async function post(p: number, path: string, body: Record<string, string>): Promise<[number, any]> {
  try {
    const res = await fetch(`http://127.0.0.1:${p}${path}`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
      redirect: "error", // the request never leaves this computer
      signal: AbortSignal.timeout(30_000),
    });
    return [res.status, await res.json().catch(() => ({}))];
  } catch {
    throw new ConnectError("Could not reach Trace Engine. Check it is running.");
  }
}

/**
 * Runs the whole flow and resolves once the user approves. onCode is called
 * once with the code to show, for example "TULIP-42". onStatus, if given,
 * gets a line to show while Trace Engine opens, or while the person installs
 * it: the download page opens by itself and this keeps waiting, then
 * connects with no second click.
 */
export async function connect(
  appName: string,
  onCode?: (code: string) => void,
  onStatus?: (text: string) => void,
): Promise<Connection> {
  const p = await findGateway(onStatus ?? (() => {}));
  const [status, start] = await post(p, "/oauth/device_authorization", { client_name: appName });
  if (status !== 200) throw new ConnectError(start.error_description ?? "Trace Engine refused the request.");
  onCode?.(start.user_code);

  let interval = Math.max(1, Number(start.interval) || 1);
  const deadline = Date.now() + (Number(start.expires_in) || 300) * 1000;
  while (Date.now() < deadline) {
    // The gateway holds this open until the user decides (up to 10 s).
    const [s, tok] = await post(p, "/oauth/token", { grant_type: DEVICE_GRANT, device_code: start.device_code });
    if (s === 200) return { baseURL: tok.base_url, key: tok.access_token };
    switch (tok.error) {
      case "authorization_pending":
        continue;
      case "slow_down":
        interval += 1;
        await sleep(interval * 1000);
        continue;
      case "access_denied":
        throw new ConnectError("The request was denied in Trace Engine.");
      case "expired_token":
        throw new ConnectError("Nobody approved the request in time. Try again.");
      default:
        throw new ConnectError(tok.error_description ?? "Connecting failed.");
    }
  }
  throw new ConnectError("Nobody approved the request in time. Try again.");
}
