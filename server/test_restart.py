"""Run from server/ with PYTHONPATH=../python-client python3 test_restart.py."""

import os
import socket
import struct
import subprocess
import tempfile
import time
import unittest
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from bbmb_client.client import (
    MAX_FILE_SIZE,
    Client,
    NotFoundError,
    QueueEmptyError,
)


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

    def start(self, binary=None):
        port = free_port()
        metrics = free_port()
        while metrics == port:
            metrics = free_port()
        self.address = f"127.0.0.1:{port}"
        self.process = subprocess.Popen(
            [binary or self.binary, f"--port={port}", f"--metrics-port={metrics}"],
            cwd=self.root,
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

    def test_available_queues_survive_restart(self):
        client = self.start()
        client.ensure_queue("jobs.empty")
        self.assertEqual(client.list_available_queues(), [])
        client.add_message("other", "unrelated")
        client.add_message("jobs.é", "first")
        client.add_message("jobs.é", "second")
        client.add_message("jobs.a", "third")
        self.assertEqual(client.list_available_queues(), ["jobs.a", "jobs.é", "other"])
        first = client.pickup_with_receipt("jobs.é", 60)
        self.assertEqual(first.content, "first")
        self.assertEqual(client.list_available_queues("jobs."), ["jobs.a", "jobs.é"])
        second = client.pickup_with_receipt("jobs.é", 60)
        client = self.restart()
        self.assertEqual(client.list_available_queues("jobs."), ["jobs.a"])
        client.acknowledge("jobs.é", first.guid, first.receipt)
        client.acknowledge("jobs.é", second.guid, second.receipt)
        self.assertEqual(client.list_available_queues("jobs.é"), [])
        client.pickup_with_receipt("jobs.a", 0)
        client = self.restart()
        self.assertEqual(client.list_available_queues("jobs."), ["jobs.a"])

    def test_files_survive_restart(self):
        client = self.start()
        data = os.urandom(MAX_FILE_SIZE)
        file_id = client.put_file(data)
        empty_id = client.put_file(b"")
        client = self.restart()
        self.assertEqual(client.get_file(file_id), data)
        self.assertEqual(client.get_file(empty_id), b"")
        client.delete_file(file_id)
        with self.assertRaises(NotFoundError):
            client.get_file(file_id)
        # The connection stays usable for ordinary messages.
        client.add_message("jobs", empty_id)
        self.assertEqual(client.pickup_with_receipt("jobs").content, empty_id)

    def test_receipts_survive_restart(self):
        client = self.start()
        guid = client.add_message("jobs", "work")
        first = client.pickup_with_receipt("jobs", 0)
        client = self.restart()
        second = client.pickup_with_receipt("jobs", 60, 1)
        self.assertEqual(first.guid, guid)
        self.assertEqual(second.guid, guid)
        self.assertNotEqual(first.receipt, second.receipt)

        client = self.restart()
        with self.assertRaises(NotFoundError):
            client.acknowledge("jobs", guid, first.receipt)
        with self.assertRaises(QueueEmptyError):
            client.pickup_with_receipt("jobs")
        client.acknowledge("jobs", guid, second.receipt)
        client = self.restart()
        with self.assertRaises(NotFoundError):
            client.acknowledge("jobs", guid, second.receipt)

    def test_retired_commands_close_connection_without_mutation(self):
        client = self.start()
        guid = client.add_message("jobs", "work")
        queue = client._write_string("jobs")
        for command, payload in [
            (0x03, queue + struct.pack(">I", 60)),
            (0x04, queue + client._write_string(guid)),
        ]:
            with Client(self.address) as old:
                old._write_frame(command, payload)
                old.sock.settimeout(2)
                self.assertEqual(old.sock.recv(1), b"")
        job = client.pickup_with_receipt("jobs")
        self.assertEqual(job.guid, guid)
        client.acknowledge("jobs", guid, job.receipt)

    @unittest.skipUnless(os.getenv("BBMB_V15_BIN"), "set BBMB_V15_BIN to test upgrades")
    def test_upgrade_from_v15(self):
        client = self.start(Path(os.environ["BBMB_V15_BIN"]).resolve())
        ids = [client.add_message("jobs", str(i)) for i in range(4)]
        active = client.pickup_with_receipt("jobs", 60)
        client._write_frame(0x03, client._write_string("jobs") + struct.pack(">I", 3))
        command, response = client._read_frame()
        self.assertEqual((command, response[0]), (0x03, 0))
        self.assertEqual(client._read_string(response, 1)[0], ids[1])

        client = self.restart()
        # Both old leases still hide their messages. Unleased work keeps FIFO order.
        for guid in ids[2:]:
            job = client.pickup_with_receipt("jobs")
            self.assertEqual(job.guid, guid)
            client.acknowledge("jobs", guid, job.receipt)
        client.acknowledge("jobs", ids[0], active.receipt)
        with self.assertRaises(NotFoundError):
            client.acknowledge("jobs", ids[1], active.receipt)
        retry = client.pickup_with_receipt("jobs", 30, 6)
        self.assertEqual((retry.guid, retry.content), (ids[1], "1"))
        self.assertTrue(retry.receipt)
        client.acknowledge("jobs", retry.guid, retry.receipt)
        with self.assertRaises(QueueEmptyError):
            client.pickup_with_receipt("jobs")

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
        job = client.pickup_with_receipt("jobs", 2)
        self.assertEqual((job.guid, job.content), (first, "waiting for quota"))
        client = self.restart()
        next_job = client.pickup_with_receipt("jobs")
        self.assertEqual(next_job.guid, second)
        client.acknowledge("jobs", second, next_job.receipt)
        client = self.restart()
        with self.assertRaises(QueueEmptyError):
            client.pickup_with_receipt("jobs")
        retry = client.pickup_with_receipt("jobs", 30, 5)
        self.assertEqual(retry.guid, first)
        self.assertNotEqual(retry.receipt, job.receipt)
        client.acknowledge("jobs", first, retry.receipt)
        client = self.restart()
        with self.assertRaises(QueueEmptyError):
            client.pickup_with_receipt("jobs")
        self.assertEqual(
            {client.pickup_with_receipt("other").guid for _ in range(32)}, ids
        )


if __name__ == "__main__":
    unittest.main()
