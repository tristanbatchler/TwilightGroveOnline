package conn

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5"
	"github.com/tristanbatchler/TwilightGroveOnline/server/internal/central"
	"github.com/tristanbatchler/TwilightGroveOnline/server/internal/states"
	"github.com/tristanbatchler/TwilightGroveOnline/server/pkg/packets"
	"google.golang.org/protobuf/proto"
)

// How big a single message from a client can be. Game messages are tiny. Only admins upload whole levels.
const (
	maxMessageBytes      = 16 * 1024
	maxAdminMessageBytes = 32 * 1024 * 1024
)

var errMessageTooBig = errors.New("message too big")

type WebSocketClient struct {
	id                       uint32
	conn                     *websocket.Conn
	hub                      *central.Hub
	sendChan                 chan *packets.Packet // Packets to send to the client i.e. WS connection
	packetsForProcessingChan chan *packets.Packet // Packets to send to the hub
	dbTx                     *central.DbTx
	state                    central.ClientStateHandler
	logger                   *log.Logger
	remoteIp                 string
	isAdmin                  atomic.Bool // Whether the client is in the admin state
	closeOnce                sync.Once
	closedChan               chan struct{} // Closed when the connection is, to stop the write pump
}

func NewWebSocketClient(hub *central.Hub, writer http.ResponseWriter, request *http.Request) (central.ClientInterfacer, error) {
	upgrader := websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
		CheckOrigin:     func(_ *http.Request) bool { return true },
	}

	conn, err := upgrader.Upgrade(writer, request, nil)

	if err != nil {
		return nil, err
	}

	remoteIp, _, err := net.SplitHostPort(request.RemoteAddr)
	if err != nil {
		remoteIp = request.RemoteAddr
	}

	c := &WebSocketClient{
		remoteIp:                 remoteIp,
		hub:                      hub,
		conn:                     conn,
		sendChan:                 make(chan *packets.Packet, 256),
		closedChan:               make(chan struct{}),
		packetsForProcessingChan: make(chan *packets.Packet, 64),
		dbTx:                     hub.NewDbTx(),
		logger:                   log.New(log.Writer(), "Client unknown: ", log.LstdFlags),
	}

	return c, nil
}

func (c *WebSocketClient) Id() uint32 {
	return c.id
}

func (c *WebSocketClient) RemoteIp() string {
	return c.remoteIp
}

func (c *WebSocketClient) PacketsForProcessingChan() chan *packets.Packet {
	return c.packetsForProcessingChan
}

func (c *WebSocketClient) Initialize(id uint32) {
	c.id = id
	c.logger.SetPrefix(fmt.Sprintf("Client %d: ", c.id))
	c.SetState(&states.Connected{})
}

func (c *WebSocketClient) ProcessMessage(senderId uint32, message packets.Msg) {
	// The state is nil once the client has disconnected, but messages can still be on their way
	if state := c.state; state != nil {
		state.HandleMessage(senderId, message)
	}
}

func (c *WebSocketClient) SocketSend(message packets.Msg) {
	c.SocketSendAs(message, c.id)
}

func (c *WebSocketClient) SocketSendAs(message packets.Msg, senderId uint32) {
	select {
	case c.sendChan <- &packets.Packet{SenderId: senderId, Msg: message}:
	default:
		c.logger.Printf("Client %d send channel full, dropping message: %T", c.id, message)
	}
}

func (c *WebSocketClient) PassToPeer(message packets.Msg, peerId uint32) {
	if peer, exists := c.hub.Clients.Get(peerId); exists {
		peer.ProcessMessage(c.id, message)
	}
}

func (c *WebSocketClient) Broadcast(message packets.Msg, to ...[]uint32) {
	c.hub.Broadcast(c.id, message, to...)
}

// Reads one message, giving up as soon as it's bigger than this client may send
func (c *WebSocketClient) readMessage() ([]byte, error) {
	_, reader, err := c.conn.NextReader()
	if err != nil {
		return nil, err
	}

	limit := int64(maxMessageBytes)
	if c.isAdmin.Load() {
		limit = maxAdminMessageBytes
	}

	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errMessageTooBig
	}
	return data, nil
}

