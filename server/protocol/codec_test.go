package protocol

import (
	"bytes"
	"io"
	"testing"
)

func TestEncodeDecodeEnsureQueue(t *testing.T) {
	req := &EnsureQueueRequest{
		QueueName: "test-queue",
	}

	buf := writeString(req.QueueName)
	decoded, err := DecodeEnsureQueue(buf)
	if err != nil {
		t.Fatalf("Failed to decode: %v", err)
	}

	if decoded.QueueName != req.QueueName {
		t.Errorf("Expected queue name '%s', got '%s'", req.QueueName, decoded.QueueName)
	}
}

func TestEncodeDecodeAddMessage(t *testing.T) {
	req := &AddMessageRequest{
		QueueName: "test-queue",
		Content:   "test content",
		Checksum:  "abc123",
	}

	buf := append(writeString(req.QueueName), writeString(req.Content)...)
	buf = append(buf, writeString(req.Checksum)...)

	decoded, err := DecodeAddMessage(buf)
	if err != nil {
		t.Fatalf("Failed to decode: %v", err)
	}

	if decoded.QueueName != req.QueueName {
		t.Errorf("Expected queue name '%s', got '%s'", req.QueueName, decoded.QueueName)
	}
	if decoded.Content != req.Content {
		t.Errorf("Expected content '%s', got '%s'", req.Content, decoded.Content)
	}
	if decoded.Checksum != req.Checksum {
		t.Errorf("Expected checksum '%s', got '%s'", req.Checksum, decoded.Checksum)
	}
}

func TestEncodeDecodePickupMessage(t *testing.T) {
	req := &PickupMessageRequest{
		QueueName:      "test-queue",
		TimeoutSeconds: 30,
		WaitSeconds:    0,
	}

	buf := writeString(req.QueueName)
	timeoutBuf := make([]byte, 4)
	timeoutBuf[0] = 0
	timeoutBuf[1] = 0
	timeoutBuf[2] = 0
	timeoutBuf[3] = 30
	buf = append(buf, timeoutBuf...)

	decoded, err := DecodePickupMessage(buf)
	if err != nil {
		t.Fatalf("Failed to decode: %v", err)
	}

	if decoded.QueueName != req.QueueName {
		t.Errorf("Expected queue name '%s', got '%s'", req.QueueName, decoded.QueueName)
	}
	if decoded.TimeoutSeconds != req.TimeoutSeconds {
		t.Errorf("Expected timeout %d, got %d", req.TimeoutSeconds, decoded.TimeoutSeconds)
	}
	if decoded.WaitSeconds != req.WaitSeconds {
		t.Errorf("Expected wait %d, got %d", req.WaitSeconds, decoded.WaitSeconds)
	}
}

func TestDecodePickupMessageWithWaitSeconds(t *testing.T) {
	req := &PickupMessageRequest{
		QueueName:      "test-queue",
		TimeoutSeconds: 30,
		WaitSeconds:    5,
	}

	buf := writeString(req.QueueName)
	timeoutBuf := make([]byte, 4)
	timeoutBuf[3] = 30
	buf = append(buf, timeoutBuf...)

	waitBuf := make([]byte, 4)
	waitBuf[3] = 5
	buf = append(buf, waitBuf...)

	decoded, err := DecodePickupMessage(buf)
	if err != nil {
		t.Fatalf("Failed to decode: %v", err)
	}

	if decoded.QueueName != req.QueueName {
		t.Errorf("Expected queue name '%s', got '%s'", req.QueueName, decoded.QueueName)
	}
	if decoded.TimeoutSeconds != req.TimeoutSeconds {
		t.Errorf("Expected timeout %d, got %d", req.TimeoutSeconds, decoded.TimeoutSeconds)
	}
	if decoded.WaitSeconds != req.WaitSeconds {
		t.Errorf("Expected wait %d, got %d", req.WaitSeconds, decoded.WaitSeconds)
	}
}

func TestFrameEncodeDecode(t *testing.T) {
	payload := []byte("test payload")
	cmdType := CmdAddMessage

	var buf bytes.Buffer
	if err := WriteFrame(&buf, cmdType, payload); err != nil {
		t.Fatalf("Failed to write frame: %v", err)
	}

	decodedCmd, decodedPayload, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("Failed to read frame: %v", err)
	}

	if decodedCmd != cmdType {
		t.Errorf("Expected command type %d, got %d", cmdType, decodedCmd)
	}

	if !bytes.Equal(decodedPayload, payload) {
		t.Errorf("Payload mismatch: expected %v, got %v", payload, decodedPayload)
	}
}

