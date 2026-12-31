import hashlib
import io
import socket
import struct
import unittest
from unittest.mock import Mock, patch

from bbmb_client.client import (
    MAX_FILE_SIZE,
    MAX_MESSAGE_SIZE,
    BBMBError,
    Client,
    InvalidChecksumError,
    MessageTooLargeError,
    NotFoundError,
)


class ClientTests(unittest.TestCase):
    def test_operations_reject_malformed_response(self):
        client = Client()
        operations = [
            (1, client.ensure_queue, ("q",)),
            (2, client.add_message, ("q", "content")),
            (5, client.pickup_with_receipt, ("q",)),
            (6, client.acknowledge, ("q", "guid", "receipt")),
            (7, client.list_available_queues, ()),
            (8, client.put_file, (b"data",)),
            (9, client.get_file, ("id",)),
            (10, client.delete_file, ("id",)),
        ]
        for command, operation, args in operations:
            cases = [
                ("Unexpected response command", struct.pack(">IBB", 2, 0xFF, 0)),
                ("Missing response status", struct.pack(">IB", 1, command)),
                ("Invalid response frame length", struct.pack(">I", 0)),
            ]
            for reason, response in cases:
                with self.subTest(operation=operation.__name__, reason=reason):
                    sock = Mock(spec=socket.socket)
                    sock.recv.side_effect = io.BytesIO(response).read
                    client.sock = sock
                    with self.assertRaisesRegex(BBMBError, reason):
                        operation(*args)
                    if reason == "Invalid response frame length":
                        sock.recv.assert_called_once_with(4)

    def test_list_available_queues(self):
        client = Client()
        with patch.object(client, "_write_frame") as send, patch.object(
            client, "_read_frame"
        ) as receive:
            receive.return_value = (7, b"\0" + client._write_string("work.é"))
            self.assertEqual(client.list_available_queues("work."), ["work.é"])
            send.assert_called_once_with(7, client._write_string("work."))
            for response in [(7, b"\0\1"), (7, b"\5")]:
                receive.return_value = response
                with self.assertRaises(BBMBError):
                    client.list_available_queues()
            receive.return_value = (7, b"\4")
            with self.assertRaises(MessageTooLargeError):
                client.list_available_queues()

    def test_files(self):
        client = Client()
        data = b"binary\0\xff"
        checksum = client._write_string(hashlib.sha256(data).hexdigest())
        with patch.object(client, "_write_frame") as send, patch.object(
            client, "_read_frame"
        ) as receive:
            receive.return_value = (8, b"\0" + client._write_string("id"))
            self.assertEqual(client.put_file(data), "id")
            send.assert_called_with(8, checksum + data)
            receive.return_value = (9, b"\0" + checksum + data)
            self.assertEqual(client.get_file("id"), data)
            send.assert_called_with(9, client._write_string("id"))
            receive.return_value = (9, b"\0" + checksum + b"corrupt")
            with self.assertRaises(InvalidChecksumError):
                client.get_file("id")
            receive.return_value = (10, b"\2")
            with self.assertRaises(NotFoundError):
                client.delete_file("id")
            send.reset_mock()
            with self.assertRaises(MessageTooLargeError):
                client.put_file(bytes(MAX_FILE_SIZE + 1))
            send.assert_not_called()

    def test_broker_addresses(self):
        for address, host, port in [
            ("localhost", "localhost", 9876),
            ("broker.local:9000", "broker.local", 9000),
            ("127.0.0.1:9001", "127.0.0.1", 9001),
            ("[::1]", "::1", 9876),
            ("[2001:db8::1]:9002", "2001:db8::1", 9002),
        ]:
            with self.subTest(address=address):
                client = Client(address)
                self.assertEqual((client.host, client.port), (host, port))

    def test_invalid_broker_addresses(self):
        for address in ("::1", "[::1", "host:", "host:65536", "host/path", "user@host"):
            with self.subTest(address=address), self.assertRaises(ValueError):
                Client(address)

    @unittest.skipUnless(socket.has_ipv6, "IPv6 unavailable")
    def test_connect_ipv6(self):
        try:
            listener = socket.create_server(("::1", 0), family=socket.AF_INET6)
        except OSError as error:
            self.skipTest(f"IPv6 loopback unavailable: {error}")
        with listener, Client(f"[::1]:{listener.getsockname()[1]}") as client:
            listener.settimeout(2)
            peer, _ = listener.accept()
            with peer:
                peer.sendall(b"hello")
                self.assertEqual(client._recv_exactly(5), b"hello")

    def test_string_round_trip(self):
        client = Client()
        encoded = client._write_string("hello")
        value, offset = client._read_string(encoded, 0)
        self.assertEqual("hello", value)
        self.assertEqual(len(encoded), offset)

    def test_operations_require_connection(self):
        client = Client()
        with self.assertRaises(BBMBError):
            client._write_frame(1, b"payload")
        with self.assertRaises(BBMBError):
            client._recv_exactly(1)

    def test_add_message_enforces_size_limit(self):
        client = Client()
        with self.assertRaises(MessageTooLargeError):
            client.add_message("queue", "x" * (MAX_MESSAGE_SIZE + 1))

    def test_add_message_utf8_byte_limit(self):
        client = Client()
        content = "é" * (MAX_MESSAGE_SIZE // 2)
        response = (0x02, b"\x00" + client._write_string("id"))
        with patch.object(client, "_write_frame") as write, patch.object(
            client, "_read_frame", return_value=response
        ):
            self.assertEqual(client.add_message("q", content), "id")
            with self.assertRaises(MessageTooLargeError):
                client.add_message("q", content + "x")

        checksum = hashlib.sha256(content.encode()).hexdigest()
        expected = b"".join(map(client._write_string, ("q", content, checksum)))
        write.assert_called_once_with(0x02, expected)

    def test_read_string_rejects_truncated_data(self):
        client = Client()
        with self.assertRaises(BBMBError):
            client._read_string(b"\x00\x00\x00\x05ab", 0)

    def test_pickup_payload_without_wait(self):
        client = Client()
        written = {}
        client._write_frame = lambda cmd, payload: written.update(
            {"cmd": cmd, "payload": payload}
        )
        client._read_frame = lambda: (0x05, b"\x01")

        with self.assertRaises(BBMBError):
            client.pickup_with_receipt("q", 30)

        expected = client._write_string("q") + struct.pack(">I", 30)
        self.assertEqual(expected, written["payload"])

    def test_pickup_payload_includes_wait_seconds(self):
        client = Client()
        written = {}
        client._write_frame = lambda cmd, payload: written.update(
            {"cmd": cmd, "payload": payload}
        )
        client._read_frame = lambda: (0x05, b"\x01")

        with self.assertRaises(BBMBError):
            client.pickup_with_receipt("q", 30, wait_seconds=5)

        expected = (
            client._write_string("q") + struct.pack(">I", 30) + struct.pack(">I", 5)
        )
        self.assertEqual(expected, written["payload"])


if __name__ == "__main__":
    unittest.main()
