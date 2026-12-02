package c1device

import (
	"encoding/binary"
	"errors"
	"os"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	DefaultIMESocket   = "/run/c1-ime/socket"
	IMEProtocolVersion = 1
	IMEMaxPacket       = 8192
	IMEMaxCandidates   = 5
	IMETextCapacity    = 1024

	imeWireMagic       = 0x4331494d // "C1IM"
	imeWireReplyBit    = 0x8000
	imeWireReqHeader   = 32
	imeWireReplyHeader = 40
)

// Wire v1 operations.
const (
	IMEOpStatus  uint32 = 1
	IMEOpMode    uint32 = 2
	IMEOpPurpose uint32 = 3
	IMEOpKey     uint32 = 4
	IMEOpSelect  uint32 = 5
	IMEOpPage    uint32 = 6
	IMEOpCancel  uint32 = 7
)

// Mode, purpose, and page values.
const (
	IMEModeEnglish     uint32 = 0
	IMEModeChinese     uint32 = 1
	IMEPurposeNormal   uint32 = 0
	IMEPurposePassword uint32 = 1
	IMEPagePrevious    uint32 = 0
	IMEPageNext        uint32 = 1
)

// Wire v1 response flags.
const (
	IMEFlagReady     uint32 = 1 << 0
	IMEFlagConsumed  uint32 = 1 << 1
	IMEFlagChinese   uint32 = 1 << 2
	IMEFlagPassword  uint32 = 1 << 3
	IMEFlagComposing uint32 = 1 << 4
	IMEFlagTruncated uint32 = 1 << 5
)

// Wire v1 response status codes.
const (
	IMEStatusOK         uint32 = 0
	IMEStatusBadRequest uint32 = 1
	IMEStatusLimit      uint32 = 2
)

// X11-compatible keysym values understood by c1-ime-service.
const (
	IMEKeyBackspace uint32 = 0xff08
	IMEKeyReturn    uint32 = 0xff0d
	IMEKeyEscape    uint32 = 0xff1b
	IMEKeyLeft      uint32 = 0xff51
	IMEKeyUp        uint32 = 0xff52
	IMEKeyRight     uint32 = 0xff53
	IMEKeyDown      uint32 = 0xff54
	IMEKeyPageUp    uint32 = 0xff55
	IMEKeyPageDown  uint32 = 0xff56
	IMEKeySpace     uint32 = 0x20
)

// Supported X11/Rime modifier masks.
const (
	IMEModShift   uint32 = 1
	IMEModLock    uint32 = 2
	IMEModControl uint32 = 4
	IMEModAlt     uint32 = 8
	IMEModSuper   uint32 = 64
)

var (
	ErrIMEUnavailable = errors.New("c1device: IME service unavailable")
	ErrIMEProtocol    = errors.New("c1device: IME protocol error")
	ErrIMETimeout     = errors.New("c1device: IME request timed out")
	ErrIMEClosed      = errors.New("c1device: IME client closed")
)

const defaultIMETimeout = 5 * time.Second

// IMERequest mirrors struct c1_ime_request in the C17 Wire v1 SDK.
type IMERequest struct {
	Operation uint32
	Keysym    uint32
	Modifiers uint32
	Value     uint32
}

// IMEResponse mirrors struct c1_ime_response in the C17 Wire v1 SDK.
type IMEResponse struct {
	Sequence   uint32
	Request    IMERequest
	Flags      uint32
	Status     uint32
	Preedit    string
	Commit     string
	Candidates []string
}

func (r IMEResponse) Ready() bool        { return r.Flags&IMEFlagReady != 0 }
func (r IMEResponse) Consumed() bool     { return r.Flags&IMEFlagConsumed != 0 }
func (r IMEResponse) Chinese() bool      { return r.Flags&IMEFlagChinese != 0 }
func (r IMEResponse) Password() bool     { return r.Flags&IMEFlagPassword != 0 }
func (r IMEResponse) Composing() bool    { return r.Flags&IMEFlagComposing != 0 }
func (r IMEResponse) Truncated() bool    { return r.Flags&IMEFlagTruncated != 0 }
func (r IMEResponse) LimitReached() bool { return r.Status == IMEStatusLimit }