func TestMessageTooLarge(t *testing.T) {
	payload := make([]byte, MaxMessageSize+2000)
	cmdType := CmdAddMessage

	var buf bytes.Buffer
	if err := WriteFrame(&buf, cmdType, payload); err != nil {
		t.Fatalf("Failed to write frame: %v", err)
	}

	_, _, err := ReadFrame(&buf)
	if err != ErrMessageTooLarge {
		t.Errorf("Expected ErrMessageTooLarge, got %v", err)
	}
}

func TestReadFrameRejectsZeroLength(t *testing.T) {
	var buf bytes.Buffer
	buf.Write([]byte{0, 0, 0, 0})
	buf.WriteByte(byte(CmdAddMessage))

	_, _, err := ReadFrame(&buf)
	if err != io.ErrUnexpectedEOF {
		t.Fatalf("expected io.ErrUnexpectedEOF, got %v", err)
	}
}

func TestResponseEncoding(t *testing.T) {
	addResp := &AddMessageResponse{
		Status: StatusOK,
		GUID:   "test-guid-123",
	}

	encoded := EncodeAddMessageResponse(addResp)
	if encoded[0] != byte(StatusOK) {
		t.Errorf("Expected status byte %d, got %d", StatusOK, encoded[0])
	}

	pickupResp := &PickupMessageResponse{
		Status:   StatusOK,
		GUID:     "test-guid",
		Content:  "test content",
		Checksum: "checksum",
	}

	encoded = EncodePickupMessageResponse(pickupResp)
	if encoded[0] != byte(StatusOK) {
		t.Errorf("Expected status byte %d, got %d", StatusOK, encoded[0])
	}
}

func TestAcknowledgementRequiresExactlyOneReceipt(t *testing.T) {
	legacy := append(writeString("q"), writeString("id")...)
	valid := append(bytes.Clone(legacy), writeString("token")...)
	for _, bad := range [][]byte{legacy, append(bytes.Clone(legacy), writeString("")...), valid[:len(valid)-1], append(bytes.Clone(valid), 0)} {
		if _, err := DecodeAcknowledge(bad); err == nil {
			t.Errorf("accepted malformed acknowledgement %x", bad)
		}
	}

	req, err := DecodeAcknowledge(valid)
	if err != nil || req.QueueName != "q" || req.GUID != "id" || req.Receipt != "token" {
		t.Fatalf("bad acknowledgement: %v %v", req, err)
	}
}

func TestAvailableQueuesCodec(t *testing.T) {
	for _, bad := range [][]byte{nil, {0, 0, 0, 1}, {0, 0, 0, 0, 1}} {
		if _, err := DecodeListAvailableQueues(bad); err == nil {
			t.Fatalf("accepted %x", bad)
		}
	}
	got := EncodeListAvailableQueuesResponse([]string{"a", "é"})
	if !bytes.Equal(got, []byte{0, 0, 0, 0, 1, 'a', 0, 0, 0, 2, 0xc3, 0xa9}) {
		t.Fatalf("response %x", got)
	}
	got = EncodeListAvailableQueuesResponse([]string{"a", string(make([]byte, MaxMessageSize+1024))})
	if !bytes.Equal(got, []byte{byte(StatusMessageTooLarge)}) {
		t.Fatal("expected oversized result error")
	}
}

func TestReadFrameLimitDependsOnCommand(t *testing.T) {
	size := MaxMessageSize + 2048
	for command, want := range map[CommandType]error{CmdAddMessage: ErrMessageTooLarge, CmdPutFile: nil} {
		var buf bytes.Buffer
		if err := WriteFrame(&buf, command, make([]byte, size)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ReadFrame(&buf); err != want {
			t.Errorf("command %d: got %v, want %v", command, err, want)
		}
	}
	oversized := []byte{0x04, 0x00, 0x04, 0x01, byte(CmdPutFile)}
	if _, _, err := ReadFrame(bytes.NewReader(oversized)); err != ErrMessageTooLarge {
		t.Errorf("oversized file: %v", err)
	}
}
