#!/usr/bin/env python3

import argparse
import sys

from bbmb_client import BBMBError, Client, NotFoundError, QueueEmptyError


def main():
    parser = argparse.ArgumentParser(
        description="BBMB Client CLI",
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog="""
Commands:
  list-available-queues  List queues with available messages
  ensure-queue  Ensure a queue exists
  add           Add a message to a queue
  pickup        Pick up a message from a queue
  consume       Pick up and delete a message (pickup + delete)
  delete        Delete a message from a queue

Examples:
  %(prog)s ensure-queue --queue myqueue
  %(prog)s add --queue myqueue --content "hello world"
  %(prog)s pickup --queue myqueue --timeout 30
  %(prog)s pickup --queue myqueue --timeout 30 --wait 5
  %(prog)s consume --queue myqueue --timeout 30
  %(prog)s delete --queue myqueue --guid <message-id> --receipt <receipt>
        """,
    )

    parser.add_argument(
        "command",
        choices=[
            "list-available-queues",
            "ensure-queue",
            "add",
            "pickup",
            "consume",
            "delete",
        ],
        help="Command to execute",
    )
    parser.add_argument(
        "--server",
        default="localhost:9876",
        help="Server address (default: localhost:9876)",
    )
    parser.add_argument("--prefix", default="", help="Queue name prefix for listing")
    parser.add_argument("--queue", help="Queue name")
    parser.add_argument("--content", help="Message content (for add command)")
    parser.add_argument("--receipt", help="Pickup receipt (for delete command)")
    parser.add_argument("--guid", help="Message GUID (for delete command)")
    parser.add_argument(
        "--timeout",
        type=int,
        default=30,
        help="Timeout in seconds (for pickup command, default: 30)",
    )
    parser.add_argument(
        "--wait",
        type=int,
        default=0,
        help="Long-poll wait in seconds (for pickup/consume, default: 0)",
    )

    args = parser.parse_args()

    if args.command == "delete" and not (args.guid and args.receipt):
        parser.error("delete requires --guid and --receipt")
    if args.command != "list-available-queues" and not args.queue:
        print("Error: --queue is required", file=sys.stderr)
        sys.exit(1)

    try:
        with Client(args.server) as client:
            if args.command == "list-available-queues":
                for name in client.list_available_queues(args.prefix):
                    print(name)

            elif args.command == "ensure-queue":
                client.ensure_queue(args.queue)
                print(f"Queue '{args.queue}' ensured")

            elif args.command == "add":
                if not args.content:
                    print(
                        "Error: --content is required for add command", file=sys.stderr
                    )
                    sys.exit(1)

                guid = client.add_message(args.queue, args.content)
                print(f"Message added with GUID: {guid}")

            elif args.command == "pickup":
                try:
                    msg = client.pickup_with_receipt(
                        args.queue, args.timeout, args.wait
                    )
                    print(f"GUID: {msg.guid}")
                    print(f"Receipt: {msg.receipt}")
                    print(f"Content: {msg.content}")
                    print(f"Checksum: {msg.checksum}")
                except QueueEmptyError:
                    print("Queue is empty")

            elif args.command == "consume":
                try:
                    msg = client.pickup_with_receipt(
                        args.queue, args.timeout, args.wait
                    )
                    print(f"GUID: {msg.guid}")
                    print(f"Content: {msg.content}")
                    print(f"Checksum: {msg.checksum}")
                    client.acknowledge(args.queue, msg.guid, msg.receipt)
                    print("Message consumed (deleted)")
                except QueueEmptyError:
                    print("Queue is empty")

            elif args.command == "delete":
                client.acknowledge(args.queue, args.guid, args.receipt)
                print(f"Message {args.guid} deleted from queue '{args.queue}'")

    except NotFoundError as e:
        print(f"Error: {e}", file=sys.stderr)
        sys.exit(1)
    except BBMBError as e:
        print(f"Error: {e}", file=sys.stderr)
        sys.exit(1)
    except KeyboardInterrupt:
        print("\nInterrupted", file=sys.stderr)
        sys.exit(1)
    except Exception as e:  # noqa: BLE001
        print(f"Unexpected error: {e}", file=sys.stderr)
        sys.exit(1)


if __name__ == "__main__":
    main()
