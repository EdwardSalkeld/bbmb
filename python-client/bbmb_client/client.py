import hashlib
import socket
import struct
from dataclasses import dataclass
from urllib.parse import urlsplit


class BBMBError(Exception):
    pass


class QueueEmptyError(BBMBError):
    pass


class NotFoundError(BBMBError):
    pass


class InvalidChecksumError(BBMBError):
    pass


class MessageTooLargeError(BBMBError):
    pass


class ServerError(BBMBError):
    pass


class CommandType:
    ENSURE_QUEUE = 0x01
    ADD_MESSAGE = 0x02
    # 0x03 and 0x04 are reserved for retired GUID-only clients.
    PICKUP_WITH_RECEIPT = 0x05
    ACKNOWLEDGE = 0x06
    LIST_AVAILABLE_QUEUES = 0x07
    PUT_FILE = 0x08
    GET_FILE = 0x09
    DELETE_FILE = 0x0A


class StatusCode:
    OK = 0x00
    EMPTY_QUEUE = 0x01
    NOT_FOUND = 0x02
    INVALID_CHECKSUM = 0x03
    MESSAGE_TOO_LARGE = 0x04
    INTERNAL_ERROR = 0x05


MAX_MESSAGE_SIZE = 1024 * 1024  # 1MB
MAX_FILE_SIZE = 64 * 1024 * 1024  # 64MB


@dataclass
class Message:
    guid: str
    content: str
    checksum: str
    receipt: str


