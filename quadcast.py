#!/usr/bin/env python3
"""Live view of a Fujitsu QUADERNO's screen in a browser window.

    quadcast.py            over USB
    quadcast.py --wifi     over Wi-Fi
    quadcast.py --demo     moving test picture, no tablet needed

The tablet has no video stream, so this does what can be done with its Web API:
request screenshots back to back, and only while a browser is watching, to spare
the tablet's battery. The server listens on this computer only.

Needs the `quaderno` package and a completed `quaderno pair` (not for --demo).
"""

import argparse
import io
import struct
import sys
import threading
import time
import webbrowser
import zlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlparse

LONG_POLL = 10.0    # seconds a browser waits for a changed frame before asking again
IDLE_AFTER = 15.0   # stop capturing this long after the last browser request
MAX_BACKOFF = 5.0   # longest pause between reconnection attempts

PAGE = b"""<!doctype html>
<meta charset="utf-8"><title>Quaderno</title>
<style>
  html, body { margin: 0; height: 100%; background: #2b2b2b; overflow: hidden;
               font: 13px system-ui, sans-serif; color: #ddd; }
  img { position: absolute; left: 50%; top: 50%; background: #fff; }
  #bar { position: fixed; left: 0; right: 0; bottom: 0; padding: 8px 12px; display: flex;
         gap: 8px; align-items: center; background: #000a; opacity: 0; transition: opacity .2s; }
  body:hover #bar, #bar:focus-within, body.error #bar { opacity: 1; }
  body:fullscreen:not(.error) #bar:not(:hover) { opacity: 0; }
  button { font: inherit; padding: 4px 10px; }
</style>
<img id="screen" alt="Quaderno screen" hidden>
<div id="bar">
  <button id="rotate">Rotate</button>
  <button id="full">Full screen</button>
  <button id="save">Save image</button>
  <span id="status" role="status">Connecting...</span>
</div>
<script>
const img = document.getElementById("screen"), statusEl = document.getElementById("status");
let seq = 0, turn = 0, shown = null, times = [];

function fit() {
  if (!img.naturalWidth) return;
  const side = turn % 180 !== 0;
  const w = side ? img.naturalHeight : img.naturalWidth;
  const h = side ? img.naturalWidth : img.naturalHeight;
  const scale = Math.min(innerWidth / w, innerHeight / h);
  img.style.width = img.naturalWidth * scale + "px";
  img.style.height = img.naturalHeight * scale + "px";
  img.style.transform = `translate(-50%, -50%) rotate(${turn}deg)`;
}
function say(text, error) {
  statusEl.textContent = text;
  document.body.classList.toggle("error", !!error);
}
async function loop() {
  for (;;) {
    try {
      const r = await fetch("/frame?after=" + seq, { cache: "no-store" });
      if (r.status === 200) {
        seq = +r.headers.get("X-Seq");
        const url = URL.createObjectURL(await r.blob());
        img.src = url;
        await img.decode();
        img.hidden = false;
        if (shown) URL.revokeObjectURL(shown);
        shown = url;
        fit();
        const now = performance.now();
        times = times.filter(t => now - t < 5000).concat(now);
        say(`Live, ${(times.length / 5).toFixed(1)} changes/s`);
      } else if (r.status === 204) {
        say("Live, nothing changing");
      } else {
        say(await r.text(), true);
        await new Promise(ok => setTimeout(ok, 1000));
      }
    } catch (err) {
      say("quadcast has stopped or the image is unreadable: " + err.message, true);
      await new Promise(ok => setTimeout(ok, 1000));
    }
  }
}
document.getElementById("rotate").onclick = () => { turn = (turn + 90) % 360; fit(); };
document.getElementById("full").onclick = () =>
  document.fullscreenElement ? document.exitFullscreen() : document.body.requestFullscreen();
document.getElementById("save").onclick = () => {
  if (!shown) return;
  const a = document.createElement("a");
  a.href = shown;
  a.download = "quaderno-" + new Date().toISOString().replace(/[:.]/g, "-");
  a.click();
};
addEventListener("resize", fit);
loop();
</script>
"""


class Caster:
    """Captures frames on one thread while somebody is watching.

    `open_source()` connects and returns a function that returns one image as bytes;
    it is called again after any failure.
    """

    def __init__(self, open_source, min_interval=0.0):
        self._open_source = open_source
        self._min_interval = min_interval
        self._cond = threading.Condition()
        self._frame = b""
        self._seq = 0
        self._error = None
        self._last_request = float("-inf")
        threading.Thread(target=self._run, daemon=True).start()

    def wait_frame(self, after, timeout=LONG_POLL):
        """(seq, frame, error). The frame is None if none newer than `after` came in time."""
        with self._cond:
            self._last_request = time.monotonic()
            self._cond.notify_all()
            # A browser left open across a restart can hold a higher number than ours.
            self._cond.wait_for(lambda: self._error or (self._seq and self._seq != after), timeout)
            self._last_request = time.monotonic()
            if self._error:
                return self._seq, None, self._error
            fresh = self._seq and self._seq != after
            return self._seq, (self._frame if fresh else None), None

    def _watched(self):
        return time.monotonic() - self._last_request < IDLE_AFTER

    def _run(self):
        grab, backoff = None, 0.5
        while True:
            with self._cond:
                self._cond.wait_for(self._watched)
            started = time.monotonic()
            try:
                if grab is None:
                    grab = self._open_source()
                frame = grab()
                if not frame:
                    raise RuntimeError("the tablet sent an empty screenshot")
            except Exception as err:  # whatever went wrong, show it and reconnect
                grab = None
                with self._cond:
                    self._error = f"{type(err).__name__}: {err}"
                    self._cond.notify_all()
                time.sleep(backoff)
                backoff = min(backoff * 2, MAX_BACKOFF)
                continue
            backoff = 0.5
            with self._cond:
                self._error = None
                if frame != self._frame:
                    self._frame = frame
                    self._seq += 1
                    self._cond.notify_all()
            time.sleep(max(0.0, self._min_interval - (time.monotonic() - started)))


