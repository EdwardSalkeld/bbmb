this project is a go message broker, and reference client implementations in go and python

the heart of it is a collection of fifo queues.
api calls will be limited to:

- ensure queue exists
- add to queue
- pick up from queue
- delete from queue

queues are simply string names
messages are arbitrary text data, the broker is agnostic about the content

pick up from queue will specify a timeout. the message will be marked as handed out
if the message is not deleted within the timeout it returns to being eligible to pick up
messages are given guid ids on add. these are then used when picking up and deleting

there is no authentication of clients

the api is to be tcp buffer based, not http.
add should be content, queue name and a checksum
pick up should be queue name + visibility timeout, and may include an optional long-poll wait timeout; it returns id, content and checksum
long polling waits only on existing queues. pickup on a missing queue returns empty immediately without creating it.
delete should take id and queue and return some success status

don't make anything about the server configurable yet. that can come later
pick a port and hardcode it

## Delivery receipts

All strings use a big-endian uint32 byte count followed by UTF-8 bytes.
Timeouts are big-endian uint32 seconds. Responses echo the command byte.

- 0x05 PICKUP_WITH_RECEIPT takes the same queue, visibility timeout and optional
  wait as 0x03. Success returns status byte 0x00, GUID, content, checksum and
  an opaque nonempty receipt, in that order. Empty returns 0x01 alone.
- 0x06 ACKNOWLEDGE takes queue, GUID and receipt. Success returns 0x00.
  Missing messages, expired or mismatched receipts and repeated acknowledgements
  return 0x02. Malformed acknowledgement frames with missing or empty receipts
  return 0x05 and never delete a message.

Every 0x05 delivery gets a fresh receipt. Persist it with the lease and
validate it under the queue lock before deletion, including the deadline
even when the timeout scanner has not run. A 0x04 delete returns 0x02 for a
protected message, including while it awaits redelivery. A subsequent 0x03
pickup restores legacy GUID-only deletion. Legacy requests and responses
otherwise keep their existing format. Upgrade brokers before consumers.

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
