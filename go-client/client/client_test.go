package client

import (
	"net"
	"strings"
	"testing"
	"time"
)

func TestClientValidatesResponseCommand(t *testing.T) {
	ok := []byte{byte(StatusOK)}
	delivery := []byte{byte(StatusOK)}
	for _, field := range []string{"id", "content", "checksum", "receipt"} {
		delivery = append(delivery, writeString(field)...)
	}
	tests := []struct {
		name    string
		command CommandType
		payload []byte
		call    func(*Client) error
	}{
		{"ensure queue", CmdEnsureQueue, ok, func(c *Client) error {
			return c.EnsureQueue("jobs")
		}},
		{"add message", CmdAddMessage, append([]byte{byte(StatusOK)}, writeString("id")...), func(c *Client) error {
			_, err := c.AddMessage("jobs", "content")
			return err
		}},
		{"pickup", CmdPickupWithReceipt, delivery, func(c *Client) error {
			_, err := c.PickupWithReceipt("jobs", 30)
			return err
		}},
		{"acknowledge", CmdAcknowledge, ok, func(c *Client) error {
			return c.Acknowledge("jobs", "id", "receipt")
		}},
		{"list queues", CmdListAvailableQueues, ok, func(c *Client) error {
			_, err := c.ListAvailableQueues("jobs")
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clientConn, serverConn := net.Pipe()
			defer clientConn.Close()
			defer serverConn.Close()
			if err := clientConn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}

			wrongCommand := CmdListAvailableQueues
			if tt.command == wrongCommand {
				wrongCommand = CmdEnsureQueue
			}
			serverDone := make(chan error, 1)
			go func() {
				defer serverConn.Close()
				for _, responseCommand := range []CommandType{tt.command, wrongCommand} {
					if _, _, err := readFrame(serverConn); err != nil {
						serverDone <- err
						return
					}
					if err := writeFrame(serverConn, responseCommand, tt.payload); err != nil {
						serverDone <- err
						return
					}
				}
				serverDone <- nil
			}()

			c := &Client{conn: clientConn}
			if err := tt.call(c); err != nil {
				t.Fatalf("matching response command: %v", err)
			}
			if err := tt.call(c); err == nil || !strings.Contains(err.Error(), "unexpected command") {
				t.Errorf("mismatched response command: got %v", err)
			}
			if err := <-serverDone; err != nil {
				t.Fatalf("test server: %v", err)
			}
		})
	}
}
