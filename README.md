# BBMB - Basic Bare-bones Message Broker

A lightweight, high-performance TCP-based message broker with FIFO queues, written in Go.

## Features

- **Simple FIFO queues** with atomic pickup operations
- **TCP-based protocol** for efficient binary communication
- **Message timeout & requeue** - messages automatically return to queue if not deleted
- **File store** for attachments too large for a message
- **SHA256 checksum validation** for data integrity
- **Prometheus metrics** for observability
- **Client libraries** in Go and Python with CLI tools

## Quick Start

### Running the Server

```bash
cd server
go build -trimpath -ldflags="-s -w" -o bbmb-server .
./bbmb-server

# Optional: override the default listen ports
./bbmb-server --port=19876 --metrics-port=19877
```

The server listens on:
- **TCP port 9876** - message broker protocol
- **HTTP port 9877** - Prometheus metrics endpoint

### Restarting and backing up BBMB

BBMB creates `bbmb.db` in its working directory (mode `0600`, under
`/var/lib/bbmb` with the supplied systemd unit). Use `--db=/absolute/path`
to choose a stable location. Give the broker a private, writable directory
on a persistent local filesystem. Only one broker can open a file at a time.
A missing file starts an empty broker. Drain older in-memory brokers before
upgrading because their queues cannot be recovered once stopped.

The server loads all pending messages into memory before listening. Each
enqueue, pickup and delete commits a bbolt transaction before success.
By default the OS flushes writes asynchronously. A broker process crash or
restart preserves acknowledged changes, but a host crash or power loss can
lose writes or corrupt the file. Use `--sync` to flush each transaction to
disk before replying, at the cost of extra write latency.

A lease keeps its original deadline across restarts. Downtime counts toward
the timeout. Expired messages return to their original FIFO positions.
Delivery is at least once. A worker can finish work and crash before deleting
the message, and retrying an enqueue after a lost reply can create a second
GUID. Deduplicate by application job ID and make side effects idempotent.

Open or recovery errors stop startup. Failed writes return an internal error.
If the disk fills or storage fails, stop the broker, fix storage and check
the database before retrying. For backup or restore, stop BBMB and copy the
whole file, preserving ownership and permissions. Stored files live beside it
in `<db>.files` (mode `0700`), so copy that directory too. Restoring an older copy
can replay deleted jobs and omit newer ones.

### Using the Go Client

```bash
cd go-client
go build -o bbmb-client ./cmd

# Ensure queue exists
./bbmb-client ensure-queue --queue=myqueue

# Add a message
./bbmb-client add --queue=myqueue --content="Hello, World!"

# Find queues with work ready to pick up
./bbmb-client list-available-queues --prefix=my

# Pick up a message (30 second visibility timeout, non-blocking)
./bbmb-client pickup --queue=myqueue --timeout=30

# Long-poll for up to 5 seconds when queue is empty
./bbmb-client pickup --queue=myqueue --timeout=30 --wait=5

# Acknowledge using both values printed by pickup
./bbmb-client delete --queue=myqueue --guid="$GUID" --receipt="$RECEIPT"
```

### Using the Python Client

Use a hostname, IPv4 address or bracketed IPv6 address with an optional port.
For example, use `Client("[::1]:9876")` or pass `--server '[::1]:9876'` to the CLI.
The default port is 9876.

```bash
cd python-client
python -m venv .venv
. .venv/bin/activate
python -m pip install --upgrade pip
python -m pip install -e .

# Ensure queue exists
python cli.py ensure-queue --queue=myqueue

# Add a message
python cli.py add --queue=myqueue --content="Hello from Python!"

# Find queues with work ready to pick up
python cli.py list-available-queues --prefix=my

# Pick up a message (non-blocking)
python cli.py pickup --queue=myqueue --timeout=30

# Long-poll for up to 5 seconds when queue is empty
python cli.py pickup --queue=myqueue --timeout=30 --wait=5

# Acknowledge using both values printed by pickup
python cli.py delete --queue=myqueue --guid="$GUID" --receipt="$RECEIPT"
```

### Using as a Library

**Go:**
```go
import "github.com/edsalkeld/bbmb/go-client/client"

c := client.NewClient("localhost:9876")
if err := c.Connect(); err != nil {
    log.Fatal(err)
}
defer c.Close()

if _, err := c.AddMessage("myqueue", "Hello, World!"); err != nil {
    log.Fatal(err)
}
msg, err := c.PickupWithReceipt("myqueue", 30, 5)
if err != nil {
    log.Fatal(err)
}
fmt.Println(msg.Content)
if err := c.Acknowledge("myqueue", msg.GUID, msg.Receipt); err != nil {
    log.Fatal(err)
}
```