type imeConn interface {
	WritePacket(pkt []byte, timeout time.Duration) error
	ReadPacket(buf []byte, timeout time.Duration) (int, error)
	Close() error
}

// IMEClient connects a third-party Go application to the C1ancher built-in
// Chinese IME service over AF_UNIX SOCK_SEQPACKET (Wire v1).
//
// Focus rule: the service allows one focused client at a time. Open IMEClient
// only while a text input field is focused, and call Close() immediately when
// focus leaves or before entering password fields.
type IMEClient struct {
	mu      sync.Mutex
	conn    imeConn
	timeout time.Duration
	nextSeq uint32
	buf     [IMEMaxPacket]byte
}

// IMESocketPath returns C1_IME_SOCKET if set, otherwise DefaultIMESocket.
func IMESocketPath() string {
	if p := os.Getenv("C1_IME_SOCKET"); p != "" {
		return p
	}
	return DefaultIMESocket
}

// IMESupported reports whether the built-in IME socket is currently present
// with valid permissions, without opening a connection or stealing IME focus.
func IMESupported() bool {
	return imeSocketPresent(IMESocketPath())
}

// OpenIME connects to the default launcher IME socket (or C1_IME_SOCKET) and
// verifies that the service reports Ready.
func OpenIME() (*IMEClient, error) {
	return OpenIMEAt(IMESocketPath(), defaultIMETimeout)
}

// OpenIMEAt connects to a specific IME socket path with a bounded request timeout.
func OpenIMEAt(socketPath string, timeout time.Duration) (*IMEClient, error) {
	if socketPath == "" {
		socketPath = DefaultIMESocket
	}
	if timeout <= 0 {
		timeout = defaultIMETimeout
	}
	conn, err := openIMEConn(socketPath)
	if err != nil {
		return nil, err
	}
	client := newIMEClient(conn, timeout)
	resp, err := client.Status()
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	if resp.Status != IMEStatusOK || !resp.Ready() {
		_ = client.Close()
		return nil, ErrIMEUnavailable
	}
	return client, nil
}

func newIMEClient(conn imeConn, timeout time.Duration) *IMEClient {
	if timeout <= 0 {
		timeout = defaultIMETimeout
	}
	return &IMEClient{
		conn:    conn,
		timeout: timeout,
		nextSeq: 1,
	}
}

// Close closes the IME connection immediately and releases focus.
func (c *IMEClient) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return nil
	}
	err := c.conn.Close()
	c.conn = nil
	return err
}

func (c *IMEClient) roundTrip(req IMERequest) (IMEResponse, error) {
	if c == nil {
		return IMEResponse{}, ErrIMEClosed
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return IMEResponse{}, ErrIMEClosed
	}
	if c.nextSeq == 0 {
		c.nextSeq = 1
	}
	seq := c.nextSeq
	pkt, err := encodeIMERequest(req, seq)
	if err != nil {
		return IMEResponse{}, err
	}
	c.nextSeq++
	if c.nextSeq == 0 {
		c.nextSeq = 1
	}
	if err := c.conn.WritePacket(pkt[:], c.timeout); err != nil {
		_ = c.conn.Close()
		c.conn = nil
		return IMEResponse{}, err
	}
	n, err := c.conn.ReadPacket(c.buf[:], c.timeout)
	if err != nil {
		_ = c.conn.Close()
		c.conn = nil
		return IMEResponse{}, err
	}
	resp, err := decodeIMEResponse(c.buf[:n], req, seq)
	if err != nil {
		_ = c.conn.Close()
		c.conn = nil
		return IMEResponse{}, err
	}
	return resp, nil
}

func (c *IMEClient) Status() (IMEResponse, error) {
	return c.roundTrip(IMERequest{Operation: IMEOpStatus})
}

