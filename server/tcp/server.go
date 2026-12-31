package tcp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"time"

	"github.com/edsalkeld/bbmb/server/files"
	"github.com/edsalkeld/bbmb/server/metrics"
	"github.com/edsalkeld/bbmb/server/protocol"
	"github.com/edsalkeld/bbmb/server/queue"
)

type Server struct {
	address   string
	manager   *queue.Manager
	files     *files.Store
	collector *metrics.Collector
}

func NewServer(address string, manager *queue.Manager, store *files.Store, collector *metrics.Collector) *Server {
	return &Server{
		address:   address,
		manager:   manager,
		files:     store,
		collector: collector,
	}
}

func (s *Server) Start() error {
	listener, err := net.Listen("tcp", s.address)
	if err != nil {
		return fmt.Errorf("failed to start TCP server: %w", err)
	}

	log.Printf("TCP server listening on %s", s.address)

	for {
		conn, err := listener.Accept()
		if err != nil {
			log.Printf("failed to accept connection: %v", err)
			continue
		}

		go s.handleConnection(conn)
	}
}

func (s *Server) handleConnection(conn net.Conn) {
	s.collector.IncrActiveConnections()
	defer func() {
		s.collector.DecrActiveConnections()
		conn.Close()
	}()

	for {
		cmdType, payload, err := protocol.ReadFrame(conn)
		if err != nil {
			if err.Error() != "EOF" {
				log.Printf("error reading frame: %v", err)
			}
			return
		}

		var response []byte

		switch cmdType {
		case protocol.CmdListAvailableQueues:
			prefix, err := protocol.DecodeListAvailableQueues(payload)
			if err != nil {
				response = []byte{byte(protocol.StatusInternalError)}
			} else {
				response = protocol.EncodeListAvailableQueuesResponse(s.manager.ListAvailableQueues(prefix))
			}
		case protocol.CmdEnsureQueue:
			response = s.handleEnsureQueue(payload)
		case protocol.CmdAddMessage:
			response = s.handleAddMessage(payload)
		case protocol.CmdPickupWithReceipt:
			response = s.handlePickupMessage(payload)
		case protocol.CmdAcknowledge:
			response = s.handleAcknowledge(payload)
		case protocol.CmdPutFile:
			response = s.handlePutFile(payload)
		case protocol.CmdGetFile:
			response = s.handleGetFile(payload)
		case protocol.CmdDeleteFile:
			response = s.handleDeleteFile(payload)
		default:
			log.Printf("unknown command type: %d", cmdType)
			return
		}

		if err := protocol.WriteFrame(conn, cmdType, response); err != nil {
			log.Printf("error writing response: %v", err)
			return
		}
	}
}

func (s *Server) handleEnsureQueue(payload []byte) []byte {
	req, err := protocol.DecodeEnsureQueue(payload)
	if err != nil {
		return protocol.EncodeEnsureQueueResponse(&protocol.EnsureQueueResponse{
			Status: protocol.StatusInternalError,
		})
	}

	if err := s.manager.EnsureQueue(req.QueueName); err != nil {
		log.Printf("Queue write failed: %v", err)
		return protocol.EncodeEnsureQueueResponse(&protocol.EnsureQueueResponse{Status: protocol.StatusInternalError})
	}

	return protocol.EncodeEnsureQueueResponse(&protocol.EnsureQueueResponse{
		Status: protocol.StatusOK,
	})
}

func (s *Server) handleAddMessage(payload []byte) []byte {
	req, err := protocol.DecodeAddMessage(payload)
	if err != nil {
		return protocol.EncodeAddMessageResponse(&protocol.AddMessageResponse{
			Status: protocol.StatusInternalError,
		})
	}

	if len(req.Content) > protocol.MaxMessageSize {
		return protocol.EncodeAddMessageResponse(&protocol.AddMessageResponse{
			Status: protocol.StatusMessageTooLarge,
		})
	}

	hash := sha256.Sum256([]byte(req.Content))
	expectedChecksum := hex.EncodeToString(hash[:])

	if expectedChecksum != req.Checksum {
		return protocol.EncodeAddMessageResponse(&protocol.AddMessageResponse{
			Status: protocol.StatusInvalidChecksum,
		})
	}

	q, exists := s.manager.GetQueue(req.QueueName)
	if !exists {
		if err := s.manager.EnsureQueue(req.QueueName); err != nil {
			log.Printf("Queue write failed: %v", err)
			return protocol.EncodeAddMessageResponse(&protocol.AddMessageResponse{Status: protocol.StatusInternalError})
		}
		q, _ = s.manager.GetQueue(req.QueueName)
	}

	msg, err := queue.NewMessage(req.Content, req.Checksum)
	if err != nil {
		return protocol.EncodeAddMessageResponse(&protocol.AddMessageResponse{
			Status: protocol.StatusInternalError,
		})
	}

	if err := q.Add(msg); err != nil {
		log.Printf("Queue write failed: %v", err)
		return protocol.EncodeAddMessageResponse(&protocol.AddMessageResponse{Status: protocol.StatusInternalError})
	}
	s.collector.IncrMessagesAdded()

	return protocol.EncodeAddMessageResponse(&protocol.AddMessageResponse{
		Status: protocol.StatusOK,
		GUID:   msg.ID,
	})
}