**Python:**
```python
from bbmb_client import Client

with Client("localhost:9876") as client:
    client.add_message("myqueue", "Hello, World!")
    msg = client.pickup_with_receipt("myqueue", timeout_seconds=30, wait_seconds=5)
    print(msg.content)
    client.acknowledge("myqueue", msg.guid, msg.receipt)
```

## Protocol

BBMB uses a simple binary protocol over TCP:

```
[4 bytes: total length][1 byte: command type][payload]
```

### Operations

1. **ENSURE_QUEUE (0x01)** - Create queue if it doesn't exist
2. **ADD_MESSAGE (0x02)** - Add message to queue (returns GUID)
3. **PICKUP_WITH_RECEIPT (0x05)** - Pick up a message with a fresh delivery receipt
4. **ACKNOWLEDGE (0x06)** - Delete only the current delivery using its receipt
5. **LIST_AVAILABLE_QUEUES (0x07)** - List queue names with at least one available message
6. **PUT_FILE (0x08)** - Store a file (returns an ID)
7. **GET_FILE (0x09)** - Fetch a file by ID
8. **DELETE_FILE (0x0A)** - Delete a file by ID

### Files

Store a file, send its ID in a message, and let the consumer fetch it:

```python
file_id = client.put_file(data)      # producer
data = client.get_file(file_id)      # consumer
client.delete_file(file_id)          # optional
```

The Go client has `PutFile`, `GetFile` and `DeleteFile`. Files can be up to
64 MB. Fetching leaves the file in place, so a redelivered message can fetch
it again. Files are independent of queues: acknowledging a message does not
delete the files it mentions.

The broker deletes files 14 days after they were stored. Change this with
`--file-ttl=72h`. Choose a lifetime longer than a message can wait in its
queue, and handle `NotFound`. A put retried after a lost reply stores a
second copy, which expires in the same way.

Any client that can reach the broker can fetch a file if it knows the ID.

### Queue discovery

Call `client.ListAvailableQueues("jobs.")` in Go or
`client.list_available_queues("jobs.")` in Python to discover work in one
request. An empty prefix matches all queues. The broker returns matching
names in lexical order, skipping empty queues and those with every message
leased. A queue with both leased and available messages appears once.

The call returns immediately and reserves nothing. Another consumer can
take the last message before pickup, so handle an empty result at pickup.
An expired lease becomes visible when the timeout scanner releases it.
Discovery reads an in-memory count per queue without inspecting message
bodies or writing to disk. Empty queues remain registered.

### Delivery receipts

**Breaking change after v15.** Use the receipt methods available in the
v14+ client libraries or the updated CLIs in this release. Upgrade older
brokers to v15 first, migrate and drain all old consumers, then upgrade
the broker beyond v15. See [release notes](RELEASE_NOTES.md).

The GUID stays the same across retries. Each pickup issues a fresh receipt
that survives reconnection and broker restart until its original deadline.
Use a positive visibility timeout long enough for processing. A zero timeout
expires immediately. A stale, expired or repeated acknowledgement returns
`NotFound`. Keep processing idempotent in case a lease expires or a reply is lost.

### Pickup Timeouts

Pickup now has two independent timeout dimensions:

- `timeout_seconds`: message visibility timeout after successful pickup. If not deleted before this timeout, the message becomes available again.
- `wait_seconds`: long-poll wait timeout while queue is empty. If no message arrives before this timeout, pickup returns `empty`.

Call `ensure_queue` before long polling if the producer may not have created
the queue yet. Pickup on a missing queue returns `empty` immediately, even
with a positive `wait_seconds`, and leaves the queue uncreated.

Protocol compatibility:
- Short pickup payloads (`queue_name + timeout_seconds`) remain supported and are interpreted as `wait_seconds=0`.
- Extended pickup payloads (`queue_name + timeout_seconds + wait_seconds`) enable long polling.

### Message Lifecycle

1. Client adds message with content and SHA256 checksum
2. Server validates checksum and assigns GUID
3. Message enters queue in "available" state
4. Client picks up message, enters "picked up" state with timeout
5. Client acknowledges with GUID and receipt, or the timeout expires and the message returns to the queue

## Metrics

Access Prometheus metrics at `http://localhost:9877/metrics`

**Global metrics:**
- `bbmb_uptime_seconds` - Server uptime
- `bbmb_memory_*` - Memory usage statistics
- `bbmb_queues_total` - Number of queues
- `bbmb_messages_added_total` - Total messages added
- `bbmb_messages_picked_up_total` - Total messages picked up
- `bbmb_messages_deleted_total` - Total messages deleted
- `bbmb_messages_timed_out_total` - Total messages timed out
- `bbmb_pickup_waits_total` - Total long-poll pickup requests
- `bbmb_pickup_wait_duration_seconds_total` - Total wall time spent waiting in long-poll pickup
- `bbmb_empty_after_wait_total` - Total long-poll pickup requests that timed out empty
- `bbmb_active_connections` - Current active connections
- `bbmb_files` - Files currently stored
- `bbmb_files_bytes` - Disk space used by stored files