func (c *WebSocketClient) ReadPump() {
	defer func() {
		c.logger.Println("Closing read pump")
		c.Close("read pump closed")
	}()

	for {
		data, err := c.readMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseAbnormalClosure) {
				c.logger.Printf("unexpected closure: %v", err)
			} else {
				c.logger.Printf("normal disconnection: %v", err)
			}
			break
		}

		packet := &packets.Packet{}
		err = proto.Unmarshal(data, packet)
		if err != nil {
			c.logger.Printf("error unmarshalling data: %v", err)
			continue
		}

		// Whatever a client sends comes from that client. Never trust the sender ID in the packet: it would let
		// anyone speak for other players and NPCs (e.g. forge a merchant's response to a sale).
		packet.SenderId = c.id

		// Try putting this out to the hub for processing, but if the channel is full, just drop it
		select {
		case c.packetsForProcessingChan <- packet:
		default:
			c.logger.Printf("Client %d processing channel full, dropping message: %T", c.id, packet.Msg)
		}
	}
}

func (c *WebSocketClient) WritePump() {
	defer func() {
		c.logger.Println("Closing write pump")
		c.Close("write pump closed")
	}()

	for {
		var packet *packets.Packet
		select {
		case packet = <-c.sendChan:
		case <-c.closedChan:
			return
		}

		writer, err := c.conn.NextWriter(websocket.BinaryMessage)
		if err != nil {
			c.logger.Printf("error getting writer for %T packet, closing client: %v", packet.Msg, err)
			return
		}

		data, err := proto.Marshal(packet)
		if err != nil {
			c.logger.Printf("error marshalling %T packet, dropping: %v", packet.Msg, err)
			continue
		}

		_, writeErr := writer.Write(data)

		if writeErr != nil {
			c.logger.Printf("error writing %T packet: %v", packet.Msg, writeErr)
			continue
		}

		writer.Write([]byte{'\n'})

		if closeErr := writer.Close(); closeErr != nil {
			c.logger.Printf("error closing writer, dropping %T packet: %v", packet.Msg, closeErr)
			continue
		}
	}
}

func (c *WebSocketClient) DbTx() *central.DbTx {
	return c.dbTx
}

func (c *WebSocketClient) RunSql(sql string) (pgx.Rows, error) {
	return c.hub.RunSql(sql)
}

func (c *WebSocketClient) UtilFunctions() *central.UtilFunctions {
	return c.hub.UtilFunctions
}

func (c *WebSocketClient) SharedGameObjects() *central.SharedGameObjects {
	return c.hub.SharedGameObjects
}

func (c *WebSocketClient) GameData() *central.GameData {
	return c.hub.GameData
}

func (c *WebSocketClient) LevelPointMaps() *central.LevelPointMaps {
	return c.hub.LevelPointMaps
}

func (c *WebSocketClient) RateLimits() *central.RateLimits {
	return c.hub.RateLimits
}

func (c *WebSocketClient) SetState(state central.ClientStateHandler) {
	prevStateName := "None"
	if c.state != nil {
		prevStateName = c.state.Name()
		c.state.OnExit()
	}

	newStateName := "None"
	if state != nil {
		newStateName = state.Name()
	}

	c.logger.Printf("Switching from state %s to %s", prevStateName, newStateName)

	_, isAdmin := state.(*states.Admin)
	c.isAdmin.Store(isAdmin)

	c.state = state

	if c.state != nil {
		c.state.SetClient(c)
		c.state.OnEnter()
	}
}

// Both pumps call this when they stop, but only the first call does anything
func (c *WebSocketClient) Close(reason string) {
	c.closeOnce.Do(func() {
		c.logger.Printf("Closing client connection because: %s", reason)

		c.SetState(nil)

		c.hub.UnregisterChan <- c
		c.conn.Close()
		close(c.closedChan)
	})
}
