this project is a go message broker, and reference client implementations in go and python

the heart of it is a collection of fifo queues.
api calls will be limited to:

- ensure queue exists
- add to queue
- pick up from queue
- acknowledge a delivery

queues are simply string names
messages are arbitrary text data, the broker is agnostic about the content

pick up from queue will specify a timeout. the message will be marked as handed out
if the message is not deleted within the timeout it returns to being eligible to pick up
messages are given guid ids on add. these are then used when picking up and deleting

there is no authentication of clients

the api is to be tcp buffer based, not http.
add should be content, queue name and a checksum
pick up should be queue name + visibility timeout, and may include an optional long-poll wait timeout; it returns id, content, checksum and receipt
long polling waits only on existing queues. pickup on a missing queue returns empty immediately without creating it.
acknowledgement requires queue, id and the current delivery receipt

don't make anything about the server configurable yet. that can come later
pick a port and hardcode it

## Delivery receipts

All strings use a big-endian uint32 byte count followed by UTF-8 bytes.
Timeouts are big-endian uint32 seconds. Responses echo the command byte.

- 0x05 PICKUP_WITH_RECEIPT takes queue, visibility timeout and optional
  wait (default zero). Success returns status byte 0x00, GUID, content, checksum and
  an opaque nonempty receipt, in that order. Empty returns 0x01 alone.
- 0x06 ACKNOWLEDGE takes queue, GUID and receipt. Success returns 0x00.
  Missing messages, expired or mismatched receipts and repeated acknowledgements
  return 0x02. Malformed acknowledgement frames with missing or empty receipts
  return 0x05 and never delete a message.

Every 0x05 delivery gets a fresh receipt. Persist it with the lease and
validate it under the queue lock before deletion, including the deadline
even when the timeout scanner has not run.

Commands 0x03 and 0x04 are reserved. Either closes the connection without
mutating queue state. On upgrade, v15 leases without receipts retain their
deadlines and become eligible for 0x05 pickup on expiry. Existing receipts
remain valid until their deadlines. Migrate consumers on v15 before upgrading.

## Queue discovery (0x07 LIST_AVAILABLE_QUEUES)

Send exactly one length-prefixed UTF-8 string. The prefix is literal and
case-sensitive. Encode an empty string to include all queue names.

Success is 0x00 followed by zero or more length-prefixed names through the
end of the frame, in ascending byte order. There is no separate count.
Each matching queue with at least one available message appears once.
An empty result is 0x00 alone. Malformed framing of the prefix returns
0x05. If the result would exceed the frame limit (1 MiB + 1024 bytes
including the command byte), return 0x04 alone. Retry with a narrower prefix.

This read is advisory, with no lease, wait or atomic snapshot across queues.
It uses the same availability state as pickup and the metrics endpoint.

## Files (0x08 PUT_FILE, 0x09 GET_FILE, 0x0A DELETE_FILE)

- 0x08 takes the lowercase hex SHA-256 as a string, then the raw file bytes
  through the end of the frame. Success returns 0x00 and an opaque ID string.
  A wrong checksum returns 0x03.
- 0x09 takes an ID. Success returns 0x00, the checksum string, then the raw
  bytes through the end of the frame. Clients verify the checksum.
- 0x0A takes an ID and returns 0x00.

Unknown, expired or deleted IDs return 0x02. Malformed frames and storage
failures return 0x05. Files may be up to 64 MiB; the frame limit for 0x08 is
64 MiB + 1024 bytes including the command byte. Exceeding it closes the
connection. Other commands keep the 1 MiB + 1024 byte limit.

Files are kept outside the queue database in `<db>.files` and deleted once
older than `--file-ttl`. They are never loaded at startup.

## observability

the server should expose prometheus style stats
there should be global stats and per queue
also memory, uptime, etc

## style

don't write comments that say what code does, only why it does it
don't use 3rd party libs for simple functionality

## tests

write tests with coverage
add github workflows to test prs
some throughput tests would be nice

## clients

the client implementations should be standalone
they should work as libs to be imported
they should also have a command line ability as well
this can be a separate build (cli wrapper for lib) if that's easiest
these should also have tests and GH workflows

## git

commit locally in small increments