func (c *IMEClient) SetChinese(enabled bool) (IMEResponse, error) {
	mode := IMEModeEnglish
	if enabled {
		mode = IMEModeChinese
	}
	return c.roundTrip(IMERequest{Operation: IMEOpMode, Value: mode})
}

func (c *IMEClient) SetPassword(password bool) (IMEResponse, error) {
	purpose := IMEPurposeNormal
	if password {
		purpose = IMEPurposePassword
	}
	return c.roundTrip(IMERequest{Operation: IMEOpPurpose, Value: purpose})
}

func (c *IMEClient) SendKey(keysym, modifiers uint32) (IMEResponse, error) {
	return c.roundTrip(IMERequest{
		Operation: IMEOpKey,
		Keysym:    keysym,
		Modifiers: modifiers,
	})
}

func (c *IMEClient) Select(index int) (IMEResponse, error) {
	if index < 0 || index >= IMEMaxCandidates {
		return IMEResponse{}, ErrIMEProtocol
	}
	return c.roundTrip(IMERequest{Operation: IMEOpSelect, Value: uint32(index)})
}

func (c *IMEClient) PageNext() (IMEResponse, error) {
	return c.roundTrip(IMERequest{Operation: IMEOpPage, Value: IMEPageNext})
}

func (c *IMEClient) PagePrev() (IMEResponse, error) {
	return c.roundTrip(IMERequest{Operation: IMEOpPage, Value: IMEPagePrevious})
}

func (c *IMEClient) Cancel() (IMEResponse, error) {
	return c.roundTrip(IMERequest{Operation: IMEOpCancel})
}

// EventToIMEKeysym maps a c1device input Event into a Wire v1 keysym.
// Returns (0, false) for events that do not map to an IME key.
func EventToIMEKeysym(ev Event) (uint32, bool) {
	switch ev.Key {
	case KeyRune:
		if ev.Rune == '\b' || ev.Rune == 0x7f {
			return IMEKeyBackspace, true
		}
		if ev.Rune == '\r' || ev.Rune == '\n' {
			return IMEKeyReturn, true
		}
		if ev.Rune >= 0x20 && ev.Rune <= 0x7e {
			return uint32(ev.Rune), true
		}
		return 0, false
	case KeyOK:
		return IMEKeyReturn, true
	case KeyBack:
		return IMEKeyEscape, true
	case KeyLeft:
		return IMEKeyLeft, true
	case KeyRight:
		return IMEKeyRight, true
	case KeyUp:
		return IMEKeyUp, true
	case KeyDown:
		return IMEKeyDown, true
	case KeyVolumeUp:
		return IMEKeyPageDown, true
	case KeyVolumeDown:
		return IMEKeyPageUp, true
	default:
		return 0, false
	}
}

// SendEvent forwards a mapped c1device.Event to the IME. If the event does not
// correspond to an IME key, mapped is false and no request is sent.
func (c *IMEClient) SendEvent(ev Event) (resp IMEResponse, mapped bool, err error) {
	keysym, ok := EventToIMEKeysym(ev)
	if !ok {
		return IMEResponse{}, false, nil
	}
	resp, err = c.SendKey(keysym, 0)
	return resp, true, err
}

func validIMERequest(req IMERequest) bool {
	if req.Operation < IMEOpStatus || req.Operation > IMEOpCancel {
		return false
	}
	if req.Operation == IMEOpKey {
		return req.Value == 0 && req.Keysym != 0
	}
	if req.Keysym != 0 || req.Modifiers != 0 {
		return false
	}
	switch req.Operation {
	case IMEOpMode:
		return req.Value <= IMEModeChinese
	case IMEOpPurpose:
		return req.Value <= IMEPurposePassword
	case IMEOpSelect:
		return req.Value < IMEMaxCandidates
	case IMEOpPage:
		return req.Value <= IMEPageNext
	default:
		return req.Value == 0
	}
}

