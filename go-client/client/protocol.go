package client

import (
	"encoding/binary"
	"io"
)

type CommandType byte

const (
	CmdEnsureQueue CommandType = 0x01
	CmdAddMessage  CommandType = 0x02
	// 0x03 and 0x04 are reserved for retired GUID-only clients.
	CmdPickupWithReceipt   CommandType = 0x05
	CmdAcknowledge         CommandType = 0x06
	CmdListAvailableQueues CommandType = 0x07
	CmdPutFile             CommandType = 0x08
	CmdGetFile             CommandType = 0x09
	CmdDeleteFile          CommandType = 0x0A
)

type StatusCode byte

const (
	StatusOK              StatusCode = 0x00
	StatusEmptyQueue      StatusCode = 0x01
	StatusNotFound        StatusCode = 0x02
	StatusInvalidChecksum StatusCode = 0x03
	StatusMessageTooLarge StatusCode = 0x04
	StatusInternalError   StatusCode = 0x05
)

const (
	MaxMessageSize = 1024 * 1024
	MaxFileSize    = 64 * 1024 * 1024
)

func writeFrame(w io.Writer, cmdType CommandType, payload []byte) error {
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

func readFrame(r io.Reader) (CommandType, []byte, error) {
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

	payload := make([]byte, length-1)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}

	return cmdType, payload, nil
}

func writeString(str string) []byte {
	length := uint32(len(str))
	buf := make([]byte, 4+length)
	binary.BigEndian.PutUint32(buf[0:4], length)
	copy(buf[4:], str)
	return buf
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

func encodeEnsureQueue(queueName string) []byte {
	return writeString(queueName)
}

func encodeAddMessage(queueName, content, checksum string) []byte {
	buf := writeString(queueName)
	buf = append(buf, writeString(content)...)
	buf = append(buf, writeString(checksum)...)
	return buf
}

func encodePickupMessage(queueName string, timeoutSeconds int, waitSeconds ...int) []byte {
	buf := writeString(queueName)
	timeoutBuf := make([]byte, 4)
	binary.BigEndian.PutUint32(timeoutBuf, uint32(timeoutSeconds))
	buf = append(buf, timeoutBuf...)

	if len(waitSeconds) > 0 && waitSeconds[0] > 0 {
		waitBuf := make([]byte, 4)
		binary.BigEndian.PutUint32(waitBuf, uint32(waitSeconds[0]))
		buf = append(buf, waitBuf...)
	}

	return buf
}

func encodeAcknowledge(queueName, guid, receipt string) []byte {
	buf := writeString(queueName)
	buf = append(buf, writeString(guid)...)
	buf = append(buf, writeString(receipt)...)
	return buf
}

func decodeAddMessageResponse(payload []byte) (StatusCode, string, error) {
	if len(payload) < 1 {
		return 0, "", io.ErrUnexpectedEOF
	}

	status := StatusCode(payload[0])
	if status != StatusOK {
		return status, "", nil
	}

	guid, _, err := readString(payload, 1)
	if err != nil {
		return 0, "", err
	}

	return status, guid, nil
}

func decodePickupMessageResponse(payload []byte) (StatusCode, *Delivery, error) {
	status, err := decodeStatusResponse(payload)
	if err != nil || status != StatusOK {
		return status, nil, err
	}
	var d Delivery
	fields := []*string{&d.GUID, &d.Content, &d.Checksum, &d.Receipt}
	offset := 1
	for _, field := range fields {
		*field, offset, err = readString(payload, offset)
		if err != nil {
			return 0, nil, err
		}
	}
	if d.Receipt == "" {
		return 0, nil, io.ErrUnexpectedEOF
	}
	return status, &d, nil
}

func decodeStatusResponse(payload []byte) (StatusCode, error) {
	if len(payload) < 1 {
		return 0, io.ErrUnexpectedEOF
	}
	return StatusCode(payload[0]), nil
}

func decodeListAvailableQueuesResponse(payload []byte) ([]string, error) {
	status, err := decodeStatusResponse(payload)
	if err != nil {
		return nil, err
	}
	switch status {
	case StatusMessageTooLarge:
		return nil, ErrMessageTooLarge
	case StatusOK:
	default:
		return nil, ErrServerError
	}
	names := []string{}
	for offset := 1; offset < len(payload); {
		name, end, err := readString(payload, offset)
		if err != nil {
			return nil, err
		}
		names = append(names, name)
		offset = end
	}
	return names, nil
}
