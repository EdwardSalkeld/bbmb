package protocol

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
	MaxMessageSize = 1024 * 1024 // 1MB
	// Files stay on disk, so their limit can be higher than the message limit.
	MaxFileSize = 64 * 1024 * 1024 // 64MB
)

type EnsureQueueRequest struct {
	QueueName string
}

type EnsureQueueResponse struct {
	Status StatusCode
}

type AddMessageRequest struct {
	QueueName string
	Content   string
	Checksum  string
}

type AddMessageResponse struct {
	Status StatusCode
	GUID   string
}

type PickupMessageRequest struct {
	QueueName      string
	TimeoutSeconds int
	WaitSeconds    int
}

type PickupMessageResponse struct {
	Receipt  string
	Status   StatusCode
	GUID     string
	Content  string
	Checksum string
}

type AcknowledgeRequest struct {
	Receipt   string
	QueueName string
	GUID      string
}

type AcknowledgeResponse struct {
	Status StatusCode
}
