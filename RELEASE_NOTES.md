## File store after v21

Upgrade the server before calling the file commands. Older servers close
connections on unknown commands. Existing clients and databases work unchanged.
Files are stored in a new `<db>.files` directory beside the database, so the
broker needs write access to the database's directory. An older broker ignores
that directory, so rolling back is safe but stored files are unavailable.

## Queue discovery after v16

Upgrade the server before calling `ListAvailableQueues` or
`list_available_queues`. Older servers close connections on unknown commands.
Existing clients and databases work unchanged. No data migration is required.

## Breaking change after v15 — delivery receipts required

BBMB now closes connections that send pickup 0x03 or delete 0x04. Producers
using only ensure and add need no changes.

1. Run v15 while migrating. Use the Go or Python libraries from v14 or later
   with receipt pickup (0x05) and acknowledgement (0x06). For command-line
   consumers, install the CLIs from this release. Pass both `--guid` and
   `--receipt` to `delete`, or use `consume` for automatic acknowledgement.
2. Stop all legacy consumers and let their work finish before upgrading the
   broker. A GUID alone can no longer acknowledge a delivery.
3. Start the new broker with the same database. Queued messages retain their
   order. Active receipts continue working until expiry. Older leases without
   receipts expire on their original schedule and receive fresh receipts on
   redelivery. No database reset is needed.
