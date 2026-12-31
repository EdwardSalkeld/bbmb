package protocol

import (
	"encoding/binary"
	"errors"
	"io"
)

var (
	ErrMessageTooLarge = errors.New("message too large")
)

func ReadFrame(r io.Reader) (CommandType, []byte, error) {
	var length uint32
	if err := binary.Read(r, binary.BigEndian, &length); err != nil {
		return 0, nil, err
	}

	if length < 1 {
		return 0, nil, io.ErrUnexpectedEOF
	}

	var cmdType CommandType
	if err := binary.Read(r, binary.BigEndian, &cmdType); err != nil {
		return 0, nil, err
	}

	limit := uint32(MaxMessageSize + 1024)
	if cmdType == CmdPutFile {
		limit = MaxFileSize + 1024
	}
	if length > limit {
		return 0, nil, ErrMessageTooLarge
	}

	payload := make([]byte, length-1)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}

	return cmdType, payload, nil
}

func WriteFrame(w io.Writer, cmdType CommandType, payload []byte) error {
	length := uint32(len(payload) + 1)

	if err := binary.Write(w, binary.BigEndian, length); err != nil {
		return err
	}

	if err := binary.Write(w, binary.BigEndian, cmdType); err != nil {
		return err
	}

	if _, err := w.Write(payload); err != nil {
		return err
	}

	return nil
}

func readString(data []byte, offset int) (string, int, error) {
	if offset+4 > len(data) {
		return "", 0, io.ErrUnexpectedEOF
	}

	length := binary.BigEndian.Uint32(data[offset : offset+4])
	offset += 4

	if offset+int(length) > len(data) {
		return "", 0, io.ErrUnexpectedEOF
	}

	str := string(data[offset : offset+int(length)])
	offset += int(length)

	return str, offset, nil
}

func writeString(str string) []byte {
	length := uint32(len(str))
	buf := make([]byte, 4+length)
	binary.BigEndian.PutUint32(buf[0:4], length)
	copy(buf[4:], str)
	return buf
}

func DecodeEnsureQueue(payload []byte) (*EnsureQueueRequest, error) {
	queueName, _, err := readString(payload, 0)
	if err != nil {
		return nil, err
	}

	return &EnsureQueueRequest{
		QueueName: queueName,
	}, nil
}

func EncodeEnsureQueueResponse(resp *EnsureQueueResponse) []byte {
	return []byte{byte(resp.Status)}
}

func DecodeAddMessage(payload []byte) (*AddMessageRequest, error) {
	offset := 0

	queueName, newOffset, err := readString(payload, offset)
	if err != nil {
		return nil, err
	}
	offset = newOffset

	content, newOffset, err := readString(payload, offset)
	if err != nil {
		return nil, err
	}
	offset = newOffset

	checksum, _, err := readString(payload, offset)
	if err != nil {
		return nil, err
	}

	return &AddMessageRequest{
		QueueName: queueName,
		Content:   content,
		Checksum:  checksum,
	}, nil
}

func EncodeAddMessageResponse(resp *AddMessageResponse) []byte {
	buf := []byte{byte(resp.Status)}
	if resp.Status == StatusOK {
		buf = append(buf, writeString(resp.GUID)...)
	}
	return buf
}

func DecodePickupMessage(payload []byte) (*PickupMessageRequest, error) {
	queueName, offset, err := readString(payload, 0)
	if err != nil {
		return nil, err
	}

	if offset+4 > len(payload) {
		return nil, io.ErrUnexpectedEOF
	}

	timeoutSeconds := int(binary.BigEndian.Uint32(payload[offset : offset+4]))
	offset += 4

	waitSeconds := 0
	switch len(payload) - offset {
	case 0:
		// Non-blocking pickup: queue_name + timeout_seconds
	case 4:
		// Optional wait: queue_name + timeout_seconds + wait_seconds
		waitSeconds = int(binary.BigEndian.Uint32(payload[offset : offset+4]))
	default:
		return nil, io.ErrUnexpectedEOF
	}

	return &PickupMessageRequest{
		QueueName:      queueName,
		TimeoutSeconds: timeoutSeconds,
		WaitSeconds:    waitSeconds,
	}, nil
}

func EncodePickupMessageResponse(resp *PickupMessageResponse) []byte {
	buf := []byte{byte(resp.Status)}
	if resp.Status == StatusOK {
		buf = append(buf, writeString(resp.GUID)...)
		buf = append(buf, writeString(resp.Content)...)
		buf = append(buf, writeString(resp.Checksum)...)
		buf = append(buf, writeString(resp.Receipt)...)
	}
	return buf
}

func DecodeAcknowledge(payload []byte) (*AcknowledgeRequest, error) {
	queueName, offset, err := readString(payload, 0)
	if err != nil {
		return nil, err
	}
	guid, offset, err := readString(payload, offset)
	if err != nil {
		return nil, err
	}

	receipt, offset, err := readString(payload, offset)
	if err != nil || receipt == "" {
		return nil, errors.New("missing receipt")
	}
	if offset != len(payload) {
		return nil, errors.New("unexpected acknowledgement data")
	}
	return &AcknowledgeRequest{
		Receipt:   receipt,
		QueueName: queueName,
		GUID:      guid,
	}, nil
}

func EncodeAcknowledgeResponse(resp *AcknowledgeResponse) []byte {
	return []byte{byte(resp.Status)}
}

func DecodeListAvailableQueues(payload []byte) (string, error) {
	prefix, end, err := readString(payload, 0)
	if err != nil {
		return "", err
	}
	if end != len(payload) {
		return "", errors.New("unexpected data after queue prefix")
	}
	return prefix, nil
}

func EncodeListAvailableQueuesResponse(names []string) []byte {
	// Fit the entire result in one frame. A partial list could starve queues.
	size := 1
	for _, name := range names {
		size += 4 + len(name)
		if size+1 > MaxMessageSize+1024 {
			return []byte{byte(StatusMessageTooLarge)}
		}
	}
	payload := make([]byte, 1, size)
	payload[0] = byte(StatusOK)
	for _, name := range names {
		payload = binary.BigEndian.AppendUint32(payload, uint32(len(name)))
		payload = append(payload, name...)
	}
	return payload
}

// File bytes run to the end of the frame, so they need no length prefix.
func DecodePutFile(payload []byte) (checksum string, data []byte, err error) {
	checksum, offset, err := readString(payload, 0)
	if err != nil {
		return "", nil, err
	}
	return checksum, payload[offset:], nil
}

func EncodePutFileResponse(id string) []byte {
	return append([]byte{byte(StatusOK)}, writeString(id)...)
}

// DecodeFileID reads the payload shared by the get and delete commands.
func DecodeFileID(payload []byte) (string, error) {
	id, end, err := readString(payload, 0)
	if err != nil {
		return "", err
	}
	if end != len(payload) {
		return "", errors.New("unexpected data after file ID")
	}
	return id, nil
}

func EncodeGetFileResponse(checksum string, data []byte) []byte {
	buf := make([]byte, 0, 1+4+len(checksum)+len(data))
	buf = append(buf, byte(StatusOK))
	buf = append(buf, writeString(checksum)...)
	return append(buf, data...)
}
