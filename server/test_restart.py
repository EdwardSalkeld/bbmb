"""Run from server/ with PYTHONPATH=../python-client python3 test_restart.py."""

import socket
import subprocess
import tempfile
import time
import unittest
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from bbmb_client.client import Client, QueueEmptyError


def free_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


class RestartTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.binary = self.root / "bbmb"
        subprocess.run(["go", "build", "-o", self.binary, "."], check=True)

    def start(self):
        port = free_port()
        metrics = free_port()
        while metrics == port:
            metrics = free_port()
        self.address = f"127.0.0.1:{port}"
        self.process = subprocess.Popen(
            [self.binary, f"--port={port}", f"--metrics-port={metrics}"], cwd=self.root
        )
        self.addCleanup(self.process.wait, timeout=5)
        self.addCleanup(self.process.kill)
        client = Client(self.address)
        for _ in range(200):
            self.assertIsNone(self.process.poll())
            try:
                client.connect()
                self.addCleanup(client.close)
                return client
            except ConnectionRefusedError:
                client.close()
                time.sleep(0.01)
        self.fail("broker did not start")

    def restart(self):
        self.process.kill()
        self.process.wait(timeout=5)
        return self.start()

    def test_restart(self):
        client = self.start()
        # No workers while quota is exhausted.
        first = client.add_message("jobs", "waiting for quota")
        second = client.add_message("jobs", "next")

        def enqueue(i):
            with Client(self.address) as producer:
                return producer.add_message("other", str(i))

        with ThreadPoolExecutor(max_workers=8) as pool:
            ids = set(pool.map(enqueue, range(32)))

        client = self.restart()
        job = client.pickup_message("jobs", 2)
        self.assertEqual((job.guid, job.content), (first, "waiting for quota"))
        client = self.restart()
        self.assertEqual(client.pickup_message("jobs", 0).guid, second)
        client.delete_message("jobs", second)
        client = self.restart()
        with self.assertRaises(QueueEmptyError):
            client.pickup_message("jobs")
        self.assertEqual(client.pickup_message("jobs", 0, 5), job)
        client.delete_message("jobs", first)
        client = self.restart()
        with self.assertRaises(QueueEmptyError):
            client.pickup_message("jobs")
        self.assertEqual({client.pickup_message("other").guid for _ in range(32)}, ids)


if __name__ == "__main__":
    unittest.main()