func (s *Server) handlePickupMessage(payload []byte) []byte {
	req, err := protocol.DecodePickupMessage(payload)
	if err != nil {
		return protocol.EncodePickupMessageResponse(&protocol.PickupMessageResponse{
			Status: protocol.StatusInternalError,
		})
	}

	q, exists := s.manager.GetQueue(req.QueueName)
	if !exists {
		return protocol.EncodePickupMessageResponse(&protocol.PickupMessageResponse{
			Status: protocol.StatusEmptyQueue,
		})
	}

	waitStart := time.Time{}
	if req.WaitSeconds > 0 {
		s.collector.IncrPickupWaits()
		waitStart = time.Now()
	}

	msg, err := q.PickupWithReceipt(req.TimeoutSeconds, req.WaitSeconds)
	if req.WaitSeconds > 0 {
		s.collector.ObservePickupWaitDuration(time.Since(waitStart))
	}
	if err == queue.ErrQueueEmpty {
		if req.WaitSeconds > 0 {
			s.collector.IncrEmptyAfterWait()
		}
		return protocol.EncodePickupMessageResponse(&protocol.PickupMessageResponse{
			Status: protocol.StatusEmptyQueue,
		})
	}
	if err != nil {
		log.Printf("Queue write failed: %v", err)
		return protocol.EncodePickupMessageResponse(&protocol.PickupMessageResponse{
			Status: protocol.StatusInternalError,
		})
	}

	s.collector.IncrMessagesPickedUp()

	return protocol.EncodePickupMessageResponse(&protocol.PickupMessageResponse{
		Status:   protocol.StatusOK,
		GUID:     msg.ID,
		Content:  msg.Content,
		Checksum: msg.Checksum,
		Receipt:  msg.Receipt,
	})
}

func (s *Server) handleAcknowledge(payload []byte) []byte {
	req, err := protocol.DecodeAcknowledge(payload)
	if err != nil {
		return protocol.EncodeAcknowledgeResponse(&protocol.AcknowledgeResponse{
			Status: protocol.StatusInternalError,
		})
	}

	q, exists := s.manager.GetQueue(req.QueueName)
	if !exists {
		return protocol.EncodeAcknowledgeResponse(&protocol.AcknowledgeResponse{
			Status: protocol.StatusNotFound,
		})
	}

	err = q.Acknowledge(req.GUID, req.Receipt)
	if err == queue.ErrMessageNotFound {
		return protocol.EncodeAcknowledgeResponse(&protocol.AcknowledgeResponse{
			Status: protocol.StatusNotFound,
		})
	}
	if err != nil {
		log.Printf("Queue write failed: %v", err)
		return protocol.EncodeAcknowledgeResponse(&protocol.AcknowledgeResponse{
			Status: protocol.StatusInternalError,
		})
	}

	s.collector.IncrMessagesDeleted()

	return protocol.EncodeAcknowledgeResponse(&protocol.AcknowledgeResponse{
		Status: protocol.StatusOK,
	})
}

func (s *Server) handlePutFile(payload []byte) []byte {
	checksum, data, err := protocol.DecodePutFile(payload)
	if err != nil {
		return []byte{byte(protocol.StatusInternalError)}
	}
	if len(data) > protocol.MaxFileSize {
		return []byte{byte(protocol.StatusMessageTooLarge)}
	}
	if files.Checksum(data) != checksum {
		return []byte{byte(protocol.StatusInvalidChecksum)}
	}
	id, err := s.files.Put(checksum, data)
	if err != nil {
		return fileErrorResponse("write", err)
	}
	return protocol.EncodePutFileResponse(id)
}

func (s *Server) handleGetFile(payload []byte) []byte {
	id, err := protocol.DecodeFileID(payload)
	if err != nil {
		return []byte{byte(protocol.StatusInternalError)}
	}
	checksum, data, err := s.files.Get(id)
	if err != nil {
		return fileErrorResponse("read", err)
	}
	return protocol.EncodeGetFileResponse(checksum, data)
}

func (s *Server) handleDeleteFile(payload []byte) []byte {
	id, err := protocol.DecodeFileID(payload)
	if err != nil {
		return []byte{byte(protocol.StatusInternalError)}
	}
	if err := s.files.Delete(id); err != nil {
		return fileErrorResponse("delete", err)
	}
	return []byte{byte(protocol.StatusOK)}
}

func fileErrorResponse(operation string, err error) []byte {
	if errors.Is(err, files.ErrNotFound) {
		return []byte{byte(protocol.StatusNotFound)}
	}
	log.Printf("File %s failed: %v", operation, err)
	return []byte{byte(protocol.StatusInternalError)}
}