def tablet_source(transport, fmt):
    """Source reading the real tablet, over one kept-alive connection."""
    import quaderno
    endpoint = ("/system/controls/screen_shot2?format=jpeg" if fmt == "jpeg"
                else "/system/controls/screen_shot")
    device = None

    def open_source():
        nonlocal device
        if device is not None:
            device.close()
            device = None
        device = quaderno.connect(transport=transport)

        def grab():
            buf = io.BytesIO()
            device.request_stream("GET", endpoint, buf, headers={"Accept": "*/*"})
            return buf.getvalue()
        return grab
    return open_source


def demo_source():
    """Test picture: a black bar moving down a white page."""
    width, height = 351, 468
    start = time.monotonic()

    def chunk(kind, data):
        return (struct.pack(">I", len(data)) + kind + data
                + struct.pack(">I", zlib.crc32(kind + data)))

    def grab():
        time.sleep(0.2)
        top = int((time.monotonic() - start) * 60) % height
        rows = b"".join(b"\0" + (b"\0" if top <= y < top + 20 else b"\xff") * width
                        for y in range(height))
        return (b"\x89PNG\r\n\x1a\n"
                + chunk(b"IHDR", struct.pack(">IIBBBBB", width, height, 8, 0, 0, 0, 0))
                + chunk(b"IDAT", zlib.compress(rows)) + chunk(b"IEND", b""))
    return grab


def make_handler(caster):
    class Handler(BaseHTTPRequestHandler):
        def do_GET(self):
            # Refuse other names for this address, so a web page can't reach the
            # screen by pointing its own domain at 127.0.0.1 (DNS rebinding).
            port = self.server.server_address[1]
            if self.headers.get("Host") not in (f"127.0.0.1:{port}", f"localhost:{port}"):
                return self._answer(403, b"forbidden")
            url = urlparse(self.path)
            if url.path == "/":
                return self._answer(200, PAGE, "text/html; charset=utf-8")
            if url.path != "/frame":
                return self._answer(404, b"not found")
            try:
                after = int(parse_qs(url.query).get("after", ["0"])[0])
            except ValueError:
                return self._answer(400, b"bad frame number")
            seq, frame, error = caster.wait_frame(after)
            if error:
                return self._answer(503, error.encode())
            if frame is None:
                return self._answer(204, b"")
            kind = "image/png" if frame.startswith(b"\x89PNG") else "image/jpeg"
            self._answer(200, frame, kind, {"X-Seq": str(seq)})

        def _answer(self, status, body, kind="text/plain; charset=utf-8", extra=None):
            try:
                self.send_response(status)
                if status != 204:
                    self.send_header("Content-Type", kind)
                    self.send_header("Content-Length", str(len(body)))
                self.send_header("Cache-Control", "no-store")
                self.send_header("X-Content-Type-Options", "nosniff")
                for name, value in (extra or {}).items():
                    self.send_header(name, value)
                self.end_headers()
                self.wfile.write(body)
            except (BrokenPipeError, ConnectionResetError):
                pass  # the browser tab was closed

        def log_message(self, *args):
            pass
    return Handler


def main():
    ap = argparse.ArgumentParser(description="Live view of a QUADERNO's screen in a browser.")
    ap.add_argument("--wifi", action="store_true", help="connect over Wi-Fi instead of USB")
    ap.add_argument("--format", choices=("png", "jpeg"), default="jpeg",
                    help="screenshot format: jpeg takes 0.3 s over USB, png 0.8 s (default: jpeg)")
    ap.add_argument("--max-fps", type=float, default=5.0,
                    help="most screenshots per second to request (default: 5)")
    ap.add_argument("--port", type=int, default=8765, help="local port (default: 8765)")
    ap.add_argument("--no-browser", action="store_true", help="don't open a browser window")
    ap.add_argument("--demo", action="store_true", help="show a test picture, without a tablet")
    args = ap.parse_args()
    if args.max_fps <= 0:
        ap.error("--max-fps must be above 0")

    if args.demo:
        source = demo_source
    else:
        try:
            source = tablet_source("wifi" if args.wifi else "usb", args.format)
        except ImportError:
            sys.exit("quadcast: the `quaderno` package isn't installed in this Python")
    server = ThreadingHTTPServer(("127.0.0.1", args.port),
                                 make_handler(Caster(source, 1 / args.max_fps)))
    url = f"http://127.0.0.1:{server.server_address[1]}/"
    print(f"Quaderno screen at {url} (Ctrl+C stops)", flush=True)
    if not args.no_browser:
        webbrowser.open(url)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass


if __name__ == "__main__":
    main()
