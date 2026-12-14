"""Offline tests: python3 -m unittest -v test_quadcast"""

import threading
import time
import unittest
import urllib.error
import urllib.request
from http.server import ThreadingHTTPServer
from unittest import mock

import quadcast


class FakeTablet:
    def __init__(self):
        self.image, self.fail, self.grabs, self.opens = b"\x89PNG-one", False, 0, 0

    def open(self):
        self.opens += 1
        return self.grab

    def grab(self):
        self.grabs += 1
        if self.fail:
            raise OSError("unplugged")
        return self.image


class CasterTest(unittest.TestCase):
    def setUp(self):
        self.tablet = FakeTablet()
        self.caster = quadcast.Caster(self.tablet.open, 0.01)

    def test_no_capture_until_watched(self):
        time.sleep(0.1)
        self.assertEqual(self.tablet.grabs, 0)

    def test_unchanged_screen_is_not_resent(self):
        seq, frame, _ = self.caster.wait_frame(0, 2)
        self.assertEqual(frame, b"\x89PNG-one")
        self.assertIsNone(self.caster.wait_frame(seq, 0.1)[1])
        self.tablet.image = b"\x89PNG-two"
        self.assertEqual(self.caster.wait_frame(seq, 2)[1], b"\x89PNG-two")

    def test_stale_browser_from_earlier_run_gets_a_frame(self):
        self.assertIsNotNone(self.caster.wait_frame(999, 2)[1])

    def test_error_is_reported_then_recovers(self):
        seq, _, _ = self.caster.wait_frame(0, 2)
        self.tablet.fail = True
        self.assertIn("unplugged", self.caster.wait_frame(seq, 2)[2])
        self.tablet.fail, self.tablet.image = False, b"\x89PNG-back"
        deadline = time.monotonic() + 5
        while time.monotonic() < deadline:
            _, frame, error = self.caster.wait_frame(seq, 1)
            if frame:
                break
            time.sleep(0.05)
        self.assertEqual((frame, error), (b"\x89PNG-back", None))
        self.assertGreaterEqual(self.tablet.opens, 2)

    def test_capture_stops_when_nobody_watches(self):
        with mock.patch.object(quadcast, "IDLE_AFTER", 0.2):
            self.caster.wait_frame(0, 2)
            time.sleep(0.5)
            count = self.tablet.grabs
            time.sleep(0.2)
            self.assertEqual(self.tablet.grabs, count)


class ServerTest(unittest.TestCase):
    def setUp(self):
        caster = quadcast.Caster(FakeTablet().open, 0.01)
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), quadcast.make_handler(caster))
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.addCleanup(self.server.server_close)
        self.addCleanup(self.server.shutdown)
        self.url = f"http://127.0.0.1:{self.server.server_address[1]}"

    def test_frame(self):
        with urllib.request.urlopen(self.url + "/frame?after=0", timeout=5) as r:
            self.assertEqual(r.headers["Content-Type"], "image/png")
            self.assertEqual(r.headers["X-Seq"], "1")
            self.assertEqual(r.read(), b"\x89PNG-one")

    def test_foreign_host_is_refused(self):
        req = urllib.request.Request(self.url + "/frame", headers={"Host": "evil.example"})
        with self.assertRaises(urllib.error.HTTPError) as caught:
            urllib.request.urlopen(req, timeout=5)
        self.assertEqual(caught.exception.code, 403)
        caught.exception.close()


if __name__ == "__main__":
    unittest.main()
