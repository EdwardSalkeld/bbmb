package client

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
)

var (
	ErrQueueEmpty      = errors.New("queue is empty")
	ErrNotFound        = errors.New("message not found")
	ErrInvalidChecksum = errors.New("invalid checksum")
	ErrMessageTooLarge = errors.New("message too large")
	ErrServerError     = errors.New("server internal error")
)

type Client struct {
	address string
	conn    net.Conn
}

func NewClient(address string) *Client {
	return &Client{
		address: address,
	}
}

func (c *Client) Connect() error {
	conn, err := net.Dial("tcp", c.address)
	if err != nil {
		return fmt.Errorf("failed to connect: %w", err)
	}
	c.conn = conn
	return nil
}

func (c *Client) Close() error {
	if c.conn != nil {
		return c.conn.Close()
	}
	return nil
}

func (c *Client) request(command CommandType, payload []byte) ([]byte, error) {
	if err := writeFrame(c.conn, command, payload); err != nil {
		return nil, err
	}
	responseCommand, responsePayload, err := readFrame(c.conn)
	if err != nil {
		return nil, err
	}
	if responseCommand != command {
		return nil, fmt.Errorf("unexpected command: %d (expected %d)", responseCommand, command)
	}
	return responsePayload, nil
}

func (c *Client) EnsureQueue(queueName string) error {
	respPayload, err := c.request(CmdEnsureQueue, encodeEnsureQueue(queueName))
	if err != nil {
		return err
	}

	status, err := decodeStatusResponse(respPayload)
	if err != nil {
		return err
	}

	if status != StatusOK {
		return fmt.Errorf("ensure queue failed with status: %d", status)
	}

	return nil
}

func (c *Client) AddMessage(queueName, content string) (string, error) {
	if len(content) > MaxMessageSize {
		return "", ErrMessageTooLarge
	}

	hash := sha256.Sum256([]byte(content))
	checksum := hex.EncodeToString(hash[:])

	payload := encodeAddMessage(queueName, content, checksum)

	respPayload, err := c.request(CmdAddMessage, payload)
	if err != nil {
		return "", err
	}

	status, guid, err := decodeAddMessageResponse(respPayload)
	if err != nil {
		return "", err
	}

	switch status {
	case StatusOK:
		return guid, nil
	case StatusInvalidChecksum:
		return "", ErrInvalidChecksum
	case StatusMessageTooLarge:
		return "", ErrMessageTooLarge
	case StatusInternalError:
		return "", ErrServerError
	default:
		return "", fmt.Errorf("unexpected status: %d", status)
	}
}

type Message struct {
	GUID     string
	Content  string
	Checksum string
}

type Delivery struct {
	Message
	Receipt string
}

func (c *Client) PickupWithReceipt(queueName string, timeoutSeconds int, waitSeconds ...int) (*Delivery, error) {
	payload := encodePickupMessage(queueName, timeoutSeconds, waitSeconds...)

	respPayload, err := c.request(CmdPickupWithReceipt, payload)
	if err != nil {
		return nil, err
	}

	status, delivery, err := decodePickupMessageResponse(respPayload)
	if err != nil {
		return nil, err
	}

	switch status {
	case StatusOK:
		return delivery, nil
	case StatusEmptyQueue:
		return nil, ErrQueueEmpty
	case StatusInternalError:
		return nil, ErrServerError
	default:
		return nil, fmt.Errorf("unexpected status: %d", status)
	}
}

func (c *Client) Acknowledge(queueName, guid, receipt string) error {
	if receipt == "" {
		return errors.New("missing pickup receipt")
	}
	payload := encodeAcknowledge(queueName, guid, receipt)
	respPayload, err := c.request(CmdAcknowledge, payload)
	if err != nil {
		return err
	}

	status, err := decodeStatusResponse(respPayload)
	if err != nil {
		return err
	}

	switch status {
	case StatusOK:
		return nil
	case StatusNotFound:
		return ErrNotFound
	case StatusInternalError:
		return ErrServerError
	default:
		return fmt.Errorf("unexpected status: %d", status)
	}
}

// ListAvailableQueues returns sorted queue names with work available for pickup.
// An empty prefix matches all names. Discovery never leases messages.
func (c *Client) ListAvailableQueues(prefix string) ([]string, error) {
	payload, err := c.request(CmdListAvailableQueues, writeString(prefix))
	if err != nil {
		return nil, err
	}
	return decodeListAvailableQueuesResponse(payload)
}