class Client:
    def __init__(self, address: str = "localhost:9876"):
        parsed = urlsplit("//" + address)
        if (
            not parsed.hostname
            or parsed.username is not None
            or parsed.path
            or parsed.query
            or parsed.fragment
            or address.endswith(":")
        ):
            raise ValueError("Expected a host and optional port, e.g. [::1]:9876")
        self.host = parsed.hostname
        self.port = parsed.port if parsed.port is not None else 9876
        self.sock: socket.socket | None = None

    def _require_socket(self) -> socket.socket:
        if self.sock is None:
            raise BBMBError("Client is not connected")
        return self.sock

    def connect(self):
        self.sock = socket.create_connection((self.host, self.port))

    def close(self):
        if self.sock:
            self.sock.close()
            self.sock = None

    def __enter__(self):
        self.connect()
        return self

    def __exit__(self, exc_type, exc_val, exc_tb):
        self.close()

    def _write_frame(self, cmd_type: int, payload: bytes):
        sock = self._require_socket()
        length = len(payload) + 1
        frame = struct.pack(">I", length)
        frame += struct.pack("B", cmd_type)
        frame += payload
        sock.sendall(frame)

    def _read_frame(self) -> tuple[int, bytes]:
        length_data = self._recv_exactly(4)
        length = struct.unpack(">I", length_data)[0]
        if length < 1:
            raise BBMBError("Invalid response frame length")

        cmd_type_data = self._recv_exactly(1)
        cmd_type = struct.unpack("B", cmd_type_data)[0]

        payload = self._recv_exactly(length - 1)
        return cmd_type, payload

    def _request(self, command: int, payload: bytes) -> tuple[int, bytes]:
        self._write_frame(command, payload)
        response_command, response_payload = self._read_frame()
        if response_command != command:
            raise BBMBError(
                f"Unexpected response command: {response_command} (expected {command})"
            )
        if not response_payload:
            raise BBMBError("Missing response status")
        return response_payload[0], response_payload

    def _recv_exactly(self, n: int) -> bytes:
        sock = self._require_socket()
        data = bytearray()
        while len(data) < n:
            chunk = sock.recv(min(n - len(data), 1024 * 1024))
            if not chunk:
                raise BBMBError("Connection closed by server")
            data += chunk
        return bytes(data)

    def _write_string(self, s: str) -> bytes:
        return self._write_bytes(s.encode("utf-8"))

    def _write_bytes(self, encoded: bytes) -> bytes:
        return struct.pack(">I", len(encoded)) + encoded

    def _read_string(self, data: bytes, offset: int) -> tuple[str, int]:
        if offset + 4 > len(data):
            raise BBMBError("Unexpected end of data")

        length = struct.unpack(">I", data[offset : offset + 4])[0]
        offset += 4

        if offset + length > len(data):
            raise BBMBError("Unexpected end of data")

        string = data[offset : offset + length].decode("utf-8")
        offset += length

        return string, offset

    def list_available_queues(self, prefix: str = "") -> list[str]:
        """Return sorted names with available messages, without leasing any."""
        status, payload = self._request(
            CommandType.LIST_AVAILABLE_QUEUES, self._write_string(prefix)
        )
        if status == StatusCode.MESSAGE_TOO_LARGE:
            raise MessageTooLargeError("Queue list too large, use a narrower prefix")
        if status != StatusCode.OK:
            raise ServerError(f"List available queues failed with status: {status}")
        names = []
        offset = 1
        while offset < len(payload):
            name, offset = self._read_string(payload, offset)
            names.append(name)
        return names

    def ensure_queue(self, queue_name: str):
        status, _ = self._request(
            CommandType.ENSURE_QUEUE, self._write_string(queue_name)
        )

        if status != StatusCode.OK:
            raise BBMBError(f"Ensure queue failed with status: {status}")

    def add_message(self, queue_name: str, content: str) -> str:
        encoded = content.encode("utf-8")
        if len(encoded) > MAX_MESSAGE_SIZE:
            raise MessageTooLargeError("Message exceeds 1MB limit")

        checksum = hashlib.sha256(encoded).hexdigest()

        payload = self._write_string(queue_name)
        payload += self._write_bytes(encoded)
        payload += self._write_string(checksum)

        status, resp_payload = self._request(CommandType.ADD_MESSAGE, payload)

        if status == StatusCode.OK:
            guid, _ = self._read_string(resp_payload, 1)
            return guid
        elif status == StatusCode.INVALID_CHECKSUM:
            raise InvalidChecksumError("Server rejected checksum")
        elif status == StatusCode.MESSAGE_TOO_LARGE:
            raise MessageTooLargeError("Message too large")
        elif status == StatusCode.INTERNAL_ERROR:
            raise ServerError("Server internal error")
        else:
            raise BBMBError(f"Unexpected status: {status}")

    def pickup_with_receipt(
        self, queue_name: str, timeout_seconds: int = 30, wait_seconds: int = 0
    ) -> Message:
        payload = self._write_string(queue_name)
        payload += struct.pack(">I", timeout_seconds)
        if wait_seconds > 0:
            payload += struct.pack(">I", wait_seconds)

        status, resp_payload = self._request(CommandType.PICKUP_WITH_RECEIPT, payload)

        if status == StatusCode.OK:
            offset = 1
            guid, offset = self._read_string(resp_payload, offset)
            content, offset = self._read_string(resp_payload, offset)
            checksum, offset = self._read_string(resp_payload, offset)
            receipt, _ = self._read_string(resp_payload, offset)
            if not receipt:
                raise BBMBError("Missing pickup receipt")
            return Message(
                guid=guid, content=content, checksum=checksum, receipt=receipt
            )
        elif status == StatusCode.EMPTY_QUEUE:
            raise QueueEmptyError("Queue is empty")
        elif status == StatusCode.INTERNAL_ERROR:
            raise ServerError("Server internal error")
        else:
            raise BBMBError(f"Unexpected status: {status}")

    def acknowledge(self, queue_name: str, guid: str, receipt: str) -> None:
        if not receipt:
            raise BBMBError("Missing pickup receipt")
        payload = self._write_string(queue_name) + self._write_string(guid)
        payload += self._write_string(receipt)
        status, _ = self._request(CommandType.ACKNOWLEDGE, payload)

        if status == StatusCode.OK:
            return
        elif status == StatusCode.NOT_FOUND:
            raise NotFoundError("Message not found")
        elif status == StatusCode.INTERNAL_ERROR:
            raise ServerError("Server internal error")
        else:
            raise BBMBError(f"Unexpected status: {status}")

    def put_file(self, data: bytes) -> str:
        """Store data in the broker and return an ID to send in a message.

        The broker deletes the file after its configured lifetime.
        """
        if len(data) > MAX_FILE_SIZE:
            raise MessageTooLargeError("File exceeds 64MB limit")
        checksum = hashlib.sha256(data).hexdigest()
        response = self._file_request(
            CommandType.PUT_FILE, self._write_string(checksum) + data
        )
        file_id, _ = self._read_string(response, 1)
        return file_id

    def get_file(self, file_id: str) -> bytes:
        """Fetch a file, leaving it in place so a retry can fetch it again."""
        response = self._file_request(CommandType.GET_FILE, self._write_string(file_id))
        checksum, offset = self._read_string(response, 1)
        data = response[offset:]
        if hashlib.sha256(data).hexdigest() != checksum:
            raise InvalidChecksumError("File does not match its checksum")
        return data

    def delete_file(self, file_id: str) -> None:
        self._file_request(CommandType.DELETE_FILE, self._write_string(file_id))

    def _file_request(self, command: int, payload: bytes) -> bytes:
        status, response = self._request(command, payload)
        if status == StatusCode.OK:
            return response
        if status == StatusCode.NOT_FOUND:
            raise NotFoundError("File not found")
        if status == StatusCode.INVALID_CHECKSUM:
            raise InvalidChecksumError("Server rejected checksum")
        if status == StatusCode.MESSAGE_TOO_LARGE:
            raise MessageTooLargeError("File too large")
        if status == StatusCode.INTERNAL_ERROR:
            raise ServerError("Server internal error")
        raise BBMBError(f"Unexpected status: {status}")