func encodeIMERequest(req IMERequest, seq uint32) ([imeWireReqHeader]byte, error) {
	var out [imeWireReqHeader]byte
	if seq == 0 || !validIMERequest(req) {
		return out, ErrIMEProtocol
	}
	binary.BigEndian.PutUint32(out[0:4], imeWireMagic)
	binary.BigEndian.PutUint16(out[4:6], IMEProtocolVersion)
	binary.BigEndian.PutUint16(out[6:8], uint16(req.Operation))
	binary.BigEndian.PutUint32(out[8:12], seq)
	binary.BigEndian.PutUint32(out[12:16], imeWireReqHeader)
	binary.BigEndian.PutUint32(out[16:20], req.Keysym)
	binary.BigEndian.PutUint32(out[20:24], req.Modifiers)
	binary.BigEndian.PutUint32(out[24:28], req.Value)
	binary.BigEndian.PutUint32(out[28:32], 0)
	return out, nil
}

func validIMEText(b []byte) bool {
	if len(b) >= IMETextCapacity {
		return false
	}
	for _, c := range b {
		if c == 0 {
			return false
		}
	}
	return utf8.Valid(b)
}

func decodeIMEResponse(data []byte, expectedReq IMERequest, expectedSeq uint32) (IMEResponse, error) {
	if len(data) < imeWireReplyHeader || len(data) > IMEMaxPacket {
		return IMEResponse{}, ErrIMEProtocol
	}
	magic := binary.BigEndian.Uint32(data[0:4])
	version := binary.BigEndian.Uint16(data[4:6])
	op := binary.BigEndian.Uint16(data[6:8])
	seq := binary.BigEndian.Uint32(data[8:12])
	length := binary.BigEndian.Uint32(data[12:16])
	keysym := binary.BigEndian.Uint32(data[16:20])
	flags := binary.BigEndian.Uint32(data[20:24])
	status := binary.BigEndian.Uint32(data[24:28])
	reserved := binary.BigEndian.Uint32(data[28:32])
	preeditLen := int(binary.BigEndian.Uint16(data[32:34]))
	commitLen := int(binary.BigEndian.Uint16(data[34:36]))
	candCount := int(binary.BigEndian.Uint16(data[36:38]))
	reserved2 := binary.BigEndian.Uint16(data[38:40])

	if magic != imeWireMagic || version != IMEProtocolVersion ||
		uint32(op) != (expectedReq.Operation|imeWireReplyBit) ||
		seq != expectedSeq || int(length) != len(data) ||
		keysym != expectedReq.Keysym || status > IMEStatusLimit ||
		reserved != 0 || reserved2 != 0 ||
		preeditLen >= IMETextCapacity || commitLen >= IMETextCapacity ||
		candCount > IMEMaxCandidates {
		return IMEResponse{}, ErrIMEProtocol
	}

	pos := imeWireReplyHeader
	if pos+preeditLen+commitLen > len(data) {
		return IMEResponse{}, ErrIMEProtocol
	}
	preBytes := data[pos : pos+preeditLen]
	pos += preeditLen
	commitBytes := data[pos : pos+commitLen]
	pos += commitLen
	if !validIMEText(preBytes) || !validIMEText(commitBytes) {
		return IMEResponse{}, ErrIMEProtocol
	}

	var candidates []string
	if candCount > 0 {
		candidates = make([]string, 0, candCount)
	}
	for i := 0; i < candCount; i++ {
		if pos+2 > len(data) {
			return IMEResponse{}, ErrIMEProtocol
		}
		itemLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
		pos += 2
		if itemLen >= IMETextCapacity || pos+itemLen > len(data) {
			return IMEResponse{}, ErrIMEProtocol
		}
		item := data[pos : pos+itemLen]
		pos += itemLen
		if !validIMEText(item) {
			return IMEResponse{}, ErrIMEProtocol
		}
		candidates = append(candidates, string(item))
	}
	if pos != len(data) {
		return IMEResponse{}, ErrIMEProtocol
	}

	return IMEResponse{
		Sequence:   seq,
		Request:    expectedReq,
		Flags:      flags,
		Status:     status,
		Preedit:    string(preBytes),
		Commit:     string(commitBytes),
		Candidates: candidates,
	}, nil
}