**Per-queue metrics:**
- `bbmb_queue_messages_total{queue="name"}` - Total messages in queue
- `bbmb_queue_messages_available{queue="name"}` - Available messages

## Architecture

```
server/
├── queue/          # Queue and message data structures
├── files/          # File store
├── protocol/       # Binary protocol codec
├── tcp/            # TCP server and handlers
├── metrics/        # Prometheus metrics
└── main.go         # Entry point

go-client/
├── client/         # Go client library
└── cmd/            # CLI wrapper

python-client/
├── bbmb_client/    # Python client library
├── cli.py          # CLI wrapper
└── setup.py        # Package setup
```

## Design Decisions

- **1MB message size limit** to prevent memory exhaustion
- **Persistent queues** with in-memory delivery and an embedded bbolt database
- **FIFO ordering** maintained even after timeout/requeue
- **Atomic pickup** - messages locked while picked up
- **Long-poll pickup support** with optional wait (`wait=0` remains non-blocking)
- **SHA256 checksums** validated by server

## Run With systemd

Use the included unit file at `deploy/systemd/bbmb.service`.

```bash
# Build and install the server binary
cd server
go build -trimpath -ldflags="-s -w" -o bbmb-server .
sudo install -m 0755 bbmb-server /usr/local/bin/bbmb-server

# Create runtime user and state directory
sudo useradd --system --no-create-home --shell /usr/sbin/nologin bbmb || true
sudo mkdir -p /var/lib/bbmb /etc/bbmb
sudo chown -R bbmb:bbmb /var/lib/bbmb

# Install unit and optional env file
sudo install -m 0644 ../deploy/systemd/bbmb.service /etc/systemd/system/bbmb.service
sudo install -m 0644 ../deploy/systemd/bbmb.env.example /etc/bbmb/bbmb.env

# Enable + start
sudo systemctl daemon-reload
sudo systemctl enable --now bbmb

# Verify
sudo systemctl status bbmb
journalctl -u bbmb -f
```

The service binds to:
- TCP `:9876` for broker traffic
- HTTP `:9877` for Prometheus metrics

To override those defaults, add `--port=<port>` and/or
`--metrics-port=<port>` to the `ExecStart=` command in your systemd unit or
override file.

## Testing

```bash
# Run server tests
cd server
go test -v ./...
go test -v -coverprofile=coverage.out ./protocol ./queue ./metrics
go tool cover -func=coverage.out

# Run Go client tests
cd go-client
go test -v ./...

# Run Python client checks
cd python-client
python -m venv .venv
. .venv/bin/activate
python -m pip install -e .
python -m pip install black mypy ruff
black --check .
mypy bbmb_client --ignore-missing-imports
python -m unittest discover -s tests -p "test_*.py"
ruff check .

# Format check
gofmt -s -l .
go vet ./...
```

## CI/CD

GitHub Actions workflows run on every PR:
- Server: build, test, coverage, format check, vet
- Go client: build, test, format check, vet
- Python client: multi-version test, black, mypy, ruff

Pushes to `main` also trigger a server release workflow that:
- Runs the server test suite
- Builds `bbmb-server-linux-amd64`
- Uploads the binary, checksum, and tarball as workflow artifacts
- Publishes a GitHub release tagged `v<run-number>` with those assets attached

## License

See specification.md for project details.

## Pull request benchmarks

Each PR gets one updated performance comment and a run summary. A negative
change means lower latency. The job measures the PR head and main on one
runner using the same Go benchmark file, alternating run order and reporting
the median of six sample averages. New operations have no baseline until
they land on main. Timing differences are informational and never gate merges.

Discovery measures a prefix lookup across 1,000 registered queues with ten
available. Delivery repeatedly creates, enqueues, leases and acknowledges one
1 KiB message using a temporary bbolt database, with and without synchronous
writes. The measurements include storage calls and exclude TCP and checksum
calculation. Hosted runner disk behaviour can differ from your deployment.

To reproduce with a disposable checkout of main and a fresh results directory,
run the following from the PR checkout. The script replaces the benchmark file
in that disposable checkout so both versions measure the same workload.

```bash
tmp=$(mktemp -d)
git archive origin/main server | tar -x -C "$tmp"
bash .github/benchmarks/run.sh "$tmp" "$tmp/results"
python3 .github/benchmarks/report.py "$tmp/results"
```
